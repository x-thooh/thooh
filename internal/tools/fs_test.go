package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestReadFile_Basic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(path, []byte("hi\nthere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := ReadFile{}.Run(context.Background(), map[string]any{"path": path})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := "     1\thi\n     2\tthere\n"; out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func TestReadFile_OffsetLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lines.txt")
	if err := os.WriteFile(path, []byte("a\nb\nc\nd\ne"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := ReadFile{}.Run(context.Background(), map[string]any{
		"path":   path,
		"offset": 2.0, // JSON numbers arrive as float64
		"limit":  2.0,
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if want := "     2\tb\n     3\tc"; out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func TestReadFile_LargePaginatedRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "large-lines.txt")

	var content strings.Builder
	for i := 1; content.Len() <= MaxReadBytes+1024; i++ {
		fmt.Fprintf(&content, "line-%05d\n", i)
	}
	if err := os.WriteFile(path, []byte(content.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := ReadFile{}.Run(context.Background(), map[string]any{
		"path":   path,
		"offset": 250,
		"limit":  3,
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	want := "   250\tline-00250\n   251\tline-00251\n   252\tline-00252"
	if out != want {
		t.Fatalf("got %q, want %q", out, want)
	}
}

func TestReadFile_OffsetPastEOF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "short.txt")
	if err := os.WriteFile(path, []byte("a\nb"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := ReadFile{}.Run(context.Background(), map[string]any{
		"path":   path,
		"offset": 10,
		"limit":  2,
	})
	if err == nil {
		t.Fatal("expected error for offset past EOF")
	}
	if !strings.Contains(err.Error(), "offset 10 is past end of file") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestReadFile_EmptyFileOffsetOne(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := ReadFile{}.Run(context.Background(), map[string]any{
		"path":   path,
		"offset": 1,
		"limit":  1,
	})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if out != "" {
		t.Fatalf("got %q, want empty string", out)
	}
}

func TestReadFile_OversizedNeedsPagination(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.bin")
	big := make([]byte, MaxReadBytes+1024)
	for i := range big {
		big[i] = 'x'
	}
	if err := os.WriteFile(path, big, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := ReadFile{}.Run(context.Background(), map[string]any{"path": path})
	if err == nil {
		t.Fatal("expected error for oversized read without pagination")
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestReadFile_PaginatedSelectionExceedsCap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "long-line.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", MaxReadBytes+1)), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := ReadFile{}.Run(context.Background(), map[string]any{
		"path":   path,
		"offset": 1,
		"limit":  1,
	})
	if err == nil {
		t.Fatal("expected error for oversized paginated selection")
	}
	if !strings.Contains(err.Error(), "selection exceeds") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestReadFile_NumbersMatchGrep(t *testing.T) {
	requireRipgrep(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "src.txt")
	if err := os.WriteFile(path, []byte("alpha\nbravo\nneedle\ndelta\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	read, err := ReadFile{}.Run(context.Background(), map[string]any{"path": path})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	found, err := Grep{Root: dir}.Run(context.Background(), map[string]any{"pattern": "needle"})
	if err != nil {
		t.Fatalf("grep: %v", err)
	}

	// grep reports src.txt:3:needle; read_file must number the same line 3.
	fields := strings.SplitN(strings.TrimSpace(found), ":", 3)
	if len(fields) != 3 {
		t.Fatalf("unexpected grep output: %q", found)
	}
	line, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Fatalf("grep line number %q: %v", fields[1], err)
	}
	if want := lineNumberPrefix(line) + "needle"; !strings.Contains(read, want) {
		t.Fatalf("read_file line %d is not numbered to match grep:\n%s", line, read)
	}
}

func TestFileState_IsPerAgent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.txt")
	if err := os.WriteFile(path, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	coordinator, subagent := NewFileTools(), NewFileTools()
	if _, err := subagent[0].(ReadFile).Run(context.Background(), map[string]any{"path": path}); err != nil {
		t.Fatalf("subagent read: %v", err)
	}
	if coordinator[2].(EditFile).State.changedSinceRead(path) {
		t.Fatal("a subagent's read must not register as the coordinator having read the file")
	}
}

// touch advances the modification time past the filesystem's timestamp
// granularity so the change is observable regardless of how fast the test runs.
func touch(t *testing.T, path string) {
	t.Helper()
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
}

func TestReadFile_CancelledContextBeforeOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(path, []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := (ReadFile{}).Run(ctx, map[string]any{"path": path}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	// A missing path must still report cancellation, not the filesystem error.
	if _, err := (ReadFile{}).Run(ctx, map[string]any{"path": filepath.Join(t.TempDir(), "absent")}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}
