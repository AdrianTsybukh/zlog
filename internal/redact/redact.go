package redact

import (
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Category identifies the type of sensitive datum replaced by Redactor.
type Category string

const (
	CategoryToken  Category = "TOKEN"
	CategoryJWT    Category = "JWT"
	CategoryCred   Category = "CRED"
	CategorySecret Category = "SECRET"
	CategoryEmail  Category = "EMAIL"
	CategoryIP     Category = "IP"
)

const (
	defaultMaxEntries       = 10000
	defaultEntropyThreshold = 4.3
	defaultMinEntropyLen    = 20
)

// Stats records replacement counts per redaction Category.
type Stats map[Category]int

// Total returns the sum of replacements across all categories.
func (s Stats) Total() int {
	total := 0
	for _, n := range s {
		total += n
	}
	return total
}

// Summary formats non-zero category counts in deterministic alphabetical order
// (e.g., "2 IP, 1 JWT, 1 SECRET").
func (s Stats) Summary() string {
	if len(s) == 0 {
		return ""
	}
	cats := make([]Category, 0, len(s))
	for c, n := range s {
		if n > 0 {
			cats = append(cats, c)
		}
	}
	if len(cats) == 0 {
		return ""
	}
	sort.Slice(cats, func(i, j int) bool { return cats[i] < cats[j] })

	parts := make([]string, len(cats))
	for i, c := range cats {
		parts[i] = fmt.Sprintf("%d %s", s[c], c)
	}
	return strings.Join(parts, ", ")
}

// Option configures a Redactor instance.
type Option func(*Redactor)

// WithMaxEntries bounds the number of cached raw->placeholder mappings retained
// in memory (FIFO eviction once full). Non-positive values disable caching while
// keeping counters monotonically increasing.
func WithMaxEntries(n int) Option {
	return func(r *Redactor) {
		r.maxEntries = n
	}
}

// WithEntropyThreshold sets the minimum Shannon entropy (bits/byte) required
// for fallback secret detection.
func WithEntropyThreshold(threshold float64) Option {
	return func(r *Redactor) {
		r.entropyThreshold = threshold
	}
}

// WithMinEntropyLen sets the minimum token length considered by the Shannon
// entropy fallback detector.
func WithMinEntropyLen(n int) Option {
	return func(r *Redactor) {
		if n > 0 {
			r.minEntropyLen = n
		}
	}
}

type mappingKey struct {
	category Category
	raw      string
}

// Redactor deterministically masks sensitive values in log lines using
// multi-layer detection (structured tokens, credentials, key-value pairs,
// emails, netip-validated IPs, and Shannon entropy fallback) with bounded-memory
// pseudonymization.
type Redactor struct {
	mu               sync.Mutex
	maxEntries       int
	entropyThreshold float64
	minEntropyLen    int

	// Bounded FIFO ring eviction keeps memory O(maxEntries) on infinite streams
	// while per-category counters stay monotonically increasing so newly minted
	// placeholders never collide with evicted ones.
	mappings map[mappingKey]string
	ringKeys []mappingKey
	ringIdx  int
	ringFull bool

	counters map[Category]int
	stats    Stats
}

var (
	placeholderExactRe    = regexp.MustCompile(`^\[(?:TOKEN|JWT|CRED|SECRET|EMAIL|IP)_[0-9]+\]$`)
	placeholderContainsRe = regexp.MustCompile(`\[(?:TOKEN|JWT|CRED|SECRET|EMAIL|IP)_[0-9]+\]`)

	// Pass 1: Known vendor/provider tokens (OpenAI, GitHub, AWS, Google API, Slack).
	providerTokenRe = regexp.MustCompile(
		`\b(?:` +
			`sk-[A-Za-z0-9_-]{20,}|` +
			`gh[pousr]_[A-Za-z0-9]{20,}|` +
			`github_pat_[A-Za-z0-9_]{20,}|` +
			`AKIA[0-9A-Z]{16}\b|` +
			`AIza[0-9A-Za-z_-]{30,}|` +
			`xox[baprs]-[0-9A-Za-z-]{10,}` +
			`)`,
	)

	// Pass 2: Standard three-segment JWTs starting with base64url-encoded JSON header ("eyJ").
	jwtRe = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)

	// Pass 3: URL embedded credentials (scheme://user:pass@host) — capture scheme and user:pass.
	urlCredRe = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^\s/@"'<>]+:[^\s/@"'<>]+)@`)

	// Pass 4: HTTP Authorization schemes (Bearer/Basic <value>).
	authHeaderRe = regexp.MustCompile(`(?i)\b(Bearer|Basic)([ \t]+)([^\s"',;}]+)`)

	// Pass 5: Sensitive JSON and plain/logfmt key-value pairs.
	sensitiveKeyPattern = `[A-Za-z0-9_.-]*(?:password|passwd|pwd|client[_-]?secret|secret|api[_-]?key|access[_-]?key|private[_-]?key|auth[_-]?token|session[_-]?token|token|cookie)[A-Za-z0-9_.-]*`
	kvJSONRe            = regexp.MustCompile(`(?i)("(?:` + sensitiveKeyPattern + `)"\s*:\s*")((?:\\.|[^"\\])*)(")`)
	kvPlainRe           = regexp.MustCompile(`(?i)(\b` + sensitiveKeyPattern + `)(=|:[ \t]+)(?:"((?:\\.|[^"\\])*)"|'([^']*)'|([^\s"',;}]+))`)

	// Pass 6: Email addresses.
	emailRe = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)

	// Pass 7: IP candidates (validated strictly via net/netip.ParseAddr).
	ipv6BracketRe = regexp.MustCompile(`\[([0-9A-Fa-f:.]+)\]`)
	ipv6RawRe     = regexp.MustCompile(`[0-9A-Fa-f:]*:[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*`)
	ipv4RawRe     = regexp.MustCompile(`\d{1,3}(?:\.\d{1,3}){3}`)
)

// New creates a new thread-safe Redactor with default limits and any provided options.
func New(opts ...Option) *Redactor {
	r := &Redactor{
		maxEntries:       defaultMaxEntries,
		entropyThreshold: defaultEntropyThreshold,
		minEntropyLen:    defaultMinEntropyLen,
		counters:         make(map[Category]int),
		stats:            make(Stats),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	if r.maxEntries > 0 {
		r.mappings = make(map[mappingKey]string)
		r.ringKeys = make([]mappingKey, r.maxEntries)
	}
	return r
}

// Redact masks sensitive values in input and returns the anonymized string.
// Passing a nil delta avoids allocating a Stats map on the hot path.
func (r *Redactor) Redact(input string) string {
	return r.redact(input, nil)
}

// RedactWithDelta masks sensitive values in input and returns both the
// anonymized string and the per-category replacement counts for this call.
func (r *Redactor) RedactWithDelta(input string) (string, Stats) {
	delta := make(Stats)
	if input == "" {
		return "", delta
	}
	return r.redact(input, delta), delta
}

func (r *Redactor) redact(input string, delta Stats) string {
	if input == "" {
		return ""
	}

	// Apply layers in strict specificity order so structured secrets are never
	// partially mangled by generic key-value, IP, or entropy passes.
	out := input
	out = r.redactProviderTokens(out, delta)
	out = r.redactJWTs(out, delta)
	out = r.redactURLCreds(out, delta)
	out = r.redactAuthHeaders(out, delta)
	out = r.redactKeyValues(out, delta)
	out = r.redactEmails(out, delta)
	out = r.redactIPs(out, delta)
	out = r.redactHighEntropy(out, delta)

	return out
}

// Stats returns a snapshot copy of cumulative replacement counts across all
// Redact calls performed on this Redactor.
func (r *Redactor) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()

	cp := make(Stats, len(r.stats))
	for k, v := range r.stats {
		cp[k] = v
	}
	return cp
}

func (r *Redactor) placeholder(cat Category, raw string, delta Stats) string {
	r.mu.Lock()
	key := mappingKey{category: cat, raw: raw}
	ph, ok := r.mappings[key]
	if !ok {
		r.counters[cat]++
		ph = fmt.Sprintf("[%s_%d]", cat, r.counters[cat])
		if r.maxEntries > 0 {
			if r.ringFull {
				delete(r.mappings, r.ringKeys[r.ringIdx])
			}
			r.mappings[key] = ph
			r.ringKeys[r.ringIdx] = key
			r.ringIdx++
			if r.ringIdx >= r.maxEntries {
				r.ringIdx = 0
				r.ringFull = true
			}
		}
	}
	r.stats[cat]++
	r.mu.Unlock()

	if delta != nil {
		delta[cat]++
	}
	return ph
}

func (r *Redactor) redactProviderTokens(s string, delta Stats) string {
	if !hasProviderTokenTrigger(s) {
		return s
	}
	return providerTokenRe.ReplaceAllStringFunc(s, func(match string) string {
		return r.placeholder(CategoryToken, match, delta)
	})
}

func (r *Redactor) redactJWTs(s string, delta Stats) string {
	if !strings.Contains(s, "eyJ") || strings.Count(s, ".") < 2 {
		return s
	}
	return jwtRe.ReplaceAllStringFunc(s, func(match string) string {
		return r.placeholder(CategoryJWT, match, delta)
	})
}

func (r *Redactor) redactURLCreds(s string, delta Stats) string {
	if !strings.Contains(s, "://") || strings.IndexByte(s, '@') < 0 {
		return s
	}
	return replaceSubmatches(s, urlCredRe, func(src string, loc []int) (string, bool) {
		scheme := src[loc[2]:loc[3]]
		cred := src[loc[4]:loc[5]]
		if cred == "" || isPlaceholder(cred) {
			return "", false
		}
		return scheme + r.placeholder(CategoryCred, cred, delta) + "@", true
	})
}

func (r *Redactor) redactAuthHeaders(s string, delta Stats) string {
	if !hasAuthHeaderTrigger(s) {
		return s
	}
	return replaceSubmatches(s, authHeaderRe, func(src string, loc []int) (string, bool) {
		scheme := src[loc[2]:loc[3]]
		ws := src[loc[4]:loc[5]]
		rawVal := src[loc[6]:loc[7]]

		val, suffix := splitTrailingBracket(rawVal)
		if val == "" || isPlaceholder(val) || containsPlaceholder(val) {
			return "", false
		}

		// Avoid false positives on lowercase English prose like "basic configuration"
		// while still matching HTTP Basic headers and non-word credential values.
		if strings.EqualFold(scheme, "basic") && scheme == "basic" && !precededByHeaderDelim(src, loc[0]) && isLowerASCIIWord(val) {
			return "", false
		}

		return scheme + ws + r.placeholder(CategoryToken, val, delta) + suffix, true
	})
}

func (r *Redactor) redactKeyValues(s string, delta Stats) string {
	if strings.IndexByte(s, ':') < 0 && strings.IndexByte(s, '=') < 0 {
		return s
	}
	if !hasSensitiveKeyStem(s) {
		return s
	}

	// Pass 5a: JSON string pairs ("key": "value") — preserve quotes so JSON stays valid.
	if strings.IndexByte(s, '"') >= 0 && strings.IndexByte(s, ':') >= 0 {
		s = replaceSubmatches(s, kvJSONRe, func(src string, loc []int) (string, bool) {
			prefix := src[loc[2]:loc[3]]
			val := src[loc[4]:loc[5]]
			suffix := src[loc[6]:loc[7]]
			if val == "" || isPlaceholder(val) || containsPlaceholder(val) {
				return "", false
			}
			return prefix + r.placeholder(CategorySecret, val, delta) + suffix, true
		})
	}

	// Pass 5b: Plain/logfmt pairs (key=value, key="value", key='value', key: value).
	s = replaceSubmatches(s, kvPlainRe, func(src string, loc []int) (string, bool) {
		key := src[loc[2]:loc[3]]
		sep := src[loc[4]:loc[5]]

		switch {
		case loc[6] >= 0: // double-quoted value
			val := src[loc[6]:loc[7]]
			if val == "" || isPlaceholder(val) || containsPlaceholder(val) {
				return "", false
			}
			return key + sep + `"` + r.placeholder(CategorySecret, val, delta) + `"`, true
		case loc[8] >= 0: // single-quoted value
			val := src[loc[8]:loc[9]]
			if val == "" || isPlaceholder(val) || containsPlaceholder(val) {
				return "", false
			}
			return key + sep + `'` + r.placeholder(CategorySecret, val, delta) + `'`, true
		case loc[10] >= 0: // unquoted value
			rawVal := src[loc[10]:loc[11]]
			val, suffix := splitTrailingBracket(rawVal)
			if val == "" || isPlaceholder(val) || containsPlaceholder(val) {
				return "", false
			}
			return key + sep + r.placeholder(CategorySecret, val, delta) + suffix, true
		default:
			return "", false
		}
	})

	return s
}

func (r *Redactor) redactEmails(s string, delta Stats) string {
	if strings.IndexByte(s, '@') < 0 {
		return s
	}
	return emailRe.ReplaceAllStringFunc(s, func(match string) string {
		return r.placeholder(CategoryEmail, match, delta)
	})
}

func (r *Redactor) redactIPs(s string, delta Stats) string {
	// Mask bracketed IPv6 first, then standalone IPv6 (including IPv4-mapped IPv6
	// like ::ffff:192.0.2.1), and finally IPv4 so IPv6 addresses are never split.
	if hasIPv6Candidate(s) {
		if strings.IndexByte(s, '[') >= 0 {
			s = replaceSubmatches(s, ipv6BracketRe, func(src string, loc []int) (string, bool) {
				inner := src[loc[2]:loc[3]]
				if strings.IndexByte(inner, ':') < 0 {
					return "", false
				}
				addr, err := netip.ParseAddr(inner)
				if err != nil || !addr.Is6() {
					return "", false
				}
				return r.placeholder(CategoryIP, addr.String(), delta), true
			})
		}

		s = replaceSubmatches(s, ipv6RawRe, func(src string, loc []int) (string, bool) {
			start, end := loc[0], loc[1]
			if start > 0 && isIPBoundaryWord(src[start-1]) {
				return "", false
			}
			if end < len(src) && isIPBoundaryWord(src[end]) {
				return "", false
			}
			cand := src[start:end]
			suffix := ""
			addr, err := netip.ParseAddr(cand)
			if err != nil {
				// Peel a trailing sentence dot or single log colon (e.g. "2001:db8::1: err")
				// without disturbing valid "::" endings.
				if strings.HasSuffix(cand, ".") || (strings.HasSuffix(cand, ":") && !strings.HasSuffix(cand, "::")) {
					suffix = cand[len(cand)-1:]
					cand = cand[:len(cand)-1]
					addr, err = netip.ParseAddr(cand)
				}
			}
			if err != nil || !addr.Is6() {
				return "", false
			}
			return r.placeholder(CategoryIP, addr.String(), delta) + suffix, true
		})
	}

	if strings.Count(s, ".") >= 3 && hasASCIIDigit(s) {
		s = replaceSubmatches(s, ipv4RawRe, func(src string, loc []int) (string, bool) {
			start, end := loc[0], loc[1]
			if start > 0 {
				prev := src[start-1]
				// Skip version strings like "v1.2.3.4" and dotted/identifier prefixes.
				if prev == 'v' || prev == 'V' || prev == '.' || isIPBoundaryWord(prev) {
					return "", false
				}
			}
			if end < len(src) {
				next := src[end]
				if next == '.' || isIPBoundaryWord(next) {
					return "", false
				}
			}
			cand := src[start:end]
			addr, err := netip.ParseAddr(cand)
			if err != nil || !addr.Is4() {
				return "", false
			}
			return r.placeholder(CategoryIP, addr.String(), delta), true
		})
	}

	return s
}

func replaceSubmatches(s string, re *regexp.Regexp, fn func(src string, loc []int) (string, bool)) string {
	locs := re.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}

	var b strings.Builder
	last := 0
	changed := false

	for _, loc := range locs {
		repl, ok := fn(s, loc)
		if !ok {
			continue
		}
		if !changed {
			b.Grow(len(s))
			changed = true
		}
		b.WriteString(s[last:loc[0]])
		b.WriteString(repl)
		last = loc[1]
	}

	if !changed {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func isPlaceholder(s string) bool {
	return len(s) >= 6 && s[0] == '[' && s[len(s)-1] == ']' && placeholderExactRe.MatchString(s)
}

func containsPlaceholder(s string) bool {
	return strings.ContainsRune(s, '[') && placeholderContainsRe.MatchString(s)
}

// splitTrailingBracket peels unmatched closing "]" or ")" off unquoted values
// like "[token=abc123]" while leaving "[SECRET_1]" placeholders intact.
func splitTrailingBracket(s string) (val, suffix string) {
	if isPlaceholder(s) {
		return s, ""
	}
	end := len(s)
	for end > 0 && (s[end-1] == ']' || s[end-1] == ')') {
		if isPlaceholder(s[:end]) {
			break
		}
		end--
	}
	return s[:end], s[end:]
}

func isIPBoundaryWord(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func isLowerASCIIWord(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

func precededByHeaderDelim(s string, pos int) bool {
	for i := pos - 1; i >= 0; i-- {
		switch s[i] {
		case ' ', '\t':
			continue
		case ':', '=', '"', '\'':
			return true
		default:
			return false
		}
	}
	return false
}

// Fast-path O(n) zero-allocation pre-checks skip regex invocation on clean log lines.
func hasProviderTokenTrigger(s string) bool {
	return strings.Contains(s, "sk-") ||
		strings.Contains(s, "ghp_") ||
		strings.Contains(s, "gho_") ||
		strings.Contains(s, "ghu_") ||
		strings.Contains(s, "ghs_") ||
		strings.Contains(s, "ghr_") ||
		strings.Contains(s, "github_pat_") ||
		strings.Contains(s, "AKIA") ||
		strings.Contains(s, "AIza") ||
		strings.Contains(s, "xox")
}

func hasAuthHeaderTrigger(s string) bool {
	return containsFoldASCII(s, "bearer ") ||
		containsFoldASCII(s, "basic ") ||
		containsFoldASCII(s, "bearer\t") ||
		containsFoldASCII(s, "basic\t")
}

func hasSensitiveKeyStem(s string) bool {
	return containsFoldASCII(s, "pass") ||
		containsFoldASCII(s, "pwd") ||
		containsFoldASCII(s, "secret") ||
		containsFoldASCII(s, "token") ||
		containsFoldASCII(s, "key") ||
		containsFoldASCII(s, "cookie")
}

func hasASCIIDigit(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			return true
		}
	}
	return false
}

// hasIPv6Candidate is a zero-alloc RFC 4291 pre-check: every valid IPv6 address
// either uses "::" compression or contains >= 6 colons within a single contiguous
// [0-9a-fA-F:.] span (8 hex groups = 7 colons; IPv4-embedded = 6 colons).
// This avoids invoking IPv6 regexes on JSON key/value colons and HH:MM:SS timestamps.
func hasIPv6Candidate(s string) bool {
	if strings.Contains(s, "::") {
		return true
	}
	if strings.Count(s, ":") < 6 {
		return false
	}
	colons := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ':' {
			colons++
			if colons >= 6 {
				return true
			}
			continue
		}
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') || c == '.' {
			continue
		}
		colons = 0
	}
	return false
}

// containsFoldASCII performs a zero-allocation ASCII case-insensitive substring
// search where lowerNeedle is already lowercase ASCII.
func containsFoldASCII(s, lowerNeedle string) bool {
	nLen := len(lowerNeedle)
	if nLen == 0 {
		return true
	}
	if len(s) < nLen {
		return false
	}

	firstLower := lowerNeedle[0]
	firstUpper := firstLower
	if firstLower >= 'a' && firstLower <= 'z' {
		firstUpper = firstLower - ('a' - 'A')
	}

	limit := len(s) - nLen
	for i := 0; i <= limit; i++ {
		c := s[i]
		if c != firstLower && c != firstUpper {
			continue
		}
		matched := true
		for j := 1; j < nLen; j++ {
			sc := s[i+j]
			if sc >= 'A' && sc <= 'Z' {
				sc += 'a' - 'A'
			}
			if sc != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}
