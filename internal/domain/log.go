package domain

import (
	"fmt"
	"regexp"
	"strings"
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

// ParseLevel converts a level name (case-insensitive) into a Level value.
// Empty string and "all" map to LevelUnknown so CLI flags can disable level filtering.
func ParseLevel(s string) (Level, error) {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "", "ALL", "UNKNOWN":
		return LevelUnknown, nil
	case "TRACE":
		return LevelTrace, nil
	case "DEBUG":
		return LevelDebug, nil
	case "INFO":
		return LevelInfo, nil
	case "WARN", "WARNING":
		return LevelWarn, nil
	case "ERROR", "ERR":
		return LevelError, nil
	case "FATAL", "PANIC":
		return LevelFatal, nil
	default:
		return LevelUnknown, fmt.Errorf("invalid log level %q (expected trace, debug, info, warn, error, fatal, or all)", s)
	}
}

type LogEntry struct {
	Seq       uint64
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

func (f Filter) Matches(entry LogEntry) bool {
	if f.MinLevel > LevelUnknown && entry.Level < f.MinLevel {
		return false
	}

	if f.Search != nil && !f.Search.MatchString(entry.Raw) {
		return false
	}

	return true
}
