package parser

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"zlog/internal/domain"
	"zlog/internal/redact"
	"zlog/internal/store"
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

func TestParseLogfmt(t *testing.T) {
	ts := time.Date(2026, 12, 22, 19, 38, 47, 0, time.UTC)

	tests := []struct {
		name        string
		raw         string
		wantLevel   domain.Level
		wantMessage string
		wantTime    time.Time
		wantFields  map[string]any
	}{
		{
			name:        "valid logfmt with quoted message and escaped quotes",
			raw:         `ts=2026-12-22T19:38:47Z level=warn msg="retry \"connect\" failed" service=checkout attempt=3`,
			wantLevel:   domain.LevelWarn,
			wantMessage: `retry "connect" failed`,
			wantTime:    ts,
			wantFields:  map[string]any{"service": "checkout", "attempt": "3"},
		},
		{
			name:        "valid logfmt with redaction placeholders",
			raw:         `time=2026-12-22T19:38:47Z lvl=error message="auth rejected" peer=[IP_4] session_token=[SECRET_2]`,
			wantLevel:   domain.LevelError,
			wantMessage: "auth rejected",
			wantTime:    ts,
			wantFields:  map[string]any{"peer": "[IP_4]", "session_token": "[SECRET_2]"},
		},
		{
			name:        "plain text with key=val must NOT be classified as logfmt",
			raw:         `ERROR Failed customer_email=a@b.c`,
			wantLevel:   domain.LevelError,
			wantMessage: `Failed customer_email=a@b.c`,
			wantFields:  nil,
		},
		{
			name:        "key=val pairs without recognized structured key stay plain",
			raw:         `foo=bar baz=qux`,
			wantLevel:   domain.LevelUnknown,
			wantMessage: `foo=bar baz=qux`,
			wantFields:  nil,
		},
		{
			name:        "single key=val pair stays plain",
			raw:         `level=error`,
			wantLevel:   domain.LevelUnknown,
			wantMessage: `level=error`,
			wantFields:  nil,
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
			if len(got.Fields) != len(tc.wantFields) {
				t.Fatalf("Fields = %#v, want %#v", got.Fields, tc.wantFields)
			}
			for k, wantVal := range tc.wantFields {
				if got.Fields[k] != wantVal {
					t.Errorf("Fields[%q] = %#v, want %#v", k, got.Fields[k], wantVal)
				}
			}
		})
	}
}

func TestParseCLF(t *testing.T) {
	wantTS := time.Date(2026, 12, 22, 19, 38, 47, 0, time.UTC)

	tests := []struct {
		name        string
		raw         string
		wantLevel   domain.Level
		wantMessage string
		wantFields  map[string]any
	}{
		{
			name:        "nginx combined 2xx with raw IP",
			raw:         `192.168.1.10 - alice [22/Dec/2026:19:38:47 +0000] "GET /api/v1/orders HTTP/1.1" 200 1234 "https://app.example.com/" "Mozilla/5.0"`,
			wantLevel:   domain.LevelInfo,
			wantMessage: "GET /api/v1/orders",
			wantFields:  map[string]any{"client": "192.168.1.10", "status": 200, "bytes": 1234, "ua": "Mozilla/5.0"},
		},
		{
			name:        "nginx combined 4xx with pre-redacted client placeholder and dash ua",
			raw:         `[IP_2] - - [22/Dec/2026:19:38:47 +0000] "GET /admin HTTP/2.0" 404 - "-" "-"`,
			wantLevel:   domain.LevelWarn,
			wantMessage: "GET /admin",
			wantFields:  map[string]any{"client": "[IP_2]", "status": 404},
		},
		{
			name:        "apache common 5xx with pre-redacted IP",
			raw:         `[IP_5] - - [22/Dec/2026:19:38:47 +0000] "POST /api/v1/charge HTTP/1.1" 502 421`,
			wantLevel:   domain.LevelError,
			wantMessage: "POST /api/v1/charge",
			wantFields:  map[string]any{"client": "[IP_5]", "status": 502, "bytes": 421},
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
			if !got.Timestamp.Equal(wantTS) {
				t.Errorf("Timestamp = %v, want %v", got.Timestamp, wantTS)
			}
			if len(got.Fields) != len(tc.wantFields) {
				t.Fatalf("Fields = %#v, want %#v", got.Fields, tc.wantFields)
			}
			for k, wantVal := range tc.wantFields {
				if got.Fields[k] != wantVal {
					t.Errorf("Fields[%q] = %#v, want %#v", k, got.Fields[k], wantVal)
				}
			}
		})
	}
}

func TestParseSyslogAndDaemonPrefixes(t *testing.T) {
	t.Run("syslog RFC 3164 double-digit day stays LevelUnknown despite Failed password", func(t *testing.T) {
		eng := NewEngine()
		got := eng.Parse("Dec 22 19:38:47 web01 sshd[1234]: Failed password for invalid user root from 10.0.0.1 port 52122")
		if got.Level != domain.LevelUnknown {
			t.Errorf("Level = %v, want UNKNOWN (strict syslog policy)", got.Level)
		}
		if got.Timestamp.IsZero() || got.Timestamp.Month() != time.December || got.Timestamp.Day() != 22 || got.Timestamp.Location() != time.Local {
			t.Errorf("unexpected syslog timestamp: %v", got.Timestamp)
		}
		if got.Message != "web01 sshd[1234]: Failed password for invalid user root from 10.0.0.1 port 52122" {
			t.Errorf("Message = %q", got.Message)
		}
	})

	t.Run("syslog RFC 3164 single-digit padded day", func(t *testing.T) {
		eng := NewEngine()
		got := eng.Parse("Dec  2 08:05:09 db01 kernel: connection denied")
		if got.Level != domain.LevelUnknown {
			t.Errorf("Level = %v, want UNKNOWN", got.Level)
		}
		if got.Timestamp.IsZero() || got.Timestamp.Month() != time.December || got.Timestamp.Day() != 2 {
			t.Errorf("unexpected single-digit syslog timestamp: %v", got.Timestamp)
		}
	})

	t.Run("syslog year rollover when Dec log is parsed in early January", func(t *testing.T) {
		janNow := time.Date(2027, time.January, 1, 0, 5, 0, 0, time.Local)
		got, err := parseSyslogTime("Dec 31 23:59:58", janNow)
		if err != nil {
			t.Fatalf("parseSyslogTime() error = %v", err)
		}
		if got.Year() != 2026 || got.Month() != time.December || got.Day() != 31 {
			t.Fatalf("rollover timestamp = %v, want 2026-12-31", got)
		}
	})

	t.Run("PostgreSQL UTC and PID prefix", func(t *testing.T) {
		eng := NewEngine()
		got := eng.Parse("2026-12-22 19:38:47 UTC [1942] ERROR:  deadlock detected while updating orders")
		wantTS := time.Date(2026, 12, 22, 19, 38, 47, 0, time.UTC)
		if !got.Timestamp.Equal(wantTS) || got.Timestamp.Location() != time.UTC {
			t.Errorf("Timestamp = %v (%v), want %v (UTC)", got.Timestamp, got.Timestamp.Location(), wantTS)
		}
		if got.Level != domain.LevelError {
			t.Errorf("Level = %v, want ERROR", got.Level)
		}
		if got.Message != "[1942] deadlock detected while updating orders" {
			t.Errorf("Message = %q, want %q", got.Message, "[1942] deadlock detected while updating orders")
		}
	})

	t.Run("Tomcat thread bracket prefix before level", func(t *testing.T) {
		eng := NewEngine()
		got := eng.Parse("2026-12-22 19:38:47.123 [http-nio-8080-exec-3] WARN com.app.Pool - pool exhausted")
		if got.Level != domain.LevelWarn {
			t.Errorf("Level = %v, want WARN", got.Level)
		}
		if got.Message != "[http-nio-8080-exec-3] com.app.Pool - pool exhausted" {
			t.Errorf("Message = %q", got.Message)
		}
	})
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

func TestMultilineStacktraceSequences(t *testing.T) {
	t.Run("Java exception with Caused by and ... N more", func(t *testing.T) {
		eng := NewEngine()
		lines := []string{
			`2026-12-22 19:38:47.100 [http-nio-8080-exec-3] ERROR com.acme.OrderService - checkout failed`,
			`java.lang.IllegalStateException: Order already charged`,
			`	at com.acme.OrderService.charge(OrderService.java:88)`,
			`Caused by: java.sql.SQLException: deadlock detected`,
			`	at org.postgresql.jdbc.PgStatement.execute(PgStatement.java:410)`,
			`... 14 more`,
			`2026-12-22 19:38:48.000 INFO next request succeeded`,
		}

		parent := eng.Parse(lines[0])
		if parent.Level != domain.LevelError || parent.IsContinuation {
			t.Fatalf("parent = %+v", parent)
		}
		for i := 1; i <= 5; i++ {
			got := eng.Parse(lines[i])
			if !got.IsContinuation || got.Level != domain.LevelError {
				t.Errorf("line %d (%q): IsContinuation=%v Level=%v, want true/ERROR", i, lines[i], got.IsContinuation, got.Level)
			}
		}
		next := eng.Parse(lines[6])
		if next.IsContinuation || next.Level != domain.LevelInfo || eng.inStacktrace {
			t.Fatalf("subsequent normal log should reset stacktrace: entry=%+v inStacktrace=%v", next, eng.inStacktrace)
		}
	})

	t.Run("Python traceback with File and trailing exception", func(t *testing.T) {
		eng := NewEngine()
		lines := []string{
			`2026-12-22 19:38:47 ERROR worker job failed`,
			`Traceback (most recent call last):`,
			`  File "/app/worker.py", line 42, in run`,
			`    conn.execute(sql)`,
			`During handling of the above exception, another exception occurred:`,
			`  File "/app/retry.py", line 15, in wrap`,
			`    raise`,
			`psycopg.OperationalError: server closed the connection unexpectedly`,
			`unrelated standalone output`,
		}

		if p := eng.Parse(lines[0]); p.Level != domain.LevelError || p.IsContinuation {
			t.Fatalf("parent = %+v", p)
		}
		for i := 1; i <= 7; i++ {
			got := eng.Parse(lines[i])
			if !got.IsContinuation || got.Level != domain.LevelError {
				t.Errorf("line %d (%q): IsContinuation=%v Level=%v, want true/ERROR", i, lines[i], got.IsContinuation, got.Level)
			}
		}
		unrelated := eng.Parse(lines[8])
		if unrelated.IsContinuation || unrelated.Level != domain.LevelUnknown || eng.inStacktrace {
			t.Fatalf("unrelated line should break out of stacktrace: entry=%+v inStacktrace=%v", unrelated, eng.inStacktrace)
		}
	})

	t.Run("Go panic with goroutine, call frames, tab paths, and created by", func(t *testing.T) {
		eng := NewEngine()
		lines := []string{
			`panic: runtime error: invalid memory address or nil pointer dereference`,
			`goroutine 42 [running]:`,
			`github.com/acme/app/billing.(*Processor).Charge(0xc0001a2000, 0x10)`,
			`	/app/billing/processor.go:94 +0x1a8`,
			`created by main.startWorkers in goroutine 1`,
			`	/app/cmd/main.go:31 +0x44`,
			`{"level":"info","msg":"restarted"}`,
		}

		parent := eng.Parse(lines[0])
		if parent.Level != domain.LevelFatal || parent.IsContinuation {
			t.Fatalf("panic parent = %+v, want FATAL non-continuation", parent)
		}
		for i := 1; i <= 5; i++ {
			got := eng.Parse(lines[i])
			if !got.IsContinuation || got.Level != domain.LevelFatal {
				t.Errorf("line %d (%q): IsContinuation=%v Level=%v, want true/FATAL", i, lines[i], got.IsContinuation, got.Level)
			}
		}
		after := eng.Parse(lines[6])
		if after.IsContinuation || after.Level != domain.LevelInfo || eng.inStacktrace {
			t.Fatalf("JSON log after Go stacktrace should reset state: entry=%+v inStacktrace=%v", after, eng.inStacktrace)
		}
	})
}

func TestRedactThenParse(t *testing.T) {
	redactor := redact.New()
	eng := NewEngine()
	ring := store.NewRingBuffer(20)

	ghToken := "ghp_" + "9aB3cD4eF5gH6iJ7kL8mN9oP0qR1sT2u"
	rawLines := []string{
		// 1. JSON with secrets + IP
		`{"time":"2026-12-22T19:38:47Z","level":"error","msg":"auth failed for alice@example.com","api_key":"` + ghToken + `","client":"10.0.0.5"}`,
		// 2. logfmt with IP & sensitive secret
		`ts=2026-12-22T19:38:48Z level=warn msg="session expired" peer=10.0.0.5 session_token=superSecretToken99`,
		// 3. HTTP CLF with IP & token in query
		`192.168.1.99 - - [22/Dec/2026:19:38:49 +0000] "POST /api/v1/pay?token=abc987 HTTP/1.1" 502 421 "-" "curl/8.5.0"`,
		// 4. PostgreSQL + Java unindented stacktrace
		`2026-12-22 19:38:50 UTC [1942] ERROR:  transaction failed for 10.0.0.5`,
		`java.lang.IllegalStateException: rollback failed for alice@example.com`,
		`	at com.acme.TxManager.rollback(TxManager.java:55)`,
		// 5. Syslog RFC 3164
		`Dec 22 19:38:51 web01 sshd[8821]: Failed password for admin from 192.168.1.99 port 51234`,
	}

	for _, line := range rawLines {
		masked := redactor.Redact(line)
		ring.Add(eng.Parse(masked))
	}

	entries := ring.Query(domain.Filter{})
	// 7 raw lines collapse into 5 logical entries (Java stacktrace merged into PostgreSQL entry).
	if len(entries) != 5 {
		t.Fatalf("RingBuffer merged count = %d, want 5", len(entries))
	}

	// Verify entry 0 (JSON) parsed cleanly and has no leaked secrets.
	if entries[0].Level != domain.LevelError || entries[0].Fields["api_key"] != "[TOKEN_1]" || entries[0].Fields["client"] != "[IP_1]" {
		t.Errorf("JSON entry = %+v", entries[0])
	}
	// Verify entry 1 (logfmt) parsed placeholders into Fields.
	if entries[1].Level != domain.LevelWarn || entries[1].Message != "session expired" || entries[1].Fields["peer"] != "[IP_1]" || entries[1].Fields["session_token"] != "[SECRET_1]" {
		t.Errorf("logfmt entry = %+v", entries[1])
	}
	// Verify entry 2 (CLF) parsed pre-redacted client IP and 502 -> ERROR.
	if entries[2].Level != domain.LevelError || entries[2].Fields["client"] != "[IP_2]" || entries[2].Fields["status"] != 502 {
		t.Errorf("CLF entry = %+v", entries[2])
	}
	// Verify entry 3 (PostgreSQL + merged Java stacktrace) kept UTC, LevelError, and redacted stacktrace.
	if entries[3].Level != domain.LevelError || entries[3].Timestamp.Location() != time.UTC {
		t.Errorf("PostgreSQL entry = %+v", entries[3])
	}
	wantStack := "java.lang.IllegalStateException: rollback failed for [EMAIL_1]\n\tat com.acme.TxManager.rollback(TxManager.java:55)"
	if entries[3].Stacktrace != wantStack {
		t.Errorf("merged Stacktrace = %q, want %q", entries[3].Stacktrace, wantStack)
	}
	// Verify entry 4 (Syslog) kept strict LevelUnknown and deterministic [IP_2].
	if entries[4].Level != domain.LevelUnknown || entries[4].Timestamp.IsZero() {
		t.Errorf("Syslog entry = %+v", entries[4])
	}
}

func TestParseJournaldJSON(t *testing.T) {
	t.Run("all syslog priorities string and numeric", func(t *testing.T) {
		tests := []struct {
			prioExpr string
			want     domain.Level
		}{
			{`"0"`, domain.LevelFatal},
			{`"1"`, domain.LevelFatal},
			{`"2"`, domain.LevelFatal},
			{`"3"`, domain.LevelError},
			{`"4"`, domain.LevelWarn},
			{`"5"`, domain.LevelInfo},
			{`"6"`, domain.LevelInfo},
			{`"7"`, domain.LevelDebug},
			{`3`, domain.LevelError},
			{`7`, domain.LevelDebug},
		}

		for _, tc := range tests {
			eng := NewEngine()
			raw := fmt.Sprintf(`{"__REALTIME_TIMESTAMP":"1735660000123456","PRIORITY":%s,"MESSAGE":"hello"}`, tc.prioExpr)
			got := eng.Parse(raw)
			if got.Level != tc.want {
				t.Errorf("PRIORITY=%s: Level = %v, want %v", tc.prioExpr, got.Level, tc.want)
			}
			wantTS := time.UnixMicro(1735660000123456)
			if !got.Timestamp.Equal(wantTS) {
				t.Errorf("PRIORITY=%s: Timestamp = %v, want %v", tc.prioExpr, got.Timestamp, wantTS)
			}
		}
	})

	t.Run("numeric timestamp, unit fallback order, pid, and noise exclusion", func(t *testing.T) {
		cases := []struct {
			name     string
			raw      string
			wantUnit string
			wantPID  string
		}{
			{
				name:     "_SYSTEMD_UNIT takes priority over SYSLOG_IDENTIFIER and _COMM",
				raw:      `{"__CURSOR":"s=abc","__REALTIME_TIMESTAMP":1735660000123456,"_BOOT_ID":"deadbeef","_CAP_EFFECTIVE":"1ffff","_SYSTEMD_UNIT":"nginx.service","SYSLOG_IDENTIFIER":"nginx","_COMM":"nginx-bin","_PID":"1942","PRIORITY":"6","MESSAGE":"ready"}`,
				wantUnit: "nginx.service",
				wantPID:  "1942",
			},
			{
				name:     "SYSLOG_IDENTIFIER fallback when _SYSTEMD_UNIT absent",
				raw:      `{"__REALTIME_TIMESTAMP":"1735660000123456","SYSLOG_IDENTIFIER":"sudo","_COMM":"su","_PID":404,"PRIORITY":"5","MESSAGE":"session opened"}`,
				wantUnit: "sudo",
				wantPID:  "404",
			},
			{
				name:     "_COMM fallback when both _SYSTEMD_UNIT and SYSLOG_IDENTIFIER absent",
				raw:      `{"__REALTIME_TIMESTAMP":"1735660000123456","_COMM":"kernel","PRIORITY":"4","MESSAGE":"oom"}`,
				wantUnit: "kernel",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				eng := NewEngine()
				got := eng.Parse(tc.raw)
				if got.Fields["unit"] != tc.wantUnit {
					t.Errorf("Fields[unit] = %#v, want %q", got.Fields["unit"], tc.wantUnit)
				}
				if tc.wantPID != "" && got.Fields["pid"] != tc.wantPID {
					t.Errorf("Fields[pid] = %#v, want %q", got.Fields["pid"], tc.wantPID)
				}
				for _, noisy := range []string{"__CURSOR", "_BOOT_ID", "_CAP_EFFECTIVE", "__REALTIME_TIMESTAMP", "_SYSTEMD_UNIT"} {
					if _, exists := got.Fields[noisy]; exists {
						t.Errorf("noisy journald field %q leaked into entry.Fields: %v", noisy, got.Fields)
					}
				}
				if got.Raw != tc.raw {
					t.Errorf("Raw must be preserved intact for inspector")
				}
			})
		}
	})

	t.Run("byte-array MESSAGE conversion", func(t *testing.T) {
		eng := NewEngine()
		raw := `{"__REALTIME_TIMESTAMP":"1735660000123456","PRIORITY":"6","_SYSTEMD_UNIT":"app.service","MESSAGE":[104,101,108,108,111]}`
		got := eng.Parse(raw)
		if got.Message != "hello" {
			t.Fatalf("byte-array Message = %q, want %q", got.Message, "hello")
		}
		if got.Level != domain.LevelInfo || got.Fields["unit"] != "app.service" {
			t.Fatalf("unexpected entry: %+v", got)
		}
	})
}

func TestRedactThenParseJournal(t *testing.T) {
	redactor := redact.New()
	eng := NewEngine()

	raw := `{"__CURSOR":"s=7a8b9c0d1e2f3a4b5c6d7e8f9a0b1c2d;i=1a2b;b=f1e2d3c4b5a69788796a5b4c3d2e1f00;m=123456789;t=62a9b1c2d3e4f;x=abcdef1234567890","__REALTIME_TIMESTAMP":"1735660000123456","_BOOT_ID":"f1e2d3c4b5a69788796a5b4c3d2e1f00","_MACHINE_ID":"0123456789abcdef0123456789abcdef","_PID":"1942","_SYSTEMD_UNIT":"sshd.service","PRIORITY":"3","MESSAGE":"Failed password for alice@example.com from 192.168.1.50 password=hunter2"}`

	masked := redactor.Redact(raw)
	if !json.Valid([]byte(masked)) {
		t.Fatalf("redacted journald JSON is no longer valid JSON:\n%s", masked)
	}
	for _, secret := range []string{"alice@example.com", "192.168.1.50", "hunter2"} {
		if strings.Contains(masked, secret) {
			t.Fatalf("redacted journald line leaked %q:\n%s", secret, masked)
		}
	}

	got := eng.Parse(masked)
	if got.Level != domain.LevelError {
		t.Errorf("Level = %v, want ERROR", got.Level)
	}
	if !got.Timestamp.Equal(time.UnixMicro(1735660000123456)) {
		t.Errorf("Timestamp = %v, want %v", got.Timestamp, time.UnixMicro(1735660000123456))
	}
	if got.Fields["unit"] != "sshd.service" || got.Fields["pid"] != "1942" || len(got.Fields) != 2 {
		t.Errorf("Fields = %#v, want unit=sshd.service and pid=1942 only", got.Fields)
	}
	for _, ph := range []string{"[EMAIL_1]", "[IP_1]", "[SECRET_1]"} {
		if !strings.Contains(got.Message, ph) {
			t.Errorf("parsed Message missing %q: %q", ph, got.Message)
		}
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

func BenchmarkParse(b *testing.B) {
	cases := []struct {
		name string
		line string
	}{
		{
			name: "JSON",
			line: `{"time":"2026-12-22T19:38:47Z","level":"error","msg":"payment failed","service":"billing","attempt":3}`,
		},
		{
			name: "logfmt",
			line: `ts=2026-12-22T19:38:47Z level=warn msg="retry connect failed" peer=[IP_4] session_token=[SECRET_2]`,
		},
		{
			name: "CLF",
			line: `[IP_2] - alice [22/Dec/2026:19:38:47 +0000] "POST /api/v1/charge HTTP/2.0" 502 421 "https://shop.example.com/" "Mozilla/5.0"`,
		},
		{
			name: "PlainPostgreSQL",
			line: `2026-12-22 19:38:47 UTC [1942] ERROR:  deadlock detected while updating orders`,
		},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			eng := NewEngine()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = eng.Parse(tc.line)
			}
		})
	}
}
