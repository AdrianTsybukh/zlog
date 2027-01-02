package store

import (
	"sort"
	"strings"
	"sync"

	"zlog/internal/domain"
)

// RingBuffer stores a bounded sliding window of parsed log entries for
// interactive querying without letting memory grow unbounded on long streams.
type RingBuffer struct {
	mu       sync.RWMutex
	entries  []domain.LogEntry
	head     int
	count    int
	capacity int
	// version monotonically increments on every Add so the TUI tick loop can
	// skip redundant Query calls and viewport re-renders when nothing changed.
	version uint64
	// dropped counts logical entries overwritten once the sliding window is full.
	dropped uint64
}

func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = 1
	}
	return &RingBuffer{
		entries:  make([]domain.LogEntry, capacity),
		capacity: capacity,
	}
}

func (r *RingBuffer) Add(entry domain.LogEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Merge indented continuation/stacktrace lines into the most recently stored
	// parent entry without advancing head or count. Orphan leading lines when
	// count == 0 fall through and are stored normally so no input is dropped.
	if entry.IsContinuation && r.count > 0 {
		lastIdx := (r.head - 1 + r.capacity) % r.capacity
		line := strings.TrimRight(entry.Raw, "\r\n")
		if r.entries[lastIdx].Stacktrace == "" {
			r.entries[lastIdx].Stacktrace = line
		} else {
			r.entries[lastIdx].Stacktrace += "\n" + line
		}
		// Bump version without altering parent's Seq so the TUI tick loop
		// refreshes while Seq remains strictly monotonic for subsequent entries.
		r.version++
		return
	}

	// Assign a strictly monotonic Seq before storing so the TUI can pin its
	// cursor to a specific entry across ring wrap-arounds while paused.
	if !entry.IsContinuation && r.count == r.capacity {
		r.dropped++
	}
	r.version++
	entry.Seq = r.version
	r.entries[r.head] = entry
	r.head = (r.head + 1) % r.capacity
	if r.count < r.capacity {
		r.count++
	}
}

// Query returns all stored entries matching filter in chronological (oldest-first) order.
func (r *RingBuffer) Query(filter domain.Filter) []domain.LogEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.count == 0 {
		return nil
	}

	start := 0
	if r.count == r.capacity {
		start = r.head
	}

	matched := make([]domain.LogEntry, 0, r.count)
	for i := 0; i < r.count; i++ {
		entry := r.entries[(start+i)%r.capacity]
		if filter.Matches(entry) {
			matched = append(matched, entry)
		}
	}
	return matched
}

// ContextAround returns up to before preceding entries, the target entry matching
// seq, and up to after following entries in raw chronological order (ignoring any
// active UI filters so AI analysis sees preceding DEBUG/INFO/WARN breadcrumbs).
// Returns (nil, -1) if seq is no longer present in the buffer.
func (r *RingBuffer) ContextAround(seq uint64, before, after int) ([]domain.LogEntry, int) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if r.count == 0 {
		return nil, -1
	}
	if before < 0 {
		before = 0
	}
	if after < 0 {
		after = 0
	}

	start := 0
	if r.count == r.capacity {
		start = r.head
	}

	// Seq is strictly monotonic in chronological order, allowing O(log N) lookup.
	idx := sort.Search(r.count, func(i int) bool {
		return r.entries[(start+i)%r.capacity].Seq >= seq
	})
	if idx >= r.count || r.entries[(start+idx)%r.capacity].Seq != seq {
		return nil, -1
	}

	winStart := idx - before
	if winStart < 0 {
		winStart = 0
	}
	winEnd := idx + after + 1
	if winEnd > r.count {
		winEnd = r.count
	}

	window := make([]domain.LogEntry, winEnd-winStart)
	for i := range window {
		window[i] = r.entries[(start+winStart+i)%r.capacity]
	}
	return window, idx - winStart
}

// Version returns the total number of Add operations performed on the buffer.
func (r *RingBuffer) Version() uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.version
}

// Count returns the current number of entries retained in the buffer.
func (r *RingBuffer) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.count
}

// Capacity returns the maximum number of entries the buffer can retain.
func (r *RingBuffer) Capacity() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.capacity
}

// Dropped returns the number of entries evicted by ring wrap-around.
func (r *RingBuffer) Dropped() uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.dropped
}
