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
	// ISO-8601 / standard YYYY-MM-DD leading timestamps (optionally wrapped in [] or ()).
	timeRegex = regexp.MustCompile(`^\s*[\[\(]?(\d{4}-\d{2}-\d{2}[T\s]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?)[\]\)]?[\s\-:]*`)
	// Syslog RFC 3164 leading timestamp (e.g., "Dec 22 19:38:47" or "Dec  2 19:38:47").
	syslogTimeRegex = regexp.MustCompile(`^\s*((?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\s+\d{1,2}\s+\d{2}:\d{2}:\d{2})\s+`)

	// Optional daemon metadata tokens between timestamp and level (e.g., PostgreSQL "UTC [1942]").
	tzPrefixRegex    = regexp.MustCompile(`^(UTC|GMT|Z)\b\s*`)
	bracketMetaRegex = regexp.MustCompile(`^\[([^\[\]\s]+)\]\s*`)

	headLevelRegex = regexp.MustCompile(`(?i)^\s*[\[\(]?\b(TRACE|DEBUG|INFO|WARN|WARNING|ERROR|ERR|FATAL|PANIC)\b[\]\)]?[\s\-:]*`)

	// HTTP Common/Combined Log Format (Nginx, Apache, Caddy, HAProxy).
	// Client matches \S+ so pre-redacted placeholders like [IP_2] parse cleanly.
	clfRegex = regexp.MustCompile(
		`^(\S+)\s+\S+\s+\S+\s+\[(\d{2}/[A-Za-z]{3}/\d{4}:\d{2}:\d{2}:\d{2}\s+[+-]\d{4})\]\s+"([^"]*)"\s+(\d{3})\s+(\d+|-)(?:\s+"([^"]*)"(?:\s+"([^"]*)")?)?`,
	)

	// Narrow unindented stacktrace signatures for Java, Python, and Go.
	javaExceptionRe = regexp.MustCompile(`^[a-zA-Z_][\w$]*(?:\.[a-zA-Z_][\w$]*)+(?:Exception|Error|Throwable)(?::.*)?$`)
	javaMoreRe      = regexp.MustCompile(`^\.\.\.\s+\d+\s+(?:more|common frames omitted)$`)
	pyExceptionRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*(?:Error|Exception|Warning)(?::.*)?$`)
	goGoroutineRe   = regexp.MustCompile(`^goroutine\s+\d+\s+\[[^\]]+\]:$`)
	goCreatedByRe   = regexp.MustCompile(`^created by\s+\S+`)
	goFrameRe       = regexp.MustCompile(`^[A-Za-z0-9_./-]+\.(?:\(\*?[A-Za-z0-9_]+(?:\[[^\]]+\])?\)\.)?[A-Za-z0-9_]+(?:\[[^\]]+\])?(?:\.[A-Za-z0-9_]+)*\(.*\)$`)
)

const clfTimeLayout = "02/Jan/2006:15:04:05 -0700"

type Engine struct {
	lastLevel    domain.Level
	inStacktrace bool
}

func NewEngine() *Engine {
	return &Engine{}
}

// Parse evaluates raw through a deterministic 4-grammar cascade
// (JSON -> logfmt -> HTTP CLF/Combined -> Plain/Syslog/Daemon) followed by
// stateful multiline stacktrace recognition.
func (e *Engine) Parse(raw string) domain.LogEntry {
	trimmed := strings.TrimSpace(raw)

	// 1. JSON object.
	if len(trimmed) > 1 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' {
		if entry, ok := e.parseJSON(trimmed, raw); ok {
			e.resetRecordState(entry.Level)
			return entry
		}
	}

	// 2. logfmt (strictly all key=value pairs + at least one recognized structured key).
	if strings.ContainsRune(trimmed, '=') {
		if entry, ok := e.parseLogfmt(trimmed, raw); ok {
			e.resetRecordState(entry.Level)
			return entry
		}
	}

	// 3. HTTP Common/Combined Log Format (Nginx, Apache, Caddy, HAProxy).
	if strings.ContainsRune(trimmed, '[') && strings.ContainsRune(trimmed, '"') {
		if entry, ok := e.parseCLF(trimmed, raw); ok {
			e.resetRecordState(entry.Level)
			return entry
		}
	}

	// 4. Plain text, Syslog RFC 3164, and daemon-prefixed logs.
	entry := e.parsePlain(raw)

	// Any line with a recognized timestamp or explicit level starts a new logical record.
	if !entry.Timestamp.IsZero() || entry.Level != domain.LevelUnknown {
		e.resetRecordState(entry.Level)
		return entry
	}

	// Stateful multiline stacktrace / continuation recognition for lines without
	// a timestamp or explicit level.
	if e.classifyContinuation(raw, trimmed, &entry) {
		return entry
	}

	// Unmatched standalone lines reset stacktrace state so unrelated logs are not swallowed.
	e.inStacktrace = false
	return entry
}

func (e *Engine) resetRecordState(level domain.Level) {
	e.inStacktrace = false
	e.lastLevel = level
}

func (e *Engine) classifyContinuation(raw, trimmed string, entry *domain.LogEntry) bool {
	if trimmed == "" {
		return false
	}

	// Case A: Indented continuation/stacktrace line (starts with space or tab).
	if raw[0] == ' ' || raw[0] == '\t' {
		if e.lastLevel == domain.LevelUnknown {
			return false
		}
		entry.Level = e.lastLevel
		entry.Message = strings.TrimRight(raw, "\r\n")
		entry.IsContinuation = true
		if e.lastLevel >= domain.LevelError {
			e.inStacktrace = true
		}
		return true
	}

	// Case B: Unindented stacktrace lines following an ERROR/FATAL record or an
	// already-active stacktrace sequence (Java, Python, Go).
	if e.lastLevel < domain.LevelError && !e.inStacktrace {
		return false
	}
	if !isUnindentedStacktraceLine(trimmed, e.inStacktrace) {
		return false
	}

	entry.Level = e.lastLevel
	entry.Message = strings.TrimRight(raw, "\r\n")
	entry.IsContinuation = true
	e.inStacktrace = true
	return true
}

func isUnindentedStacktraceLine(trimmed string, inStacktrace bool) bool {
	// Java: qualified exception/error/throwable, "Caused by:", "... N more".
	if strings.HasPrefix(trimmed, "Caused by:") || javaMoreRe.MatchString(trimmed) || javaExceptionRe.MatchString(trimmed) {
		return true
	}

	// Python: traceback headers, chained-exception connectors, and trailing exception when active.
	if strings.HasPrefix(trimmed, "Traceback (most recent call last):") ||
		strings.HasPrefix(trimmed, "During handling of the above exception") ||
		strings.HasPrefix(trimmed, "The above exception was the direct cause of the following exception") {
		return true
	}
	if inStacktrace && pyExceptionRe.MatchString(trimmed) {
		return true
	}

	// Go: goroutine header, "created by ...", and active stack frame call lines.
	if goGoroutineRe.MatchString(trimmed) || goCreatedByRe.MatchString(trimmed) {
		return true
	}
	if inStacktrace && goFrameRe.MatchString(trimmed) {
		return true
	}

	return false
}

func (e *Engine) parseJSON(trimmed, raw string) (domain.LogEntry, bool) {
	var fields map[string]any
	if err := json.Unmarshal([]byte(trimmed), &fields); err != nil {
		return domain.LogEntry{}, false
	}

	if isJournaldEntry(fields) {
		return parseJournaldJSON(fields, raw), true
	}

	entry := domain.LogEntry{
		Level:  domain.LevelUnknown,
		Raw:    raw,
		Fields: fields,
	}

	for _, key := range []string{"level", "lvl", "severity", "log.level"} {
		if val, ok := fields[key].(string); ok {
			entry.Level, _ = domain.ParseLevel(val)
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

func isJournaldEntry(fields map[string]any) bool {
	if _, ok := fields["__REALTIME_TIMESTAMP"]; ok {
		return true
	}
	if _, hasMsg := fields["MESSAGE"]; !hasMsg {
		return false
	}
	if _, ok := fields["PRIORITY"]; ok {
		return true
	}
	if _, ok := fields["_SYSTEMD_UNIT"]; ok {
		return true
	}
	return false
}

// parseJournaldJSON normalizes `journalctl -o json` objects into a clean
// domain.LogEntry without leaking ~35 internal systemd metadata fields into
// TUI list rows, while preserving the full raw JSON in entry.Raw for inspection.
func parseJournaldJSON(fields map[string]any, raw string) domain.LogEntry {
	entry := domain.LogEntry{
		Level: domain.LevelUnknown,
		Raw:   raw,
	}

	if ts, ok := parseJournaldTimestamp(fields["__REALTIME_TIMESTAMP"]); ok {
		entry.Timestamp = ts
	}

	if lvl, ok := parseJournaldPriority(fields["PRIORITY"]); ok {
		entry.Level = lvl
	}

	if msg, ok := parseJournaldMessage(fields["MESSAGE"]); ok && msg != "" {
		entry.Message = msg
	} else {
		entry.Message = raw
	}

	cleanFields := make(map[string]any, 2)
	for _, key := range []string{"_SYSTEMD_UNIT", "SYSLOG_IDENTIFIER", "_COMM"} {
		if s, ok := fields[key].(string); ok && strings.TrimSpace(s) != "" {
			cleanFields["unit"] = s
			break
		}
	}
	if pid, ok := formatJournaldScalar(fields["_PID"]); ok && pid != "" {
		cleanFields["pid"] = pid
	}
	if len(cleanFields) > 0 {
		entry.Fields = cleanFields
	}

	return entry
}

func parseJournaldTimestamp(val any) (time.Time, bool) {
	switch v := val.(type) {
	case string:
		us, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return time.Time{}, false
		}
		return time.UnixMicro(us), true
	case float64:
		return time.UnixMicro(int64(v)), true
	default:
		return time.Time{}, false
	}
}

func parseJournaldPriority(val any) (domain.Level, bool) {
	var prio int
	switch v := val.(type) {
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return domain.LevelUnknown, false
		}
		prio = n
	case float64:
		prio = int(v)
	default:
		return domain.LevelUnknown, false
	}

	switch prio {
	case 0, 1, 2:
		return domain.LevelFatal, true
	case 3:
		return domain.LevelError, true
	case 4:
		return domain.LevelWarn, true
	case 5, 6:
		return domain.LevelInfo, true
	case 7:
		return domain.LevelDebug, true
	default:
		return domain.LevelUnknown, false
	}
}

// parseJournaldMessage handles both standard JSON strings and byte arrays
// (which journalctl -o json emits for non-UTF-8 or control-character payloads).
func parseJournaldMessage(val any) (string, bool) {
	switch v := val.(type) {
	case string:
		return v, true
	case []any:
		buf := make([]byte, 0, len(v))
		for _, elem := range v {
			num, ok := elem.(float64)
			if !ok || num < 0 || num > 255 {
				return "", false
			}
			buf = append(buf, byte(num))
		}
		return string(buf), true
	default:
		return "", false
	}
}

func formatJournaldScalar(val any) (string, bool) {
	switch v := val.(type) {
	case string:
		return strings.TrimSpace(v), true
	case float64:
		return strconv.FormatInt(int64(v), 10), true
	default:
		return "", false
	}
}

type logfmtPair struct {
	key string
	val string
}

// parseLogfmt tokenizes strict logfmt lines without regex backtracking.
// To avoid misclassifying plain text containing key=val snippets, the entire
// line must consist of >= 2 valid key=value pairs AND include at least one
// recognized structured key (level/lvl/severity/ts/time/timestamp/msg/message).
func (e *Engine) parseLogfmt(trimmed, raw string) (domain.LogEntry, bool) {
	pairs, ok := scanLogfmt(trimmed)
	if !ok || len(pairs) < 2 {
		return domain.LogEntry{}, false
	}

	hasStructuredKey := false
	for _, p := range pairs {
		if isLogfmtStructuredKey(strings.ToLower(p.key)) {
			hasStructuredKey = true
			break
		}
	}
	if !hasStructuredKey {
		return domain.LogEntry{}, false
	}

	entry := domain.LogEntry{
		Level: domain.LevelUnknown,
		Raw:   raw,
	}
	fields := make(map[string]any, len(pairs))

	for _, p := range pairs {
		lk := strings.ToLower(p.key)
		switch {
		case entry.Level == domain.LevelUnknown && (lk == "level" || lk == "lvl" || lk == "severity"):
			if lvl, err := domain.ParseLevel(p.val); err == nil {
				entry.Level = lvl
				continue
			}
		case entry.Timestamp.IsZero() && (lk == "ts" || lk == "time" || lk == "timestamp" || lk == "@timestamp"):
			if t, err := parseTimeString(p.val); err == nil {
				entry.Timestamp = t
				continue
			}
		case entry.Message == "" && (lk == "msg" || lk == "message"):
			entry.Message = p.val
			continue
		}
		fields[p.key] = p.val
	}

	if len(fields) > 0 {
		entry.Fields = fields
	}
	if entry.Message == "" {
		entry.Message = raw
	}
	return entry, true
}

func scanLogfmt(s string) ([]logfmtPair, bool) {
	var pairs []logfmtPair
	n := len(s)
	i := 0

	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}

		// Parse key: must start with letter, underscore, or '@', and contain no whitespace/quotes/'='.
		keyStart := i
		if !isLogfmtKeyStart(s[i]) {
			return nil, false
		}
		i++
		for i < n && isLogfmtKeyChar(s[i]) {
			i++
		}
		if i >= n || s[i] != '=' {
			// Stray bare word without '=' rejects the line as plain text.
			return nil, false
		}
		key := s[keyStart:i]
		i++ // consume '='

		// Parse value: either double-quoted (supporting escapes) or unquoted token.
		var val string
		if i < n && s[i] == '"' {
			i++ // consume opening '"'
			var b strings.Builder
			closed := false
			for i < n {
				c := s[i]
				if c == '\\' {
					if i+1 >= n {
						return nil, false
					}
					i++
					switch s[i] {
					case '"', '\\':
						b.WriteByte(s[i])
					case 'n':
						b.WriteByte('\n')
					case 'r':
						b.WriteByte('\r')
					case 't':
						b.WriteByte('\t')
					default:
						b.WriteByte('\\')
						b.WriteByte(s[i])
					}
					i++
					continue
				}
				if c == '"' {
					i++
					closed = true
					break
				}
				b.WriteByte(c)
				i++
			}
			if !closed {
				return nil, false
			}
			// Quoted value must end at whitespace or end-of-line.
			if i < n && s[i] != ' ' && s[i] != '\t' {
				return nil, false
			}
			val = b.String()
		} else {
			valStart := i
			for i < n && s[i] != ' ' && s[i] != '\t' {
				if s[i] == '"' {
					return nil, false
				}
				i++
			}
			val = s[valStart:i]
		}

		pairs = append(pairs, logfmtPair{key: key, val: val})
	}

	return pairs, len(pairs) > 0
}

func isLogfmtKeyStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '@'
}

func isLogfmtKeyChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
		c == '_' || c == '-' || c == '.' || c == '/' || c == ':'
}

func isLogfmtStructuredKey(lk string) bool {
	switch lk {
	case "level", "lvl", "severity", "ts", "time", "timestamp", "@timestamp", "msg", "message":
		return true
	default:
		return false
	}
}

func (e *Engine) parseCLF(trimmed, raw string) (domain.LogEntry, bool) {
	m := clfRegex.FindStringSubmatch(trimmed)
	if m == nil {
		return domain.LogEntry{}, false
	}

	ts, err := time.Parse(clfTimeLayout, m[2])
	if err != nil {
		return domain.LogEntry{}, false
	}

	status, err := strconv.Atoi(m[4])
	if err != nil {
		return domain.LogEntry{}, false
	}

	level := domain.LevelInfo
	switch {
	case status >= 500:
		level = domain.LevelError
	case status >= 400:
		level = domain.LevelWarn
	}

	req := strings.TrimSpace(m[3])
	msg := raw
	if parts := strings.Fields(req); len(parts) >= 2 {
		msg = parts[0] + " " + parts[1]
	} else if req != "" {
		msg = req
	}

	fields := map[string]any{
		"client": m[1],
		"status": status,
	}
	if m[5] != "-" {
		if n, err := strconv.Atoi(m[5]); err == nil {
			fields["bytes"] = n
		}
	}
	if len(m) > 7 && m[7] != "" && m[7] != "-" {
		fields["ua"] = m[7]
	}

	return domain.LogEntry{
		Level:     level,
		Timestamp: ts,
		Message:   msg,
		Raw:       raw,
		Fields:    fields,
	}, true
}

func (e *Engine) parsePlain(raw string) domain.LogEntry {
	entry := domain.LogEntry{
		Level: domain.LevelUnknown,
		Raw:   raw,
	}

	msg := raw
	naiveTS := false

	if submatches := timeRegex.FindStringSubmatchIndex(msg); submatches != nil {
		timeStr := msg[submatches[2]:submatches[3]]
		if t, naive, err := parseTimeStringWithTZInfo(timeStr); err == nil {
			entry.Timestamp = t
			naiveTS = naive
			msg = msg[submatches[1]:]
		}
	} else if submatches := syslogTimeRegex.FindStringSubmatchIndex(msg); submatches != nil {
		timeStr := msg[submatches[2]:submatches[3]]
		if t, err := parseSyslogTime(timeStr, time.Now()); err == nil {
			entry.Timestamp = t
			naiveTS = true
			msg = msg[submatches[1]:]
		}
	}

	// Allow up to 2 optional daemon metadata tokens between the leading timestamp
	// and an explicit level (e.g., PostgreSQL "UTC [1942] ERROR:" or Tomcat "[http-nio-8080-exec-3] ERROR").
	var metaTokens []string
	if !entry.Timestamp.IsZero() {
		tzApplied := false
		for i := 0; i < 2; i++ {
			msg = strings.TrimLeft(msg, " \t")
			if headLevelRegex.MatchString(msg) {
				break
			}
			if !tzApplied {
				if tzLoc := tzPrefixRegex.FindStringIndex(msg); tzLoc != nil {
					if naiveTS {
						entry.Timestamp = reinterpretAsUTC(entry.Timestamp)
					}
					tzApplied = true
					msg = msg[tzLoc[1]:]
					continue
				}
			}
			if bLoc := bracketMetaRegex.FindStringSubmatchIndex(msg); bLoc != nil {
				metaTokens = append(metaTokens, "["+msg[bLoc[2]:bLoc[3]]+"]")
				msg = msg[bLoc[1]:]
				continue
			}
			break
		}
	}

	if submatches := headLevelRegex.FindStringSubmatchIndex(msg); submatches != nil {
		levelStr := msg[submatches[2]:submatches[3]]
		entry.Level, _ = domain.ParseLevel(levelStr)
		msg = msg[submatches[1]:]
	}

	msg = strings.TrimSpace(msg)
	if len(metaTokens) > 0 {
		prefix := strings.Join(metaTokens, " ")
		if msg != "" {
			msg = prefix + " " + msg
		} else {
			msg = prefix
		}
	}
	if msg == "" {
		msg = raw
	}
	entry.Message = msg

	return entry
}

func reinterpretAsUTC(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}

func parseTimeString(s string) (time.Time, error) {
	t, _, err := parseTimeStringWithTZInfo(s)
	return t, err
}

func parseTimeStringWithTZInfo(s string) (time.Time, bool, error) {
	tzLayouts := []string{
		time.RFC3339,
		time.RFC3339Nano,
	}
	for _, layout := range tzLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, false, nil
		}
	}

	// Interpret timezone-less log timestamps in time.Local rather than UTC so they
	// align with local wall-clock time when mixed with RFC3339 entries.
	localLayouts := []string{
		"2006-01-02 15:04:05.000",
		"2006-01-02 15:04:05",
	}
	for _, layout := range localLayouts {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, true, nil
		}
	}

	return time.Time{}, false, strconv.ErrSyntax
}

// parseSyslogTime parses RFC 3164 timestamps ("Jan _2 15:04:05") in time.Local
// using now.Year(), rolling back one year if the result is >24h in the future
// to handle December logs read in early January.
func parseSyslogTime(s string, now time.Time) (time.Time, error) {
	layouts := []string{
		time.Stamp,       // "Jan _2 15:04:05" (handles "Dec  2" and "Dec 22")
		"Jan 2 15:04:05", // single-space single-digit day fallback
	}
	for _, layout := range layouts {
		parsed, err := time.Parse(layout, s)
		if err != nil {
			continue
		}
		t := time.Date(now.Year(), parsed.Month(), parsed.Day(), parsed.Hour(), parsed.Minute(), parsed.Second(), 0, time.Local)
		if t.After(now.Add(24 * time.Hour)) {
			t = time.Date(now.Year()-1, parsed.Month(), parsed.Day(), parsed.Hour(), parsed.Minute(), parsed.Second(), 0, time.Local)
		}
		return t, nil
	}
	return time.Time{}, strconv.ErrSyntax
}
