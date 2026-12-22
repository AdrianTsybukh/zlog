package parser

import (
	"testing"
	"time"

	"zlog/internal/domain"
)

func TestEngineParse(t *testing.T) {
	utcTime := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	localTime := time.Date(2026, 5, 10, 14, 30, 5, 0, time.Local)
	localMillis := time.Date(2026, 5, 10, 14, 30, 5, 123*int(time.Millisecond), time.Local)

	tests := []struct {
		name        string
		raw         string
		wantLevel   domain.Level
		wantMessage string
		wantTime    time.Time
		wantFields  map[string]any
	}{
		{
			name:        "json standard keys",
			raw:         `{"time":"2026-05-10T12:00:00Z","level":"error","msg":"db timeout","host":"db1"}`,
			wantLevel:   domain.LevelError,
			wantMessage: "db timeout",
			wantTime:    utcTime,
			wantFields:  map[string]any{"host": "db1"},
		},
		{
			name:        "json alternate keys and local timestamp",
			raw:         `{"@timestamp":"2026-05-10 14:30:05.123","lvl":"WARNING","message":"high latency","ms":420}`,
			wantLevel:   domain.LevelWarn,
			wantMessage: "high latency",
			wantTime:    localMillis,
			wantFields:  map[string]any{"ms": float64(420)},
		},
		{
			name:        "json without message falls back to raw",
			raw:         `{"level":"info","code":200}`,
			wantLevel:   domain.LevelInfo,
			wantMessage: `{"level":"info","code":200}`,
			wantFields:  map[string]any{"code": float64(200)},
		},
		{
			name:        "malformed json falls back to plain",
			raw:         `{not valid json}`,
			wantLevel:   domain.LevelUnknown,
			wantMessage: `{not valid json}`,
		},
		{
			name:        "plain with naive local timestamp and bracketed level",
			raw:         `[2026-05-10 14:30:05] [WARN] disk almost full`,
			wantLevel:   domain.LevelWarn,
			wantMessage: "disk almost full",
			wantTime:    localTime,
		},
		{
			name:        "plain with RFC3339 timestamp and short err alias",
			raw:         `2026-05-10T12:00:00Z ERR connection reset`,
			wantLevel:   domain.LevelError,
			wantMessage: "connection reset",
			wantTime:    utcTime,
		},
		{
			name:        "plain without timestamp or level",
			raw:         `plain unstructured message`,
			wantLevel:   domain.LevelUnknown,
			wantMessage: "plain unstructured message",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			eng := NewEngine()
			got := eng.Parse(tc.raw)

			if got.Level != tc.wantLevel {
				t.Errorf("Level = %v, want %v", got.Level, tc.wantLevel)
			}
			if got.Message != tc.wantMessage {
				t.Errorf("Message = %q, want %q", got.Message, tc.wantMessage)
			}
			if !got.Timestamp.Equal(tc.wantTime) {
				t.Errorf("Timestamp = %v, want %v", got.Timestamp, tc.wantTime)
			}
			if !tc.wantTime.IsZero() && got.Timestamp.Location() != tc.wantTime.Location() {
				t.Errorf("Timestamp.Location() = %v, want %v", got.Timestamp.Location(), tc.wantTime.Location())
			}
			if len(got.Fields) != len(tc.wantFields) {
				t.Errorf("Fields = %v, want %v", got.Fields, tc.wantFields)
			}
			for k, wantVal := range tc.wantFields {
				if got.Fields[k] != wantVal {
					t.Errorf("Fields[%q] = %#v, want %#v", k, got.Fields[k], wantVal)
				}
			}
		})
	}
}

func TestEngineStacktraceLevelInheritance(t *testing.T) {
	eng := NewEngine()

	first := eng.Parse(`{"level":"error","msg":"panic in worker"}`)
	if first.Level != domain.LevelError {
		t.Fatalf("first.Level = %v, want ERROR", first.Level)
	}
	if first.IsContinuation {
		t.Errorf("first.IsContinuation = true, want false")
	}

	frame1 := eng.Parse("\tgithub.com/app/worker.go:42")
	if frame1.Level != domain.LevelError {
		t.Errorf("indented tab frame Level = %v, want inherited ERROR", frame1.Level)
	}
	if !frame1.IsContinuation {
		t.Errorf("frame1.IsContinuation = false, want true")
	}
	if frame1.Message != "\tgithub.com/app/worker.go:42" {
		t.Errorf("frame1.Message = %q, want preserved indentation", frame1.Message)
	}

	frame2 := eng.Parse("    caused by timeout\r\n")
	if frame2.Level != domain.LevelError {
		t.Errorf("indented space frame Level = %v, want inherited ERROR", frame2.Level)
	}
	if !frame2.IsContinuation {
		t.Errorf("frame2.IsContinuation = false, want true")
	}
	if frame2.Message != "    caused by timeout" {
		t.Errorf("frame2.Message = %q, want trimmed CRLF", frame2.Message)
	}

	unindented := eng.Parse("standalone line without level")
	if unindented.Level != domain.LevelUnknown {
		t.Errorf("unindented line Level = %v, want UNKNOWN", unindented.Level)
	}
	if unindented.IsContinuation {
		t.Errorf("unindented.IsContinuation = true, want false")
	}

	indentedJSON := eng.Parse(`  {"level":"info","msg":"indented json"}`)
	if indentedJSON.IsContinuation {
		t.Errorf("indentedJSON.IsContinuation = true, want false")
	}
}

func TestParseTimeString(t *testing.T) {
	t.Run("naive layout uses local timezone", func(t *testing.T) {
		got, err := parseTimeString("2026-05-10 14:30:05")
		if err != nil {
			t.Fatalf("parseTimeString() error = %v", err)
		}
		if got.Location() != time.Local {
			t.Fatalf("Location() = %v, want time.Local", got.Location())
		}
	})

	t.Run("invalid timestamp returns error", func(t *testing.T) {
		if _, err := parseTimeString("not-a-time"); err == nil {
			t.Fatal("expected error for invalid timestamp")
		}
	})
}
