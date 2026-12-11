// Package ports hands out TCP ports that are not shared between
// simultaneously live probes.
//
// Ports are claimed by binding at Listen time, never by a separate
// "is it free?" check, which would race with the actual bind (TOCTOU).
// Next only reserves numbers atomically; Listen is the claim.
package ports

import (
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"syscall"
)

const maxPort = 65535

// maxAttempts bounds how many ports Listen tries before giving up.
// It is a var so tests can lower it; production never changes it.
var maxAttempts = 2000

// ErrExhausted is returned when the port range is exhausted or exceeded.
var ErrExhausted = errors.New("ports: port range exhausted")

// Allocator hands out sequential port numbers starting at base.
// The counter is incremented atomically so concurrent Next() calls
// never hand out the same port (no modulo, no TOCTOU pre-check).
type Allocator struct {
	next int32
}

func New(base int) *Allocator {
	return &Allocator{next: int32(base)}
}

// Next atomically reserves and returns the next port number starting at base.
// It returns ErrExhausted once the counter passes maxPort.
func (a *Allocator) Next() (int, error) {
	p := atomic.AddInt32(&a.next, 1) - 1
	if p > maxPort {
		return 0, fmt.Errorf("next port %d: %w", p, ErrExhausted)
	}
	return int(p), nil
}

// Listen reserves a port and binds it on 127.0.0.1. On EADDRINUSE it retries
// with the next port, at most maxAttempts times; any other bind error is
// returned immediately. The reported port is the one actually bound.
func (a *Allocator) Listen() (net.Listener, int, error) {
	for i := 0; i < maxAttempts; i++ {
		port, err := a.Next()
		if err != nil {
			return nil, 0, err
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			return ln, ln.Addr().(*net.TCPAddr).Port, nil
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			return nil, 0, fmt.Errorf("ports: listen on %d: %w", port, err)
		}
	}
	return nil, 0, fmt.Errorf("%w: no free port after %d attempts", ErrExhausted, maxAttempts)
}
