// Package xfail runs a test that must fail until a ticket is done, like a
// strict xfail in pytest. Go has no such mark.
package xfail

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
)

// T records the failures of a test instead of failing it. It embeds the real
// *testing.T, so it satisfies testing.TB and the go-testing-interface T that
// terraform-plugin-testing takes.
type T struct {
	*testing.T

	mu       sync.Mutex
	failures []string
	skipped  bool
	skipArgs []any
}

func (x *T) record(msg string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.failures = append(x.failures, msg)
}

func (x *T) Error(args ...any)                 { x.record(fmt.Sprint(args...)) }
func (x *T) Errorf(format string, args ...any) { x.record(fmt.Sprintf(format, args...)) }
func (x *T) Fail()                             { x.record("Fail") }
func (x *T) FailNow()                          { x.record("FailNow"); runtime.Goexit() }
func (x *T) Fatal(args ...any)                 { x.Error(args...); runtime.Goexit() }
func (x *T) Fatalf(format string, args ...any) { x.Errorf(format, args...); runtime.Goexit() }

// Parallel does nothing: Run calls it from another goroutine.
func (x *T) Parallel() {}

func (x *T) Skip(args ...any) { x.skip(args...) }
func (x *T) SkipNow()         { x.skip() }
func (x *T) Skipf(format string, args ...any) {
	x.skip(fmt.Sprintf(format, args...))
}

func (x *T) skip(args ...any) {
	x.mu.Lock()
	x.skipped = true
	x.skipArgs = args
	x.mu.Unlock()
	runtime.Goexit()
}

func (x *T) Failed() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return len(x.failures) > 0
}

func (x *T) Skipped() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.skipped
}

// Run runs test, which must fail until ticket is done. A failure makes t
// skipped, with the first failure in the message. A pass fails t, so that
// the caller removes the mark. A skip in test skips t.
//
// test runs in its own goroutine, so that Fatal stops only test. It must use
// the *T that it gets, not t. Setup that is not part of the bug can use t.T,
// so that a setup failure fails t and is not taken as the expected failure.
func Run(t *testing.T, ticket string, test func(t *T)) {
	t.Helper()
	x := &T{T: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		test(x)
	}()
	<-done

	switch {
	case x.Skipped():
		t.Skip(x.skipArgs...)
	case !x.Failed():
		t.Fatalf("%s: the test passes now. Remove its xfail mark.", ticket)
	default:
		t.Skipf("expected failure until %s: %s", ticket, x.failures[0])
	}
}
