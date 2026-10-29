package testutil

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestWaitForReturnsAsSoonAsConditionHolds(t *testing.T) {
	var calls atomic.Int32
	ok := WaitFor(t, time.Second, func() bool {
		return calls.Add(1) >= 3
	})
	if !ok {
		t.Fatal("WaitFor reported a timeout for a condition that became true")
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("condition evaluated %d times, want 3", got)
	}
}

func TestWaitForReportsTimeout(t *testing.T) {
	if WaitFor(t, 5*time.Millisecond, func() bool { return false }) {
		t.Fatal("WaitFor reported success for a condition that never held")
	}
}
