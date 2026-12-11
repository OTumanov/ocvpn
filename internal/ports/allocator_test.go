package ports

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
)

func hold(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("hold: %v", err)
	}
	return ln, ln.Addr().(*net.TCPAddr).Port
}

func TestNextConcurrentUnique(t *testing.T) {
	a := New(20000)
	const n = 20
	got := make([]int, n)
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p, err := a.Next()
			if err != nil {
				errs <- err
				return
			}
			got[i] = p
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("Next: %v", err)
	}
	seen := make(map[int]bool, n)
	for _, p := range got {
		if seen[p] {
			t.Fatalf("duplicate port %d handed out", p)
		}
		seen[p] = true
	}
}

func TestNextSequential(t *testing.T) {
	a := New(10000)
	for want := 10000; want < 10005; want++ {
		p, err := a.Next()
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		if p != want {
			t.Fatalf("got %d, want %d", p, want)
		}
	}
}

func TestNextExhaustion(t *testing.T) {
	a := New(65535)
	p, err := a.Next()
	if err != nil {
		t.Fatalf("first Next: %v", err)
	}
	if p != 65535 {
		t.Fatalf("got %d, want 65535", p)
	}
	for i := 0; i < 3; i++ {
		if _, err := a.Next(); !errors.Is(err, ErrExhausted) {
			t.Fatalf("call %d: want ErrExhausted, got %v", i+2, err)
		}
	}
}

func TestNextBaseAboveMax(t *testing.T) {
	a := New(65536)
	if _, err := a.Next(); !errors.Is(err, ErrExhausted) {
		t.Fatalf("want ErrExhausted, got %v", err)
	}
}

func TestListenSkipsBusyPort(t *testing.T) {
	holder, busy := hold(t)
	defer holder.Close() // stays open for the whole test: the fixture really holds the port

	a := New(busy)
	ln, got, err := a.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()
	if got == busy {
		t.Fatalf("Listen returned busy port %d", got)
	}
	if got < busy+1 {
		t.Fatalf("got %d, want >= %d (allocator must move forward)", got, busy+1)
	}

	// The returned listener must actually work.
	dialed := make(chan error, 1)
	go func() {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", got))
		if err == nil {
			c.Close()
		}
		dialed <- err
	}()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	conn.Close()
	if err := <-dialed; err != nil {
		t.Fatalf("Dial %d: %v", got, err)
	}
}

func TestListenBoundedRetry(t *testing.T) {
	old := maxAttempts
	maxAttempts = 1 // one shot: busy port must surface as an error, not an infinite retry
	defer func() { maxAttempts = old }()

	holder, busy := hold(t)
	defer holder.Close()

	a := New(busy)
	if _, _, err := a.Listen(); !errors.Is(err, ErrExhausted) {
		t.Fatalf("want ErrExhausted after bounded retries, got %v", err)
	}
}

func TestListenRangeExhausted(t *testing.T) {
	a := New(65536) // Next fails before any bind happens
	if _, _, err := a.Listen(); !errors.Is(err, ErrExhausted) {
		t.Fatalf("want ErrExhausted, got %v", err)
	}
}

func TestListenInvalidBaseReturnsError(t *testing.T) {
	a := New(-1) // bind fails with a non-EADDRINUSE error; must not retry forever
	if _, _, err := a.Listen(); err == nil {
		t.Fatal("expected error for invalid base, got nil")
	}
}
