package domain

import (
	"regexp"
	"time"
)

type Level int

const (
	LevelUnknown Level = iota
	LevelTrace
	LevelDebug
	LevelInfo
	LevelWarn
	LevelError
	LevelFatal
)

func (l Level) String() string {
	switch l {
	case LevelTrace:
		return "TRACE"
	case LevelDebug:
		return "DEBUG"
	case LevelInfo:
		return "INFO"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	case LevelFatal:
		return "FATAL"
	default:
		return "UNKNOWN"
	}
}

type LogEntry struct {
	Level     Level
	Timestamp time.Time
	Message   string
	Raw       string
	Fields    map[string]any
}

type Filter struct {
	MinLevel Level
	Search   *regexp.Regexp
}

// checks if provided log entry matches filtering options
func (f Filter) Matches(entry LogEntry) bool {
	if f.MinLevel > LevelUnknown && entry.Level < f.MinLevel {
		return false
	}

	if f.Search != nil && !f.Search.MatchString(entry.Raw) {
		return false
	}

	return true
}
