package redact

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
)

func TestRedactProviderTokens(t *testing.T) {
	// Construct synthetic vendor-prefixed tokens via concatenation so secret
	// scanners / push protection do not falsely flag test fixtures.
	openAI := "sk-" + "proj-9aB3cD4eF5gH6iJ7kL8mN9oP0qR"
	github := "ghp_" + "9aB3cD4eF5gH6iJ7kL8mN9oP0qR1sT2u"
	aws := "AKIA" + "IOSFODNN7EXAMPLE"
	google := "AIza" + "SyDaGmWKa4JsXZ-HjGw7ISLn_3namBGewQe"
	slack := "xoxb-" + "1234567890-1234567890-aBcDeFgHiJkLmN"

	r := New()
	line := fmt.Sprintf("openai=%s github=%s aws=%s google=%s slack=%s", openAI, github, aws, google, slack)
	got, delta := r.RedactWithDelta(line)

	want := "openai=[TOKEN_1] github=[TOKEN_2] aws=[TOKEN_3] google=[TOKEN_4] slack=[TOKEN_5]"
	if got != want {
		t.Fatalf("Redact() = %q, want %q", got, want)
	}
	if delta[CategoryToken] != 5 || delta.Total() != 5 {
		t.Fatalf("delta = %v, want 5 TOKEN", delta)
	}
}

func TestRedactJWTAndAuthHeaders(t *testing.T) {
	jwt := "eyJ" + "hbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9." +
		"eyJ" + "zdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkFsaWNlIn0." +
		"SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"

	r := New()

	// Bearer JWT should be categorized as JWT (Pass 2), not double-masked as TOKEN (Pass 4).
	line1 := "Authorization: Bearer " + jwt
	got1, d1 := r.RedactWithDelta(line1)
	if got1 != "Authorization: Bearer [JWT_1]" {
		t.Fatalf("got1 = %q, want %q", got1, "Authorization: Bearer [JWT_1]")
	}
	if d1[CategoryJWT] != 1 || d1[CategoryToken] != 0 {
		t.Fatalf("d1 = %v, want 1 JWT and 0 TOKEN", d1)
	}

	// Non-JWT Bearer and case-insensitive Basic headers should mask only the credential value.
	line2 := "authorization: bearer opaque-session-token-99 | Authorization: basic dXNlcjpwYXNz"
	got2, d2 := r.RedactWithDelta(line2)
	want2 := "authorization: bearer [TOKEN_1] | Authorization: basic [TOKEN_2]"
	if got2 != want2 {
		t.Fatalf("got2 = %q, want %q", got2, want2)
	}
	if d2[CategoryToken] != 2 {
		t.Fatalf("d2 = %v, want 2 TOKEN", d2)
	}
}

func TestRedactURLCredentials(t *testing.T) {
	r := New()
	line := "connecting to postgres://admin:s3cr3tPass@db.prod.internal:5432/orders?sslmode=require"
	got, delta := r.RedactWithDelta(line)

	want := "connecting to postgres://[CRED_1]@db.prod.internal:5432/orders?sslmode=require"
	if got != want {
		t.Fatalf("got = %q, want %q", got, want)
	}
	if delta[CategoryCred] != 1 || delta[CategoryEmail] != 0 {
		t.Fatalf("delta = %v, want 1 CRED and 0 EMAIL", delta)
	}
}

func TestRedactJSONAndLogfmtKeyValues(t *testing.T) {
	r := New()

	jsonLine := `{"level":"error","msg":"auth failed","password":"hunter2","client_secret":"top-secret","api_key":"key-12345","empty_secret":"","cookie":"sid=xyz; theme=dark","user":"alice"}`
	gotJSON, delta := r.RedactWithDelta(jsonLine)
	if !json.Valid([]byte(gotJSON)) {
		t.Fatalf("redacted JSON is no longer valid JSON: %s", gotJSON)
	}
	wantJSON := `{"level":"error","msg":"auth failed","password":"[SECRET_1]","client_secret":"[SECRET_2]","api_key":"[SECRET_3]","empty_secret":"","cookie":"[SECRET_4]","user":"alice"}`
	if gotJSON != wantJSON {
		t.Fatalf("gotJSON =\n  %s\nwant:\n  %s", gotJSON, wantJSON)
	}
	if delta[CategorySecret] != 4 {
		t.Fatalf("delta = %v, want 4 SECRET", delta)
	}

	plainLine := `password=hunter2 api_key="key-12345" session_token: sess-abc999 pwd= next=ok`
	gotPlain := r.Redact(plainLine)
	// hunter2 and key-12345 reuse [SECRET_1] and [SECRET_3] deterministically.
	wantPlain := `password=[SECRET_1] api_key="[SECRET_3]" session_token: [SECRET_5] pwd= next=ok`
	if gotPlain != wantPlain {
		t.Fatalf("gotPlain = %q, want %q", gotPlain, wantPlain)
	}
}

func TestRedactEmailsAndIPs(t *testing.T) {
	r := New()

	line := "2026-12-22 18:47:51 INFO release=v1.2.3.4 bad=999.999.1.1 user=alice.smith+ops@example.com src=192.168.1.10 dst=10.0.0.5:8080 repeat=192.168.1.10 v6=[2001:db8::1]:443 v6b=2001:db8::1 mapped=::ffff:192.0.2.1"
	got, delta := r.RedactWithDelta(line)

	// IPv6 passes run before IPv4 (to keep ::ffff:192.0.2.1 intact), so IPv6
	// addresses receive [IP_1]/[IP_2] and IPv4 addresses receive [IP_3]/[IP_4].
	want := "2026-12-22 18:47:51 INFO release=v1.2.3.4 bad=999.999.1.1 user=[EMAIL_1] src=[IP_3] dst=[IP_4]:8080 repeat=[IP_3] v6=[IP_1]:443 v6b=[IP_1] mapped=[IP_2]"
	if got != want {
		t.Fatalf("got  = %q\nwant = %q", got, want)
	}
	if delta[CategoryEmail] != 1 || delta[CategoryIP] != 6 {
		t.Fatalf("delta = %v, want 1 EMAIL and 6 IP replacements", delta)
	}
	if gotSummary := delta.Summary(); gotSummary != "1 EMAIL, 6 IP" {
		t.Fatalf("delta.Summary() = %q, want %q", gotSummary, "1 EMAIL, 6 IP")
	}
}

func TestRedactShannonEntropyAndFalsePositives(t *testing.T) {
	r := New()

	// High-entropy opaque secret (len >= 20, >= 3 character classes, H >= 4.3).
	opaque := "X9k$mP2qR7vW4zA8cE1fG5hJ"
	if h := ShannonEntropy(opaque); h < defaultEntropyThreshold {
		t.Fatalf("test fixture entropy = %.2f, want >= %.2f", h, defaultEntropyThreshold)
	}

	jsonLine := fmt.Sprintf(`{"level":"info","blob":"%s","note":"ok"}`, opaque)
	gotJSON := r.Redact(jsonLine)
	if !json.Valid([]byte(gotJSON)) {
		t.Fatalf("entropy-redacted JSON invalid: %s", gotJSON)
	}
	wantJSON := `{"level":"info","blob":"[SECRET_1]","note":"ok"}`
	if gotJSON != wantJSON {
		t.Fatalf("gotJSON = %q, want %q", gotJSON, wantJSON)
	}

	// False positives that must remain completely untouched.
	safeLines := []string{
		"request_id=550e8400-e29b-41d4-a716-446655440000 status=200",
		"md5=d41d8cd98f00b204e9800998ecf8427e sha1=2fd4e1c67a2d28fced849ee1bb76e7391b93eb12",
		"sha256=e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"file=/var/log/zlog/2026-12-22/worker_v12_prod.log line=42",
		"func=serializationOfUpstreamResponseBody elapsed=14ms",
		"2026-12-22T18:47:51.123456Z INFO The basic configuration loaded successfully without errors.",
		"version=v1.2.3.4 build=2026.12.22",
	}

	for _, safe := range safeLines {
		got, delta := r.RedactWithDelta(safe)
		if got != safe || delta.Total() != 0 {
			t.Errorf("false positive redaction:\n  in:    %q\n  out:   %q\n  delta: %v", safe, got, delta)
		}
	}
}

func TestRedactorDeterministicPseudonymizationAndFIFOEviction(t *testing.T) {
	r := New(WithMaxEntries(3))

	if got := r.Redact("10.0.0.1 10.0.0.2 10.0.0.3"); got != "[IP_1] [IP_2] [IP_3]" {
		t.Fatalf("initial 3 IPs = %q", got)
	}
	// Still cached before eviction.
	if got := r.Redact("10.0.0.1"); got != "[IP_1]" {
		t.Fatalf("cached IP1 = %q, want [IP_1]", got)
	}

	// 4th unique IP evicts oldest (10.0.0.1) via FIFO ring.
	if got := r.Redact("10.0.0.4"); got != "[IP_4]" {
		t.Fatalf("4th IP = %q, want [IP_4]", got)
	}
	if len(r.mappings) != 3 {
		t.Fatalf("len(mappings) = %d, want capped at 3", len(r.mappings))
	}

	// 10.0.0.2 and 10.0.0.3 are still retained; 10.0.0.1 was evicted and gets a
	// monotonic counter ([IP_5]) rather than colliding with [IP_1].
	if got := r.Redact("10.0.0.2 10.0.0.3 10.0.0.1"); got != "[IP_2] [IP_3] [IP_5]" {
		t.Fatalf("after eviction = %q, want %q", got, "[IP_2] [IP_3] [IP_5]")
	}

	stats := r.Stats()
	if stats[CategoryIP] != 8 || stats.Total() != 8 {
		t.Fatalf("cumulative stats = %v, want 8 IP", stats)
	}
}

func TestRedactorConcurrency(t *testing.T) {
	r := New(WithMaxEntries(64))
	const workers = 8
	const iters = 100

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				line := fmt.Sprintf(`{"user":"u%d@example.com","ip":"10.0.%d.%d","password":"pw-%d-%d"}`, id, id, i%250, id, i)
				out := r.Redact(line)
				if !json.Valid([]byte(out)) {
					t.Errorf("concurrent output invalid JSON: %s", out)
				}
				_ = r.Stats().Summary()
			}
		}(w)
	}
	wg.Wait()

	stats := r.Stats()
	if stats[CategoryEmail] != workers*iters || stats[CategoryIP] != workers*iters || stats[CategorySecret] != workers*iters {
		t.Fatalf("unexpected concurrent stats = %v", stats)
	}
}

func BenchmarkRedact(b *testing.B) {
	cleanLine := `{"time":"2026-12-22T18:47:51Z","level":"info","msg":"order processed successfully","request_id":"550e8400-e29b-41d4-a716-446655440000","commit":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855","file":"/var/log/zlog/worker.log","elapsed_ms":14}`

	gh := "ghp_" + "9aB3cD4eF5gH6iJ7kL8mN9oP0qR1sT2u"
	jwt := "eyJ" + "hbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9." +
		"eyJ" + "zdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkFsaWNlIn0." +
		"SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
	sensitiveLine := `{"time":"2026-12-22T18:47:51Z","level":"error","msg":"auth failed for alice@example.com from 192.168.1.42","auth":"Bearer ` + jwt + `","token":"` + gh + `","dsn":"postgres://admin:s3cr3tPass@db.internal:5432/app","password":"hunter2"}`

	b.Run("CleanLine", func(b *testing.B) {
		r := New()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = r.Redact(cleanLine)
		}
	})

	b.Run("SensitiveLine", func(b *testing.B) {
		r := New()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = r.Redact(sensitiveLine)
		}
	})
}
