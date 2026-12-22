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
	"github.com/muesli/termenv"

	"zlog/internal/domain"
	"zlog/internal/store"
)

func keyMsg(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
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

func TestCursorNavigationAndLivePausedTransitions(t *testing.T) {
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
	if m.selectedIdx != 39 || m.selectedSeq != 40 {
		t.Fatalf("initial cursor = (idx=%d, seq=%d), want (39, 40)", m.selectedIdx, m.selectedSeq)
	}

	// Pressing 'G' while already LIVE must keep autoScroll enabled and stay at last entry.
	m, _ = updateModel(t, m, keyMsg("G"))
	if !m.autoScroll || m.selectedIdx != 39 {
		t.Fatalf("after 'G' in LIVE: autoScroll=%v idx=%d", m.autoScroll, m.selectedIdx)
	}
	if !strings.Contains(ansi.Strip(m.renderStatusBar()), "LIVE") {
		t.Fatalf("expected LIVE in status bar, got %q", ansi.Strip(m.renderStatusBar()))
	}

	// Moving cursor up ('k') pauses and locks selectedSeq to entry 38 (Seq 39).
	m, _ = updateModel(t, m, keyMsg("k"))
	if m.autoScroll {
		t.Fatal("pressing 'k' should disable autoScroll (PAUSED)")
	}
	if m.selectedIdx != 38 || m.selectedSeq != 39 {
		t.Fatalf("after 'k': (idx=%d, seq=%d), want (38, 39)", m.selectedIdx, m.selectedSeq)
	}
	if !strings.Contains(ansi.Strip(m.renderStatusBar()), "PAUSED") {
		t.Fatalf("expected PAUSED in status bar, got %q", ansi.Strip(m.renderStatusBar()))
	}

	// Moving down ('j') advances selectedIdx while remaining PAUSED.
	m, _ = updateModel(t, m, keyMsg("j"))
	if m.selectedIdx != 39 || m.selectedSeq != 40 {
		t.Fatalf("after 'j': (idx=%d, seq=%d), want (39, 40)", m.selectedIdx, m.selectedSeq)
	}
	if m.autoScroll {
		t.Fatal("pressing 'j' should not automatically re-enable autoScroll; only 'G' returns to LIVE")
	}

	// 'g' jumps to index 0 and keeps PAUSED.
	m, _ = updateModel(t, m, keyMsg("g"))
	if m.autoScroll || m.selectedIdx != 0 || m.topIdx != 0 || m.selectedSeq != 1 {
		t.Fatalf("after 'g': autoScroll=%v idx=%d top=%d seq=%d", m.autoScroll, m.selectedIdx, m.topIdx, m.selectedSeq)
	}

	// PgDn advances by a page; PgUp moves back up.
	m, _ = updateModel(t, m, keyMsg("pgdown"))
	if m.selectedIdx <= 0 {
		t.Fatalf("after pgdown from 0: idx=%d, want > 0", m.selectedIdx)
	}
	m, _ = updateModel(t, m, keyMsg("pgup"))
	if m.selectedIdx != 0 {
		t.Fatalf("after pgup back: idx=%d, want 0", m.selectedIdx)
	}

	// 'G' jumps to last entry and re-enables LIVE mode.
	m, _ = updateModel(t, m, keyMsg("G"))
	if !m.autoScroll || m.selectedIdx != 39 {
		t.Fatalf("after 'G': autoScroll=%v idx=%d, want true and 39", m.autoScroll, m.selectedIdx)
	}
	if !strings.Contains(ansi.Strip(m.renderStatusBar()), "LIVE") {
		t.Fatalf("expected LIVE in status bar after 'G', got %q", ansi.Strip(m.renderStatusBar()))
	}

	// New entries arriving while LIVE must advance cursor to the newest entry.
	ring.Add(domain.LogEntry{Level: domain.LevelInfo, Message: "newest", Raw: "INFO newest"})
	m, _ = updateModel(t, m, tickMsg(time.Now()))
	if m.selectedIdx != 40 || m.selectedSeq != 41 {
		t.Fatalf("after LIVE tick: (idx=%d, seq=%d), want (40, 41)", m.selectedIdx, m.selectedSeq)
	}
	listText := ansi.Strip(m.renderList(m.listHeight()))
	if !strings.Contains(listText, "> ") || !strings.Contains(listText, "newest") {
		t.Fatalf("expected selected marker and newest entry in visible list:\n%s", listText)
	}
}

func TestCursorPinningAcrossRingWrapAroundWhenPaused(t *testing.T) {
	ring := store.NewRingBuffer(5)
	for i := 1; i <= 5; i++ {
		ring.Add(domain.LogEntry{
			Level:   domain.LevelInfo,
			Message: fmt.Sprintf("msg-%d", i),
			Raw:     fmt.Sprintf("INFO msg-%d", i),
		})
	}

	m := NewModel(ring, domain.Filter{}, "stdin")
	m, _ = updateModel(t, m, tea.WindowSizeMsg{Width: 80, Height: 10})

	// Move up twice from msg-5 (Seq 5) to pin msg-3 (Seq 3) in PAUSED mode.
	m, _ = updateModel(t, m, keyMsg("k"))
	m, _ = updateModel(t, m, keyMsg("k"))
	if m.autoScroll {
		t.Fatal("expected PAUSED mode after moving cursor up")
	}
	if m.selectedIdx != 2 || m.selectedSeq != 3 || m.filtered[m.selectedIdx].Message != "msg-3" {
		t.Fatalf("pinned entry = (idx=%d, seq=%d, msg=%q), want (2, 3, msg-3)", m.selectedIdx, m.selectedSeq, m.filtered[m.selectedIdx].Message)
	}

	// Add 2 more entries: ring wraps around and evicts msg-1, msg-2.
	// Remaining entries: msg-3 (Seq 3), msg-4 (Seq 4), msg-5 (Seq 5), msg-6 (Seq 6), msg-7 (Seq 7).
	ring.Add(domain.LogEntry{Level: domain.LevelInfo, Message: "msg-6", Raw: "INFO msg-6"})
	ring.Add(domain.LogEntry{Level: domain.LevelInfo, Message: "msg-7", Raw: "INFO msg-7"})
	m, _ = updateModel(t, m, tickMsg(time.Now()))

	if m.selectedIdx != 0 || m.selectedSeq != 3 || m.filtered[m.selectedIdx].Message != "msg-3" {
		t.Fatalf("after partial wrap: (idx=%d, seq=%d, msg=%q), want (0, 3, msg-3)", m.selectedIdx, m.selectedSeq, m.filtered[m.selectedIdx].Message)
	}

	// Add 3 more entries: msg-3 itself is now evicted. Cursor must clamp safely into bounds.
	ring.Add(domain.LogEntry{Level: domain.LevelInfo, Message: "msg-8", Raw: "INFO msg-8"})
	ring.Add(domain.LogEntry{Level: domain.LevelInfo, Message: "msg-9", Raw: "INFO msg-9"})
	ring.Add(domain.LogEntry{Level: domain.LevelInfo, Message: "msg-10", Raw: "INFO msg-10"})
	m, _ = updateModel(t, m, tickMsg(time.Now()))

	if m.selectedIdx < 0 || m.selectedIdx >= len(m.filtered) {
		t.Fatalf("selectedIdx = %d out of bounds [0, %d)", m.selectedIdx, len(m.filtered))
	}
	if m.selectedIdx != 0 || m.selectedSeq != 6 || m.filtered[m.selectedIdx].Message != "msg-6" {
		t.Fatalf("after pinned eviction: (idx=%d, seq=%d, msg=%q), want (0, 6, msg-6)", m.selectedIdx, m.selectedSeq, m.filtered[m.selectedIdx].Message)
	}
}

func TestInspectorToggleFormattingAndFocusSwitching(t *testing.T) {
	ring := store.NewRingBuffer(20)
	ts := time.Date(2026, 5, 10, 12, 34, 56, 0, time.UTC)

	// Entry 1: plain text / stacktrace with structured fields.
	ring.Add(domain.LogEntry{
		Timestamp: ts,
		Level:     domain.LevelWarn,
		Message:   "plain failure\nat handler.go:42",
		Raw:       "WARN plain failure\nat handler.go:42",
		Fields:    map[string]any{"retry": 3, "component": "worker"},
	})

	// Entry 2: valid nested JSON with enough keys to require scrolling in the inspector viewport.
	rawJSON := `{"level":"error","msg":"payment failed","count":42,"ok":false,"note":null,"nested":{"a":"v1","b":"v2","c":"v3","d":"v4","e":"v5","f":"v6","g":"v7","h":"v8","i":"v9","j":"v10"}}`
	ring.Add(domain.LogEntry{
		Timestamp: ts,
		Level:     domain.LevelError,
		Message:   "payment failed",
		Raw:       rawJSON,
	})

	m := NewModel(ring, domain.Filter{}, "app.log")
	m, _ = updateModel(t, m, tea.WindowSizeMsg{Width: 100, Height: 20})

	// Selected entry defaults to the last entry (valid JSON, Seq 2).
	m, _ = updateModel(t, m, keyMsg("enter"))
	if !m.inspectorOpen {
		t.Fatal("Enter should open inspector")
	}
	if m.inspectorFocus {
		t.Fatal("opening inspector should keep focus on the log list by default")
	}

	view := ansi.Strip(m.View())
	if !strings.Contains(view, "#2") || !strings.Contains(view, "ERROR") || !strings.Contains(view, "Tab: focus inspector | Enter/Esc: close") {
		t.Fatalf("inspector header missing metadata or hint:\n%s", view)
	}
	// Verify JSON is pretty-printed across indented lines.
	inspBody := ansi.Strip(FormatInspectorBody(m.filtered[m.selectedIdx], 90))
	if !strings.Contains(inspBody, "  \"nested\": {\n") || !strings.Contains(inspBody, "  \"count\": 42") {
		t.Fatalf("expected pretty-printed JSON in inspector, got:\n%s", inspBody)
	}

	// Tab switches focus to the inspector viewport; j/k/G/g scroll inspector without moving list cursor.
	m, _ = updateModel(t, m, keyMsg("tab"))
	if !m.inspectorFocus {
		t.Fatal("Tab should focus the inspector pane")
	}
	if !strings.Contains(ansi.Strip(m.View()), "Tab: focus list | Enter/Esc: close") {
		t.Fatalf("expected focused inspector header hint, got:\n%s", ansi.Strip(m.View()))
	}

	prevIdx := m.selectedIdx
	prevAutoScroll := m.autoScroll
	m, _ = updateModel(t, m, keyMsg("G"))
	if m.selectedIdx != prevIdx || m.autoScroll != prevAutoScroll {
		t.Fatalf("scrolling focused inspector must not change list cursor or autoScroll: idx=%d->%d autoScroll=%v->%v", prevIdx, m.selectedIdx, prevAutoScroll, m.autoScroll)
	}
	if m.inspectorVP.YOffset == 0 {
		t.Fatal("pressing 'G' while inspector is focused should scroll inspector viewport down")
	}
	m, _ = updateModel(t, m, keyMsg("g"))
	if m.inspectorVP.YOffset != 0 {
		t.Fatalf("pressing 'g' while inspector is focused should scroll back to top, got YOffset=%d", m.inspectorVP.YOffset)
	}

	// Tab returns focus to the log list; pressing 'k' steps to plain-text entry 1 and live-updates inspector.
	m, _ = updateModel(t, m, keyMsg("tab"))
	if m.inspectorFocus {
		t.Fatal("second Tab should return focus to log list")
	}
	m, _ = updateModel(t, m, keyMsg("k"))
	if m.selectedIdx != 0 || m.selectedSeq != 1 {
		t.Fatalf("after 'k' with list focused: (idx=%d, seq=%d), want (0, 1)", m.selectedIdx, m.selectedSeq)
	}
	if m.inspectorSeq != 1 {
		t.Fatalf("inspectorSeq = %d, want 1 after stepping cursor", m.inspectorSeq)
	}

	plainBody := ansi.Strip(FormatInspectorBody(m.filtered[0], 90))
	for _, want := range []string{"Message", "plain failure", "Fields", "\"component\": \"worker\"", "Raw", "WARN plain failure"} {
		if !strings.Contains(plainBody, want) {
			t.Fatalf("plain-text inspector fallback missing %q:\n%s", want, plainBody)
		}
	}

	// Esc closes inspector.
	m, _ = updateModel(t, m, keyMsg("esc"))
	if m.inspectorOpen || m.inspectorFocus {
		t.Fatalf("Esc should close inspector: open=%v focus=%v", m.inspectorOpen, m.inspectorFocus)
	}
}

func TestTotalRenderedHeightNeverExceedsTerminalHeight(t *testing.T) {
	ring := store.NewRingBuffer(50)
	for i := 0; i < 30; i++ {
		ring.Add(domain.LogEntry{
			Timestamp: time.Date(2026, 5, 10, 12, 0, i, 0, time.UTC),
			Level:     domain.LevelInfo,
			Message:   fmt.Sprintf("entry-%d with a moderately long message to exercise wrapping", i),
			Raw:       fmt.Sprintf(`{"id":%d,"message":"entry-%d","nested":{"k":"v"}}`, i, i),
		})
	}

	m := NewModel(ring, domain.Filter{}, "stdin")
	for _, tc := range []struct {
		w, h int
		open bool
	}{
		{80, 40, false},
		{80, 40, true},
		{45, 20, true},
		{30, 10, true},
		{20, 5, true},
		{20, 3, true},
		{20, 2, true},
		{20, 1, true},
	} {
		m.inspectorOpen = tc.open
		m, _ = updateModel(t, m, tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
		view := m.View()
		lineCount := len(strings.Split(view, "\n"))
		if lineCount > tc.h {
			t.Errorf("size %dx%d (inspectorOpen=%v): rendered %d lines, exceeds terminal height %d", tc.w, tc.h, tc.open, lineCount, tc.h)
		}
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

	listView := m.renderList(m.listHeight())
	unwrapped := strings.ReplaceAll(ansi.Strip(listView), "\n", "")
	if !strings.Contains(unwrapped, "tail-marker-end") || !strings.Contains(unwrapped, "billing-api") || !strings.Contains(unwrapped, "MARKER") {
		t.Fatalf("wrapped list clipped content:\n%s", ansi.Strip(listView))
	}
	for i, line := range strings.Split(listView, "\n") {
		if w := lipgloss.Width(line); w > width {
			t.Errorf("wrapped line %d width = %d, exceeds terminal width %d: %q", i, w, width, ansi.Strip(line))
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

func TestFormatEntryRowSelectedWrappingParity(t *testing.T) {
	// Force ANSI256 color output so background SGR codes are actually emitted;
	// non-TTY go test defaults to Ascii profile which would hide ANSI wrap bugs.
	prevProfile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() {
		lipgloss.SetColorProfile(prevProfile)
	})

	ts := time.Date(2026, 12, 22, 18, 31, 10, 0, time.Local)
	wantTS := ts.Local().Format(timestampLayout)
	rawJSON := `{"ts":"2026-12-22T18:31:10Z","level":"fatal","msg":"fatal panic processing webhook payload for checkout session","service":"billing-worker","request_id":"req-9876543210-abcdef","payload":"` + strings.Repeat("a", 45) + `"}`
	entry := domain.LogEntry{
		Seq:       42,
		Timestamp: ts,
		Level:     domain.LevelFatal,
		Message:   "fatal panic processing webhook payload for checkout session",
		Raw:       rawJSON,
		Fields: map[string]any{
			"service":    "billing-worker",
			"request_id": "req-9876543210-abcdef",
			"payload":    strings.Repeat("a", 45),
		},
	}

	for _, width := range []int{100, 140} {
		unselected := FormatEntryRow(entry, width, false, true)
		selected := FormatEntryRow(entry, width, true, true)

		if len(selected) != len(unselected) {
			t.Fatalf("width=%d: selected line count = %d, unselected = %d\nselected:\n%s\nunselected:\n%s",
				width, len(selected), len(unselected),
				ansi.Strip(strings.Join(selected, "\n")),
				ansi.Strip(strings.Join(unselected, "\n")))
		}
		if len(selected) < 2 {
			t.Fatalf("width=%d: expected long entry to wrap to >=2 lines, got %d", width, len(selected))
		}

		// Full timestamp (YYYY-MM-DD HH:MM:SS) must stay intact on line 0 in both states.
		if !strings.Contains(ansi.Strip(unselected[0]), wantTS) {
			t.Errorf("width=%d: unselected line 0 split timestamp %q: %q", width, wantTS, ansi.Strip(unselected[0]))
		}
		if !strings.Contains(ansi.Strip(selected[0]), wantTS) {
			t.Errorf("width=%d: selected line 0 split timestamp %q: %q", width, wantTS, ansi.Strip(selected[0]))
		}

		for i := range selected {
			if w := lipgloss.Width(unselected[i]); w > width {
				t.Errorf("width=%d: unselected line %d width = %d > %d", width, i, w, width)
			}
			if w := lipgloss.Width(selected[i]); w > width {
				t.Errorf("width=%d: selected line %d width = %d > %d", width, i, w, width)
			}

			// Everything after the 2-cell gutter must wrap identically.
			uPlain := ansi.Strip(unselected[i])
			sPlain := ansi.Strip(selected[i])
			if uPlain[2:] != sPlain[2:] {
				t.Errorf("width=%d: line %d wrap mismatch:\n  unselected: %q\n  selected:   %q", width, i, uPlain, sPlain)
			}
			if i == 0 && !strings.HasPrefix(sPlain, "> ") {
				t.Errorf("width=%d: selected line 0 missing '> ' gutter: %q", width, sPlain)
			}
			if !strings.Contains(selected[i], "48;5;237") {
				t.Errorf("width=%d: selected line %d missing 237 background SGR: %q", width, i, selected[i])
			}
			// Every inner reset before the trailing end-of-line reset must immediately
			// re-establish background 237 so severity colors never drop the row highlight.
			trimmed := strings.TrimSuffix(selected[i], "\x1b[0m")
			if strings.Contains(trimmed, "\x1b[0m") && !strings.Contains(trimmed, "\x1b[0m\x1b[48;5;237m") {
				t.Errorf("width=%d: selected line %d dropped background after inner reset: %q", width, i, selected[i])
			}
		}
	}
}

func TestInspectorStacktraceAndLiveUpdates(t *testing.T) {
	prevProfile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	t.Cleanup(func() {
		lipgloss.SetColorProfile(prevProfile)
	})

	ring := store.NewRingBuffer(20)
	ts := time.Date(2026, 12, 22, 18, 31, 10, 0, time.Local)

	// Entry 1: plain entry where Raw == Message (duplicate Raw should be omitted).
	ring.Add(domain.LogEntry{
		Timestamp: ts,
		Level:     domain.LevelError,
		Message:   "unhandled exception in worker",
		Raw:       "unhandled exception in worker",
	})
	ring.Add(domain.LogEntry{
		Level:          domain.LevelError,
		Raw:            "    at worker.run(worker.go:18)",
		IsContinuation: true,
	})

	// Entry 2: valid JSON entry with multi-line stacktrace.
	jsonRaw := `{"level":"fatal","msg":"db connection panic during checkout commit","service":"orders","tx":"tx-998877665544332211"}`
	ring.Add(domain.LogEntry{
		Timestamp: ts,
		Level:     domain.LevelFatal,
		Message:   "db connection panic during checkout commit",
		Raw:       jsonRaw,
		Fields:    map[string]any{"service": "orders", "tx": "tx-998877665544332211"},
	})
	ring.Add(domain.LogEntry{
		Level:          domain.LevelFatal,
		Raw:            "    goroutine 12 [running]:",
		IsContinuation: true,
	})
	ring.Add(domain.LogEntry{
		Level:          domain.LevelFatal,
		Raw:            "\tgithub.com/app/db/pool.go:142",
		IsContinuation: true,
	})

	entries := ring.Query(domain.Filter{})
	if len(entries) != 2 {
		t.Fatalf("expected 2 merged entries, got %d", len(entries))
	}

	// Verify (+1 line) and (+2 lines) badges and selected/unselected wrapping parity.
	plainRow := ansi.Strip(strings.Join(FormatEntryRow(entries[0], 100, false, true), "\n"))
	if !strings.Contains(plainRow, "(+1 line)") {
		t.Fatalf("expected (+1 line) badge for single-line stacktrace, got %q", plainRow)
	}

	for _, width := range []int{90, 120, 140} {
		unselected := FormatEntryRow(entries[1], width, false, true)
		selected := FormatEntryRow(entries[1], width, true, true)
		if len(selected) != len(unselected) {
			t.Fatalf("width=%d: selected line count=%d != unselected=%d", width, len(selected), len(unselected))
		}
		var normalizedParts []string
		for _, l := range unselected {
			normalizedParts = append(normalizedParts, strings.TrimSpace(ansi.Strip(l)))
		}
		normalized := strings.Join(normalizedParts, " ")
		if !strings.Contains(normalized, "(+2 lines)") {
			t.Fatalf("width=%d: expected (+2 lines) badge in row, got:\n%s", width, normalized)
		}
		for i := range selected {
			if ansi.Strip(selected[i])[2:] != ansi.Strip(unselected[i])[2:] {
				t.Errorf("width=%d: line %d wrap mismatch with badge:\n  sel: %q\n  uns: %q", width, i, ansi.Strip(selected[i]), ansi.Strip(unselected[i]))
			}
			if lipgloss.Width(selected[i]) > width {
				t.Errorf("width=%d: selected line %d exceeds width", width, i)
			}
		}
	}

	// Verify inspector renders pretty JSON AND Stacktrace together (preserving indentation).
	jsonBody := ansi.Strip(FormatInspectorBody(entries[1], 100))
	for _, want := range []string{
		"\"service\": \"orders\"",
		"Stacktrace",
		"    goroutine 12 [running]:",
		"github.com/app/db/pool.go:142",
	} {
		if !strings.Contains(jsonBody, want) {
			t.Fatalf("JSON inspector body missing %q:\n%s", want, jsonBody)
		}
	}

	// Verify plain entry omits duplicate Raw when Raw == Message, while showing Message and Stacktrace.
	plainBody := ansi.Strip(FormatInspectorBody(entries[0], 100))
	if !strings.Contains(plainBody, "Message") || !strings.Contains(plainBody, "Stacktrace") || !strings.Contains(plainBody, "    at worker.run(worker.go:18)") {
		t.Fatalf("plain inspector body missing expected sections:\n%s", plainBody)
	}
	if strings.Contains(plainBody, "\nRaw\n") || strings.HasPrefix(plainBody, "Raw\n") {
		t.Fatalf("plain inspector body should omit duplicate Raw section:\n%s", plainBody)
	}

	// Verify open inspector updates live when a new stacktrace line arrives on the same selectedSeq.
	m := NewModel(ring, domain.Filter{}, "stdin")
	m, _ = updateModel(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m, _ = updateModel(t, m, keyMsg("enter"))
	if !m.inspectorOpen || m.selectedSeq != entries[1].Seq {
		t.Fatalf("expected inspector open on Seq %d, got open=%v seq=%d", entries[1].Seq, m.inspectorOpen, m.selectedSeq)
	}

	ring.Add(domain.LogEntry{
		Level:          domain.LevelFatal,
		Raw:            "    at checkout.Commit(checkout.go:305)",
		IsContinuation: true,
	})
	m, _ = updateModel(t, m, tickMsg(time.Now()))

	if m.selectedSeq != entries[1].Seq {
		t.Fatalf("selectedSeq changed to %d after continuation merge, want %d", m.selectedSeq, entries[1].Seq)
	}
	// Scroll inspector to bottom and verify newly appended frame is present.
	m.inspectorVP.GotoBottom()
	inspView := ansi.Strip(m.inspectorVP.View())
	if !strings.Contains(inspView, "checkout.Commit(checkout.go:305)") {
		t.Fatalf("open inspector did not live-update with newly arrived stacktrace frame:\n%s", inspView)
	}
}

func TestRedactedStatusBarBadge(t *testing.T) {
	ring := store.NewRingBuffer(10)
	plain := NewModel(ring, domain.Filter{}, "stdin")
	if strings.Contains(ansi.Strip(plain.renderStatusBar()), "REDACTED") {
		t.Fatalf("status bar should not show REDACTED by default: %q", ansi.Strip(plain.renderStatusBar()))
	}

	redacted := NewModel(ring, domain.Filter{}, "stdin", WithRedacted(true))
	bar := ansi.Strip(redacted.renderStatusBar())
	if !strings.Contains(bar, "REDACTED") {
		t.Fatalf("expected REDACTED badge in status bar, got %q", bar)
	}
	if strings.Contains(bar, "\n") {
		t.Fatalf("status bar with REDACTED badge must stay single-line: %q", bar)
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
