package store

import (
	"fmt"
	"regexp"
	"sync"
	"testing"

	"zlog/internal/domain"
)

func TestRingBufferOrderAndEviction(t *testing.T) {
	rb := NewRingBuffer(3)

	if rb.Capacity() != 3 {
		t.Fatalf("Capacity() = %d, want 3", rb.Capacity())
	}
	if rb.Count() != 0 {
		t.Fatalf("Count() = %d, want 0", rb.Count())
	}
	if rb.Version() != 0 {
		t.Fatalf("Version() = %d, want 0", rb.Version())
	}

	for i := 1; i <= 5; i++ {
		rb.Add(domain.LogEntry{
			Level:   domain.LevelInfo,
			Message: fmt.Sprintf("msg-%d", i),
			Raw:     fmt.Sprintf("INFO msg-%d", i),
		})
	}

	// Version tracks every Add even after Count saturates at Capacity.
	if rb.Version() != 5 {
		t.Fatalf("Version() = %d, want 5", rb.Version())
	}
	if rb.Count() != 3 {
		t.Fatalf("Count() = %d, want 3", rb.Count())
	}
	if rb.Capacity() != 3 {
		t.Fatalf("Capacity() = %d, want 3", rb.Capacity())
	}

	entries := rb.Query(domain.Filter{})
	want := []string{"msg-3", "msg-4", "msg-5"}
	wantSeq := []uint64{3, 4, 5}
	if len(entries) != len(want) {
		t.Fatalf("Query returned %d entries, want %d", len(entries), len(want))
	}
	for i, w := range want {
		if entries[i].Message != w {
			t.Errorf("entries[%d].Message = %q, want %q", i, entries[i].Message, w)
		}
		if entries[i].Seq != wantSeq[i] {
			t.Errorf("entries[%d].Seq = %d, want %d", i, entries[i].Seq, wantSeq[i])
		}
	}
}

func TestRingBufferMonotonicSeqAcrossWrapAround(t *testing.T) {
	const capacity = 4
	rb := NewRingBuffer(capacity)

	// Write enough entries to wrap the buffer multiple times.
	for i := 1; i <= 15; i++ {
		rb.Add(domain.LogEntry{
			Level:   domain.LevelInfo,
			Message: fmt.Sprintf("item-%d", i),
			Raw:     fmt.Sprintf("INFO item-%d", i),
		})

		entries := rb.Query(domain.Filter{})
		for j := 0; j < len(entries); j++ {
			if entries[j].Seq == 0 {
				t.Fatalf("after %d adds: entries[%d].Seq = 0, want > 0", i, j)
			}
			if j > 0 && entries[j].Seq <= entries[j-1].Seq {
				t.Fatalf("after %d adds: Seq not strictly increasing at %d: %d <= %d", i, j, entries[j].Seq, entries[j-1].Seq)
			}
		}
	}

	got := rb.Query(domain.Filter{})
	wantSeq := []uint64{12, 13, 14, 15}
	if len(got) != len(wantSeq) {
		t.Fatalf("Query returned %d entries, want %d", len(got), len(wantSeq))
	}
	for i, seq := range wantSeq {
		if got[i].Seq != seq {
			t.Errorf("got[%d].Seq = %d, want %d", i, got[i].Seq, seq)
		}
	}
}

func TestRingBufferQueryFiltering(t *testing.T) {
	rb := NewRingBuffer(10)
	rb.Add(domain.LogEntry{Level: domain.LevelDebug, Message: "cache miss", Raw: "DEBUG cache miss"})
	rb.Add(domain.LogEntry{Level: domain.LevelInfo, Message: "request ok", Raw: "INFO request ok"})
	rb.Add(domain.LogEntry{Level: domain.LevelError, Message: "db timeout", Raw: "ERROR db timeout"})
	rb.Add(domain.LogEntry{Level: domain.LevelFatal, Message: "db crash", Raw: "FATAL db crash"})

	filter := domain.Filter{
		MinLevel: domain.LevelError,
		Search:   regexp.MustCompile(`timeout`),
	}

	got := rb.Query(filter)
	if len(got) != 1 || got[0].Message != "db timeout" {
		t.Fatalf("Query() = %+v, want single 'db timeout' entry", got)
	}
}

func TestRingBufferContinuationMerging(t *testing.T) {
	t.Run("orphan leading continuation when empty is stored normally", func(t *testing.T) {
		rb := NewRingBuffer(4)
		rb.Add(domain.LogEntry{
			Level:          domain.LevelUnknown,
			Message:        "    orphan line",
			Raw:            "    orphan line",
			IsContinuation: true,
		})
		if rb.Count() != 1 || rb.Version() != 1 {
			t.Fatalf("Count=%d Version=%d, want 1 and 1", rb.Count(), rb.Version())
		}
		got := rb.Query(domain.Filter{})
		if len(got) != 1 || got[0].Raw != "    orphan line" || got[0].Seq != 1 || got[0].Stacktrace != "" {
			t.Fatalf("orphan entry = %+v", got)
		}
	})

	t.Run("merges stacktrace into JSON and plain parents across wrap-around", func(t *testing.T) {
		rb := NewRingBuffer(2)

		jsonRaw := `{"level":"error","msg":"panic in handler"}`
		rb.Add(domain.LogEntry{Level: domain.LevelError, Message: "panic in handler", Raw: jsonRaw})
		rb.Add(domain.LogEntry{Level: domain.LevelError, Raw: "\tmain.handle()", IsContinuation: true})
		rb.Add(domain.LogEntry{Level: domain.LevelError, Raw: "    at /app/server.go:99\r\n", IsContinuation: true})

		if rb.Count() != 1 {
			t.Fatalf("Count after merging 2 continuations = %d, want 1", rb.Count())
		}
		if rb.Version() != 3 {
			t.Fatalf("Version after parent + 2 continuations = %d, want 3", rb.Version())
		}

		// Add second entry so buffer fills and head wraps to 0.
		rb.Add(domain.LogEntry{Level: domain.LevelFatal, Message: "plain crash", Raw: "FATAL plain crash"})
		// Continuation right when head == 0 must attach to entries[capacity-1] (Seq 4).
		rb.Add(domain.LogEntry{Level: domain.LevelFatal, Raw: "\truntime/panic.go:12", IsContinuation: true})

		// Query matching text inside the JSON entry's Stacktrace returns parent with untouched Raw JSON.
		matched := rb.Query(domain.Filter{Search: regexp.MustCompile(`server\.go:99`)})
		if len(matched) != 1 {
			t.Fatalf("Query(server.go:99) returned %d entries, want 1", len(matched))
		}
		if matched[0].Raw != jsonRaw {
			t.Errorf("parent Raw = %q, want untouched JSON %q", matched[0].Raw, jsonRaw)
		}
		wantStack := "\tmain.handle()\n    at /app/server.go:99"
		if matched[0].Stacktrace != wantStack {
			t.Errorf("parent Stacktrace = %q, want %q", matched[0].Stacktrace, wantStack)
		}

		// Verify wrap-around target and strictly increasing Seq values.
		all := rb.Query(domain.Filter{})
		if len(all) != 2 {
			t.Fatalf("all entries = %d, want 2", len(all))
		}
		if all[0].Seq != 1 || all[1].Seq != 4 {
			t.Fatalf("Seqs = [%d, %d], want [1, 4]", all[0].Seq, all[1].Seq)
		}
		if all[1].Stacktrace != "\truntime/panic.go:12" {
			t.Errorf("wrapped parent Stacktrace = %q, want %q", all[1].Stacktrace, "\truntime/panic.go:12")
		}
	})
}

func TestRingBufferContextAround(t *testing.T) {
	t.Run("empty buffer returns nil and -1", func(t *testing.T) {
		rb := NewRingBuffer(5)
		got, idx := rb.ContextAround(1, 2, 2)
		if got != nil || idx != -1 {
			t.Fatalf("ContextAround on empty = (%v, %d), want (nil, -1)", got, idx)
		}
	})

	t.Run("start, middle, and end boundaries without wrap", func(t *testing.T) {
		rb := NewRingBuffer(10)
		for i := 1; i <= 6; i++ {
			rb.Add(domain.LogEntry{Level: domain.LevelInfo, Message: fmt.Sprintf("m-%d", i), Raw: fmt.Sprintf("INFO m-%d", i)})
		}

		// Start boundary (Seq 1): 0 before, target, 2 after -> [1, 2, 3], targetIdx=0.
		got, idx := rb.ContextAround(1, 3, 2)
		if idx != 0 || len(got) != 3 || got[0].Seq != 1 || got[2].Seq != 3 {
			t.Fatalf("start boundary = (len=%d, idx=%d, first=%d, last=%d)", len(got), idx, got[0].Seq, got[len(got)-1].Seq)
		}

		// Middle window (Seq 4): 2 before, target, 1 after -> [2, 3, 4, 5], targetIdx=2.
		got, idx = rb.ContextAround(4, 2, 1)
		if idx != 2 || len(got) != 4 || got[0].Seq != 2 || got[2].Seq != 4 || got[3].Seq != 5 {
			t.Fatalf("middle window = (len=%d, idx=%d)", len(got), idx)
		}

		// End boundary (Seq 6): 2 before, target, 0 after -> [4, 5, 6], targetIdx=2.
		got, idx = rb.ContextAround(6, 2, 5)
		if idx != 2 || len(got) != 3 || got[0].Seq != 4 || got[2].Seq != 6 {
			t.Fatalf("end boundary = (len=%d, idx=%d)", len(got), idx)
		}
	})

	t.Run("wrap-around and evicted seq", func(t *testing.T) {
		rb := NewRingBuffer(5)
		for i := 1; i <= 8; i++ {
			rb.Add(domain.LogEntry{Level: domain.LevelInfo, Message: fmt.Sprintf("m-%d", i), Raw: fmt.Sprintf("INFO m-%d", i)})
		}
		// Retained Seqs: [4, 5, 6, 7, 8].
		if got, idx := rb.ContextAround(3, 2, 2); got != nil || idx != -1 {
			t.Fatalf("evicted seq 3 = (%v, %d), want (nil, -1)", got, idx)
		}
		if got, idx := rb.ContextAround(99, 2, 2); got != nil || idx != -1 {
			t.Fatalf("missing seq 99 = (%v, %d), want (nil, -1)", got, idx)
		}

		got, idx := rb.ContextAround(6, 2, 1)
		wantSeqs := []uint64{4, 5, 6, 7}
		if idx != 2 || len(got) != len(wantSeqs) {
			t.Fatalf("wrapped window = (len=%d, idx=%d), want (4, 2)", len(got), idx)
		}
		for i, want := range wantSeqs {
			if got[i].Seq != want {
				t.Errorf("got[%d].Seq = %d, want %d", i, got[i].Seq, want)
			}
		}
	})
}

func TestRingBufferConcurrency(t *testing.T) {
	rb := NewRingBuffer(128)
	const writers = 4
	const perWriter = 250

	var wg sync.WaitGroup
	wg.Add(writers + 2)

	for w := 0; w < writers; w++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				rb.Add(domain.LogEntry{
					Level:   domain.LevelInfo,
					Message: fmt.Sprintf("w%d-%d", id, i),
					Raw:     fmt.Sprintf("w%d-%d", id, i),
				})
			}
		}(w)
	}

	stop := make(chan struct{})
	go func() {
		defer wg.Done()
		var last uint64
		for {
			select {
			case <-stop:
				return
			default:
				v := rb.Version()
				if v < last {
					t.Errorf("version moved backwards: %d < %d", v, last)
				}
				last = v
				_ = rb.Count()
				_ = rb.Capacity()
			}
		}
	}()

	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = rb.Query(domain.Filter{MinLevel: domain.LevelInfo})
			}
		}
	}()

	// Wait only for writers, then stop reader goroutines.
	var writerDone sync.WaitGroup
	writerDone.Add(1)
	go func() {
		defer writerDone.Done()
		for rb.Version() < writers*perWriter {
		}
		close(stop)
	}()

	wg.Wait()
	writerDone.Wait()

	if rb.Version() != writers*perWriter {
		t.Fatalf("Version() = %d, want %d", rb.Version(), writers*perWriter)
	}
	if rb.Count() != 128 {
		t.Fatalf("Count() = %d, want 128", rb.Count())
	}
	wantDropped := uint64(writers*perWriter - 128)
	if rb.Dropped() != wantDropped {
		t.Fatalf("Dropped() = %d, want %d", rb.Dropped(), wantDropped)
	}
}

func TestRingBufferDroppedCounter(t *testing.T) {
	rb := NewRingBuffer(3)
	if rb.Dropped() != 0 {
		t.Fatalf("initial Dropped() = %d, want 0", rb.Dropped())
	}

	// Fill up to capacity: no evictions yet.
	for i := 1; i <= 3; i++ {
		rb.Add(domain.LogEntry{Level: domain.LevelInfo, Message: fmt.Sprintf("m-%d", i), Raw: fmt.Sprintf("INFO m-%d", i)})
	}
	if rb.Dropped() != 0 {
		t.Fatalf("Dropped() at full capacity before wrap = %d, want 0", rb.Dropped())
	}

	// Continuation lines merged into the latest entry must NOT increment Dropped().
	rb.Add(domain.LogEntry{Level: domain.LevelInfo, Raw: "\tat handler.go:10", IsContinuation: true})
	rb.Add(domain.LogEntry{Level: domain.LevelInfo, Raw: "\tat main.go:20", IsContinuation: true})
	if rb.Dropped() != 0 {
		t.Fatalf("Dropped() after continuation merges = %d, want 0", rb.Dropped())
	}

	// Overwriting 4 more logical entries increments Dropped() to 4.
	for i := 4; i <= 7; i++ {
		rb.Add(domain.LogEntry{Level: domain.LevelError, Message: fmt.Sprintf("m-%d", i), Raw: fmt.Sprintf("ERROR m-%d", i)})
	}
	if rb.Dropped() != 4 {
		t.Fatalf("Dropped() after 4 overwrites = %d, want 4", rb.Dropped())
	}

	// Continuation after wrap-around still must not increment Dropped().
	rb.Add(domain.LogEntry{Level: domain.LevelError, Raw: "    caused by: timeout", IsContinuation: true})
	if rb.Dropped() != 4 {
		t.Fatalf("Dropped() after post-wrap continuation = %d, want 4", rb.Dropped())
	}
}

func BenchmarkRingBufferAdd(b *testing.B) {
	rb := NewRingBuffer(50000)
	entry := domain.LogEntry{
		Level:   domain.LevelInfo,
		Message: "processed checkout request",
		Raw:     `{"level":"info","msg":"processed checkout request","service":"orders"}`,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rb.Add(entry)
	}
}

func BenchmarkRingBufferQuery(b *testing.B) {
	rb := NewRingBuffer(50000)
	for i := 0; i < 50000; i++ {
		lvl := domain.LevelInfo
		raw := "INFO request handled ok"
		if i%20 == 0 {
			lvl = domain.LevelError
			raw = "ERROR database timeout on shard-3"
		}
		rb.Add(domain.LogEntry{Level: lvl, Message: raw, Raw: raw})
	}

	b.Run("LevelThreshold", func(b *testing.B) {
		f := domain.Filter{MinLevel: domain.LevelError}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = rb.Query(f)
		}
	})

	b.Run("LevelAndRegex", func(b *testing.B) {
		f := domain.Filter{MinLevel: domain.LevelError, Search: regexp.MustCompile(`timeout`)}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = rb.Query(f)
		}
	})
}
