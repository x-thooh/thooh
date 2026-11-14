package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteFile_CreatesAndIsAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "out.txt")
	_, err := WriteFile{}.Run(context.Background(), map[string]any{
		"path":    path,
		"content": "hello",
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("readback: %v", err)
	}
	if string(b) != "hello" {
		t.Fatalf("got %q", string(b))
	}
	if got := fileMode(t, path); got != 0o644 {
		t.Fatalf("mode = %v, want %v", got, os.FileMode(0o644))
	}
	// No leftover temp files in the target directory.
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".thooh-write-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func TestWriteFile_PreservesExistingMode(t *testing.T) {
	tests := []struct {
		name string
		mode os.FileMode
	}{
		{name: "executable", mode: 0o755},
		{name: "private", mode: 0o600},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "f.txt")
			writeFileWithMode(t, path, []byte("old"), tt.mode)

			if _, err := (WriteFile{}).Run(context.Background(), map[string]any{
				"path":    path,
				"content": "new",
			}); err != nil {
				t.Fatalf("write: %v", err)
			}

			if got := fileMode(t, path); got != tt.mode {
				t.Fatalf("mode = %v, want %v", got, tt.mode)
			}
		})
	}
}

func TestEditFile_UniqueMatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	os.WriteFile(path, []byte("alpha bravo charlie"), 0o644)

	if _, err := (EditFile{}).Run(context.Background(), map[string]any{
		"path":       path,
		"old_string": "bravo",
		"new_string": "BRAVO",
	}); err != nil {
		t.Fatalf("edit: %v", err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "alpha BRAVO charlie" {
		t.Fatalf("got %q", string(b))
	}
}

func TestEditFile_PreservesExistingMode(t *testing.T) {
	tests := []struct {
		name string
		mode os.FileMode
	}{
		{name: "executable", mode: 0o755},
		{name: "private", mode: 0o600},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "f.txt")
			writeFileWithMode(t, path, []byte("alpha bravo charlie"), tt.mode)

			if _, err := (EditFile{}).Run(context.Background(), map[string]any{
				"path":       path,
				"old_string": "bravo",
				"new_string": "BRAVO",
			}); err != nil {
				t.Fatalf("edit: %v", err)
			}

			if got := fileMode(t, path); got != tt.mode {
				t.Fatalf("mode = %v, want %v", got, tt.mode)
			}
		})
	}
}

func TestEditFile_AmbiguousMatchFailsAndDoesNotMutate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	original := "foo foo foo"
	os.WriteFile(path, []byte(original), 0o644)

	_, err := EditFile{}.Run(context.Background(), map[string]any{
		"path":       path,
		"old_string": "foo",
		"new_string": "bar",
	})
	if err == nil {
		t.Fatal("expected error on ambiguous match")
	}
	b, _ := os.ReadFile(path)
	if string(b) != original {
		t.Fatalf("file mutated on failed edit: %q", string(b))
	}
}

func TestEditFile_MissingMatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	os.WriteFile(path, []byte("nothing here"), 0o644)

	_, err := EditFile{}.Run(context.Background(), map[string]any{
		"path":       path,
		"old_string": "missing",
		"new_string": "x",
	})
	if err == nil {
		t.Fatal("expected error when old_string is absent")
	}
	if !strings.Contains(err.Error(), "read the file and retry with exact text") {
		t.Fatalf("error is not actionable: %v", err)
	}
}

func TestEditFile_EmptyMatchFailsAndDoesNotMutate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	original := "leave me alone"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := EditFile{}.Run(context.Background(), map[string]any{
		"path":       path,
		"old_string": "",
		"new_string": "surprise",
	})
	if err == nil || !strings.Contains(err.Error(), "must not be empty") {
		t.Fatalf("expected actionable empty match error, got %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != original {
		t.Fatalf("file mutated on failed edit: %q", b)
	}
}

func writeFileWithMode(t *testing.T, path string, content []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, content, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestEditFile_RejectsExternalChangeSinceRead(t *testing.T) {
	files := NewFileTools()
	read, write, edit := files[0].(ReadFile), files[1].(WriteFile), files[2].(EditFile)
	ctx := context.Background()

	path := filepath.Join(t.TempDir(), "code.go")
	if err := os.WriteFile(path, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := read.Run(ctx, map[string]any{"path": path}); err != nil {
		t.Fatalf("read: %v", err)
	}
	// Something outside the agent rewrites the file. The unique-match check
	// would still pass, so only the stamp catches this.
	if err := os.WriteFile(path, []byte("original\nadded by the user\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	touch(t, path)

	_, err := edit.Run(ctx, map[string]any{"path": path, "old_string": "original", "new_string": "edited"})
	if err == nil {
		t.Fatal("expected the stale edit to be rejected")
	}
	if !strings.Contains(err.Error(), "changed since you read it") {
		t.Fatalf("error does not tell the agent what to do: %v", err)
	}

	// Re-reading clears it.
	if _, err := read.Run(ctx, map[string]any{"path": path}); err != nil {
		t.Fatalf("re-read: %v", err)
	}
	if _, err := edit.Run(ctx, map[string]any{"path": path, "old_string": "original", "new_string": "edited"}); err != nil {
		t.Fatalf("edit after re-read: %v", err)
	}

	// The agent's own edits and writes are not external changes.
	if _, err := edit.Run(ctx, map[string]any{"path": path, "old_string": "edited", "new_string": "again"}); err != nil {
		t.Fatalf("consecutive edit: %v", err)
	}
	if _, err := write.Run(ctx, map[string]any{"path": path, "content": "replaced\n"}); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := edit.Run(ctx, map[string]any{"path": path, "old_string": "replaced", "new_string": "final"}); err != nil {
		t.Fatalf("edit after write: %v", err)
	}
}

func TestEditFile_UnreadFileIsNotStale(t *testing.T) {
	files := NewFileTools()
	edit := files[2].(EditFile)

	path := filepath.Join(t.TempDir(), "never-read.txt")
	if err := os.WriteFile(path, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := edit.Run(context.Background(), map[string]any{"path": path, "old_string": "hello", "new_string": "bye"}); err != nil {
		t.Fatalf("editing a file the agent never read must work: %v", err)
	}
}
