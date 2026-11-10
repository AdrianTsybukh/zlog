package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"syscall"

	"zlog/internal/domain"
	"zlog/internal/parser"
	"zlog/internal/source"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	src := source.NewReaderSource(os.Stdin)
	eng := parser.NewEngine()

	filter := domain.Filter{
		MinLevel: domain.LevelUnknown,
		Search: regexp.MustCompile(`retry|memory`),
	}

	rawChan := make(chan string, 100)

	go func() {
		defer close(rawChan)
		if err := src.Stream(ctx, rawChan); err != nil {
			fmt.Fprintf(os.Stderr, "stream error: %v\n", err)
		}
	}()

	for raw := range rawChan {
		entry := eng.Parse(raw)
		if !filter.Matches(entry) {
			continue
		}
		printFormatted(entry)
	}
}

func printFormatted(e domain.LogEntry) {
	timeStr := "                   "
	if !e.Timestamp.IsZero() {
		timeStr = e.Timestamp.Format("2006-01-02 15:04:05")
	}

	extra := ""
	if len(e.Fields) > 0 {
		extra = fmt.Sprintf(" %v", e.Fields)
	}

	fmt.Printf("%s | %-7s | %s%s\n", timeStr, e.Level.String(), e.Message, extra)
}
