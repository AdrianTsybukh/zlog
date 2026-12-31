package redact

import (
	"math"
	"strings"
)

// ShannonEntropy computes the Shannon information entropy H = -sum(p_i * log2(p_i))
// in bits per byte for s. Stack-allocated frequency counting keeps it zero-alloc.
func ShannonEntropy(s string) float64 {
	if len(s) == 0 {
		return 0
	}

	var freq [256]int
	for i := 0; i < len(s); i++ {
		freq[s[i]]++
	}

	n := float64(len(s))
	var entropy float64
	for _, count := range freq {
		if count == 0 {
			continue
		}
		p := float64(count) / n
		entropy -= p * math.Log2(p)
	}
	return entropy
}

// redactHighEntropy scans delimiter-separated tokens in s and masks opaque
// high-entropy secrets while preserving quotes, punctuation, and structured
// formats like JSON.
func (r *Redactor) redactHighEntropy(s string, delta Stats) string {
	if len(s) < r.minEntropyLen {
		return s
	}

	var b strings.Builder
	wrote := false
	n := len(s)

	for i := 0; i < n; {
		if isEntropyDelimiter(s[i]) {
			if wrote {
				b.WriteByte(s[i])
			}
			i++
			continue
		}

		// Scan full non-delimiter span so URLs ("://"), file paths ("/"), and
		// ISO-8601 timestamps stay intact for exclusion checks before splitting.
		start := i
		for i < n && !isEntropyDelimiter(s[i]) {
			i++
		}
		// Fast-path: skip tokens shorter than minEntropyLen before any further inspection.
		if i-start < r.minEntropyLen {
			if wrote {
				b.WriteString(s[start:i])
			}
			continue
		}

		span := s[start:i]

		// Handle plain "key:value" tokens (when not a URL or ISO-8601 timestamp)
		// by evaluating only the value portion after the first colon.
		candStart := start
		candEnd := i
		if !strings.Contains(span, "://") && !isISO8601(span) {
			if colon := strings.IndexByte(span, ':'); colon > 0 && colon < len(span)-1 {
				candStart = start + colon + 1
			}
		}

		if candEnd-candStart < r.minEntropyLen {
			if wrote {
				b.WriteString(s[start:i])
			}
			continue
		}

		// Trim trailing sentence/bracket punctuation so "secret." or "[secret]"
		// preserves surrounding delimiters without distorting entropy.
		for candStart < candEnd && isTrimPunct(s[candStart]) && !isPlaceholder(s[candStart:candEnd]) {
			candStart++
		}
		for candEnd > candStart && isTrimPunct(s[candEnd-1]) && !isPlaceholder(s[candStart:candEnd]) {
			candEnd--
		}

		if candEnd-candStart < r.minEntropyLen {
			if wrote {
				b.WriteString(s[start:i])
			}
			continue
		}

		cand := s[candStart:candEnd]
		if r.isHighEntropySecret(cand) {
			if !wrote {
				b.Grow(len(s))
				b.WriteString(s[:start])
				wrote = true
			}
			b.WriteString(s[start:candStart])
			b.WriteString(r.placeholder(CategorySecret, cand, delta))
			b.WriteString(s[candEnd:i])
			continue
		}

		if wrote {
			b.WriteString(s[start:i])
		}
	}

	if !wrote {
		return s
	}
	return b.String()
}

func (r *Redactor) isHighEntropySecret(tok string) bool {
	if len(tok) < r.minEntropyLen {
		return false
	}
	if isPlaceholder(tok) || containsPlaceholder(tok) {
		return false
	}
	// Exclude file paths, URLs, UUIDs, ISO-8601 timestamps, and pure hex hashes
	// (MD5/SHA1/SHA256) to prevent false positives on common engineering logs.
	if strings.ContainsRune(tok, '/') || strings.ContainsRune(tok, '\\') {
		return false
	}
	if strings.Contains(tok, "://") {
		return false
	}
	if isUUID(tok) || isISO8601(tok) || isPureHex(tok) {
		return false
	}
	// Require at least 3 of 4 character classes (lower, upper, digit, symbol)
	// so camelCase or snake_case identifiers do not trigger false positives.
	if charClassCount(tok) < 3 {
		return false
	}
	return ShannonEntropy(tok) >= r.entropyThreshold
}

func isEntropyDelimiter(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '"', '\'', ',', ';', '{', '}', '(', ')', '<', '>', '=':
		return true
	default:
		return false
	}
}

func isTrimPunct(c byte) bool {
	switch c {
	case '.', '!', '?', ':', '[', ']':
		return true
	default:
		return false
	}
}

func charClassCount(s string) int {
	var hasLower, hasUpper, hasDigit, hasSymbol int
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z':
			hasLower = 1
		case c >= 'A' && c <= 'Z':
			hasUpper = 1
		case c >= '0' && c <= '9':
			hasDigit = 1
		default:
			hasSymbol = 1
		}
	}
	return hasLower + hasUpper + hasDigit + hasSymbol
}

// isUUID checks standard 8-4-4-4-12 hexadecimal UUID format.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return false
			}
			continue
		}
		if !isHexByte(s[i]) {
			return false
		}
	}
	return true
}

// isISO8601 checks for ISO-8601 date-time strings (e.g. 2026-12-22T19:33:22.123Z).
func isISO8601(s string) bool {
	if len(s) < 19 {
		return false
	}
	if s[4] != '-' || s[7] != '-' || (s[10] != 'T' && s[10] != 't' && s[10] != ' ') || s[13] != ':' || s[16] != ':' {
		return false
	}
	for _, idx := range []int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18} {
		if s[idx] < '0' || s[idx] > '9' {
			return false
		}
	}
	return true
}

func isPureHex(s string) bool {
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		s = s[2:]
	}
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isHexByte(s[i]) {
			return false
		}
	}
	return true
}

func isHexByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
