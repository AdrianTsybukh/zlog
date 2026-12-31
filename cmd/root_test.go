package cmd

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"zlog/internal/redact"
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
	if err := runPlain(context.Background(), src, filter, &out, nil); err != nil {
		t.Fatalf("runPlain() error = %v", err)
	}

	got := out.String()
	want := "2026-05-10 10:00:02 | ERROR   | db timeout\n"
	if got != want {
		t.Fatalf("runPlain() output = %q, want %q", got, want)
	}
}

func TestRunPlainWithRedactor(t *testing.T) {
	tok := "ghp_" + "9aB3cD4eF5gH6iJ7kL8mN9oP0qR1sT2u"
	input := strings.Join([]string{
		`{"time":"2026-05-10 10:00:00","level":"error","msg":"auth failed for alice@example.com from 192.168.1.5","api_key":"` + tok + `"}`,
		`2026-05-10 10:00:01 WARN retry from 192.168.1.5 password=hunter2`,
	}, "\n") + "\n"

	filter, err := buildFilter("all", "")
	if err != nil {
		t.Fatalf("buildFilter() error = %v", err)
	}

	var out bytes.Buffer
	src := source.NewReaderSource(strings.NewReader(input))
	if err := runPlain(context.Background(), src, filter, &out, redact.New()); err != nil {
		t.Fatalf("runPlain() error = %v", err)
	}

	got := out.String()
	for _, secret := range []string{tok, "alice@example.com", "192.168.1.5", "hunter2"} {
		if strings.Contains(got, secret) {
			t.Errorf("redacted output leaked %q:\n%s", secret, got)
		}
	}
	for _, placeholder := range []string{"[EMAIL_1]", "[IP_1]", "[TOKEN_1]", "[SECRET_1]"} {
		if !strings.Contains(got, placeholder) {
			t.Errorf("redacted output missing %q:\n%s", placeholder, got)
		}
	}
}

func TestRootCommandRedactPlainCLI(t *testing.T) {
	tok := "AKIA" + "IOSFODNN7EXAMPLE"
	tmp, err := os.CreateTemp(t.TempDir(), "zlog-redact-*.log")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	content := "2026-05-10 10:00:00 ERROR aws_key=" + tok + " email=bob@example.com ip=10.20.30.40\n"
	if _, err := tmp.WriteString(content); err != nil {
		t.Fatalf("WriteString: %v", err)
	}
	if err := tmp.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Capture os.Stdout while executing `zlog -f <file> --redact -p`.
	origStdout := os.Stdout
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = wPipe
	t.Cleanup(func() {
		os.Stdout = origStdout
	})

	root := NewRootCmd()
	root.SetArgs([]string{"-f", tmp.Name(), "--redact", "-p"})
	runErr := root.Execute()
	_ = wPipe.Close()
	os.Stdout = origStdout

	var out bytes.Buffer
	if _, err := out.ReadFrom(rPipe); err != nil {
		t.Fatalf("ReadFrom pipe: %v", err)
	}
	_ = rPipe.Close()

	if runErr != nil {
		t.Fatalf("root.Execute() error = %v", runErr)
	}

	got := out.String()
	for _, secret := range []string{tok, "bob@example.com", "10.20.30.40"} {
		if strings.Contains(got, secret) {
			t.Errorf("CLI --redact -p leaked %q:\n%s", secret, got)
		}
	}
	for _, placeholder := range []string{"[TOKEN_1]", "[EMAIL_1]", "[IP_1]"} {
		if !strings.Contains(got, placeholder) {
			t.Errorf("CLI --redact -p missing %q:\n%s", placeholder, got)
		}
	}
}

func TestRootCommandFlags(t *testing.T) {
	cmd := NewRootCmd()
	for _, flag := range []string{"file", "level", "search", "watch", "plain", "redact", "journal", "unit", "lines", "config", "ai-provider", "ai-lang"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("expected flag --%s to be registered", flag)
		}
	}
}

func TestJournalCLIValidationAndSourceSelection(t *testing.T) {
	t.Run("-j combined with -f returns error", func(t *testing.T) {
		root := NewRootCmd()
		root.SetArgs([]string{"-j", "-f", "/var/log/syslog", "-p"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "cannot be combined with --file") {
			t.Fatalf("Execute() error = %v, want --journal/--unit cannot be combined with --file", err)
		}
	})

	t.Run("-u combined with -f returns error", func(t *testing.T) {
		root := NewRootCmd()
		root.SetArgs([]string{"-u", "sshd", "-f", "/var/log/syslog", "-p"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "cannot be combined with --file") {
			t.Fatalf("Execute() error = %v, want --journal/--unit cannot be combined with --file", err)
		}
	})

	t.Run("-n -1 returns error", func(t *testing.T) {
		root := NewRootCmd()
		root.SetArgs([]string{"-j", "-n", "-1", "-p"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "--lines must be >= 0") {
			t.Fatalf("Execute() error = %v, want --lines must be >= 0", err)
		}
	})

	t.Run("-u implies journal mode with concise label", func(t *testing.T) {
		src, label, readsStdin, err := buildSource(&cliOptions{units: []string{"sshd", "nginx"}, lines: 500})
		if err != nil {
			t.Fatalf("buildSource() error = %v", err)
		}
		if _, ok := src.(*source.JournalSource); !ok {
			t.Fatalf("src type = %T, want *source.JournalSource", src)
		}
		if label != "journald:sshd,nginx" || readsStdin {
			t.Fatalf("got (label=%q, readsStdin=%v), want (journald:sshd,nginx, false)", label, readsStdin)
		}
	})

	t.Run("-j without units uses journald label", func(t *testing.T) {
		src, label, readsStdin, err := buildSource(&cliOptions{journal: true, lines: 1000})
		if err != nil {
			t.Fatalf("buildSource() error = %v", err)
		}
		if _, ok := src.(*source.JournalSource); !ok {
			t.Fatalf("src type = %T, want *source.JournalSource", src)
		}
		if label != "journald" || readsStdin {
			t.Fatalf("got (label=%q, readsStdin=%v), want (journald, false)", label, readsStdin)
		}
	})
}

func TestBuildAIRouterOptions(t *testing.T) {
	// Explicit missing --config must return an error.
	if _, err := buildAIRouter(&cliOptions{configPath: "/nonexistent/zlog-config.json"}); err == nil {
		t.Fatal("expected error for missing explicit --config")
	}

	// Default options with --ai-lang override produce a valid router with updated language.
	router, err := buildAIRouter(&cliOptions{aiLang: "uk", aiLangChanged: true})
	if err != nil {
		t.Fatalf("buildAIRouter() error = %v", err)
	}
	if router.Config().AI.Lang != "uk" {
		t.Fatalf("AI.Lang = %q, want uk", router.Config().AI.Lang)
	}
}
