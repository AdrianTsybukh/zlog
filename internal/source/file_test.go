package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFileSourceStaticRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	content := "line one\nline two\nline three"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}

	src := NewFileSource(path, false)
	out := make(chan string, 10)
	if err := src.Stream(context.Background(), out); err != nil {
		t.Fatalf("Stream() error = %v", err)
	}
	close(out)

	var got []string
	for line := range out {
		got = append(got, line)
	}

	want := []string{"line one", "line two", "line three"}
	if len(got) != len(want) {
		t.Fatalf("got %d lines (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestFileSourceWatchAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.log")
	if err := os.WriteFile(path, []byte("initial\n"), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	out := make(chan string, 10)
	errCh := make(chan error, 1)
	go func() {
		errCh <- NewFileSource(path, true).Stream(ctx, out)
	}()

	select {
	case line := <-out:
		if line != "initial" {
			t.Fatalf("first line = %q, want %q", line, "initial")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial line")
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open for append: %v", err)
	}
	if _, err := f.WriteString("appended\n"); err != nil {
		_ = f.Close()
		t.Fatalf("append line: %v", err)
	}
	_ = f.Close()

	select {
	case line := <-out:
		if line != "appended" {
			t.Fatalf("second line = %q, want %q", line, "appended")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for appended line")
	}

	cancel()
	select {
	case err := <-errCh:
		if err != context.Canceled {
			t.Fatalf("Stream() returned %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Stream to exit after cancel")
	}
}
