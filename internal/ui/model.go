package ui

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"zlog/internal/ai"
	"zlog/internal/domain"
	"zlog/internal/store"
)

// tickInterval bounds TUI refresh rate to ~10 Hz. Polling RingBuffer.Version()
// on a fixed tick decouples high-throughput log ingestion from Bubbletea's
// message loop, avoiding the UI freezes caused by sending a tea.Msg per line.
const tickInterval = 100 * time.Millisecond

// inspectorHeightPercent allocates ~45% of terminal height to the bottom
// inspector drawer when open, leaving the upper ~55% for live log browsing.
const inspectorHeightPercent = 45

type tickMsg time.Time

type inspectorMode int

const (
	inspectorEntry inspectorMode = iota
	inspectorAIConfirm
	inspectorAILoading
	inspectorAIResult
)

type aiResultMsg struct {
	reqID     uint64
	targetSeq uint64
	result    ai.ExplainResult
	err       error
}

// StreamErrMsg surfaces fatal or stream-level errors from the background
// ingestion goroutine into the status bar without disrupting terminal layout.
type StreamErrMsg struct {
	Err error
}

type Model struct {
	ring        *store.RingBuffer
	sourceLabel string
	filter      domain.Filter

	// Virtualized log list state: keeping filtered entries in memory and only
	// styling the visible rows starting at topIdx keeps cursor movement O(height)
	// even with 50,000 buffered entries.
	filtered    []domain.LogEntry
	selectedIdx int
	selectedSeq uint64
	topIdx      int

	// Split-pane inspector state.
	inspectorOpen    bool
	inspectorFocus   bool
	inspectorMode    inspectorMode
	inspectorVP      viewport.Model
	inspectorSeq     uint64
	inspectorWidth   int
	inspectorVersion uint64

	// Async AI explanation state.
	aiRouter          *ai.Router
	activeProviderIdx int
	aiTargetSeq       uint64
	aiPrepared        ai.PreparedPrompt
	aiPreviewing      bool
	aiRetryPending    bool
	aiReqID           uint64
	aiCancel          context.CancelFunc
	aiResult          ai.ExplainResult
	aiErr             string
	aiLoadingProvider string
	aiLoadingModel    string

	searchInput textinput.Model

	width  int
	height int
	ready  bool

	autoScroll    bool
	redacted      bool
	helpOpen      bool
	searching     bool
	searchPattern string
	statusErr     string

	lastVersion  uint64
	filterDirty  bool
	matchedCount int
	droppedCount uint64
	renderCount  uint64
}

// ModelOption configures optional UI state on a Model.
type ModelOption func(*Model)

// WithRedacted toggles the REDACTED indicator badge in the TUI status bar.
func WithRedacted(enabled bool) ModelOption {
	return func(m *Model) {
		m.redacted = enabled
	}
}

// WithAIRouter attaches an AI explanation router to the TUI model.
func WithAIRouter(router *ai.Router) ModelOption {
	return func(m *Model) {
		m.aiRouter = router
	}
}

// WithAIProvider selects the initial AI provider by name when present in the router.
func WithAIProvider(name string) ModelOption {
	return func(m *Model) {
		if m.aiRouter == nil || strings.TrimSpace(name) == "" {
			return
		}
		if idx := m.aiRouter.ProviderIndexByName(name); idx >= 0 {
			m.activeProviderIdx = idx
		}
	}
}

func NewModel(ring *store.RingBuffer, initialFilter domain.Filter, sourceLabel string, opts ...ModelOption) Model {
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

	m := Model{
		ring:          ring,
		sourceLabel:   sourceLabel,
		filter:        initialFilter,
		inspectorVP:   viewport.New(76, 8),
		searchInput:   ti,
		width:         80,
		height:        24,
		autoScroll:    true,
		searchPattern: initialPattern,
		filterDirty:   true,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&m)
		}
	}
	m.resizeInspectorVP()
	return m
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
		m.width = msg.Width
		m.height = msg.Height
		m.ready = true
		m.resizeInspectorVP()

		if m.filterDirty || m.ring.Version() != m.lastVersion {
			m.refreshData()
		} else {
			m.ensureSelectionVisible(m.listHeight())
			m.syncInspectorIfOpen()
		}
		return m, nil

	case tickMsg:
		if m.ring.Version() != m.lastVersion || m.filterDirty {
			m.refreshData()
		}
		return m, tickCmd()

	case StreamErrMsg:
		if msg.Err != nil {
			m.statusErr = fmt.Sprintf("stream error: %v", msg.Err)
		}
		return m, nil

	case aiResultMsg:
		// Ignore stale responses from cancelled or superseded AI requests.
		if msg.reqID != m.aiReqID {
			return m, nil
		}
		m.aiCancel = nil
		m.inspectorOpen = true
		m.inspectorMode = inspectorAIResult
		m.aiTargetSeq = msg.targetSeq
		m.aiPreviewing = false
		m.aiRetryPending = false
		if msg.err != nil {
			m.aiErr = msg.err.Error()
			m.aiResult = ai.ExplainResult{}
		} else {
			m.aiErr = ""
			m.aiResult = msg.result
		}
		m.resizeInspectorVP()
		m.renderAIInspectorBody(true)
		return m, nil

	case tea.KeyMsg:
		return m.handleKeyMsg(msg)
	}

	return m, nil
}

func (m Model) handleKeyMsg(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// Ctrl+C always exits cleanly regardless of search or inspector focus.
	if key == "ctrl+c" {
		m.cancelAIRequest()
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
				m.refreshData()
				return m, nil
			}
			re, err := regexp.Compile(pattern)
			if err != nil {
				// Keep the last working search filter intact so an in-progress typo
				// does not blank the list or crash the TUI.
				m.statusErr = fmt.Sprintf("invalid regex: %v", err)
				return m, nil
			}
			m.filter.Search = re
			m.searchPattern = pattern
			m.statusErr = ""
			m.filterDirty = true
			m.refreshData()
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

	if m.helpOpen {
		switch key {
		case "q":
			m.cancelAIRequest()
			return m, tea.Quit
		case "?", "esc", "enter":
			m.helpOpen = false
			return m, nil
		}
		return m, nil
	}

	switch key {
	case "q":
		m.cancelAIRequest()
		return m, tea.Quit

	case "?":
		m.helpOpen = true
		return m, nil

	case "/":
		m.searching = true
		m.statusErr = ""
		m.searchInput.SetValue(m.searchPattern)
		m.searchInput.CursorEnd()
		return m, m.searchInput.Focus()

	case "e":
		return m.handleExplainKey()

	case "tab":
		if m.inspectorOpen {
			m.inspectorFocus = !m.inspectorFocus
		}
		return m, nil

	case "0", "1", "2", "3", "4", "5", "6":
		m.filter.MinLevel = domain.Level(key[0] - '0')
		m.filterDirty = true
		m.refreshData()
		return m, nil

	case "l":
		m.filter.MinLevel = (m.filter.MinLevel + 1) % (domain.LevelFatal + 1)
		m.filterDirty = true
		m.refreshData()
		return m, nil

	case "=":
		m.filter.ExactLevel = !m.filter.ExactLevel
		m.filterDirty = true
		m.refreshData()
		return m, nil
	}

	// Handle AI inspector mode-specific controls before generic inspector/list keys.
	if m.inspectorOpen {
		switch m.inspectorMode {
		case inspectorAIConfirm:
			switch key {
			case "v":
				m.aiPreviewing = !m.aiPreviewing
				m.renderAIInspectorBody(true)
				return m, nil
			case "p":
				m.cycleAIProvider()
				m.renderAIInspectorBody(false)
				return m, nil
			case "y", "enter":
				return m.startAIRequest(false)
			case "esc":
				m.closeInspector()
				return m, nil
			case "pgup", "pgdown":
				if m.aiPreviewing {
					var cmd tea.Cmd
					m.inspectorVP, cmd = m.inspectorVP.Update(msg)
					return m, cmd
				}
			}

		case inspectorAILoading:
			if key == "esc" {
				m.cancelAIRequest()
				m.closeInspector()
				return m, nil
			}
			if key == "enter" {
				return m, nil
			}

		case inspectorAIResult:
			switch key {
			case "R", "shift+r":
				return m.startAIRequest(true)
			case "p":
				m.cycleAIProvider()
				m.aiRetryPending = true
				m.renderAIInspectorBody(false)
				return m, nil
			case "y":
				if m.aiErr != "" || m.aiRetryPending {
					return m.startAIRequest(true)
				}
				return m, nil
			case "enter":
				if m.aiErr != "" || m.aiRetryPending {
					return m.startAIRequest(true)
				}
				// Switch back to standard JSON/Entry inspector for the current cursor row.
				m.inspectorMode = inspectorEntry
				m.aiPreviewing = false
				m.aiRetryPending = false
				m.inspectorSeq = 0
				m.syncInspectorContent()
				return m, nil
			case "esc":
				m.closeInspector()
				return m, nil
			}
		}
	}

	switch key {
	case "enter":
		if m.inspectorOpen {
			m.closeInspector()
		} else if len(m.filtered) > 0 {
			m.openInspector()
		}
		return m, nil

	case "esc":
		if m.inspectorOpen {
			m.closeInspector()
		}
		return m, nil
	}

	// Route scrolling keys to the inspector viewport only when the inspector
	// pane is open and explicitly focused via Tab; otherwise keep focus on the
	// log list so j/k lets users step through logs while inspecting live.
	if m.inspectorOpen && m.inspectorFocus {
		switch key {
		case "g":
			m.inspectorVP.GotoTop()
			return m, nil
		case "G", "shift+g":
			m.inspectorVP.GotoBottom()
			return m, nil
		case "up", "k", "down", "j", "pgup", "pgdown":
			var cmd tea.Cmd
			m.inspectorVP, cmd = m.inspectorVP.Update(msg)
			return m, cmd
		}
		return m, nil
	}

	switch key {
	case "g":
		m.autoScroll = false
		if len(m.filtered) > 0 {
			m.selectedIdx = 0
			m.selectedSeq = m.filtered[0].Seq
			m.topIdx = 0
			m.resetAIInspectorOnCursorMove()
			m.syncInspectorIfOpen()
		}
		return m, nil

	case "G", "shift+g":
		m.autoScroll = true
		if len(m.filtered) > 0 {
			m.selectedIdx = len(m.filtered) - 1
			m.selectedSeq = m.filtered[m.selectedIdx].Seq
			m.ensureSelectionVisible(m.listHeight())
			m.resetAIInspectorOnCursorMove()
			m.syncInspectorIfOpen()
		}
		return m, nil

	case "up", "k":
		m.moveCursor(-1, true)
		return m, nil

	case "down", "j":
		m.moveCursor(1, false)
		return m, nil

	case "pgup":
		m.moveCursor(-m.pageStep(), true)
		return m, nil

	case "pgdown":
		m.moveCursor(m.pageStep(), false)
		return m, nil

	case "]":
		m.jumpError(1)
		return m, nil

	case "[":
		m.jumpError(-1)
		return m, nil
	}

	return m, nil
}

func (m *Model) moveCursor(delta int, pause bool) {
	if pause {
		m.autoScroll = false
	}
	if len(m.filtered) == 0 {
		return
	}

	next := m.selectedIdx + delta
	if next < 0 {
		next = 0
	}
	if next >= len(m.filtered) {
		next = len(m.filtered) - 1
	}

	m.selectedIdx = next
	m.selectedSeq = m.filtered[m.selectedIdx].Seq
	m.ensureSelectionVisible(m.listHeight())
	m.resetAIInspectorOnCursorMove()
	m.syncInspectorIfOpen()
}

func (m *Model) jumpError(dir int) {
	n := len(m.filtered)
	if n == 0 {
		return
	}
	for step := 1; step <= n; step++ {
		idx := (m.selectedIdx + (dir*step)%n + n) % n
		if m.filtered[idx].Level >= domain.LevelError {
			m.autoScroll = false
			m.selectedIdx = idx
			m.selectedSeq = m.filtered[idx].Seq
			m.ensureSelectionVisible(m.listHeight())
			m.resetAIInspectorOnCursorMove()
			m.syncInspectorIfOpen()
			return
		}
	}
}

func (m *Model) resetAIInspectorOnCursorMove() {
	if !m.inspectorOpen {
		return
	}
	if m.inspectorMode == inspectorAIConfirm || m.inspectorMode == inspectorAIResult {
		m.inspectorMode = inspectorEntry
		m.aiPreviewing = false
		m.aiRetryPending = false
		m.inspectorSeq = 0
	}
}

func (m Model) handleExplainKey() (tea.Model, tea.Cmd) {
	if len(m.filtered) == 0 || m.selectedIdx < 0 || m.selectedIdx >= len(m.filtered) {
		return m, nil
	}
	if m.aiRouter == nil || len(m.aiRouter.Providers()) == 0 {
		m.statusErr = "AI explainer not configured"
		return m, nil
	}

	target := m.filtered[m.selectedIdx]
	m.statusErr = ""
	m.aiTargetSeq = target.Seq
	m.aiPreviewing = false
	m.aiRetryPending = false
	m.aiErr = ""

	if cached, ok := m.aiRouter.Cached(target.Seq); ok {
		m.aiResult = cached
		m.inspectorOpen = true
		m.inspectorFocus = false
		m.inspectorMode = inspectorAIResult
		m.resizeInspectorVP()
		m.ensureSelectionVisible(m.listHeight())
		m.renderAIInspectorBody(true)
		return m, nil
	}

	m.aiPrepared = m.buildAIPrompt(target)
	m.inspectorOpen = true
	m.inspectorFocus = false
	m.inspectorMode = inspectorAIConfirm
	m.resizeInspectorVP()
	m.ensureSelectionVisible(m.listHeight())
	m.renderAIInspectorBody(true)
	return m, nil
}

func (m Model) buildAIPrompt(fallback domain.LogEntry) ai.PreparedPrompt {
	cfg := m.aiRouter.Config()
	entries, targetIdx := m.ring.ContextAround(fallback.Seq, cfg.AI.ContextBefore, cfg.AI.ContextAfter)
	if targetIdx < 0 || len(entries) == 0 {
		entries = []domain.LogEntry{fallback}
		targetIdx = 0
	}
	return ai.BuildRequestContext(entries, targetIdx, cfg)
}

func (m *Model) cycleAIProvider() {
	if m.aiRouter == nil {
		return
	}
	providers := m.aiRouter.Providers()
	if len(providers) == 0 {
		return
	}
	m.activeProviderIdx = (m.activeProviderIdx + 1) % len(providers)
}

func (m Model) currentAIProvider() ai.ProviderConfig {
	if m.aiRouter == nil {
		return ai.ProviderConfig{}
	}
	providers := m.aiRouter.Providers()
	if len(providers) == 0 {
		return ai.ProviderConfig{}
	}
	idx := m.activeProviderIdx
	if idx < 0 || idx >= len(providers) {
		idx = 0
	}
	return providers[idx]
}

func (m *Model) cancelAIRequest() {
	if m.aiCancel != nil {
		m.aiCancel()
		m.aiCancel = nil
	}
	// Advance reqID so any racing completion message from the cancelled goroutine is ignored.
	m.aiReqID++
}

func (m Model) startAIRequest(bypassCache bool) (tea.Model, tea.Cmd) {
	if m.aiRouter == nil || len(m.aiRouter.Providers()) == 0 {
		m.statusErr = "AI explainer not configured"
		return m, nil
	}

	targetSeq := m.aiTargetSeq
	if targetSeq == 0 && len(m.filtered) > 0 && m.selectedIdx < len(m.filtered) {
		targetSeq = m.filtered[m.selectedIdx].Seq
		m.aiTargetSeq = targetSeq
	}

	if bypassCache && targetSeq != 0 {
		m.aiRouter.InvalidateCache(targetSeq)
	}

	// Rebuild prepared prompt if opening directly from cache or after a re-run.
	if m.aiPrepared.TargetSeq != targetSeq || m.aiPrepared.RedactedText == "" {
		var fallback domain.LogEntry
		if len(m.filtered) > 0 && m.selectedIdx < len(m.filtered) {
			fallback = m.filtered[m.selectedIdx]
		}
		if targetSeq != 0 {
			fallback.Seq = targetSeq
		}
		m.aiPrepared = m.buildAIPrompt(fallback)
	}

	m.cancelAIRequest()
	reqID := m.aiReqID
	ctx, cancel := context.WithCancel(context.Background())
	m.aiCancel = cancel

	provider := m.currentAIProvider()
	providerIdx := m.activeProviderIdx
	router := m.aiRouter
	prepared := m.aiPrepared

	m.inspectorOpen = true
	m.inspectorMode = inspectorAILoading
	m.aiPreviewing = false
	m.aiRetryPending = false
	m.aiErr = ""
	m.aiLoadingProvider = provider.Name
	m.aiLoadingModel = provider.Model
	m.resizeInspectorVP()
	m.ensureSelectionVisible(m.listHeight())
	m.renderAIInspectorBody(true)

	cmd := func() tea.Msg {
		defer cancel()
		res, err := router.Explain(ctx, providerIdx, prepared)
		return aiResultMsg{
			reqID:     reqID,
			targetSeq: targetSeq,
			result:    res,
			err:       err,
		}
	}
	return m, cmd
}

func (m *Model) renderAIInspectorBody(gotoTop bool) {
	innerWidth := m.inspectorInnerWidth()
	var content string
	switch m.inspectorMode {
	case inspectorAIConfirm:
		content = FormatAIConfirmBody(m.currentAIProvider(), m.aiPrepared, m.aiPreviewing, innerWidth)
	case inspectorAILoading:
		content = FormatAILoadingBody(m.aiLoadingProvider, m.aiLoadingModel, innerWidth)
	case inspectorAIResult:
		content = FormatAIResultBody(m.aiResult, m.aiErr, m.currentAIProvider(), m.aiRetryPending, innerWidth)
	}
	m.inspectorVP.SetContent(content)
	if gotoTop {
		m.inspectorVP.GotoTop()
	}
	m.inspectorWidth = innerWidth
}

func (m Model) pageStep() int {
	step := m.listHeight() - 1
	if step < 1 {
		return 1
	}
	return step
}

func (m *Model) openInspector() {
	m.inspectorOpen = true
	// Keep focus on the log list on open so j/k updates the inspector live.
	m.inspectorFocus = false
	m.inspectorMode = inspectorEntry
	m.aiPreviewing = false
	m.aiRetryPending = false
	m.resizeInspectorVP()
	m.ensureSelectionVisible(m.listHeight())
	// Reset inspectorSeq so opening always loads content and scrolls to top.
	m.inspectorSeq = 0
	m.syncInspectorContent()
}

func (m *Model) closeInspector() {
	m.inspectorOpen = false
	m.inspectorFocus = false
	m.inspectorMode = inspectorEntry
	m.aiPreviewing = false
	m.aiRetryPending = false
	m.ensureSelectionVisible(m.listHeight())
}

func (m *Model) refreshData() {
	// Capture version before Query so entries added concurrently during Query
	// still trigger a follow-up refresh on the next tick rather than being missed.
	version := m.ring.Version()
	entries := m.ring.Query(m.filter)
	prevSelectedIdx := m.selectedIdx
	prevTopIdx := m.topIdx

	m.filtered = entries
	m.matchedCount = len(entries)
	m.droppedCount = m.ring.Dropped()

	if len(entries) == 0 {
		m.selectedIdx = 0
		m.selectedSeq = 0
		m.topIdx = 0
	} else if m.autoScroll {
		m.selectedIdx = len(entries) - 1
		m.selectedSeq = entries[m.selectedIdx].Seq
	} else {
		// Pin the cursor to selectedSeq via binary search (Seq is strictly
		// monotonic in chronological query order) so ring wrap-around evictions
		// do not silently move selection onto a different entry while paused.
		if m.selectedSeq != 0 {
			idx := sort.Search(len(entries), func(i int) bool {
				return entries[i].Seq >= m.selectedSeq
			})
			if idx >= len(entries) {
				idx = len(entries) - 1
			}
			m.selectedIdx = idx
		} else if m.selectedIdx >= len(entries) {
			m.selectedIdx = len(entries) - 1
		}
		if m.selectedIdx < 0 {
			m.selectedIdx = 0
		}
		m.selectedSeq = entries[m.selectedIdx].Seq

		// Preserve relative viewport offset so wrap-around evictions above the
		// visible window keep the pinned entry visually stationary.
		if prevSelectedIdx >= prevTopIdx {
			offset := prevSelectedIdx - prevTopIdx
			if m.selectedIdx >= offset {
				m.topIdx = m.selectedIdx - offset
			} else {
				m.topIdx = 0
			}
		}
	}

	m.lastVersion = version
	m.filterDirty = false
	m.renderCount++

	m.ensureSelectionVisible(m.listHeight())
	m.syncInspectorIfOpen()
}

func (m Model) effectiveWidth() int {
	if m.width <= 0 {
		return 80
	}
	return m.width
}

func (m Model) effectiveHeight() int {
	if m.height <= 0 {
		return 24
	}
	return m.height
}

// paneHeights divides terminal height between the log list, optional inspector
// drawer, and single-line status bar so total rendered rows never exceed height.
func (m Model) paneHeights() (listHeight, inspectorHeight int) {
	totalHeight := m.effectiveHeight()
	// Reserve 1 row at the bottom for the compact status bar.
	bodyHeight := totalHeight - 1
	if bodyHeight < 1 {
		return 0, 0
	}
	if !m.inspectorOpen || bodyHeight == 1 {
		return bodyHeight, 0
	}

	inspectorHeight = (totalHeight * inspectorHeightPercent) / 100
	// Prefer at least 4 rows (top border + 2 content rows + bottom border)
	// whenever the terminal is tall enough, while always keeping >=1 list row.
	minInspector := 4
	if bodyHeight < minInspector+1 {
		minInspector = bodyHeight - 1
	}
	if inspectorHeight < minInspector {
		inspectorHeight = minInspector
	}
	if inspectorHeight > bodyHeight-1 {
		inspectorHeight = bodyHeight - 1
	}

	listHeight = bodyHeight - inspectorHeight
	return listHeight, inspectorHeight
}

func (m Model) listHeight() int {
	lh, _ := m.paneHeights()
	return lh
}

func (m Model) inspectorInnerWidth() int {
	w := m.effectiveWidth()
	// Reserve 4 columns for left/right borders plus 1-space padding ("│ " and " │").
	if w >= 6 {
		return w - 4
	}
	return w
}

func (m *Model) resizeInspectorVP() {
	_, inspectorHeight := m.paneHeights()
	m.inspectorVP.Width = m.inspectorInnerWidth()
	switch {
	case inspectorHeight >= 3:
		// Subtract 2 rows for top header border and bottom border.
		m.inspectorVP.Height = inspectorHeight - 2
	case inspectorHeight == 2:
		// Subtract 1 row for top header border; omit bottom border on tiny heights.
		m.inspectorVP.Height = 1
	default:
		m.inspectorVP.Height = 0
	}
}

func (m Model) entryLines(idx int, width int) []string {
	selected := idx == m.selectedIdx
	listFocused := !m.inspectorOpen || !m.inspectorFocus
	return FormatEntryRowHighlighted(m.filtered[idx], width, selected, listFocused, m.filter.Search)
}

// ensureSelectionVisible adjusts topIdx in O(listHeight) time so selectedIdx is
// visible within listHeight wrapped rows without measuring off-screen entries.
func (m *Model) ensureSelectionVisible(listHeight int) {
	if len(m.filtered) == 0 || listHeight <= 0 {
		m.topIdx = 0
		return
	}

	if m.selectedIdx < 0 {
		m.selectedIdx = 0
	}
	if m.selectedIdx >= len(m.filtered) {
		m.selectedIdx = len(m.filtered) - 1
	}

	width := m.effectiveWidth()

	if m.autoScroll {
		m.topIdx = m.topIdxEndingAt(m.selectedIdx, listHeight, width)
		return
	}

	if m.topIdx < 0 {
		m.topIdx = 0
	}
	if m.topIdx >= len(m.filtered) {
		m.topIdx = len(m.filtered) - 1
	}

	if m.selectedIdx < m.topIdx {
		m.topIdx = m.selectedIdx
	} else {
		rows := 0
		fits := true
		for i := m.topIdx; i <= m.selectedIdx; i++ {
			rows += len(m.entryLines(i, width))
			if rows > listHeight {
				fits = false
				break
			}
		}
		if !fits {
			m.topIdx = m.topIdxEndingAt(m.selectedIdx, listHeight, width)
		}
	}

	// If shrinking filtered results or growing terminal height left unused space
	// at the bottom while earlier entries exist above topIdx, pull topIdx back.
	if m.topIdx > 0 {
		used := 0
		for i := m.topIdx; i < len(m.filtered) && used < listHeight; i++ {
			used += len(m.entryLines(i, width))
		}
		for m.topIdx > 0 && used < listHeight {
			prevRows := len(m.entryLines(m.topIdx-1, width))
			if used+prevRows > listHeight {
				break
			}
			used += prevRows
			m.topIdx--
		}
	}
}

// topIdxEndingAt walks backward from anchorIdx until prepending another entry
// would exceed listHeight visual rows. Bounded to at most listHeight steps.
func (m Model) topIdxEndingAt(anchorIdx, listHeight, width int) int {
	rows := len(m.entryLines(anchorIdx, width))
	top := anchorIdx
	for top > 0 && rows < listHeight {
		prevRows := len(m.entryLines(top-1, width))
		if rows+prevRows > listHeight {
			break
		}
		rows += prevRows
		top--
	}
	return top
}

func (m *Model) syncInspectorIfOpen() {
	if m.inspectorOpen {
		m.syncInspectorContent()
	}
}

func (m *Model) syncInspectorContent() {
	innerWidth := m.inspectorInnerWidth()
	if m.inspectorMode != inspectorEntry {
		if innerWidth != m.inspectorWidth {
			m.renderAIInspectorBody(false)
		}
		return
	}

	if len(m.filtered) == 0 || m.selectedIdx < 0 || m.selectedIdx >= len(m.filtered) {
		m.inspectorVP.SetContent(inspectorMutedStyle.Render("No log entry selected"))
		m.inspectorVP.GotoTop()
		m.inspectorSeq = 0
		m.inspectorWidth = innerWidth
		m.inspectorVersion = m.lastVersion
		return
	}

	entry := m.filtered[m.selectedIdx]
	// Re-render whenever the selected entry, width, or ring version changes so
	// newly merged stacktrace lines appear live without resetting scroll on the
	// same entry.
	if entry.Seq == m.inspectorSeq && innerWidth == m.inspectorWidth && m.lastVersion == m.inspectorVersion {
		return
	}

	entryChanged := entry.Seq != m.inspectorSeq
	m.inspectorVP.SetContent(FormatInspectorBody(entry, innerWidth))
	if entryChanged {
		m.inspectorVP.GotoTop()
	}
	m.inspectorSeq = entry.Seq
	m.inspectorWidth = innerWidth
	m.inspectorVersion = m.lastVersion
}

func (m Model) View() string {
	statusBar := m.renderStatusBar()
	bodyHeight := m.effectiveHeight() - 1
	if bodyHeight <= 0 {
		return statusBar
	}
	if m.helpOpen {
		return FormatHelpOverlay(m.effectiveWidth(), bodyHeight) + "\n" + statusBar
	}

	listHeight, inspectorHeight := m.paneHeights()
	if listHeight <= 0 {
		return statusBar
	}

	listView := m.renderList(listHeight)
	if inspectorHeight > 0 {
		return listView + "\n" + m.renderInspector(inspectorHeight) + "\n" + statusBar
	}
	return listView + "\n" + statusBar
}

func (m Model) renderList(listHeight int) string {
	if listHeight <= 0 {
		return ""
	}

	width := m.effectiveWidth()
	lines := make([]string, 0, listHeight)

	for i := m.topIdx; i < len(m.filtered) && len(lines) < listHeight; i++ {
		for _, l := range m.entryLines(i, width) {
			if len(lines) >= listHeight {
				break
			}
			lines = append(lines, l)
		}
	}

	for len(lines) < listHeight {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderInspector(inspectorHeight int) string {
	if inspectorHeight <= 0 {
		return ""
	}

	width := m.effectiveWidth()
	borderStyle := inspectorUnfocusedBorderStyle
	if m.inspectorFocus {
		borderStyle = inspectorFocusedBorderStyle
	}

	header := m.renderInspectorHeader(width, borderStyle)
	if inspectorHeight == 1 {
		return header
	}

	bodyHeight := 1
	if inspectorHeight >= 3 {
		bodyHeight = inspectorHeight - 2
	}

	rawLines := strings.Split(m.inspectorVP.View(), "\n")
	if len(rawLines) > bodyHeight {
		rawLines = rawLines[:bodyHeight]
	}
	for len(rawLines) < bodyHeight {
		rawLines = append(rawLines, "")
	}

	innerWidth := m.inspectorInnerWidth()
	useSideBorders := width >= 6
	leftBorder := borderStyle.Render("│") + " "
	rightBorder := " " + borderStyle.Render("│")

	bodyLines := make([]string, bodyHeight)
	for i, line := range rawLines {
		line = ansi.Truncate(line, innerWidth, "")
		if pad := innerWidth - lipgloss.Width(line); pad > 0 {
			line += strings.Repeat(" ", pad)
		}
		if useSideBorders {
			bodyLines[i] = leftBorder + line + rightBorder
		} else {
			bodyLines[i] = line
		}
	}

	if inspectorHeight == 2 {
		return header + "\n" + bodyLines[0]
	}

	var bottom string
	if width >= 2 {
		bottom = borderStyle.Render("╰" + strings.Repeat("─", width-2) + "╯")
	} else {
		bottom = borderStyle.Render("─")
	}

	return header + "\n" + strings.Join(bodyLines, "\n") + "\n" + bottom
}

func (m Model) renderInspectorHeader(width int, borderStyle lipgloss.Style) string {
	var meta string
	var hintText string

	switch m.inspectorMode {
	case inspectorAIConfirm:
		p := m.currentAIProvider()
		meta = inspectorMetaSeqStyle.Render(fmt.Sprintf("AI #%d", m.aiTargetSeq)) + " " + p.Name
		hintText = "y/Enter: send | v: preview | p: provider | Esc: cancel"
	case inspectorAILoading:
		meta = inspectorMetaSeqStyle.Render(fmt.Sprintf("AI #%d", m.aiTargetSeq)) + " " + m.aiLoadingProvider
		hintText = "Esc: cancel"
	case inspectorAIResult:
		tag := fmt.Sprintf("AI #%d", m.aiTargetSeq)
		if m.aiErr != "" {
			meta = aiErrorStyle.Render(tag + " ERROR")
			hintText = "p: provider | y/Enter: retry | Esc: close"
		} else {
			meta = inspectorMetaSeqStyle.Render(tag) + " " + m.aiResult.ProviderName
			if m.aiResult.FromCache {
				meta += " " + inspectorMutedStyle.Render("(cached)")
			}
			if m.inspectorFocus {
				hintText = "Tab: focus list | R: rerun | Esc: close"
			} else {
				hintText = "Tab: scroll | R: rerun | Enter: entry | Esc: close"
			}
		}
	default:
		if len(m.filtered) > 0 && m.selectedIdx >= 0 && m.selectedIdx < len(m.filtered) {
			entry := m.filtered[m.selectedIdx]
			seqPart := inspectorMetaSeqStyle.Render(fmt.Sprintf("#%d", entry.Seq))
			lvlPart := levelStyle(entry.Level).Render(entry.Level.String())
			ts := strings.TrimSpace(formatTimestamp(entry))
			if ts != "" {
				meta = seqPart + " " + timestampStyle.Render(ts) + " " + lvlPart
			} else {
				meta = seqPart + " " + lvlPart
			}
		} else {
			meta = inspectorMutedStyle.Render("Inspector")
		}
		hintText = "Tab: focus inspector | Enter/Esc: close"
		if m.inspectorFocus {
			hintText = "Tab: focus list | Enter/Esc: close"
		}
	}

	if width < 6 {
		return ansi.Truncate(meta, width, "")
	}

	hint := inspectorHintStyle.Render(hintText)

	// Subtract 6 columns for "╭─ " on the left and " ─╮" on the right.
	avail := width - 6
	metaW := lipgloss.Width(meta)
	hintW := lipgloss.Width(hint)

	var mid string
	switch {
	case metaW+hintW+3 <= avail:
		dashCount := avail - metaW - hintW - 2
		mid = meta + " " + borderStyle.Render(strings.Repeat("─", dashCount)) + " " + hint
	case metaW+2 <= avail:
		dashCount := avail - metaW - 1
		mid = meta + " " + borderStyle.Render(strings.Repeat("─", dashCount))
	case metaW == avail:
		mid = meta
	default:
		mid = ansi.Truncate(meta, avail, "")
		if rem := avail - lipgloss.Width(mid); rem > 0 {
			mid += borderStyle.Render(strings.Repeat("─", rem))
		}
	}

	return borderStyle.Render("╭─") + " " + mid + " " + borderStyle.Render("─╮")
}

func (m Model) renderStatusBar() string {
	width := m.effectiveWidth()

	sourceText := m.sourceLabel
	if sourceText == "" {
		sourceText = "stdin"
	}
	maxSourceLen := width / 4
	if maxSourceLen < 8 {
		maxSourceLen = 8
	}
	sourceSeg := statusSourceStyle.Render(truncateMiddle(sourceText, maxSourceLen))
	levelSeg := statusLevelStyle.Render(levelFilterLabelWithMode(m.filter.MinLevel, m.filter.ExactLevel))

	statsText := fmt.Sprintf("%d/%d/%d", m.matchedCount, m.ring.Count(), m.ring.Capacity())
	statsSeg := statusStatsStyle.Render(statsText)
	var modeSeg string
	if m.autoScroll {
		modeSeg = statusLiveStyle.Render("LIVE")
	} else {
		modeSeg = statusPausedStyle.Render("PAUSED")
	}

	left := sourceSeg + levelSeg
	if m.redacted {
		left += statusRedactedStyle.Render("REDACTED")
	}

	if droppedText := formatDroppedSuffix(m.droppedCount); droppedText != "" {
		// Combine stats and muted dropped suffix only when terminal width fits both
		// cleanly without clipping the LIVE/PAUSED badge or source label.
		combinedStats := statusStatsStyle.Padding(0, 0, 0, 1).Render(statsText) +
			statusDroppedStyle.Padding(0, 1, 0, 1).Render(droppedText)
		if width-lipgloss.Width(left)-lipgloss.Width(combinedStats)-lipgloss.Width(modeSeg) >= 2 {
			statsSeg = combinedStats
		}
	}

	right := statsSeg + modeSeg
	if !m.searching {
		helpSeg := statusHelpHintStyle.Render("? help")
		// Show subtle "? help" hint only when terminal width leaves breathing room.
		if width-lipgloss.Width(left)-lipgloss.Width(right)-lipgloss.Width(helpSeg) >= 6 {
			right = helpSeg + right
		}
	}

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
