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
