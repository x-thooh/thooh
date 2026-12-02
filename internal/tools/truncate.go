package tools

import (
	"fmt"
	"sync"
)

// truncateTailReserve keeps room for the truncation marker so a bounded
// buffer always renders under its advertised limit.
const truncateTailReserve = 256

// boundedOutput is a streaming output buffer that keeps the head and tail of
// what was written and drops the middle. Commands put the useful start and
// the decisive error at the two ends, so cutting the middle preserves what
// the model needs. It moved out of bash.go so other tool adapters can reuse
// the same convention.
type boundedOutput struct {
	mu      sync.Mutex
	limit   int
	headCap int
	head    []byte
	tail    []byte
	total   int
}

func newBoundedOutput(limit int) boundedOutput {
	headCap := limit / 2
	return boundedOutput{limit: limit, headCap: headCap}
}

// Write appends p to the bounded buffer, keeping its head and tail.
func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	n := len(p)
	b.total += n
	if remaining := b.headCap - len(b.head); remaining > 0 {
		keep := min(remaining, len(p))
		b.head = append(b.head, p[:keep]...)
		p = p[keep:]
	}
	if len(p) > 0 {
		// Reserve space for the truncation marker so String always remains
		// below the advertised limit.
		tailCap := max(0, b.limit-b.headCap-truncateTailReserve)
		if len(p) >= tailCap {
			b.tail = append(b.tail[:0], p[len(p)-tailCap:]...)
		} else {
			b.tail = append(b.tail, p...)
			if len(b.tail) > tailCap {
				b.tail = append(b.tail[:0], b.tail[len(b.tail)-tailCap:]...)
			}
		}
	}
	return n, nil
}

// String renders the buffered output, with a marker when truncated.
func (b *boundedOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.total <= len(b.head)+len(b.tail) {
		return string(append(append([]byte(nil), b.head...), b.tail...))
	}
	return truncateRender(b.head, b.tail, b.total, "bash output")
}

// truncateRender joins head and tail around a marker that reports how much
// was omitted. The label is the marker's subject ("bash output", "output")
// so each caller keeps its established marker text while sharing the layout.
func truncateRender(head, tail []byte, total int, label string) string {
	omitted := total - len(head) - len(tail)
	marker := fmt.Sprintf("\n\n[%s truncated: omitted %d bytes; showing first %d and last %d bytes]\n\n", label, omitted, len(head), len(tail))
	out := make([]byte, 0, len(head)+len(marker)+len(tail))
	out = append(out, head...)
	out = append(out, marker...)
	out = append(out, tail...)
	return string(out)
}

// TruncateOutput caps a complete one-shot tool output to limit bytes,
// keeping the head and tail around a truncation marker. Tool adapters that
// receive whole results (as opposed to streaming command output) cap here so
// no single call floods the transcript.
func TruncateOutput(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	head := limit / 2
	tail := max(0, limit-head-truncateTailReserve)
	return truncateRender([]byte(s[:head]), []byte(s[len(s)-tail:]), len(s), "output")
}
