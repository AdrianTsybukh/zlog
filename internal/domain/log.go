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
	// IsContinuation marks indented stacktrace/continuation lines so RingBuffer
	// can merge them into the preceding parent entry without buffering in plain mode.
	IsContinuation bool
	// Stacktrace holds newline-joined continuation lines attached to this entry.
	// Stored as an immutable string so value copies from RingBuffer.Query are race-free.
	Stacktrace string
}

type Filter struct {
	MinLevel   Level
	ExactLevel bool
	Search     *regexp.Regexp
}

func (f Filter) Matches(entry LogEntry) bool {
	if f.MinLevel > LevelUnknown {
		if f.ExactLevel {
			if entry.Level != f.MinLevel {
				return false
			}
		} else if entry.Level < f.MinLevel {
			return false
		}
	}

	if f.Search != nil {
		matched := f.Search.MatchString(entry.Raw) ||
			(entry.Stacktrace != "" && f.Search.MatchString(entry.Stacktrace))
		if !matched {
			return false
		}
	}

	return true
}
