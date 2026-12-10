package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"zlog/internal/domain"
)

const (
	timestampLayout = "2006-01-02 15:04:05"
	emptyTimestamp  = "                   "
)

var (
	timestampStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	separatorStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
	fieldsStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))

	traceLevelStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("240"))
	debugLevelStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	infoLevelStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	warnLevelStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	errorLevelStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	fatalLevelStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("196")).Bold(true)
	unknownLevelStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))

	traceMsgStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("242"))
	debugMsgStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("246"))
	warnMsgStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("222"))
	errorMsgStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	fatalMsgStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("196")).Bold(true)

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
	ts := timestampStyle.Render(formatTimestamp(e))
	sep := separatorStyle.Render(" | ")
	lvl := levelStyle(e.Level).Render(fmt.Sprintf("%-7s", e.Level.String()))
	msg := formatMessage(e.Level, sanitizeMessage(e.Message))

	extra := formatFields(e.Fields)
	if extra != "" {
		extra = fieldsStyle.Render(extra)
	}

	return ts + sep + lvl + sep + msg + extra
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

func formatMessage(l domain.Level, msg string) string {
	switch l {
	case domain.LevelTrace:
		return traceMsgStyle.Render(msg)
	case domain.LevelDebug:
		return debugMsgStyle.Render(msg)
	case domain.LevelWarn:
		return warnMsgStyle.Render(msg)
	case domain.LevelError:
		return errorMsgStyle.Render(msg)
	case domain.LevelFatal:
		return fatalMsgStyle.Render(msg)
	default:
		return msg
	}
}

func levelFilterLabel(l domain.Level) string {
	if l == domain.LevelUnknown {
		return "ALL"
	}
	// Append "+" to convey minimum-threshold (>=) semantics rather than exact-level matching.
	return l.String() + "+"
}
