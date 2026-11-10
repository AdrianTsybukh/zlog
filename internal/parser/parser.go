package parser

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"zlog/internal/domain"
)

var (
	timeRegex      = regexp.MustCompile(`^\s*[\[\(]?(\d{4}-\d{2}-\d{2}[T\s]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?)[\]\)]?[\s\-:]*`)
	headLevelRegex = regexp.MustCompile(`(?i)^\s*[\[\(]?\b(TRACE|DEBUG|INFO|WARN|WARNING|ERROR|ERR|FATAL|PANIC)\b[\]\)]?[\s\-:]*`)
)

type Engine struct {
	lastLevel domain.Level
}

func NewEngine() *Engine {
	return &Engine{}
}

func (e *Engine) Parse(raw string) domain.LogEntry {
	trimmed := strings.TrimSpace(raw)

	if len(trimmed) > 1 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' {
		if entry, ok := e.parseJSON(trimmed, raw); ok {
			if entry.Level != domain.LevelUnknown {
				e.lastLevel = entry.Level
			}
			return entry
		}
	}

	entry := e.parsePlain(raw)

	if entry.Level == domain.LevelUnknown && entry.Timestamp.IsZero() {
		if len(raw) > 0 && (raw[0] == ' ' || raw[0] == '\t') {
			entry.Level = e.lastLevel
			entry.Message = strings.TrimRight(raw, "\r\n")
		}
	} else if entry.Level != domain.LevelUnknown {
		e.lastLevel = entry.Level
	}

	return entry
}

func (e *Engine) parseJSON(trimmed, raw string) (domain.LogEntry, bool) {
	var fields map[string]any
	if err := json.Unmarshal([]byte(trimmed), &fields); err != nil {
		return domain.LogEntry{}, false
	}

	entry := domain.LogEntry{
		Level:  domain.LevelUnknown,
		Raw:    raw,
		Fields: fields,
	}

	for _, key := range []string{"level", "lvl", "severity", "log.level"} {
		if val, ok := fields[key].(string); ok {
			entry.Level = parseLevelString(val)
			delete(fields, key)
			break
		}
	}

	for _, key := range []string{"msg", "message", "log", "err", "error"} {
		if val, ok := fields[key].(string); ok {
			entry.Message = val
			delete(fields, key)
			break
		}
	}
	if entry.Message == "" {
		entry.Message = raw
	}

	for _, key := range []string{"time", "ts", "timestamp", "@timestamp"} {
		if val, ok := fields[key].(string); ok {
			if t, err := parseTimeString(val); err == nil {
				entry.Timestamp = t
				delete(fields, key)
				break
			}
		}
	}

	return entry, true
}

func (e *Engine) parsePlain(raw string) domain.LogEntry {
	entry := domain.LogEntry{
		Level: domain.LevelUnknown,
		Raw:   raw,
	}

	msg := raw

	if submatches := timeRegex.FindStringSubmatchIndex(msg); submatches != nil {
		timeStr := msg[submatches[2]:submatches[3]]
		if t, err := parseTimeString(timeStr); err == nil {
			entry.Timestamp = t
			msg = msg[submatches[1]:]
		}
	}

	if submatches := headLevelRegex.FindStringSubmatchIndex(msg); submatches != nil {
		levelStr := msg[submatches[2]:submatches[3]]
		entry.Level = parseLevelString(levelStr)
		msg = msg[submatches[1]:]
	}

	msg = strings.TrimSpace(msg)
	if msg == "" {
		msg = raw
	}
	entry.Message = msg

	return entry
}

func parseLevelString(s string) domain.Level {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "TRACE":
		return domain.LevelTrace
	case "DEBUG":
		return domain.LevelDebug
	case "INFO":
		return domain.LevelInfo
	case "WARN", "WARNING":
		return domain.LevelWarn
	case "ERROR", "ERR":
		return domain.LevelError
	case "FATAL", "PANIC":
		return domain.LevelFatal
	default:
		return domain.LevelUnknown
	}
}

func parseTimeString(s string) (time.Time, error) {
	layouts := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02 15:04:05.000",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, strconv.ErrSyntax
}
