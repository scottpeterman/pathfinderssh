// internal/sshcore/dial.go
// Dialing: direct targets and jump-host (bastion) tunneling.
//
// The one invariant carried over from the tetherssh backend, on purpose and
// with emphasis: the jump-host hop and the target hop use the IDENTICAL
// algorithm policy and host-key preference order. Diverging them is what
// produced false host-key MISMATCH reports when the same box was reached
// both directly and as a bastion.
package sshcore

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Client is an established SSH connection, plus the bastion client when the
// target was reached through a jump host.
type Client struct {
	ssh  *ssh.Client
	jump *ssh.Client // nil for direct connections
	addr string

	// Close runs once. The keepalive and the owner can both reach it, and
	// the owner's call must not report the keepalive's teardown as an error.
	closeOnce sync.Once
	closeErr  error
}

// SSH exposes the underlying x/crypto client for higher layers (netexec).
func (c *Client) SSH() *ssh.Client { return c.ssh }

// Addr returns the target address this client dialed ("host:port"). This is
// the string that was dialed, which may be a name.
func (c *Client) Addr() string { return c.addr }

// RemoteAddr returns the peer address of the underlying connection, which is
// the resolved address rather than the string that was dialed. A device
// reached by name on one hop and by address on another is only recognizable
// as one device if something records the address it actually answered on.
//
// Through a jump host this is the tunneled connection's view and may still be
// a name, in which case the caller gets no worse than Addr gives it.
func (c *Client) RemoteAddr() string {
	if c.ssh == nil || c.ssh.Conn == nil {
		return ""
	}
	ra := c.ssh.Conn.RemoteAddr()
	if ra == nil {
		return ""
	}
	return ra.String()
}

// Close tears down the target connection, then the bastion. It closes the
// underlying net.Conn directly, so it never waits on the peer and unblocks
// any Read, Write or request parked on this connection. Idempotent.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		if c.ssh != nil {
			c.closeErr = c.ssh.Close()
		}
		if c.jump != nil {
			if err := c.jump.Close(); err != nil && c.closeErr == nil {
				c.closeErr = err
			}
		}
	})
	return c.closeErr
}

// handshake runs the SSH handshake on conn, bounded by timeout.
//
// conn.SetDeadline cannot do this job on every path: through a jump host,
// conn is an SSH channel, and x/crypto's channel conn rejects deadlines, so
// the old SetDeadline call was a silent no-op there and a target that
// accepted the forwarded TCP but never spoke SSH hung Dial indefinitely.
// ssh.Dial, used for the bastion itself, bounds only the TCP connect.
// Closing conn from a timer unblocks the handshake on any conn type.
func handshake(conn net.Conn, addr string, cfg *ssh.ClientConfig, timeout time.Duration) (*ssh.Client, error) {
	timer := time.AfterFunc(timeout, func() { conn.Close() })
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if !timer.Stop() {
		// The timer fired, whatever NewClientConn returned.
		if err == nil {
			sshConn.Close()
		}
		return nil, fmt.Errorf("SSH handshake with %s: no response within %s", addr, timeout)
	}
	if err != nil {
		conn.Close()
		// EOF here is the classic "TCP connected, then the peer vanished"
		// case — offline gear, wrong port, or a non-SSH listener.
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("SSH handshake with %s: host closed the connection (EOF) — usually offline, wrong port, or not an SSH service", addr)
		}
		return nil, fmt.Errorf("SSH handshake with %s: %w", addr, err)
	}
	return ssh.NewClient(sshConn, chans, reqs), nil
}

// setTCPKeepalive tightens OS keepalive on a direct TCP connection. The SSH
// keepalive is the real detector; this is a backstop that costs nothing and
// also keeps idle NAT/firewall state alive.
func setTCPKeepalive(conn net.Conn) {
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetKeepAliveConfig(net.KeepAliveConfig{
			Enable:   true,
			Idle:     30 * time.Second,
			Interval: 10 * time.Second,
			Count:    3,
		})
	}
}

// Dial connects to cfg.Host, tunneling through cfg.Jump when configured.
func Dial(cfg Config) (*Client, error) {
	c := cfg.withDefaults()
	addr := net.JoinHostPort(c.Host, fmt.Sprintf("%d", c.Port))

	authMethods, err := buildAuthMethods(&c)
	if err != nil {
		return nil, err
	}
	hostKeyCB, err := buildHostKeyCallback(&c)
	if err != nil {
		return nil, err
	}

	clientConfig := &ssh.ClientConfig{
		User:              c.Username,
		Auth:              authMethods,
		HostKeyCallback:   hostKeyCB,
		Timeout:           c.Timeout,
		Config:            algorithmPolicy(c.LegacyAlgorithms),
		HostKeyAlgorithms: hostKeyAlgos(c.LegacyAlgorithms),
	}

	var (
		conn       net.Conn
		jumpClient *ssh.Client
	)

	if c.Jump != nil && c.Jump.Host != "" {
		jumpClient, err = dialJump(&c, hostKeyCB)
		if err != nil {
			return nil, err
		}
		// Opening the direct-tcpip channel waits on the bastion's reply with
		// no deadline of its own; a bastion that stopped answering after
		// auth would park Dial here forever.
		timer := time.AfterFunc(c.Timeout, func() { jumpClient.Close() })
		conn, err = jumpClient.Dial("tcp", addr)
		fired := !timer.Stop()
		if err != nil || fired {
			jumpClient.Close()
			if conn != nil {
				conn.Close()
			}
			if fired {
				return nil, fmt.Errorf("reach %s through jump host: no response within %s", addr, c.Timeout)
			}
			return nil, fmt.Errorf("reach %s through jump host: %w", addr, err)
		}
	} else {
		conn, err = net.DialTimeout("tcp", addr, c.Timeout)
		if err != nil {
			return nil, fmt.Errorf("connect to %s: %w", addr, err)
		}
	}

	setTCPKeepalive(conn)

	target, err := handshake(conn, addr, clientConfig, c.Timeout)
	if err != nil {
		if jumpClient != nil {
			jumpClient.Close()
		}
		return nil, err
	}

	client := &Client{
		ssh:  target,
		jump: jumpClient,
		addr: addr,
	}
	// On the target only. Its probes traverse the bastion, so a dead
	// bastion is detected too, and Close takes both down.
	client.startKeepalive(c.KeepaliveInterval, c.KeepaliveMaxMissed)
	return client, nil
}

// dialJump establishes the bastion connection. Same algorithm policy, same
// host-key callback, same known_hosts file as the target hop.
func dialJump(c *Config, hostKeyCB ssh.HostKeyCallback) (*ssh.Client, error) {
	j := c.Jump
	port := j.Port
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(j.Host, fmt.Sprintf("%d", port))

	var methods []ssh.AuthMethod
	if j.PrivateKeyPath != "" {
		keyData, err := readKeyFile(j.PrivateKeyPath)
		if err != nil {
			return nil, fmt.Errorf("jump host key: %w", err)
		}
		signer, err := parseSigner(keyData, j.KeyPassphrase)
		if err != nil {
			return nil, fmt.Errorf("jump host key: %w", err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if j.Password != "" {
		methods = append(methods, ssh.Password(j.Password))
	}
	if len(methods) == 0 {
		return nil, fmt.Errorf("jump host %s: no usable credentials (set a key or password)", addr)
	}

	conn, err := net.DialTimeout("tcp", addr, c.Timeout)
	if err != nil {
		return nil, fmt.Errorf("connect to jump host %s: %w", addr, err)
	}
	setTCPKeepalive(conn)
	jumpClient, err := handshake(conn, addr, &ssh.ClientConfig{
		User:              j.Username,
		Auth:              methods,
		HostKeyCallback:   hostKeyCB,
		Timeout:           c.Timeout,
		Config:            algorithmPolicy(c.LegacyAlgorithms),
		HostKeyAlgorithms: hostKeyAlgos(c.LegacyAlgorithms),
	}, c.Timeout)
	if err != nil {
		return nil, fmt.Errorf("jump host %s: %w", addr, err)
	}
	return jumpClient, nil
}

func readKeyFile(path string) ([]byte, error) {
	return os.ReadFile(expandHome(path))
}
