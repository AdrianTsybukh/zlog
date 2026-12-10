package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"zlog/internal/source"
)

func TestBuildFilter(t *testing.T) {
	f, err := buildFilter("warn", `timeout|retry`)
	if err != nil {
		t.Fatalf("buildFilter() error = %v", err)
	}
	if f.MinLevel.String() != "WARN" {
		t.Fatalf("MinLevel = %v, want WARN", f.MinLevel)
	}
	if f.Search == nil || f.Search.String() != `timeout|retry` {
		t.Fatalf("Search = %v, want timeout|retry", f.Search)
	}

	if _, err := buildFilter("nope", ""); err == nil {
		t.Fatal("expected error for invalid level")
	}
	if _, err := buildFilter("info", "[invalid"); err == nil {
		t.Fatal("expected error for invalid regex")
	}
}

func TestRunPlainStreamsFilteredOutput(t *testing.T) {
	input := strings.Join([]string{
		"2026-05-10 10:00:00 INFO starting server",
		"2026-05-10 10:00:01 WARN disk retry",
		"2026-05-10 10:00:02 ERROR db timeout",
	}, "\n") + "\n"

	filter, err := buildFilter("warn", "timeout")
	if err != nil {
		t.Fatalf("buildFilter() error = %v", err)
	}

	var out bytes.Buffer
	src := source.NewReaderSource(strings.NewReader(input))
	if err := runPlain(context.Background(), src, filter, &out); err != nil {
		t.Fatalf("runPlain() error = %v", err)
	}

	got := out.String()
	want := "2026-05-10 10:00:02 | ERROR   | db timeout\n"
	if got != want {
		t.Fatalf("runPlain() output = %q, want %q", got, want)
	}
}

func TestRootCommandFlags(t *testing.T) {
	cmd := NewRootCmd()
	for _, flag := range []string{"file", "level", "search", "watch", "plain"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("expected flag --%s to be registered", flag)
		}
	}
}
