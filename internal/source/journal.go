package source

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	defaultJournalBinary = "journalctl"
	journalMaxStderr     = 4 * 1024
	journalWaitDelay     = 2 * time.Second
)

// JournalSource streams systemd journal entries by spawning `journalctl -o json`.
type JournalSource struct {
	units     []string
	follow    bool
	lines     int
	binary    string
	extraArgs []string // internal test hook for TestHelperProcess
	extraEnv  []string // internal test hook for TestHelperProcess
}

// NewJournalSource creates a Source reading JSON entries from systemd's journalctl.
func NewJournalSource(units []string, follow bool, lines int) *JournalSource {
	cp := make([]string, len(units))
	copy(cp, units)
	return &JournalSource{
		units:  cp,
		follow: follow,
		lines:  lines,
		binary: defaultJournalBinary,
	}
}

func (s *JournalSource) buildArgs() []string {
	args := make([]string, 0, len(s.extraArgs)+6+len(s.units)*2)
	args = append(args, s.extraArgs...)
	args = append(args, "--no-pager", "-o", "json")

	if s.lines > 0 {
		args = append(args, "-n", strconv.Itoa(s.lines))
	} else if s.lines == 0 && !s.follow {
		args = append(args, "--no-tail")
	}

	if s.follow {
		args = append(args, "-f")
	}

	for _, u := range s.units {
		if trimmed := strings.TrimSpace(u); trimmed != "" {
			args = append(args, "-u", trimmed)
		}
	}
	return args
}

func (s *JournalSource) Stream(ctx context.Context, out chan<- string) error {
	bin := s.binary
	if bin == "" {
		bin = defaultJournalBinary
	}

	if _, err := exec.LookPath(bin); err != nil {
		return fmt.Errorf("%s not found in PATH: %w", bin, err)
	}

	cmd := exec.CommandContext(ctx, bin, s.buildArgs()...)
	// Cap pipe teardown delay so quitting the TUI never hangs on open subprocess FDs.
	cmd.WaitDelay = journalWaitDelay
	if len(s.extraEnv) > 0 {
		cmd.Env = append(os.Environ(), s.extraEnv...)
	}

	stderr := &limitedBuffer{limit: journalMaxStderr}
	cmd.Stderr = stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("create %s stdout pipe: %w", bin, err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", bin, err)
	}

	scanner := bufio.NewScanner(stdout)
	buf := make([]byte, initialBufSize)
	scanner.Buffer(buf, maxBufSize)

scanLoop:
	for scanner.Scan() {
		select {
		case <-ctx.Done():
			break scanLoop
		case out <- scanner.Text():
		}
	}

	scanErr := scanner.Err()
	waitErr := cmd.Wait()

	// Treat context cancellation (TUI quit / Ctrl+C) as clean shutdown.
	if ctx.Err() != nil {
		return nil
	}
	if scanErr != nil {
		return scanErr
	}
	if waitErr != nil {
		if errText := strings.TrimSpace(stderr.String()); errText != "" {
			return fmt.Errorf("%s failed: %s (%w)", bin, errText, waitErr)
		}
		return fmt.Errorf("%s failed: %w", bin, waitErr)
	}
	return nil
}

// limitedBuffer caps captured stderr bytes so noisy child errors cannot grow
// memory unbounded while still letting writes succeed without blocking the child.
type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	rem := b.limit - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}
