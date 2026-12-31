package domain

import (
	"regexp"
	"testing"
)

func TestParseLevel(t *testing.T) {
	tests := []struct {
		input   string
		want    Level
		wantErr bool
	}{
		{"", LevelUnknown, false},
		{"all", LevelUnknown, false},
		{"ALL", LevelUnknown, false},
		{"unknown", LevelUnknown, false},
		{"trace", LevelTrace, false},
		{"DEBUG", LevelDebug, false},
		{"info", LevelInfo, false},
		{"warn", LevelWarn, false},
		{"WARNING", LevelWarn, false},
		{"error", LevelError, false},
		{"err", LevelError, false},
		{"fatal", LevelFatal, false},
		{"panic", LevelFatal, false},
		{"  Error  ", LevelError, false},
		{"verbose", LevelUnknown, true},
	}

	for _, tc := range tests {
		got, err := ParseLevel(tc.input)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseLevel(%q) error = %v, wantErr %v", tc.input, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseLevel(%q) = %v, want %v", tc.input, got, tc.want)
		}
	}
}

func TestFilterMatches(t *testing.T) {
	re := regexp.MustCompile(`timeout|retry`)

	entry := LogEntry{
		Level:   LevelWarn,
		Message: "connection retry",
		Raw:     "2026-01-01 10:00:00 WARN connection retry",
	}

	if !(Filter{MinLevel: LevelUnknown}).Matches(entry) {
		t.Fatal("expected LevelUnknown filter to match any level")
	}
	if !(Filter{MinLevel: LevelWarn, Search: re}).Matches(entry) {
		t.Fatal("expected matching level and regex to pass")
	}
	if (Filter{MinLevel: LevelError, Search: re}).Matches(entry) {
		t.Fatal("expected entry below MinLevel to be filtered out")
	}
	if (Filter{MinLevel: LevelWarn, Search: regexp.MustCompile(`fatal`)}).Matches(entry) {
		t.Fatal("expected non-matching regex to be filtered out")
	}
}

func TestFilterMatchesStacktrace(t *testing.T) {
	entry := LogEntry{
		Level:      LevelError,
		Message:    "panic in worker",
		Raw:        `{"level":"error","msg":"panic in worker"}`,
		Stacktrace: "\tgithub.com/app/billing/charge.go:88\n    caused by: sql.ErrConnDone",
	}

	// Regex matching only inside Stacktrace must match the parent entry.
	if !(Filter{MinLevel: LevelError, Search: regexp.MustCompile(`charge\.go:88`)}).Matches(entry) {
		t.Fatal("expected regex matching Stacktrace to match parent entry")
	}
	if !(Filter{Search: regexp.MustCompile(`ErrConnDone`)}).Matches(entry) {
		t.Fatal("expected regex matching second Stacktrace line to match parent entry")
	}
	// MinLevel still applies even when Stacktrace matches.
	if (Filter{MinLevel: LevelFatal, Search: regexp.MustCompile(`charge\.go:88`)}).Matches(entry) {
		t.Fatal("expected entry below MinLevel to be rejected even when Stacktrace matches")
	}
	// Non-matching regex against both Raw and Stacktrace must be rejected.
	if (Filter{Search: regexp.MustCompile(`does-not-exist`)}).Matches(entry) {
		t.Fatal("expected non-matching regex to be rejected")
	}
}

func TestFilterExactLevel(t *testing.T) {
	warnEntry := LogEntry{Level: LevelWarn, Raw: "WARN slow query"}
	errEntry := LogEntry{Level: LevelError, Raw: "ERROR db down"}
	infoEntry := LogEntry{Level: LevelInfo, Raw: "INFO ok"}

	threshold := Filter{MinLevel: LevelWarn, ExactLevel: false}
	if !threshold.Matches(warnEntry) || !threshold.Matches(errEntry) || threshold.Matches(infoEntry) {
		t.Fatal("threshold filter WARN+ should match WARN and ERROR, reject INFO")
	}

	exact := Filter{MinLevel: LevelWarn, ExactLevel: true}
	if !exact.Matches(warnEntry) || exact.Matches(errEntry) || exact.Matches(infoEntry) {
		t.Fatal("exact filter =WARN should match only WARN, rejecting ERROR and INFO")
	}

	allExact := Filter{MinLevel: LevelUnknown, ExactLevel: true}
	if !allExact.Matches(warnEntry) || !allExact.Matches(errEntry) || !allExact.Matches(infoEntry) {
		t.Fatal("MinLevel=LevelUnknown should match all levels even when ExactLevel=true")
	}
}
