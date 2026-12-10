package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"zlog/internal/domain"
	"zlog/internal/store"
)

func keyMsg(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "pgup":
		return tea.KeyMsg{Type: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
}

func updateModel(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(msg)
	updated, ok := next.(Model)
	if !ok {
		t.Fatalf("Update returned %T, want ui.Model", next)
	}
	return updated, cmd
}

func TestTickSkipsRedundantRenders(t *testing.T) {
	ring := store.NewRingBuffer(100)
	ring.Add(domain.LogEntry{Level: domain.LevelInfo, Message: "boot", Raw: "INFO boot"})

	m := NewModel(ring, domain.Filter{}, "stdin")
	m, _ = updateModel(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})

	initialRenders := m.renderCount
	if initialRenders != 1 {
		t.Fatalf("renderCount after initial resize = %d, want 1", initialRenders)
	}

	// Multiple ticks with no RingBuffer writes must not re-query or re-render.
	for i := 0; i < 5; i++ {
		m, _ = updateModel(t, m, tickMsg(time.Now()))
	}
	if m.renderCount != initialRenders {
		t.Fatalf("renderCount = %d after idle ticks, want %d", m.renderCount, initialRenders)
	}

	// Adding a new entry advances ring.Version(), causing the next tick to refresh.
	ring.Add(domain.LogEntry{Level: domain.LevelError, Message: "boom", Raw: "ERROR boom"})
	m, _ = updateModel(t, m, tickMsg(time.Now()))
	if m.renderCount != initialRenders+1 {
		t.Fatalf("renderCount = %d after Add + tick, want %d", m.renderCount, initialRenders+1)
	}
	if m.matchedCount != 2 {
		t.Fatalf("matchedCount = %d, want 2", m.matchedCount)
	}
}

func TestLevelKeybindingsAndThresholdBadge(t *testing.T) {
	ring := store.NewRingBuffer(100)
	ring.Add(domain.LogEntry{Level: domain.LevelTrace, Message: "t", Raw: "TRACE t"})
	ring.Add(domain.LogEntry{Level: domain.LevelInfo, Message: "i", Raw: "INFO i"})
	ring.Add(domain.LogEntry{Level: domain.LevelError, Message: "e", Raw: "ERROR e"})
	ring.Add(domain.LogEntry{Level: domain.LevelFatal, Message: "f", Raw: "FATAL f"})

	m := NewModel(ring, domain.Filter{}, "app.log")
	m, _ = updateModel(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})

	if !strings.Contains(ansi.Strip(m.renderStatusBar()), "ALL") {
		t.Fatalf("expected ALL badge for LevelUnknown, got %q", ansi.Strip(m.renderStatusBar()))
	}

	m, _ = updateModel(t, m, keyMsg("5"))
	if m.filter.MinLevel != domain.LevelError {
		t.Fatalf("MinLevel after '5' = %v, want ERROR", m.filter.MinLevel)
	}
	if m.matchedCount != 2 {
		t.Fatalf("matchedCount at ERROR = %d, want 2", m.matchedCount)
	}
	if !strings.Contains(ansi.Strip(m.renderStatusBar()), "ERROR+") {
		t.Fatalf("expected ERROR+ badge in status bar, got %q", ansi.Strip(m.renderStatusBar()))
	}

	m, _ = updateModel(t, m, keyMsg("4"))
	if !strings.Contains(ansi.Strip(m.renderStatusBar()), "WARN+") {
		t.Fatalf("expected WARN+ badge in status bar, got %q", ansi.Strip(m.renderStatusBar()))
	}

	m, _ = updateModel(t, m, keyMsg("0"))
	if m.filter.MinLevel != domain.LevelUnknown || m.matchedCount != 4 {
		t.Fatalf("after '0': MinLevel=%v matched=%d, want UNKNOWN and 4", m.filter.MinLevel, m.matchedCount)
	}

	// 'l' cycles through all levels and wraps back to LevelUnknown.
	for expected := domain.LevelTrace; expected <= domain.LevelFatal; expected++ {
		m, _ = updateModel(t, m, keyMsg("l"))
		if m.filter.MinLevel != expected {
			t.Fatalf("after 'l': MinLevel = %v, want %v", m.filter.MinLevel, expected)
		}
		if got := levelFilterLabel(m.filter.MinLevel); got != expected.String()+"+" {
			t.Fatalf("levelFilterLabel(%v) = %q, want %q", expected, got, expected.String()+"+")
		}
	}
	m, _ = updateModel(t, m, keyMsg("l"))
	if m.filter.MinLevel != domain.LevelUnknown {
		t.Fatalf("after wrap 'l': MinLevel = %v, want UNKNOWN", m.filter.MinLevel)
	}
}

func TestScrollAndAutoScrollLivePausedTransitions(t *testing.T) {
	ring := store.NewRingBuffer(100)
	for i := 0; i < 40; i++ {
		ring.Add(domain.LogEntry{
			Level:   domain.LevelInfo,
			Message: fmt.Sprintf("line-%d", i),
			Raw:     fmt.Sprintf("INFO line-%d", i),
		})
	}

	m := NewModel(ring, domain.Filter{}, "stdin")
	m, _ = updateModel(t, m, tea.WindowSizeMsg{Width: 80, Height: 10})
	if !m.autoScroll {
		t.Fatal("autoScroll should start enabled (LIVE)")
	}

	// Pressing 'G' while already in LIVE must keep autoScroll == true.
	m, _ = updateModel(t, m, keyMsg("G"))
	if !m.autoScroll {
		t.Fatal("pressing 'G' while LIVE must keep autoScroll enabled")
	}
	if !strings.Contains(ansi.Strip(m.renderStatusBar()), "LIVE") {
		t.Fatalf("expected LIVE in status bar, got %q", ansi.Strip(m.renderStatusBar()))
	}

	// Scrolling up switches to PAUSED; pressing 'G' returns to LIVE and bottom.
	m, _ = updateModel(t, m, keyMsg("k"))
	if m.autoScroll {
		t.Fatal("scrolling up away from bottom should disable autoScroll")
	}
	if !strings.Contains(ansi.Strip(m.renderStatusBar()), "PAUSED") {
		t.Fatalf("expected PAUSED in status bar, got %q", ansi.Strip(m.renderStatusBar()))
	}

	m, _ = updateModel(t, m, keyMsg("G"))
	if !m.autoScroll {
		t.Fatal("pressing 'G' after scrolling up must re-enable autoScroll (LIVE)")
	}
	if !m.viewport.AtBottom() {
		t.Fatal("pressing 'G' must jump viewport to bottom")
	}
	if !strings.Contains(ansi.Strip(m.renderStatusBar()), "LIVE") {
		t.Fatalf("expected LIVE in status bar after 'G', got %q", ansi.Strip(m.renderStatusBar()))
	}

	// New entries arriving while LIVE must keep the viewport anchored at the bottom.
	ring.Add(domain.LogEntry{Level: domain.LevelInfo, Message: "newest", Raw: "INFO newest"})
	m, _ = updateModel(t, m, tickMsg(time.Now()))
	if !m.viewport.AtBottom() {
		t.Fatal("viewport should remain at bottom after tick update in LIVE mode")
	}

	// Lowercase 'g' jumps to top and switches to PAUSED.
	m, _ = updateModel(t, m, keyMsg("g"))
	if m.autoScroll {
		t.Fatal("'g' should disable autoScroll")
	}
	if !m.viewport.AtTop() {
		t.Fatal("'g' should jump viewport to top")
	}
}

func TestLongLogLineWrapping(t *testing.T) {
	ring := store.NewRingBuffer(10)
	longMsg := "fatal panic processing payload with very long structured message tail-marker-end"
	unbroken := `{"payload":"` + strings.Repeat("x", 60) + `","end":"MARKER"}`
	ring.Add(domain.LogEntry{
		Timestamp: time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC),
		Level:     domain.LevelFatal,
		Message:   longMsg,
		Raw:       longMsg,
		Fields:    map[string]any{"request_id": "req-1234567890-abcdef", "service": "billing-api", "blob": unbroken},
	})

	const width = 45
	m := NewModel(ring, domain.Filter{}, "stdin")
	m, _ = updateModel(t, m, tea.WindowSizeMsg{Width: width, Height: 20})

	vpView := m.viewport.View()
	unwrapped := strings.ReplaceAll(ansi.Strip(vpView), "\n", "")
	if !strings.Contains(unwrapped, "tail-marker-end") || !strings.Contains(unwrapped, "billing-api") || !strings.Contains(unwrapped, "MARKER") {
		t.Fatalf("wrapped viewport clipped content:\n%s", ansi.Strip(vpView))
	}
	for i, line := range strings.Split(vpView, "\n") {
		if w := lipgloss.Width(line); w > width {
			t.Errorf("wrapped line %d width = %d, exceeds viewport width %d: %q", i, w, width, ansi.Strip(line))
		}
	}
	if strings.Contains(m.renderStatusBar(), "\n") {
		t.Fatalf("status bar must stay single-line at narrow width %d", width)
	}
}

func TestSearchModeAndInvalidRegexRecovery(t *testing.T) {
	ring := store.NewRingBuffer(100)
	ring.Add(domain.LogEntry{Level: domain.LevelInfo, Message: "alpha ok", Raw: "INFO alpha ok"})
	ring.Add(domain.LogEntry{Level: domain.LevelError, Message: "beta fail", Raw: "ERROR beta fail"})

	m := NewModel(ring, domain.Filter{}, "stdin")
	m, _ = updateModel(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})

	// Enter search mode and verify typing 'q' does not quit.
	m, _ = updateModel(t, m, keyMsg("/"))
	if !m.searching {
		t.Fatal("'/' should enter search mode")
	}
	m, cmd := updateModel(t, m, keyMsg("q"))
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("'q' must not quit while search input is focused")
		}
	}
	m, _ = updateModel(t, m, keyMsg("esc"))
	if m.searching || m.searchPattern != "" {
		t.Fatalf("after Esc: searching=%v pattern=%q", m.searching, m.searchPattern)
	}

	// Apply valid regex "beta".
	m, _ = updateModel(t, m, keyMsg("/"))
	for _, r := range "beta" {
		m, _ = updateModel(t, m, keyMsg(string(r)))
	}
	m, _ = updateModel(t, m, keyMsg("enter"))
	if m.searching || m.matchedCount != 1 || m.searchPattern != "beta" {
		t.Fatalf("after valid search: searching=%v matched=%d pattern=%q", m.searching, m.matchedCount, m.searchPattern)
	}

	// Apply invalid regex "[" -> must keep previous working filter and show error.
	m, _ = updateModel(t, m, keyMsg("/"))
	m.searchInput.SetValue("[")
	m, _ = updateModel(t, m, keyMsg("enter"))
	if m.searching {
		t.Fatal("Enter should exit search mode even on invalid regex")
	}
	if m.searchPattern != "beta" || m.filter.Search == nil || m.filter.Search.String() != "beta" {
		t.Fatalf("invalid regex must preserve previous filter, got pattern=%q filter=%v", m.searchPattern, m.filter.Search)
	}
	if !strings.Contains(m.statusErr, "invalid regex") {
		t.Fatalf("expected invalid regex status error, got %q", m.statusErr)
	}

	// Empty Enter clears search.
	m, _ = updateModel(t, m, keyMsg("/"))
	m.searchInput.SetValue("")
	m, _ = updateModel(t, m, keyMsg("enter"))
	if m.filter.Search != nil || m.searchPattern != "" || m.matchedCount != 2 {
		t.Fatalf("empty Enter should clear search: filter=%v pattern=%q matched=%d", m.filter.Search, m.searchPattern, m.matchedCount)
	}
}

func TestQuitAndStreamErrMsg(t *testing.T) {
	ring := store.NewRingBuffer(10)
	m := NewModel(ring, domain.Filter{}, "/var/log/app.log")
	m, _ = updateModel(t, m, tea.WindowSizeMsg{Width: 80, Height: 12})

	m, _ = updateModel(t, m, StreamErrMsg{Err: errors.New("permission denied\nline two")})
	if !strings.Contains(m.statusErr, "permission denied") {
		t.Fatalf("statusErr = %q, want permission denied", m.statusErr)
	}
	bar := m.renderStatusBar()
	if strings.Contains(bar, "\n") {
		t.Fatalf("status bar must stay single-line, got %q", bar)
	}

	// Ctrl+C quits even while search mode is active.
	m, _ = updateModel(t, m, keyMsg("/"))
	_, cmd := updateModel(t, m, keyMsg("ctrl+c"))
	if cmd == nil {
		t.Fatal("Ctrl+C must return quit command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("Ctrl+C must emit tea.QuitMsg")
	}

	// 'q' quits when not searching.
	m.searching = false
	_, cmd = updateModel(t, m, keyMsg("q"))
	if cmd == nil {
		t.Fatal("'q' must return quit command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("'q' must emit tea.QuitMsg")
	}
}

func TestFormatEntryPlainLocalTime(t *testing.T) {
	ts := time.Date(2026, 5, 10, 14, 30, 0, 0, time.UTC)
	entry := domain.LogEntry{
		Timestamp: ts,
		Level:     domain.LevelWarn,
		Message:   "slow query",
		Fields:    map[string]any{"ms": 420, "db": "primary"},
	}

	got := FormatEntryPlain(entry)
	want := ts.Local().Format(timestampLayout) + " | WARN    | slow query db=primary ms=420"
	if got != want {
		t.Fatalf("FormatEntryPlain() = %q, want %q", got, want)
	}
}
