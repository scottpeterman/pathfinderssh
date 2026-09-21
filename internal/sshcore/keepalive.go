// internal/sshcore/keepalive.go
// Dead-link detection for an established connection.
//
// TCP keepalive alone does not cover the cases that hang a terminal:
//
//   - Through a jump host the target connection is an SSH channel, not a
//     *net.TCPConn, so no TCP keepalive is set on it at all.
//   - TCP keepalive only probes an IDLE socket. Once a keystroke is sitting
//     unacknowledged in the send queue, the kernel is in retransmission
//     instead, and on Linux that runs for ~15 minutes (tcp_retries2) before
//     the socket errors.
//
// An SSH global request with want-reply is answered by any conforming server
// (with REQUEST_FAILURE if it does not know the name, which still proves the
// peer is alive), and it rides the same path the session does, bastion
// included.
package sshcore

import "time"

// startKeepalive probes every interval and closes the client after maxMissed
// consecutive probes go unanswered for longer than interval. It exits when
// the connection ends for any other reason.
func (c *Client) startKeepalive(interval time.Duration, maxMissed int) {
	if interval <= 0 || c.ssh == nil {
		return
	}
	ended := make(chan struct{})
	go func() {
		_ = c.ssh.Wait()
		close(ended)
	}()

	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		missed := 0
		for {
			select {
			case <-ended:
				return
			case <-t.C:
			}
			if c.probe(interval, ended) {
				missed = 0
				continue
			}
			missed++
			if missed >= maxMissed {
				_ = c.Close()
				return
			}
		}
	}()
}

// probe sends one keepalive and waits up to timeout for any reply.
//
// SendRequest can block past any deadline -- on a reply that never comes, or
// on the transport write itself once the TCP send buffer is full -- so it runs
// in its own goroutine. A probe abandoned here stays parked until Close tears
// the transport down, which unblocks it; at most maxMissed of them exist.
func (c *Client) probe(timeout time.Duration, ended <-chan struct{}) bool {
	res := make(chan error, 1)
	go func() {
		_, _, err := c.ssh.SendRequest("keepalive@openssh.com", true, nil)
		res <- err
	}()
	select {
	case err := <-res:
		return err == nil
	case <-ended:
		return true // ended on its own; the loop exits on its next select
	case <-time.After(timeout):
		return false
	}
}
