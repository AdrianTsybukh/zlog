package ai

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"zlog/internal/domain"
	"zlog/internal/redact"
)

const (
	targetMarker    = ">>> TARGET ENTRY <<<"
	truncSuffix     = "...[truncated]"
	promptTSLayout  = "2006-01-02 15:04:05"
	emptyPromptTime = "----/--/-- --:--:--"
)

// PreparedPrompt holds the bounded, mandatorily redacted prompt ready to be
// previewed by the user and sent to an OpenAI-compatible provider.
type PreparedPrompt struct {
	TargetSeq      uint64
	SystemPrompt   string
	RedactedText   string
	RedactionStats redact.Stats
	LineCount      int
	PayloadBytes   int
	Truncated      bool
}

// BuildRequestContext formats the chronological log window around targetIdx,
// enforces MaxLineChars and MaxPayloadBytes while never dropping targetIdx,
// and runs the assembled text through a fresh redact.New() instance so
// placeholders always start cleanly at _1 for the outgoing request.
func BuildRequestContext(entries []domain.LogEntry, targetIdx int, cfg Config) PreparedPrompt {
	normalizeConfig(&cfg)

	if len(entries) == 0 {
		return PreparedPrompt{
			SystemPrompt:   SystemPrompt(cfg.AI.Lang),
			RedactionStats: make(redact.Stats),
		}
	}
	if targetIdx < 0 {
		targetIdx = 0
	}
	if targetIdx >= len(entries) {
		targetIdx = len(entries) - 1
	}

	blocks := make([]string, len(entries))
	truncated := false
	for i, e := range entries {
		var wasTrunc bool
		blocks[i], wasTrunc = formatContextEntry(e, i == targetIdx, cfg.AI.MaxLineChars)
		if wasTrunc {
			truncated = true
		}
	}

	// Trim surrounding entries from the farthest edge away from targetIdx until
	// the payload fits within MaxPayloadBytes, keeping targetIdx intact.
	left := 0
	right := len(blocks) // exclusive
	totalBytes := joinedByteLen(blocks[left:right])
	for totalBytes > cfg.AI.MaxPayloadBytes && right-left > 1 {
		distLeft := targetIdx - left
		distRight := (right - 1) - targetIdx
		if distLeft > 0 && (distRight == 0 || distLeft >= distRight) {
			totalBytes -= len(blocks[left]) + 1
			left++
		} else if distRight > 0 {
			right--
			totalBytes -= len(blocks[right]) + 1
		} else {
			break
		}
		truncated = true
	}

	assembled := strings.Join(blocks[left:right], "\n")
	if len(assembled) > cfg.AI.MaxPayloadBytes {
		assembled = truncateBytesUTF8(assembled, cfg.AI.MaxPayloadBytes)
		truncated = true
	}

	// Mandatory pre-send redaction using a fresh Redactor so placeholders start at _1.
	redactor := redact.New()
	redactedText, stats := redactor.RedactWithDelta(assembled)

	lineCount := 0
	if redactedText != "" {
		lineCount = strings.Count(redactedText, "\n") + 1
	}

	return PreparedPrompt{
		TargetSeq:      entries[targetIdx].Seq,
		SystemPrompt:   SystemPrompt(cfg.AI.Lang),
		RedactedText:   redactedText,
		RedactionStats: stats,
		LineCount:      lineCount,
		PayloadBytes:   len(redactedText),
		Truncated:      truncated,
	}
}

// SystemPrompt returns the system instructions for the log analyzer model.
// The 4 plain section headers stay in English regardless of lang so the TUI
// can highlight them deterministically.
func SystemPrompt(lang string) string {
	var b strings.Builder
	b.WriteString("You are a senior backend and systems engineer analyzing terminal application logs.\n")
	b.WriteString("Analyze the entry marked with `>>> TARGET ENTRY <<<` using the surrounding chronological log lines as context.\n")
	b.WriteString("Tokens like [IP_1], [TOKEN_1], [JWT_1], [CRED_1], [SECRET_1], and [EMAIL_1] are intentional privacy redaction placeholders, not syntax errors; matching indices refer to the same redacted entity across lines.\n")
	b.WriteString("Do not guess or fabricate causes that are not supported by the log evidence. If evidence is insufficient, state what is missing.\n")
	b.WriteString("Do not use markdown tables.\n")
	b.WriteString("Structure your response using strictly these 4 plain section headers on their own lines:\n")
	b.WriteString("SUMMARY:\n")
	b.WriteString("ROOT CAUSE:\n")
	b.WriteString("NEXT STEPS:\n")
	b.WriteString("CONFIDENCE:\n")

	langLabel := languageLabel(lang)
	if langLabel == "" || strings.EqualFold(langLabel, "English") {
		b.WriteString("Respond concisely in English.")
	} else {
		fmt.Fprintf(&b, "Write the content of each section concisely in %s, while keeping the exact 4 English section headers (SUMMARY:, ROOT CAUSE:, NEXT STEPS:, CONFIDENCE:) unchanged.", langLabel)
	}
	return b.String()
}

func languageLabel(lang string) string {
	norm := strings.TrimSpace(lang)
	if norm == "" {
		return "English"
	}
	switch strings.ToLower(norm) {
	case "en", "eng", "english":
		return "English"
	case "uk", "ua", "ukrainian":
		return "Ukrainian"
	case "de", "german":
		return "German"
	case "fr", "french":
		return "French"
	case "es", "spanish":
		return "Spanish"
	case "pl", "polish":
		return "Polish"
	case "pt", "portuguese":
		return "Portuguese"
	case "it", "italian":
		return "Italian"
	case "ja", "japanese":
		return "Japanese"
	case "zh", "chinese":
		return "Chinese"
	default:
		return norm
	}
}

func formatContextEntry(e domain.LogEntry, isTarget bool, maxLineChars int) (string, bool) {
	ts := emptyPromptTime
	if !e.Timestamp.IsZero() {
		ts = e.Timestamp.Local().Format(promptTSLayout)
	}

	msg := strings.ReplaceAll(e.Message, "\r", "")
	extra := formatSortedFields(e.Fields)
	headerLine := fmt.Sprintf("%s %-7s %s%s", ts, e.Level.String(), msg, extra)

	truncated := false
	headerLine, wasTrunc := truncateRunes(headerLine, maxLineChars)
	if wasTrunc {
		truncated = true
	}

	var lines []string
	if isTarget {
		lines = append(lines, targetMarker)
	}
	lines = append(lines, headerLine)

	if e.Stacktrace != "" {
		cleanStack := strings.ReplaceAll(e.Stacktrace, "\r", "")
		for _, sl := range strings.Split(cleanStack, "\n") {
			sl, stTrunc := truncateRunes(sl, maxLineChars)
			if stTrunc {
				truncated = true
			}
			lines = append(lines, sl)
		}
	}

	return strings.Join(lines, "\n"), truncated
}

func formatSortedFields(fields map[string]any) string {
	if len(fields) == 0 {
		return ""
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, k := range keys {
		b.WriteByte(' ')
		b.WriteString(k)
		b.WriteByte('=')
		fmt.Fprintf(&b, "%v", fields[k])
	}
	return b.String()
}

func truncateRunes(s string, maxRunes int) (string, bool) {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s, false
	}
	runes := []rune(s)
	suffixRunes := []rune(truncSuffix)
	if maxRunes <= len(suffixRunes) {
		return string(runes[:maxRunes]), true
	}
	return string(runes[:maxRunes-len(suffixRunes)]) + truncSuffix, true
}

func truncateBytesUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	if maxBytes <= len(truncSuffix) {
		return s[:maxBytes]
	}
	limit := maxBytes - len(truncSuffix)
	// Walk back to a valid UTF-8 rune boundary so we never split a multi-byte char.
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + truncSuffix
}

func joinedByteLen(parts []string) int {
	if len(parts) == 0 {
		return 0
	}
	total := len(parts) - 1 // '\n' separators
	for _, p := range parts {
		total += len(p)
	}
	return total
}
