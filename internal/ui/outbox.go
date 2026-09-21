// internal/ui/outbox.go
// The single path from the UI to the transport.
//
// Every keystroke and every resize used to call tp.Write / tp.Resize on
// whatever goroutine produced it -- for typing and window drags, that is the
// Fyne UI goroutine. Both are transport writes, and on a link that has died
// without a FIN (VPN drop, sleep, a firewall that forgot the flow) a transport
// write blocks as soon as the TCP send buffer and the SSH channel window are
// full. The whole application then freezes until the kernel gives up on the
// socket, which on Linux is ~15 minutes of retransmission.
//
// Same rule the Qt widget follows by construction, where the widget only ever
// emits a signal and the session owns the I/O: the UI enqueues, and one
// goroutine per attached transport does the blocking. A wedged link now costs
// a stalled writer goroutine and nothing else; the keepalive in sshcore tears
// the connection down, the writer unblocks with an error, and watchDone
// reports the disconnect as it always has.
package ui

import (
	"context"
	"log"
	"sync"

	"github.com/scottpeterman/pathfinderssh/internal/term"
)

// outboxLimit bounds queued-but-unsent input. Past it, input is dropped
// rather than queued, because the only way to get there is a transport that
// has stopped accepting writes -- and a paste that fills 4 MiB against a live
// link is already being paced by the paste path.
const outboxLimit = 4 << 20

type outbox struct {
	mu      sync.Mutex
	buf     []byte
	size    term.Size
	hasSize bool
	dropped bool
	wake    chan struct{} // cap 1: "something is waiting"
}

func newOutbox() *outbox {
	return &outbox{wake: make(chan struct{}, 1)}
}

func (o *outbox) signal() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// put queues bytes. It never blocks. It reports false when the bytes were
// dropped because the queue is full.
func (o *outbox) put(p []byte) bool {
	if len(p) == 0 {
		return true
	}
	o.mu.Lock()
	if len(o.buf)+len(p) > outboxLimit {
		first := !o.dropped
		o.dropped = true
		o.mu.Unlock()
		if first {
			log.Printf("outbox: %d bytes queued and unsent; dropping input until the transport drains or ends", outboxLimit)
		}
		return false
	}
	o.dropped = false
	o.buf = append(o.buf, p...)
	o.mu.Unlock()
	o.signal()
	return true
}

// resize records the latest size. Sizes coalesce: a drag that produces sixty
// sizes while the writer is busy sends one, the last.
func (o *outbox) resize(sz term.Size) {
	o.mu.Lock()
	o.size, o.hasSize = sz, true
	o.mu.Unlock()
	o.signal()
}

func (o *outbox) take() (data []byte, sz term.Size, hasSize bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	data, o.buf = o.buf, nil
	sz, hasSize = o.size, o.hasSize
	o.hasSize = false
	return
}

// run drains the outbox into tp until ctx ends or the transport does. It is
// the only goroutine that writes to tp, which also makes it the serialiser
// writeMu used to be.
func (o *outbox) run(ctx context.Context, tp term.Transport) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tp.Done():
			return
		case <-o.wake:
		}
		data, sz, hasSize := o.take()
		if hasSize {
			if err := tp.Resize(sz); err != nil {
				log.Printf("transport resize to %dx%d: %v", sz.Cols, sz.Rows, err)
			}
		}
		if len(data) > 0 {
			if _, err := tp.Write(data); err != nil {
				log.Printf("transport write error: %v", err)
			}
		}
	}
}
