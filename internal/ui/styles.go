package ui

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"zlog/internal/ai"
	"zlog/internal/domain"
)

const (
	timestampLayout = "2006-01-02 15:04:05"
	emptyTimestamp  = "                   "
)

var (
	selectedRowBg = lipgloss.Color("237")

	timestampStyle         = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	separatorStyle         = lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
	fieldsStyle            = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	continuationBadgeStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	searchMatchStyle       = lipgloss.NewStyle().
				Background(lipgloss.Color("214")).
				Foreground(lipgloss.Color("16")).
				Bold(true)

	traceLevelStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	debugLevelStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	infoLevelStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	warnLevelStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	errorLevelStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	fatalLevelStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("196")).Bold(true)
	unknownLevelStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))

	traceMsgStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("242"))
	debugMsgStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("246"))
	defaultMsgStyle = lipgloss.NewStyle()
	warnMsgStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("222"))
	errorMsgStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	fatalMsgStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("196")).Bold(true)

	selectedMarkerFocusedStyle = lipgloss.NewStyle().
					Foreground(lipgloss.Color("81")).
					Background(selectedRowBg).
					Bold(true)
	selectedMarkerUnfocusedStyle = lipgloss.NewStyle().
					Foreground(lipgloss.Color("244")).
					Background(selectedRowBg).
					Bold(true)
	selectedContMarkerStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("240")).
				Background(selectedRowBg)

	inspectorFocusedBorderStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("81"))
	inspectorUnfocusedBorderStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	inspectorMetaSeqStyle         = lipgloss.NewStyle().Foreground(lipgloss.Color("81")).Bold(true)
	inspectorHintStyle            = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	inspectorSectionStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("81")).Bold(true)
	inspectorMutedStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	inspectorStacktraceStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("174"))

	aiLocalBadgeStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("22")).
				Foreground(lipgloss.Color("120")).
				Bold(true).
				Padding(0, 1)
	aiCloudBadgeStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("94")).
				Foreground(lipgloss.Color("222")).
				Bold(true).
				Padding(0, 1)
	aiSummaryHeaderStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("81")).Bold(true)
	aiRootCauseHeaderStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("203")).Bold(true)
	aiNextStepsHeaderStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("114")).Bold(true)
	aiConfidenceHeaderStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("177")).Bold(true)
	aiErrorStyle            = lipgloss.NewStyle().Foreground(lipgloss.Color("203")).Bold(true)
	aiKeyHintStyle          = lipgloss.NewStyle().Foreground(lipgloss.Color("252")).Bold(true)

	jsonKeyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("81"))
	jsonStringStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("114"))
	jsonNumberStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	jsonBoolStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("177"))
	jsonNullStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))

	statusBarStyle = lipgloss.NewStyle().
			Background(lipgloss.Color("236")).
			Foreground(lipgloss.Color("252"))
	statusSourceStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("24")).
				Foreground(lipgloss.Color("255")).
				Bold(true).
				Padding(0, 1)
	statusLevelStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("238")).
				Foreground(lipgloss.Color("255")).
				Bold(true).
				Padding(0, 1)
	statusSearchStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("236")).
				Foreground(lipgloss.Color("81")).
				Padding(0, 1)
	statusErrorStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("52")).
				Foreground(lipgloss.Color("210")).
				Bold(true).
				Padding(0, 1)
	statusStatsStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("236")).
				Foreground(lipgloss.Color("248")).
				Padding(0, 1)
	statusDroppedStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("236")).
				Foreground(lipgloss.Color("243"))
	statusLiveStyle = lipgloss.NewStyle().
			Background(lipgloss.Color("22")).
			Foreground(lipgloss.Color("120")).
			Bold(true).
			Padding(0, 1)
	statusPausedStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("94")).
				Foreground(lipgloss.Color("222")).
				Bold(true).
				Padding(0, 1)
	statusRedactedStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("53")).
				Foreground(lipgloss.Color("219")).
				Bold(true).
				Padding(0, 1)
	statusHelpHintStyle = lipgloss.NewStyle().
				Background(lipgloss.Color("236")).
				Foreground(lipgloss.Color("244")).
				Padding(0, 1)

	helpBorderStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("81"))
	helpTitleStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("81")).Bold(true)
	helpSectionStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true)
	helpKeyStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("255")).Bold(true)
	helpDescStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("249"))
)

// FormatEntryPlain formats a log entry without ANSI escapes for plain/pipe mode.
func FormatEntryPlain(e domain.LogEntry) string {
	ts := formatTimestamp(e)
	msg := sanitizeMessage(e.Message)
	extra := formatFields(e.Fields)
	return fmt.Sprintf("%s | %-7s | %s%s", ts, e.Level.String(), msg, extra)
}

// FormatEntry formats a log entry with lipgloss colors keyed to its severity level.
func FormatEntry(e domain.LogEntry) string {
	return formatEntryWithHighlight(e, nil)
}

func formatEntryWithHighlight(e domain.LogEntry, search *regexp.Regexp) string {
	ts := timestampStyle.Render(formatTimestamp(e))
	sep := separatorStyle.Render(" | ")
	lvl := levelStyle(e.Level).Render(fmt.Sprintf("%-7s", e.Level.String()))
	msg := highlightMatches(sanitizeMessage(e.Message), search, messageStyle(e.Level))

	extra := formatFields(e.Fields)
	if extra != "" {
		extra = highlightMatches(extra, search, fieldsStyle)
	}

	return ts + sep + lvl + sep + msg + extra
}

// highlightMatches highlights regex matches within text using searchMatchStyle
// while styling unmatched segments with baseStyle and preserving exact text.
func highlightMatches(text string, re *regexp.Regexp, baseStyle lipgloss.Style) string {
	if re == nil || text == "" {
		return baseStyle.Render(text)
	}
	locs := re.FindAllStringIndex(text, -1)
	if len(locs) == 0 {
		return baseStyle.Render(text)
	}

	var b strings.Builder
	b.Grow(len(text) + len(locs)*24)
	last := 0
	for _, loc := range locs {
		if loc[0] == loc[1] || loc[0] < last {
			continue
		}
		if loc[0] > last {
			b.WriteString(baseStyle.Render(text[last:loc[0]]))
		}
		b.WriteString(searchMatchStyle.Render(text[loc[0]:loc[1]]))
		last = loc[1]
	}
	if last == 0 {
		return baseStyle.Render(text)
	}
	if last < len(text) {
		b.WriteString(baseStyle.Render(text[last:]))
	}
	return b.String()
}

// FormatEntryWrapped formats a log entry and wraps it to width columns so long
// messages and JSON fields remain readable instead of clipping at the terminal edge.
func FormatEntryWrapped(e domain.LogEntry, width int) string {
	line := FormatEntry(e)
	if width <= 0 {
		return line
	}
	return lipgloss.NewStyle().Width(width).Render(line)
}

// FormatEntryRow renders a single log entry into wrapped visual lines for the
// virtualized log list.
func FormatEntryRow(e domain.LogEntry, width int, selected bool, listFocused bool) []string {
	return FormatEntryRowHighlighted(e, width, selected, listFocused, nil)
}

// FormatEntryRowHighlighted renders a single log entry into wrapped visual lines
// with optional regex search highlighting.
//
// Wrapping is always performed on the shared pre-selection output first:
// cellbuf.Wrap disables word breaking on spaces when an active background SGR
// style is present (hasBlankStyle requires style.Bg == nil), which would cause
// selected rows to break differently from unselected rows. Applying the selected
// background per physical line afterward guarantees identical line breaks and
// heights whether a row is selected or not.
func FormatEntryRowHighlighted(e domain.LogEntry, width int, selected bool, listFocused bool, search *regexp.Regexp) []string {
	line := formatEntryWithHighlight(e, search)
	if badge := formatContinuationBadge(e.Stacktrace); badge != "" {
		// Append the badge before wrapping so selected and unselected rows
		// always share identical line breaks and physical heights.
		line += continuationBadgeStyle.Render(badge)
	}

	// Reserve 2 columns for the cursor gutter ("> " or "  ") when width allows.
	useGutter := width <= 0 || width >= 4
	contentWidth := width
	if useGutter && width > 0 {
		contentWidth = width - 2
	}

	wrapped := line
	if contentWidth > 0 {
		wrapped = lipgloss.NewStyle().Width(contentWidth).Render(line)
	}

	lines := strings.Split(wrapped, "\n")
	if selected {
		for i := range lines {
			lines[i] = applyLineBackground(lines[i], selectedRowBg, contentWidth)
		}
	}

	if !useGutter {
		return lines
	}

	firstPrefix := "  "
	contPrefix := "  "
	if selected {
		markerStyle := selectedMarkerFocusedStyle
		if !listFocused {
			markerStyle = selectedMarkerUnfocusedStyle
		}
		firstPrefix = markerStyle.Render("> ")
		contPrefix = selectedContMarkerStyle.Render("  ")
	}

	for i := range lines {
		if i == 0 {
			lines[i] = firstPrefix + lines[i]
		} else {
			lines[i] = contPrefix + lines[i]
		}
	}
	return lines
}

// applyLineBackground pads a single wrapped physical line to width and applies
// bg across the entire line, re-emitting the background SGR after any inner
// ANSI reset so foreground severity styles remain intact without dropping bg.
func applyLineBackground(line string, bg lipgloss.Color, width int) string {
	if width > 0 {
		if pad := width - lipgloss.Width(line); pad > 0 {
			line += strings.Repeat(" ", pad)
		}
	}

	bgOpen, bgClose := bgSequences(bg)
	if bgOpen == "" {
		return line
	}

	styled := reapplyBgAfterResets(line, bgOpen)
	styled = strings.TrimSuffix(styled, bgOpen)
	return bgOpen + styled + bgClose
}

// bgSequences extracts the active terminal profile's open/close SGR sequences
// for bg via lipgloss so Ascii/ANSI/ANSI256/TrueColor profiles are all honored.
func bgSequences(bg lipgloss.Color) (openSeq, closeSeq string) {
	probe := lipgloss.NewStyle().Background(bg).Render("X")
	idx := strings.IndexByte(probe, 'X')
	if idx < 0 {
		return "", ""
	}
	return probe[:idx], probe[idx+1:]
}

func reapplyBgAfterResets(s, bgOpen string) string {
	if !strings.Contains(s, "\x1b[") {
		return s
	}

	var b strings.Builder
	b.Grow(len(s) + len(bgOpen)*4)

	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			// Scan CSI sequence "\x1b[<params><final>".
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				b.WriteString(s[i : j+1])
				if s[j] == 'm' && sgrResetsBackground(s[i+2:j]) {
					b.WriteString(bgOpen)
				}
				i = j + 1
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func sgrResetsBackground(params string) bool {
	if params == "" {
		return true
	}
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		switch parts[i] {
		case "38", "48":
			// Skip extended color arguments (5;N or 2;R;G;B) so a 0 channel value
			// is never mistaken for an SGR reset.
			if i+1 < len(parts) {
				switch parts[i+1] {
				case "5":
					i += 2
				case "2":
					i += 4
				}
			}
		case "", "0", "49":
			return true
		}
	}
	return false
}

// FormatInspectorBody renders the inspector pane body for a log entry.
// Valid JSON raw lines are pretty-printed and syntax-highlighted; plain text
// lines show Message, pretty-printed Fields (if any), and Raw (omitted when
// identical to Message). Attached continuation lines render under a Stacktrace
// section below the primary payload for both JSON and plain entries.
func FormatInspectorBody(e domain.LogEntry, width int) string {
	var sections []string

	rawTrimmed := strings.TrimSpace(e.Raw)
	if rawTrimmed != "" && json.Valid([]byte(rawTrimmed)) {
		if pretty, ok := prettyJSON(rawTrimmed); ok {
			sections = append(sections, wrapInspectorLines(colorizeJSON(pretty), width))
		}
	}

	if len(sections) == 0 {
		msgBody := sanitizeMessage(e.Message)
		if msgBody == "" {
			msgBody = inspectorMutedStyle.Render("(empty)")
		}
		sections = append(sections, inspectorSectionStyle.Render("Message")+"\n"+wrapInspectorLines(msgBody, width))

		if len(e.Fields) > 0 {
			fieldsBody := formatInspectorFields(e.Fields)
			sections = append(sections, inspectorSectionStyle.Render("Fields")+"\n"+wrapInspectorLines(fieldsBody, width))
		}

		if strings.TrimSpace(e.Raw) != strings.TrimSpace(e.Message) {
			rawBody := strings.ReplaceAll(e.Raw, "\r", "")
			if rawBody == "" {
				rawBody = inspectorMutedStyle.Render("(empty)")
			}
			sections = append(sections, inspectorSectionStyle.Render("Raw")+"\n"+wrapInspectorLines(rawBody, width))
		}
	}

	if e.Stacktrace != "" {
		stackBody := formatInspectorStacktrace(e.Stacktrace, width)
		sections = append(sections, inspectorSectionStyle.Render("Stacktrace")+"\n"+stackBody)
	}

	return strings.Join(sections, "\n\n")
}

func formatContinuationBadge(stacktrace string) string {
	if stacktrace == "" {
		return ""
	}
	count := strings.Count(stacktrace, "\n") + 1
	if count == 1 {
		return " (+1 line)"
	}
	return fmt.Sprintf(" (+%d lines)", count)
}

func formatInspectorStacktrace(stacktrace string, width int) string {
	clean := strings.ReplaceAll(stacktrace, "\r", "")
	lines := strings.Split(clean, "\n")
	// Style line-by-line rather than the whole multiline block so lipgloss does
	// not pad shorter stack frames out to the longest line width.
	for i, l := range lines {
		lines[i] = inspectorStacktraceStyle.Render(l)
	}
	return wrapInspectorLines(strings.Join(lines, "\n"), width)
}

func prettyJSON(raw string) (string, bool) {
	dec := json.NewDecoder(strings.NewReader(raw))
	// UseNumber preserves exact integer/float formatting instead of float64 scientific notation.
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return "", false
	}
	b, err := json.MarshalIndent(val, "", "  ")
	if err != nil {
		return "", false
	}
	return string(b), true
}

func formatInspectorFields(fields map[string]any) string {
	b, err := json.MarshalIndent(fields, "", "  ")
	if err == nil {
		return colorizeJSON(string(b))
	}

	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	for i, k := range keys {
		if i > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(jsonKeyStyle.Render(k))
		sb.WriteString(": ")
		fmt.Fprintf(&sb, "%v", fields[k])
	}
	return sb.String()
}

// colorizeJSON applies lightweight ANSI syntax highlighting to canonical
// json.MarshalIndent output without altering any underlying JSON text.
func colorizeJSON(s string) string {
	var b strings.Builder
	b.Grow(len(s) + len(s)/4)

	n := len(s)
	for i := 0; i < n; {
		c := s[i]
		switch {
		case c == '"':
			j := i + 1
			for j < n {
				if s[j] == '\\' {
					j += 2
					continue
				}
				if s[j] == '"' {
					break
				}
				j++
			}
			if j >= n {
				b.WriteString(s[i:])
				return b.String()
			}
			tok := s[i : j+1]
			// Distinguish object keys from string values by checking for a following colon.
			k := j + 1
			for k < n && (s[k] == ' ' || s[k] == '\t' || s[k] == '\n' || s[k] == '\r') {
				k++
			}
			if k < n && s[k] == ':' {
				b.WriteString(jsonKeyStyle.Render(tok))
			} else {
				b.WriteString(jsonStringStyle.Render(tok))
			}
			i = j + 1

		case c == '-' || (c >= '0' && c <= '9'):
			j := i + 1
			for j < n && (s[j] >= '0' && s[j] <= '9' || s[j] == '.' || s[j] == 'e' || s[j] == 'E' || s[j] == '+' || s[j] == '-') {
				j++
			}
			b.WriteString(jsonNumberStyle.Render(s[i:j]))
			i = j

		case strings.HasPrefix(s[i:], "true"):
			b.WriteString(jsonBoolStyle.Render("true"))
			i += 4

		case strings.HasPrefix(s[i:], "false"):
			b.WriteString(jsonBoolStyle.Render("false"))
			i += 5

		case strings.HasPrefix(s[i:], "null"):
			b.WriteString(jsonNullStyle.Render("null"))
			i += 4

		default:
			b.WriteByte(c)
			i++
		}
	}

	return b.String()
}

func wrapInspectorLines(content string, width int) string {
	if width <= 0 {
		return content
	}
	lines := strings.Split(content, "\n")
	wrapStyle := lipgloss.NewStyle().Width(width)
	for i, line := range lines {
		if lipgloss.Width(line) > width {
			lines[i] = wrapStyle.Render(line)
		}
	}
	return strings.Join(lines, "\n")
}

func formatTimestamp(e domain.LogEntry) string {
	if e.Timestamp.IsZero() {
		return emptyTimestamp
	}
	// Normalize all timestamps to local time so mixed RFC3339 UTC and local logs
	// align on a single wall-clock timeline.
	return e.Timestamp.Local().Format(timestampLayout)
}

func sanitizeMessage(msg string) string {
	return strings.ReplaceAll(msg, "\r", "")
}

// formatFields renders structured fields in deterministic key order so log lines
// do not flicker or reorder across viewport refreshes.
func formatFields(fields map[string]any) string {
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

func levelStyle(l domain.Level) lipgloss.Style {
	switch l {
	case domain.LevelTrace:
		return traceLevelStyle
	case domain.LevelDebug:
		return debugLevelStyle
	case domain.LevelInfo:
		return infoLevelStyle
	case domain.LevelWarn:
		return warnLevelStyle
	case domain.LevelError:
		return errorLevelStyle
	case domain.LevelFatal:
		return fatalLevelStyle
	default:
		return unknownLevelStyle
	}
}

func messageStyle(l domain.Level) lipgloss.Style {
	switch l {
	case domain.LevelTrace:
		return traceMsgStyle
	case domain.LevelDebug:
		return debugMsgStyle
	case domain.LevelWarn:
		return warnMsgStyle
	case domain.LevelError:
		return errorMsgStyle
	case domain.LevelFatal:
		return fatalMsgStyle
	default:
		return defaultMsgStyle
	}
}

func levelFilterLabel(l domain.Level) string {
	return levelFilterLabelWithMode(l, false)
}

func levelFilterLabelWithMode(l domain.Level, exact bool) string {
	if l == domain.LevelUnknown {
		return "ALL"
	}
	if exact {
		return "=" + l.String()
	}
	// Append "+" to convey minimum-threshold (>=) semantics rather than exact-level matching.
	return l.String() + "+"
}

func formatDroppedSuffix(dropped uint64) string {
	switch {
	case dropped == 0:
		return ""
	case dropped < 1000:
		return fmt.Sprintf("(+%d dropped)", dropped)
	case dropped < 1_000_000:
		return fmt.Sprintf("(+%.1fk dropped)", float64(dropped)/1_000.0)
	default:
		return fmt.Sprintf("(+%.1fM dropped)", float64(dropped)/1_000_000.0)
	}
}

// FormatHelpOverlay renders a centered, bordered keybinding help modal strictly
// bounded to width x height so it never overflows small terminals.
func FormatHelpOverlay(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}

	rawContent := []string{
		helpTitleStyle.Render("zlog Keybindings"),
		"",
		helpSectionStyle.Render("Navigation"),
		"  " + helpKeyStyle.Render("j / k, ↑ / ↓") + "   " + helpDescStyle.Render("Move cursor"),
		"  " + helpKeyStyle.Render("PgUp / PgDn") + "    " + helpDescStyle.Render("Page up / down"),
		"  " + helpKeyStyle.Render("g / G") + "          " + helpDescStyle.Render("Top / bottom (LIVE)"),
		"  " + helpKeyStyle.Render("] / [") + "          " + helpDescStyle.Render("Next / prev error (ERROR/FATAL)"),
		"",
		helpSectionStyle.Render("Filtering"),
		"  " + helpKeyStyle.Render("0-6, l") + "         " + helpDescStyle.Render("Set or cycle log level"),
		"  " + helpKeyStyle.Render("=") + "              " + helpDescStyle.Render("Toggle exact (=LVL) vs threshold (LVL+)"),
		"  " + helpKeyStyle.Render("/") + "              " + helpDescStyle.Render("Regex search (Enter apply, Esc cancel)"),
		"",
		helpSectionStyle.Render("Inspector & AI"),
		"  " + helpKeyStyle.Render("Enter / Tab") + "    " + helpDescStyle.Render("Toggle inspector / switch pane focus"),
		"  " + helpKeyStyle.Render("e") + "              " + helpDescStyle.Render("AI explain selected entry"),
		"  " + helpKeyStyle.Render("v / p / R") + "      " + helpDescStyle.Render("Preview redacted / switch provider / refresh AI"),
		"  " + helpKeyStyle.Render("Esc") + "            " + helpDescStyle.Render("Close inspector or cancel AI request"),
		"",
		helpSectionStyle.Render("General"),
		"  " + helpKeyStyle.Render("? / q / Ctrl+C") + " " + helpDescStyle.Render("Toggle help / quit"),
		"",
		inspectorMutedStyle.Render("Press ?, Esc, or Enter to close"),
	}

	// Size the modal box to fit comfortably inside the available terminal area.
	maxBoxWidth := 68
	if width-2 < maxBoxWidth {
		maxBoxWidth = width - 2
	}
	if maxBoxWidth < 1 {
		maxBoxWidth = width
	}
	innerWidth := maxBoxWidth - 4 // "│ " + content + " │"
	if innerWidth < 1 {
		innerWidth = 1
	}

	maxInnerLines := height - 2 // top and bottom borders
	if maxInnerLines < 0 {
		maxInnerLines = 0
	}

	// Tiny terminal fallback when a bordered box cannot fit.
	if width < 6 || height < 3 {
		out := make([]string, height)
		for i := 0; i < height && i < len(rawContent); i++ {
			out[i] = ansi.Truncate(rawContent[i], width, "")
		}
		return strings.Join(out, "\n")
	}

	if len(rawContent) > maxInnerLines {
		rawContent = rawContent[:maxInnerLines]
	}

	boxWidth := innerWidth + 4
	top := helpBorderStyle.Render("╭" + strings.Repeat("─", boxWidth-2) + "╮")
	bottom := helpBorderStyle.Render("╰" + strings.Repeat("─", boxWidth-2) + "╯")
	leftB := helpBorderStyle.Render("│") + " "
	rightB := " " + helpBorderStyle.Render("│")

	boxLines := make([]string, 0, len(rawContent)+2)
	boxLines = append(boxLines, top)
	for _, l := range rawContent {
		clipped := ansi.Truncate(l, innerWidth, "")
		if pad := innerWidth - lipgloss.Width(clipped); pad > 0 {
			clipped += strings.Repeat(" ", pad)
		}
		boxLines = append(boxLines, leftB+clipped+rightB)
	}
	boxLines = append(boxLines, bottom)

	placed := lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, strings.Join(boxLines, "\n"))
	placedLines := strings.Split(placed, "\n")
	if len(placedLines) > height {
		placedLines = placedLines[:height]
	}
	for len(placedLines) < height {
		placedLines = append(placedLines, "")
	}
	return strings.Join(placedLines, "\n")
}

func formatProviderBadge(local bool) string {
	if local {
		return aiLocalBadgeStyle.Render("LOCAL")
	}
	return aiCloudBadgeStyle.Render("CLOUD")
}

// FormatAIConfirmBody renders the pre-send confirmation summary (and optional
// full redacted prompt preview) inside the bottom inspector viewport.
func FormatAIConfirmBody(provider ai.ProviderConfig, prepared ai.PreparedPrompt, previewing bool, width int) string {
	masked := prepared.RedactionStats.Summary()
	if masked == "" {
		masked = "none"
	}

	sizeKB := float64(prepared.PayloadBytes) / 1024.0
	truncNote := ""
	if prepared.Truncated {
		truncNote = " (trimmed to budget)"
	}

	providerLine := fmt.Sprintf("Provider: %s (%s) %s",
		aiKeyHintStyle.Render(provider.Name),
		provider.Model,
		formatProviderBadge(provider.Local),
	)
	windowLine := fmt.Sprintf("Window: %d lines (%.1f KB)%s | Masked: %s",
		prepared.LineCount, sizeKB, truncNote, masked,
	)

	previewLabel := "[v] Preview redacted"
	if previewing {
		previewLabel = "[v] Hide preview"
	}
	hintLine := fmt.Sprintf("%s Send | %s | %s Switch provider | %s Cancel",
		aiKeyHintStyle.Render("[y/Enter]"),
		aiKeyHintStyle.Render(previewLabel),
		aiKeyHintStyle.Render("[p]"),
		aiKeyHintStyle.Render("[Esc]"),
	)

	lines := []string{
		wrapInspectorLines(providerLine, width),
		wrapInspectorLines(windowLine, width),
		wrapInspectorLines(hintLine, width),
	}

	if previewing {
		lines = append(lines,
			"",
			inspectorSectionStyle.Render("Redacted Prompt Preview"),
			wrapInspectorLines(prepared.RedactedText, width),
		)
	}

	return strings.Join(lines, "\n")
}

// FormatAILoadingBody renders the non-blocking loading view while an AI request is in flight.
func FormatAILoadingBody(providerName, model string, width int) string {
	line := fmt.Sprintf("Querying %s (%s)... [Esc to cancel]", providerName, model)
	return wrapInspectorLines(inspectorMutedStyle.Render(line), width)
}

// FormatAIResultBody renders either an AI error message or a styled explanation
// with distinct colors for the 4 structured headers and routing metadata.
func FormatAIResultBody(res ai.ExplainResult, errMsg string, activeProvider ai.ProviderConfig, retryPending bool, width int) string {
	if errMsg != "" {
		var sections []string
		sections = append(sections,
			aiErrorStyle.Render("AI Explanation Failed"),
			wrapInspectorLines(errMsg, width),
			"",
			wrapInspectorLines(fmt.Sprintf("Active provider: %s (%s) %s",
				aiKeyHintStyle.Render(activeProvider.Name),
				activeProvider.Model,
				formatProviderBadge(activeProvider.Local),
			), width),
			wrapInspectorLines(fmt.Sprintf("%s Switch provider | %s Retry | %s Close",
				aiKeyHintStyle.Render("[p]"),
				aiKeyHintStyle.Render("[y/Enter]"),
				aiKeyHintStyle.Render("[Esc]"),
			), width),
		)
		return strings.Join(sections, "\n")
	}

	body := styleAISections(res.Content, width)

	var metaParts []string
	metaParts = append(metaParts, fmt.Sprintf("%s (%s)", res.ProviderName, res.Model))
	if res.IsLocal {
		metaParts = append(metaParts, "LOCAL")
	} else {
		metaParts = append(metaParts, "CLOUD")
	}
	if res.FromCache {
		metaParts = append(metaParts, "cached")
	} else if res.Duration > 0 {
		metaParts = append(metaParts, formatAIDuration(res.Duration))
	}
	if masked := res.RedactionStats.Summary(); masked != "" {
		metaParts = append(metaParts, "masked: "+masked)
	}

	var footer []string
	footer = append(footer, inspectorMutedStyle.Render(strings.Join(metaParts, " | ")))
	if len(res.FailoverTrace) > 0 {
		footer = append(footer, inspectorMutedStyle.Render("fallback from "+strings.Join(res.FailoverTrace, "; ")))
	}
	if retryPending {
		footer = append(footer, wrapInspectorLines(fmt.Sprintf("Next provider: %s (%s) %s — press %s to re-run",
			aiKeyHintStyle.Render(activeProvider.Name),
			activeProvider.Model,
			formatProviderBadge(activeProvider.Local),
			aiKeyHintStyle.Render("[y/Enter]"),
		), width))
	}
	footer = append(footer, inspectorMutedStyle.Render("[R] Re-run | [p] Switch provider | [Enter] Entry inspector | [Tab] Scroll | [Esc] Close"))

	return body + "\n\n" + wrapInspectorLines(strings.Join(footer, "\n"), width)
}

func styleAISections(content string, width int) string {
	clean := strings.ReplaceAll(content, "\r", "")
	rawLines := strings.Split(clean, "\n")
	styled := make([]string, len(rawLines))

	headers := []struct {
		prefix string
		style  lipgloss.Style
	}{
		{"SUMMARY:", aiSummaryHeaderStyle},
		{"ROOT CAUSE:", aiRootCauseHeaderStyle},
		{"NEXT STEPS:", aiNextStepsHeaderStyle},
		{"CONFIDENCE:", aiConfidenceHeaderStyle},
	}

	for i, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		matched := false
		for _, h := range headers {
			if strings.HasPrefix(trimmed, h.prefix) {
				rest := strings.TrimSpace(strings.TrimPrefix(trimmed, h.prefix))
				if rest != "" {
					styled[i] = h.style.Render(h.prefix) + " " + rest
				} else {
					styled[i] = h.style.Render(h.prefix)
				}
				matched = true
				break
			}
		}
		if !matched {
			styled[i] = line
		}
	}

	return wrapInspectorLines(strings.Join(styled, "\n"), width)
}

func formatAIDuration(d interface{ Milliseconds() int64 }) string {
	ms := d.Milliseconds()
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}
