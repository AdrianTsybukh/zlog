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
	if len(entries) != len(want) {
		t.Fatalf("Query returned %d entries, want %d", len(entries), len(want))
	}
	for i, w := range want {
		if entries[i].Message != w {
			t.Errorf("entries[%d].Message = %q, want %q", i, entries[i].Message, w)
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
}
