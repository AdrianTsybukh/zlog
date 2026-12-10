package ui

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"zlog/internal/domain"
	"zlog/internal/store"
)

// tickInterval bounds TUI refresh rate to ~10 Hz. Polling RingBuffer.Version()
// on a fixed tick decouples high-throughput log ingestion from Bubbletea's
// message loop, avoiding the UI freezes caused by sending a tea.Msg per line.
const tickInterval = 100 * time.Millisecond

type tickMsg time.Time

// StreamErrMsg surfaces fatal or stream-level errors from the background
// ingestion goroutine into the status bar without disrupting terminal layout.
type StreamErrMsg struct {
	Err error
}

type Model struct {
	ring        *store.RingBuffer
	sourceLabel string
	filter      domain.Filter

	viewport    viewport.Model
	searchInput textinput.Model

	width  int
	height int
	ready  bool

	autoScroll    bool
	searching     bool
	searchPattern string
	statusErr     string

	lastVersion  uint64
	filterDirty  bool
	matchedCount int
	renderCount  uint64
}

func NewModel(ring *store.RingBuffer, initialFilter domain.Filter, sourceLabel string) Model {
	ti := textinput.New()
	ti.Prompt = "/"
	ti.Placeholder = "regex..."
	ti.CharLimit = 256
	ti.PromptStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("81")).Bold(true)
	ti.TextStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("255"))

	var initialPattern string
	if initialFilter.Search != nil {
		initialPattern = initialFilter.Search.String()
		ti.SetValue(initialPattern)
	}

	vp := viewport.New(80, 23)

	return Model{
		ring:          ring,
		sourceLabel:   sourceLabel,
		filter:        initialFilter,
		viewport:      vp,
		searchInput:   ti,
		width:         80,
		height:        24,
		autoScroll:    true,
		searchPattern: initialPattern,
		filterDirty:   true,
	}
}

func (m Model) Init() tea.Cmd {
	return tickCmd()
}

func tickCmd() tea.Cmd {
	return tea.Tick(tickInterval, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		widthChanged := msg.Width != m.width
		m.width = msg.Width
		m.height = msg.Height
		// Reserve a single row at the bottom for the compact status bar.
		vpHeight := msg.Height - 1
		if vpHeight < 1 {
			vpHeight = 1
		}
		m.viewport.Width = msg.Width
		m.viewport.Height = vpHeight
		m.ready = true

		// Re-render on width changes so wrapped log lines reflow to the new viewport width.
		if widthChanged || m.filterDirty || m.ring.Version() != m.lastVersion {
			m.refreshViewport()
		} else if m.autoScroll {
			m.viewport.GotoBottom()
		}
		return m, nil

	case tickMsg:
		if m.ring.Version() != m.lastVersion || m.filterDirty {
			m.refreshViewport()
		}
		return m, tickCmd()

	case StreamErrMsg:
		if msg.Err != nil {
			m.statusErr = fmt.Sprintf("stream error: %v", msg.Err)
		}
		return m, nil

	case tea.KeyMsg:
		return m.handleKeyMsg(msg)
	}

	return m, nil
}

func (m Model) handleKeyMsg(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// Ctrl+C always exits cleanly regardless of search input focus.
	if key == "ctrl+c" {
		return m, tea.Quit
	}

	if m.searching {
		switch key {
		case "enter":
			m.searching = false
			m.searchInput.Blur()
			pattern := m.searchInput.Value()
			if pattern == "" {
				m.filter.Search = nil
				m.searchPattern = ""
				m.statusErr = ""
				m.filterDirty = true
				m.refreshViewport()
				return m, nil
			}
			re, err := regexp.Compile(pattern)
			if err != nil {
				// Keep the last working search filter intact so an in-progress typo
				// does not blank the viewport or crash the TUI.
				m.statusErr = fmt.Sprintf("invalid regex: %v", err)
				return m, nil
			}
			m.filter.Search = re
			m.searchPattern = pattern
			m.statusErr = ""
			m.filterDirty = true
			m.refreshViewport()
			return m, nil

		case "esc":
			m.searching = false
			m.searchInput.Blur()
			m.searchInput.SetValue(m.searchPattern)
			return m, nil

		default:
			var cmd tea.Cmd
			m.searchInput, cmd = m.searchInput.Update(msg)
			return m, cmd
		}
	}

	switch key {
	case "q":
		return m, tea.Quit

	case "/":
		m.searching = true
		m.statusErr = ""
		m.searchInput.SetValue(m.searchPattern)
		m.searchInput.CursorEnd()
		return m, m.searchInput.Focus()

	case "g":
		m.viewport.GotoTop()
		m.autoScroll = false
		return m, nil

	case "G", "shift+g":
		// Return immediately without passing msg to viewport.Update so autoScroll
		// stays enabled and is not cleared by post-scroll bottom checks.
		m.viewport.GotoBottom()
		m.autoScroll = true
		return m, nil

	case "0", "1", "2", "3", "4", "5", "6":
		m.filter.MinLevel = domain.Level(key[0] - '0')
		m.filterDirty = true
		m.refreshViewport()
		return m, nil

	case "l":
		m.filter.MinLevel = (m.filter.MinLevel + 1) % (domain.LevelFatal + 1)
		m.filterDirty = true
		m.refreshViewport()
		return m, nil

	case "up", "k", "down", "j", "pgup", "pgdown":
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		if !m.viewport.AtBottom() {
			m.autoScroll = false
		}
		return m, cmd
	}

	return m, nil
}

func (m *Model) refreshViewport() {
	// Capture version before Query so entries added concurrently during Query
	// still trigger a follow-up refresh on the next tick rather than being missed.
	version := m.ring.Version()
	entries := m.ring.Query(m.filter)
	m.matchedCount = len(entries)

	var b strings.Builder
	for i, entry := range entries {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(FormatEntryWrapped(entry, m.viewport.Width))
	}

	m.viewport.SetContent(b.String())
	if m.autoScroll {
		m.viewport.GotoBottom()
	}

	m.lastVersion = version
	m.filterDirty = false
	m.renderCount++
}

func (m Model) View() string {
	return m.viewport.View() + "\n" + m.renderStatusBar()
}

func (m Model) renderStatusBar() string {
	width := m.width
	if width <= 0 {
		width = 80
	}

	sourceText := m.sourceLabel
	if sourceText == "" {
		sourceText = "stdin"
	}
	maxSourceLen := width / 4
	if maxSourceLen < 8 {
		maxSourceLen = 8
	}
	sourceSeg := statusSourceStyle.Render(truncateMiddle(sourceText, maxSourceLen))
	levelSeg := statusLevelStyle.Render(levelFilterLabel(m.filter.MinLevel))

	statsSeg := statusStatsStyle.Render(fmt.Sprintf("%d/%d/%d", m.matchedCount, m.ring.Count(), m.ring.Capacity()))
	var modeSeg string
	if m.autoScroll {
		modeSeg = statusLiveStyle.Render("LIVE")
	} else {
		modeSeg = statusPausedStyle.Render("PAUSED")
	}

	left := sourceSeg + levelSeg
	right := statsSeg + modeSeg

	avail := width - lipgloss.Width(left) - lipgloss.Width(right)
	var mid string
	if avail > 2 {
		switch {
		case m.searching:
			ti := m.searchInput
			inputWidth := avail - 3
			if inputWidth < 4 {
				inputWidth = 4
			}
			ti.Width = inputWidth
			mid = statusBarStyle.Padding(0, 1).Render(ti.View())
		case m.statusErr != "":
			errText := sanitizeSingleLine(m.statusErr)
			mid = statusErrorStyle.Render(truncateRight(errText, avail-2))
		case m.searchPattern != "":
			patText := "/" + sanitizeSingleLine(m.searchPattern)
			mid = statusSearchStyle.Render(truncateRight(patText, avail-2))
		}
	}

	used := lipgloss.Width(left) + lipgloss.Width(mid) + lipgloss.Width(right)
	fillerWidth := width - used
	if fillerWidth < 0 {
		fillerWidth = 0
	}
	filler := statusBarStyle.Render(strings.Repeat(" ", fillerWidth))

	bar := left + mid + filler + right
	return statusBarStyle.MaxWidth(width).MaxHeight(1).Render(bar)
}

func sanitizeSingleLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func truncateRight(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func truncateMiddle(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 4 {
		return string(runes[len(runes)-maxRunes:])
	}
	// Preserve the trailing filename when truncating long paths.
	return "..." + string(runes[len(runes)-(maxRunes-3):])
}
