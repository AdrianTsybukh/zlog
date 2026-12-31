package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"zlog/internal/domain"
)

// hostRewriteTransport routes synthetic cloud URLs (e.g. https://cloud-a.example/v1)
// to local httptest servers while keeping ProviderConfig.BaseURL non-loopback so
// IsLocalURL and the Local->Cloud privacy boundary are exercised faithfully.
type hostRewriteTransport struct {
	routes map[string]string
	base   http.RoundTripper
}

func (t *hostRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if targetBase, ok := t.routes[req.URL.Host]; ok {
		u, err := url.Parse(targetBase)
		if err != nil {
			return nil, err
		}
		cloned := req.Clone(req.Context())
		cloned.URL.Scheme = u.Scheme
		cloned.URL.Host = u.Host
		return t.base.RoundTrip(cloned)
	}
	return t.base.RoundTrip(req)
}

func TestIsLocalURLAndConfigLoading(t *testing.T) {
	localCases := []string{
		"http://127.0.0.1:11434/v1",
		"http://localhost:11434/v1",
		"https://LOCALHOST:8443/v1",
		"http://[::1]:11434/v1",
	}
	for _, raw := range localCases {
		if !IsLocalURL(raw) {
			t.Errorf("IsLocalURL(%q) = false, want true", raw)
		}
	}

	remoteCases := []string{
		"https://api.groq.com/openai/v1",
		"https://generativelanguage.googleapis.com/v1beta/openai",
		"http://192.168.1.50:11434/v1",
		"ftp://localhost/v1",
		"://bad-url",
		"",
	}
	for _, raw := range remoteCases {
		if IsLocalURL(raw) {
			t.Errorf("IsLocalURL(%q) = true, want false", raw)
		}
	}

	// Explicit missing config file must fail loudly.
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("expected error when explicit config path does not exist")
	}

	// Explicit JSON config cannot spoof Local=true on a cloud URL.
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	rawJSON := `{
  "ai": {
    "lang": "uk",
    "timeout_sec": 15,
    "providers": [
      {"name": "spoofed-cloud", "base_url": "https://api.groq.com/openai/v1", "api_key_env": "GROQ_API_KEY", "model": "llama-3.3-70b-versatile", "local": true},
      {"name": "local-ollama", "base_url": "http://127.0.0.1:11434/v1", "model": "qwen2.5-coder:7b", "local": false}
    ]
  }
}`
	if err := os.WriteFile(cfgPath, []byte(rawJSON), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.AI.Lang != "uk" || cfg.AI.TimeoutSec != 15 {
		t.Fatalf("loaded AI config = %+v", cfg.AI)
	}
	if cfg.AI.Providers[0].Local {
		t.Fatal("cloud URL must never be classified as Local=true even if config JSON sets local:true")
	}
	if !cfg.AI.Providers[1].Local {
		t.Fatal("loopback URL must be classified as Local=true")
	}

	// Env precedence: ZLOG_AI_URL overrides free-tier keys; default falls back to ollama-local.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ZLOG_AI_URL", "")
	t.Setenv("ZLOG_AI_KEY", "")
	t.Setenv("ZLOG_AI_MODEL", "")
	t.Setenv("GROQ_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")

	fallbackCfg, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig('') fallback error = %v", err)
	}
	if len(fallbackCfg.AI.Providers) != 1 || fallbackCfg.AI.Providers[0].Name != "ollama-local" || !fallbackCfg.AI.Providers[0].Local {
		t.Fatalf("fallback providers = %+v, want single ollama-local", fallbackCfg.AI.Providers)
	}

	t.Setenv("GROQ_API_KEY", "gsk_"+"testkey123456")
	t.Setenv("GEMINI_API_KEY", "AIza"+"TestKey123456")
	envCfg, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig('') env error = %v", err)
	}
	if len(envCfg.AI.Providers) != 2 || envCfg.AI.Providers[0].Name != "groq-free" || envCfg.AI.Providers[1].Name != "gemini-free" {
		t.Fatalf("env providers = %+v, want [groq-free, gemini-free]", envCfg.AI.Providers)
	}
	if envCfg.AI.Providers[1].Model != "gemini-3.5-flash-lite" {
		t.Fatalf("gemini-free default model = %q, want gemini-3.5-flash-lite", envCfg.AI.Providers[1].Model)
	}

	t.Setenv("ZLOG_AI_URL", "http://localhost:8080/v1")
	customCfg, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig('') custom URL error = %v", err)
	}
	if len(customCfg.AI.Providers) != 1 || customCfg.AI.Providers[0].Model != "llama3.2" || !customCfg.AI.Providers[0].Local {
		t.Fatalf("custom env providers = %+v, want custom llama3.2 local", customCfg.AI.Providers)
	}
}

func TestChatCompletionsRequestAndLanguageDirective(t *testing.T) {
	var capturedPath string
	var capturedAuth string
	var capturedReq chatCompletionRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.Path
		capturedAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &capturedReq)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"SUMMARY:\nDB pool exhausted.\nROOT CAUSE:\nSlow query.\nNEXT STEPS:\nCheck locks.\nCONFIDENCE:\nHigh"}}]}`))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.AI.Lang = "uk"
	cfg.AI.Providers = []ProviderConfig{
		{Name: "test-local", BaseURL: srv.URL + "/v1", APIKey: "tok-" + "secret123", Model: "test-model"},
	}

	entries := []domain.LogEntry{
		{Seq: 10, Timestamp: time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC), Level: domain.LevelError, Message: "connection pool exhausted"},
	}
	prepared := BuildRequestContext(entries, 0, cfg)

	router := NewRouter(cfg)
	res, err := router.Explain(context.Background(), 0, prepared)
	if err != nil {
		t.Fatalf("Explain() error = %v", err)
	}

	if capturedPath != "/v1/chat/completions" {
		t.Errorf("request path = %q, want /v1/chat/completions", capturedPath)
	}
	if capturedAuth != "Bearer tok-secret123" {
		t.Errorf("Authorization = %q, want Bearer tok-secret123", capturedAuth)
	}
	if capturedReq.Model != "test-model" || capturedReq.MaxTokens != 600 || capturedReq.Temperature != 0.2 {
		t.Errorf("unexpected request params: %+v", capturedReq)
	}
	if len(capturedReq.Messages) != 2 {
		t.Fatalf("messages len = %d, want 2", len(capturedReq.Messages))
	}

	sysPrompt := capturedReq.Messages[0].Content
	for _, want := range []string{"SUMMARY:", "ROOT CAUSE:", "NEXT STEPS:", "CONFIDENCE:", "Ukrainian", "[IP_1]"} {
		if !strings.Contains(sysPrompt, want) {
			t.Errorf("Ukrainian system prompt missing %q:\n%s", want, sysPrompt)
		}
	}
	enPrompt := SystemPrompt("en")
	if !strings.Contains(enPrompt, "English") || strings.Contains(enPrompt, "Ukrainian") {
		t.Errorf("English system prompt mismatch:\n%s", enPrompt)
	}

	if res.ProviderName != "test-local" || !res.IsLocal || res.FromCache {
		t.Errorf("unexpected result metadata: %+v", res)
	}
	if !strings.Contains(res.Content, "DB pool exhausted.") {
		t.Errorf("unexpected result content: %q", res.Content)
	}
}

func TestMandatoryPreSendRedaction(t *testing.T) {
	// Build synthetic secrets via concatenation so push protection ignores test fixtures.
	jwt := "eyJ" + "hbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9." +
		"eyJ" + "zdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkFsaWNlIn0." +
		"SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
	rawIP := "10.42.99.7"
	rawPass := "S3cr3tDbPass!"
	rawEmail := "alice@prod.example.com"

	var rawHTTPBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rawHTTPBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"SUMMARY:\nAuth failed.\nROOT CAUSE:\nBad token.\nNEXT STEPS:\nRotate.\nCONFIDENCE:\nHigh"}}]}`))
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.AI.Providers = []ProviderConfig{
		{Name: "local-test", BaseURL: srv.URL + "/v1", Model: "qwen2.5-coder:7b"},
	}

	entries := []domain.LogEntry{
		{
			Seq:       1,
			Timestamp: time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC),
			Level:     domain.LevelInfo,
			Message:   fmt.Sprintf("login from %s user=%s", rawIP, rawEmail),
		},
		{
			Seq:        2,
			Timestamp:  time.Date(2026, 12, 30, 12, 0, 1, 0, time.UTC),
			Level:      domain.LevelError,
			Message:    fmt.Sprintf("auth failed password=%s Authorization: Bearer %s", rawPass, jwt),
			Stacktrace: "    at auth.Verify(auth.go:55) peer=" + rawIP,
		},
	}

	prepared := BuildRequestContext(entries, 1, cfg)
	router := NewRouter(cfg)
	res, err := router.Explain(context.Background(), 0, prepared)
	if err != nil {
		t.Fatalf("Explain() error = %v", err)
	}

	for _, secret := range []string{jwt, rawIP, rawPass, rawEmail} {
		if strings.Contains(rawHTTPBody, secret) {
			t.Fatalf("HTTP request body leaked raw secret %q:\n%s", secret, rawHTTPBody)
		}
	}
	for _, placeholder := range []string{"[JWT_1]", "[IP_1]", "[SECRET_1]", "[EMAIL_1]"} {
		if !strings.Contains(rawHTTPBody, placeholder) {
			t.Errorf("HTTP request body missing placeholder %q:\n%s", placeholder, rawHTTPBody)
		}
	}
	if res.RedactionStats.Total() < 5 {
		t.Errorf("RedactionStats = %v, want >= 5 masked items", res.RedactionStats)
	}
}

func TestBuildRequestContextTruncationKeepsTarget(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AI.MaxLineChars = 60
	cfg.AI.MaxPayloadBytes = 240

	entries := make([]domain.LogEntry, 12)
	for i := range entries {
		entries[i] = domain.LogEntry{
			Seq:       uint64(i + 1),
			Timestamp: time.Date(2026, 12, 30, 12, 0, i, 0, time.UTC),
			Level:     domain.LevelInfo,
			Message:   fmt.Sprintf("entry-%d %s", i+1, strings.Repeat("x", 90)),
		}
	}
	entries[6].Level = domain.LevelError
	entries[6].Message = "CRITICAL_TARGET_BOOM"

	prepared := BuildRequestContext(entries, 6, cfg)
	if !prepared.Truncated {
		t.Fatal("expected Truncated=true when payload exceeds MaxPayloadBytes/MaxLineChars")
	}
	if prepared.PayloadBytes > cfg.AI.MaxPayloadBytes {
		t.Fatalf("PayloadBytes = %d, exceeds MaxPayloadBytes %d", prepared.PayloadBytes, cfg.AI.MaxPayloadBytes)
	}
	if !strings.Contains(prepared.RedactedText, ">>> TARGET ENTRY <<<") || !strings.Contains(prepared.RedactedText, "CRITICAL_TARGET_BOOM") {
		t.Fatalf("target entry must never be dropped during truncation:\n%s", prepared.RedactedText)
	}
	for _, line := range strings.Split(prepared.RedactedText, "\n") {
		if len([]rune(line)) > cfg.AI.MaxLineChars {
			t.Errorf("line exceeds MaxLineChars (%d): %q", cfg.AI.MaxLineChars, line)
		}
	}
}

func TestRouterRateLimit429FailoverAndCooldown(t *testing.T) {
	var hitsA, hitsB atomic.Int32

	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsA.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limit exceeded"}}`))
	}))
	defer srvA.Close()

	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsB.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"SUMMARY:\nHandled by B.\nROOT CAUSE:\nN/A\nNEXT STEPS:\nNone\nCONFIDENCE:\nHigh"}}]}`))
	}))
	defer srvB.Close()

	cfg := DefaultConfig()
	cfg.AI.Providers = []ProviderConfig{
		{Name: "groq-free", BaseURL: "https://cloud-a.example/v1", APIKey: "k-a", Model: "m-a"},
		{Name: "gemini-free", BaseURL: "https://cloud-b.example/v1", APIKey: "k-b", Model: "m-b"},
	}

	router := NewRouter(cfg)
	fakeNow := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	router.now = func() time.Time { return fakeNow }
	router.client.Transport = &hostRewriteTransport{
		routes: map[string]string{
			"cloud-a.example": srvA.URL,
			"cloud-b.example": srvB.URL,
		},
		base: http.DefaultTransport,
	}

	p1 := BuildRequestContext([]domain.LogEntry{{Seq: 1, Level: domain.LevelError, Message: "err 1"}}, 0, cfg)
	res1, err := router.Explain(context.Background(), 0, p1)
	if err != nil {
		t.Fatalf("first Explain() error = %v", err)
	}
	if res1.ProviderName != "gemini-free" || hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("res1=%+v hitsA=%d hitsB=%d", res1, hitsA.Load(), hitsB.Load())
	}
	if len(res1.FailoverTrace) != 1 || !strings.Contains(res1.FailoverTrace[0], "429") {
		t.Fatalf("FailoverTrace = %v, want 429 trace", res1.FailoverTrace)
	}

	// Second call while groq-free is still inside the 120s cooldown must skip groq-free (no new HTTP hit).
	fakeNow = fakeNow.Add(30 * time.Second)
	p2 := BuildRequestContext([]domain.LogEntry{{Seq: 2, Level: domain.LevelError, Message: "err 2"}}, 0, cfg)
	res2, err := router.Explain(context.Background(), 0, p2)
	if err != nil {
		t.Fatalf("second Explain() error = %v", err)
	}
	if res2.ProviderName != "gemini-free" || hitsA.Load() != 1 || hitsB.Load() != 2 {
		t.Fatalf("expected cooldown to skip groq-free: res2=%+v hitsA=%d hitsB=%d", res2, hitsA.Load(), hitsB.Load())
	}

	// Once cooldown expires, groq-free is attempted again.
	fakeNow = fakeNow.Add(95 * time.Second)
	p3 := BuildRequestContext([]domain.LogEntry{{Seq: 3, Level: domain.LevelError, Message: "err 3"}}, 0, cfg)
	_, err = router.Explain(context.Background(), 0, p3)
	if err != nil {
		t.Fatalf("third Explain() error = %v", err)
	}
	if hitsA.Load() != 2 {
		t.Fatalf("expected groq-free to be retried after cooldown expiry, hitsA=%d", hitsA.Load())
	}
}

func TestRouter503And401FailoverAnd400NoLoop(t *testing.T) {
	var hits503, hits401, hitsOK, hits400 atomic.Int32

	srv503 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits503.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv503.Close()

	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits401.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv401.Close()

	srvOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsOK.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"SUMMARY:\nOK\nROOT CAUSE:\nOK\nNEXT STEPS:\nOK\nCONFIDENCE:\nHigh"}}]}`))
	}))
	defer srvOK.Close()

	srv400 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits400.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid model"}}`))
	}))
	defer srv400.Close()

	cfg := DefaultConfig()
	cfg.AI.Providers = []ProviderConfig{
		{Name: "p-503", BaseURL: "https://p503.example/v1", APIKey: "k1", Model: "m1"},
		{Name: "p-401", BaseURL: "https://p401.example/v1", APIKey: "k2", Model: "m2"},
		{Name: "p-ok", BaseURL: "https://pok.example/v1", APIKey: "k3", Model: "m3"},
	}

	router := NewRouter(cfg)
	router.client.Transport = &hostRewriteTransport{
		routes: map[string]string{
			"p503.example": srv503.URL,
			"p401.example": srv401.URL,
			"pok.example":  srvOK.URL,
		},
		base: http.DefaultTransport,
	}

	p1 := BuildRequestContext([]domain.LogEntry{{Seq: 1, Level: domain.LevelError, Message: "boom"}}, 0, cfg)
	res, err := router.Explain(context.Background(), 0, p1)
	if err != nil {
		t.Fatalf("Explain() error = %v", err)
	}
	if res.ProviderName != "p-ok" || hits503.Load() != 1 || hits401.Load() != 1 || hitsOK.Load() != 1 {
		t.Fatalf("unexpected failover counts: res=%+v hits=(%d,%d,%d)", res, hits503.Load(), hits401.Load(), hitsOK.Load())
	}

	// Next call must skip p-401 (disabled for session after 401).
	p2 := BuildRequestContext([]domain.LogEntry{{Seq: 2, Level: domain.LevelError, Message: "boom2"}}, 0, cfg)
	_, err = router.Explain(context.Background(), 0, p2)
	if err != nil {
		t.Fatalf("second Explain() error = %v", err)
	}
	if hits401.Load() != 1 {
		t.Fatalf("disabled 401 provider should not be called again, hits401=%d", hits401.Load())
	}

	// 400 Bad Request must stop immediately without failing over to p-ok.
	cfg400 := DefaultConfig()
	cfg400.AI.Providers = []ProviderConfig{
		{Name: "p-400", BaseURL: "https://p400.example/v1", APIKey: "k1", Model: "m1"},
		{Name: "p-ok", BaseURL: "https://pok.example/v1", APIKey: "k3", Model: "m3"},
	}
	r400 := NewRouter(cfg400)
	r400.client.Transport = &hostRewriteTransport{
		routes: map[string]string{
			"p400.example": srv400.URL,
			"pok.example":  srvOK.URL,
		},
		base: http.DefaultTransport,
	}
	beforeOK := hitsOK.Load()
	if _, err := r400.Explain(context.Background(), 0, p1); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("expected 400 error without failover, got %v", err)
	}
	if hits400.Load() != 1 || hitsOK.Load() != beforeOK {
		t.Fatalf("400 should not fail over: hits400=%d hitsOK delta=%d", hits400.Load(), hitsOK.Load()-beforeOK)
	}
}

func TestRouterTrustBoundaryBlocksLocalToCloudFailover(t *testing.T) {
	var cloudHits atomic.Int32

	// Create and immediately close a local server to guarantee connection refused.
	deadLocal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := deadLocal.URL
	deadLocal.Close()

	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"SHOULD NEVER BE CALLED"}}]}`))
	}))
	defer cloudSrv.Close()

	cfg := DefaultConfig()
	cfg.AI.Providers = []ProviderConfig{
		{Name: "ollama-local", BaseURL: deadURL + "/v1", Model: "qwen2.5-coder:7b"},
		{Name: "groq-free", BaseURL: "https://api.groq.com/openai/v1", APIKey: "k-cloud", Model: "llama-3.3-70b-versatile"},
	}

	router := NewRouter(cfg)
	router.client.Transport = &hostRewriteTransport{
		routes: map[string]string{
			"api.groq.com": cloudSrv.URL,
		},
		base: http.DefaultTransport,
	}

	prepared := BuildRequestContext([]domain.LogEntry{{Seq: 7, Level: domain.LevelError, Message: "local secret error"}}, 0, cfg)
	_, err := router.Explain(context.Background(), 0, prepared)
	if err == nil {
		t.Fatal("expected error when local provider fails")
	}
	if cloudHits.Load() != 0 {
		t.Fatalf("PRIVACY VIOLATION: cloud provider received %d requests after local provider failure", cloudHits.Load())
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "local") || !strings.Contains(msg, "privacy") || !strings.Contains(msg, "'p'") {
		t.Fatalf("expected clear privacy boundary error with 'p' hint, got: %v", err)
	}
}

func TestExtractAPIErrorMessageAnd404Failover(t *testing.T) {
	// Standard OpenAI object envelope with multiline message -> single-line.
	if got := extractAPIErrorMessage([]byte(`{"error":{"message":"invalid key\nplease check settings"}}`)); got != "invalid key please check settings" {
		t.Errorf("object error message = %q", got)
	}

	// Google OpenAI-compatible array-wrapped envelope.
	googleBody := `[{"error":{"code":404,"message":"models/gemini-2.5-flash is not found for API version v1beta","status":"NOT_FOUND"}}]`
	if got := extractAPIErrorMessage([]byte(googleBody)); got != "models/gemini-2.5-flash is not found for API version v1beta" {
		t.Errorf("array-wrapped error message = %q", got)
	}

	// Raw non-JSON body fallback -> single-line and truncated to <= maxErrorMsgChars.
	rawLong := "gateway error:\n" + strings.Repeat("x", 300)
	gotRaw := extractAPIErrorMessage([]byte(rawLong))
	if strings.Contains(gotRaw, "\n") || len([]rune(gotRaw)) > maxErrorMsgChars || !strings.HasSuffix(gotRaw, "...") {
		t.Errorf("raw fallback = %q (len=%d)", gotRaw, len([]rune(gotRaw)))
	}

	// Cloud provider returning Google array-wrapped 404 disables for session and fails over to next cloud provider.
	var hits404, hitsOK atomic.Int32
	srv404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits404.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(googleBody))
	}))
	defer srv404.Close()

	srvOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitsOK.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"SUMMARY:\nFallback OK\nROOT CAUSE:\nX\nNEXT STEPS:\nY\nCONFIDENCE:\nHigh"}}]}`))
	}))
	defer srvOK.Close()

	cfg := DefaultConfig()
	cfg.AI.Providers = []ProviderConfig{
		{Name: "gemini-free", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", APIKey: "k-gem", Model: "gemini-old"},
		{Name: "openrouter-free", BaseURL: "https://openrouter.ai/api/v1", APIKey: "k-or", Model: "llama-3.3-70b"},
	}

	router := NewRouter(cfg)
	router.client.Transport = &hostRewriteTransport{
		routes: map[string]string{
			"generativelanguage.googleapis.com": srv404.URL,
			"openrouter.ai":                     srvOK.URL,
		},
		base: http.DefaultTransport,
	}

	p1 := BuildRequestContext([]domain.LogEntry{{Seq: 101, Level: domain.LevelError, Message: "disk full"}}, 0, cfg)
	res1, err := router.Explain(context.Background(), 0, p1)
	if err != nil {
		t.Fatalf("Explain() after 404 error = %v", err)
	}
	if res1.ProviderName != "openrouter-free" || hits404.Load() != 1 || hitsOK.Load() != 1 {
		t.Fatalf("res1=%+v hits404=%d hitsOK=%d", res1, hits404.Load(), hitsOK.Load())
	}
	if len(res1.FailoverTrace) != 1 || !strings.Contains(res1.FailoverTrace[0], "models/gemini-2.5-flash is not found") {
		t.Fatalf("FailoverTrace = %v, want extracted 404 message", res1.FailoverTrace)
	}

	// Next request must skip disabled 404 provider (no second HTTP call to srv404).
	p2 := BuildRequestContext([]domain.LogEntry{{Seq: 102, Level: domain.LevelError, Message: "disk full 2"}}, 0, cfg)
	res2, err := router.Explain(context.Background(), 0, p2)
	if err != nil {
		t.Fatalf("second Explain() error = %v", err)
	}
	if res2.ProviderName != "openrouter-free" || hits404.Load() != 1 || hitsOK.Load() != 2 {
		t.Fatalf("expected 404 provider to remain disabled: res2=%+v hits404=%d hitsOK=%d", res2, hits404.Load(), hitsOK.Load())
	}

	// Trust boundary: local provider returning 404 must NOT fail over to cloud provider.
	localCfg := DefaultConfig()
	localCfg.AI.Providers = []ProviderConfig{
		{Name: "ollama-local", BaseURL: srv404.URL + "/v1", Model: "missing-model"},
		{Name: "openrouter-free", BaseURL: "https://openrouter.ai/api/v1", APIKey: "k-or", Model: "llama-3.3-70b"},
	}
	localRouter := NewRouter(localCfg)
	localRouter.client.Transport = &hostRewriteTransport{
		routes: map[string]string{
			"openrouter.ai": srvOK.URL,
		},
		base: http.DefaultTransport,
	}
	beforeOK := hitsOK.Load()
	if _, err := localRouter.Explain(context.Background(), 0, p1); err == nil || !strings.Contains(strings.ToLower(err.Error()), "privacy") {
		t.Fatalf("local 404 must block cloud failover with privacy error, got %v", err)
	}
	if hitsOK.Load() != beforeOK {
		t.Fatalf("PRIVACY VIOLATION: cloud provider called after local 404")
	}
}

func TestRouterCacheHitBySeq(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"content":"SUMMARY:\nCall #%d\nROOT CAUSE:\nX\nNEXT STEPS:\nY\nCONFIDENCE:\nHigh"}}]}`, n)
	}))
	defer srv.Close()

	cfg := DefaultConfig()
	cfg.AI.Providers = []ProviderConfig{
		{Name: "local-cache-test", BaseURL: srv.URL + "/v1", Model: "m1"},
	}
	router := NewRouter(cfg)
	prepared := BuildRequestContext([]domain.LogEntry{{Seq: 42, Level: domain.LevelError, Message: "timeout"}}, 0, cfg)

	first, err := router.Explain(context.Background(), 0, prepared)
	if err != nil {
		t.Fatalf("first Explain() error = %v", err)
	}
	if first.FromCache || hits.Load() != 1 {
		t.Fatalf("first call = (FromCache=%v, hits=%d), want (false, 1)", first.FromCache, hits.Load())
	}

	second, err := router.Explain(context.Background(), 0, prepared)
	if err != nil {
		t.Fatalf("second Explain() error = %v", err)
	}
	if !second.FromCache || hits.Load() != 1 || second.Content != first.Content {
		t.Fatalf("second call should hit cache: FromCache=%v hits=%d", second.FromCache, hits.Load())
	}

	router.InvalidateCache(42)
	third, err := router.Explain(context.Background(), 0, prepared)
	if err != nil {
		t.Fatalf("third Explain() error = %v", err)
	}
	if third.FromCache || hits.Load() != 2 {
		t.Fatalf("after InvalidateCache: FromCache=%v hits=%d, want (false, 2)", third.FromCache, hits.Load())
	}
}
