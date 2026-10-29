// Package testutil holds small helpers shared by tests: waiting on external
// state, and other scaffolding that would otherwise be copy-pasted per package.
package testutil

import (
	"testing"
	"time"
)

// WaitFor polls cond until it returns true or timeout elapses, and reports
// whether the condition was met. Tests that must observe a subprocess or a
// file written by another process use it instead of sleeping for a guessed
// duration: it returns as soon as the state is there, and fails fast when it
// never arrives.
func WaitFor(t testing.TB, timeout time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		<-ticker.C
	}
}
