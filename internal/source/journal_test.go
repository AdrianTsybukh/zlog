package source

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestJournalHelperProcess acts as a cross-platform mock `journalctl` binary
// invoked via os.Args[0] when GO_WANT_HELPER_PROCESS=1 is set.
func TestJournalHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	defer os.Exit(0)

	// Extract arguments passed after "--".
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}

	switch os.Getenv("ZLOG_JOURNAL_HELPER_MODE") {
	case "emit":
		fmt.Println(`{"__REALTIME_TIMESTAMP":"1735660000123456","PRIORITY":"6","_SYSTEMD_UNIT":"sshd.service","_PID":"101","MESSAGE":"line one"}`)
		fmt.Println(`{"__REALTIME_TIMESTAMP":"1735660001123456","PRIORITY":"3","_SYSTEMD_UNIT":"nginx.service","_PID":"202","MESSAGE":"line two"}`)
	case "echo-args":
		fmt.Println(strings.Join(args, " "))
	case "follow-block":
		fmt.Println(`{"MESSAGE":"first live line"}`)
		// Block until killed by parent context cancellation.
		select {}
	case "fail-stderr":
		fmt.Fprintln(os.Stderr, "Hint: You are currently not seeing messages from other users and the system.")
		fmt.Fprintln(os.Stderr, "Failed to open journal: Permission denied")
		os.Exit(1)
	}
}

func newHelperJournalSource(mode string, units []string, follow bool, lines int) *JournalSource {
	src := NewJournalSource(units, follow, lines)
	src.binary = os.Args[0]
	src.extraArgs = []string{"-test.run=TestJournalHelperProcess", "--"}
	src.extraEnv = []string{
		"GO_WANT_HELPER_PROCESS=1",
		"ZLOG_JOURNAL_HELPER_MODE=" + mode,
	}
	return src
}

func TestJournalSourceBuildArgs(t *testing.T) {
	tests := []struct {
		name   string
		units  []string
		follow bool
		lines  int
		want   []string
	}{
		{
			name:   "lines follow and multiple units",
			units:  []string{"sshd", "nginx"},
			follow: true,
			lines:  500,
			want:   []string{"--no-pager", "-o", "json", "-n", "500", "-f", "-u", "sshd", "-u", "nginx"},
		},
		{
			name:   "zero lines without follow adds --no-tail",
			units:  nil,
			follow: false,
			lines:  0,
			want:   []string{"--no-pager", "-o", "json", "--no-tail"},
		},
		{
			name:   "zero lines with follow omits -n and --no-tail",
			units:  []string{"docker.service", " "},
			follow: true,
			lines:  0,
			want:   []string{"--no-pager", "-o", "json", "-f", "-u", "docker.service"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := NewJournalSource(tc.units, tc.follow, tc.lines)
			got := src.buildArgs()
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("buildArgs() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestJournalSourceStreamJSONAndArgs(t *testing.T) {
	t.Run("streams JSON lines through out channel", func(t *testing.T) {
		src := newHelperJournalSource("emit", []string{"sshd", "nginx"}, false, 500)
		out := make(chan string, 10)

		if err := src.Stream(context.Background(), out); err != nil {
			t.Fatalf("Stream() error = %v", err)
		}
		close(out)

		var got []string
		for line := range out {
			got = append(got, line)
		}
		if len(got) != 2 {
			t.Fatalf("got %d lines, want 2: %v", len(got), got)
		}
		if !strings.Contains(got[0], `"sshd.service"`) || !strings.Contains(got[1], `"nginx.service"`) {
			t.Fatalf("unexpected lines: %v", got)
		}
	})

	t.Run("passes exact flags to subprocess", func(t *testing.T) {
		src := newHelperJournalSource("echo-args", []string{"sshd", "nginx"}, true, 500)
		out := make(chan string, 2)

		if err := src.Stream(context.Background(), out); err != nil {
			t.Fatalf("Stream() error = %v", err)
		}
		close(out)

		got := <-out
		want := "--no-pager -o json -n 500 -f -u sshd -u nginx"
		if got != want {
			t.Fatalf("subprocess args = %q, want %q", got, want)
		}
	})
}

func TestJournalSourceCleanCancellation(t *testing.T) {
	src := newHelperJournalSource("follow-block", nil, true, 10)
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan string, 4)

	errCh := make(chan error, 1)
	go func() {
		errCh <- src.Stream(ctx, out)
	}()

	select {
	case line := <-out:
		if !strings.Contains(line, "first live line") {
			t.Fatalf("unexpected first line: %q", line)
		}
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("timed out waiting for first line from helper process")
	}

	cancel()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Stream() after ctx cancel = %v, want nil", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Stream() hung after context cancellation")
	}
}

func TestJournalSourceErrors(t *testing.T) {
	t.Run("non-zero exit surfaces stderr", func(t *testing.T) {
		src := newHelperJournalSource("fail-stderr", nil, false, 10)
		out := make(chan string, 4)

		err := src.Stream(context.Background(), out)
		if err == nil {
			t.Fatal("expected error on non-zero exit")
		}
		if !strings.Contains(err.Error(), "Permission denied") {
			t.Fatalf("error = %q, want stderr context containing 'Permission denied'", err.Error())
		}
	})

	t.Run("missing binary returns clear PATH error", func(t *testing.T) {
		src := NewJournalSource(nil, false, 10)
		src.binary = "nonexistent-journalctl-binary-zlog-test"
		out := make(chan string, 1)

		err := src.Stream(context.Background(), out)
		if err == nil {
			t.Fatal("expected error for missing binary")
		}
		if !strings.Contains(err.Error(), "not found in PATH") {
			t.Fatalf("error = %q, want 'not found in PATH'", err.Error())
		}
	})
}
