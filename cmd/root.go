package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"zlog/internal/ai"
	"zlog/internal/domain"
	"zlog/internal/parser"
	"zlog/internal/redact"
	"zlog/internal/source"
	"zlog/internal/store"
	"zlog/internal/ui"
)

const (
	// defaultRingCapacity caps TUI memory usage at 50,000 parsed entries, giving
	// generous interactive scrollback without risking OOM on long-running streams.
	defaultRingCapacity = 50000

	// streamBufferSize smooths bursty log producers without excessive buffering.
	streamBufferSize = 256
)

type cliOptions struct {
	filePath      string
	level         string
	search        string
	watch         bool
	plain         bool
	redact        bool
	journal       bool
	units         []string
	lines         int
	configPath    string
	aiProvider    string
	aiLang        string
	aiLangChanged bool
}

func NewRootCmd() *cobra.Command {
	opts := &cliOptions{}

	cmd := &cobra.Command{
		Use:          "zlog",
		Short:        "Local CLI/TUI log analyzer and filter",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.aiLangChanged = cmd.Flags().Changed("ai-lang")
			return run(opts)
		},
	}

	cmd.Flags().StringVarP(&opts.filePath, "file", "f", "", "path to log file (reads from stdin when empty)")
	cmd.Flags().StringVarP(&opts.level, "level", "l", "", "minimum log level (trace, debug, info, warn, error, fatal, all)")
	cmd.Flags().StringVarP(&opts.search, "search", "s", "", "regex pattern to filter log lines")
	cmd.Flags().BoolVarP(&opts.watch, "watch", "w", false, "follow file or journal for newly appended log lines")
	cmd.Flags().BoolVarP(&opts.plain, "plain", "p", false, "force plain stdout streaming mode even in an interactive terminal")
	cmd.Flags().BoolVarP(&opts.redact, "redact", "r", false, "anonymize sensitive data (tokens, passwords, emails, IPs, high-entropy secrets)")
	cmd.Flags().BoolVarP(&opts.journal, "journal", "j", false, "read logs from systemd journal via journalctl")
	cmd.Flags().StringSliceVarP(&opts.units, "unit", "u", nil, "filter systemd journal by unit (implies --journal; repeatable)")
	cmd.Flags().IntVarP(&opts.lines, "lines", "n", 1000, "number of recent journal entries to fetch (0 for all)")
	cmd.Flags().StringVar(&opts.configPath, "config", "", "path to JSON config file (defaults to ~/.config/zlog/config.json)")
	cmd.Flags().StringVar(&opts.aiProvider, "ai-provider", "", "initial AI provider name override")
	cmd.Flags().StringVar(&opts.aiLang, "ai-lang", "en", "AI explanation language (e.g. en, uk)")

	return cmd
}

func Execute() {
	if err := NewRootCmd().Execute(); err != nil {
		os.Exit(1)
	}
}

func buildSource(opts *cliOptions) (src source.Source, label string, readsStdin bool, err error) {
	journalMode := opts.journal || len(opts.units) > 0
	if journalMode && opts.filePath != "" {
		return nil, "", false, errors.New("--journal/--unit cannot be combined with --file")
	}
	if opts.lines < 0 {
		return nil, "", false, errors.New("--lines must be >= 0")
	}

	if journalMode {
		var cleanUnits []string
		for _, u := range opts.units {
			if trimmed := strings.TrimSpace(u); trimmed != "" {
				cleanUnits = append(cleanUnits, trimmed)
			}
		}
		label = "journald"
		if len(cleanUnits) > 0 {
			label = "journald:" + strings.Join(cleanUnits, ",")
		}
		return source.NewJournalSource(cleanUnits, opts.watch, opts.lines), label, false, nil
	}

	if opts.filePath != "" {
		return source.NewFileSource(opts.filePath, opts.watch), opts.filePath, false, nil
	}
	return source.NewReaderSource(os.Stdin), "stdin", true, nil
}

func run(opts *cliOptions) error {
	filter, err := buildFilter(opts.level, opts.search)
	if err != nil {
		return err
	}

	src, sourceLabel, readsStdin, err := buildSource(opts)
	if err != nil {
		return err
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var redactor *redact.Redactor
	if opts.redact {
		redactor = redact.New()
	}

	// Use term.IsTerminal instead of ModeCharDevice because non-TTY character
	// devices like /dev/null would otherwise falsely trigger interactive TUI mode.
	useTUI := !opts.plain && term.IsTerminal(int(os.Stdout.Fd()))
	if !useTUI {
		return runPlain(sigCtx, src, filter, os.Stdout, redactor)
	}

	var tty *os.File
	if readsStdin {
		// When logs arrive over piped stdin, Bubbletea must read keyboard input from
		// /dev/tty instead of competing with ReaderSource for os.Stdin.
		tty, err = os.Open("/dev/tty")
		if err != nil {
			// Fall back to plain mode when no controlling terminal is attached.
			return runPlain(sigCtx, src, filter, os.Stdout, redactor)
		}
		defer tty.Close()
	}

	return runTUI(sigCtx, src, filter, sourceLabel, tty, redactor, opts)
}

func buildFilter(levelStr, searchStr string) (domain.Filter, error) {
	minLevel, err := domain.ParseLevel(levelStr)
	if err != nil {
		return domain.Filter{}, err
	}

	var re *regexp.Regexp
	if searchStr != "" {
		re, err = regexp.Compile(searchStr)
		if err != nil {
			return domain.Filter{}, fmt.Errorf("invalid search regex %q: %w", searchStr, err)
		}
	}

	return domain.Filter{
		MinLevel: minLevel,
		Search:   re,
	}, nil
}

// runPlain streams directly from Source -> Redactor -> Parser -> Filter -> out without
// allocating a RingBuffer, keeping memory O(1) for shell pipelines and redirects.
func runPlain(ctx context.Context, src source.Source, filter domain.Filter, out io.Writer, redactor *redact.Redactor) error {
	rawChan := make(chan string, streamBufferSize)
	errChan := make(chan error, 1)

	go func() {
		defer close(rawChan)
		errChan <- src.Stream(ctx, rawChan)
	}()

	eng := parser.NewEngine()
	for raw := range rawChan {
		if redactor != nil {
			// Redact raw lines before parsing so Raw, Message, Fields, and
			// Stacktrace stay consistently masked and JSON remains valid.
			raw = redactor.Redact(raw)
		}
		entry := eng.Parse(raw)
		if !filter.Matches(entry) {
			continue
		}
		if _, err := fmt.Fprintln(out, ui.FormatEntryPlain(entry)); err != nil {
			return err
		}
	}

	if err := <-errChan; err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("stream error: %w", err)
	}
	return nil
}

func buildAIRouter(opts *cliOptions) (*ai.Router, error) {
	cfg, err := ai.LoadConfig(opts.configPath)
	if err != nil {
		// Fail loudly only when --config was explicitly passed; otherwise fall back
		// to env/default config so the interactive TUI stays usable.
		if opts.configPath != "" {
			return nil, err
		}
		cfg = ai.DefaultConfig()
	}
	if opts.aiLangChanged && opts.aiLang != "" {
		cfg.AI.Lang = opts.aiLang
	}
	return ai.NewRouter(cfg), nil
}

func runTUI(parentCtx context.Context, src source.Source, filter domain.Filter, sourceLabel string, tty *os.File, redactor *redact.Redactor, opts *cliOptions) error {
	aiRouter, err := buildAIRouter(opts)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	ring := store.NewRingBuffer(defaultRingCapacity)
	modelOpts := []ui.ModelOption{
		ui.WithRedacted(redactor != nil),
		ui.WithAIRouter(aiRouter),
	}
	if opts.aiProvider != "" {
		modelOpts = append(modelOpts, ui.WithAIProvider(opts.aiProvider))
	}
	model := ui.NewModel(ring, filter, sourceLabel, modelOpts...)

	programOpts := []tea.ProgramOption{
		tea.WithAltScreen(),
		tea.WithContext(ctx),
	}
	if tty != nil {
		programOpts = append(programOpts, tea.WithInput(tty))
	}

	program := tea.NewProgram(model, programOpts...)

	rawChan := make(chan string, streamBufferSize)
	go func() {
		defer close(rawChan)
		if err := src.Stream(ctx, rawChan); err != nil && !errors.Is(err, context.Canceled) {
			program.Send(ui.StreamErrMsg{Err: err})
		}
	}()

	go func() {
		eng := parser.NewEngine()
		for raw := range rawChan {
			if redactor != nil {
				// Redact before parsing so raw secrets never enter RingBuffer,
				// regex search matches, or the JSON inspector.
				raw = redactor.Redact(raw)
			}
			ring.Add(eng.Parse(raw))
		}
	}()

	_, err = program.Run()
	cancel()
	if err != nil && !errors.Is(err, tea.ErrProgramKilled) {
		return err
	}
	return nil
}
