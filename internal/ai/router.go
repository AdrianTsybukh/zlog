package ai

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"zlog/internal/redact"
)

const defaultRateLimitCooldown = 60 * time.Second

// ExplainResult holds the completed AI explanation and routing metadata.
type ExplainResult struct {
	Content        string
	ProviderName   string
	Model          string
	IsLocal        bool
	Duration       time.Duration
	FailoverTrace  []string
	RedactionStats redact.Stats
	FromCache      bool
}

// Router manages OpenAI-compatible providers, per-provider rate-limit cooldowns,
// session-level auth disabling, trust-boundary-safe failover, and Seq caching.
type Router struct {
	mu             sync.Mutex
	cfg            Config
	providers      []ProviderConfig
	client         *http.Client
	now            func() time.Time
	cooldownUntil  map[string]time.Time
	disabledReason map[string]string
	cache          map[uint64]ExplainResult
}

// NewRouter creates a thread-safe Router configured from cfg.
func NewRouter(cfg Config) *Router {
	normalizeConfig(&cfg)
	providers := make([]ProviderConfig, len(cfg.AI.Providers))
	copy(providers, cfg.AI.Providers)

	return &Router{
		cfg:       cfg,
		providers: providers,
		client: &http.Client{
			Timeout: time.Duration(cfg.AI.TimeoutSec) * time.Second,
		},
		now:            time.Now,
		cooldownUntil:  make(map[string]time.Time),
		disabledReason: make(map[string]string),
		cache:          make(map[uint64]ExplainResult),
	}
}

// Config returns a copy of the normalized AI configuration.
func (r *Router) Config() Config {
	r.mu.Lock()
	defer r.mu.Unlock()

	cp := r.cfg
	cp.AI.Providers = make([]ProviderConfig, len(r.providers))
	copy(cp.AI.Providers, r.providers)
	return cp
}

// Providers returns a snapshot slice of configured providers.
func (r *Router) Providers() []ProviderConfig {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]ProviderConfig, len(r.providers))
	copy(out, r.providers)
	return out
}

// ProviderIndexByName returns the index of the first provider matching name
// (case-insensitive), or -1 if not found.
func (r *Router) ProviderIndexByName(name string) int {
	target := strings.TrimSpace(name)
	if target == "" {
		return -1
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	for i, p := range r.providers {
		if strings.EqualFold(p.Name, target) {
			return i
		}
	}
	return -1
}

// Cached returns a cached explanation for seq (with FromCache = true) if present.
func (r *Router) Cached(seq uint64) (ExplainResult, bool) {
	if seq == 0 {
		return ExplainResult{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	res, ok := r.cache[seq]
	if !ok {
		return ExplainResult{}, false
	}
	res.FromCache = true
	return cloneResult(res), true
}

// InvalidateCache removes any cached explanation for seq so the next Explain
// call queries a provider fresh.
func (r *Router) InvalidateCache(seq uint64) {
	if seq == 0 {
		return
	}
	r.mu.Lock()
	delete(r.cache, seq)
	r.mu.Unlock()
}

// Explain sends prepared to startProviderIdx, failing over across subsequent
// providers on retryable failures while strictly enforcing the local->cloud
// privacy trust boundary.
func (r *Router) Explain(ctx context.Context, startProviderIdx int, prepared PreparedPrompt) (ExplainResult, error) {
	if prepared.TargetSeq != 0 {
		if cached, ok := r.Cached(prepared.TargetSeq); ok {
			return cached, nil
		}
	}

	providers := r.Providers()
	if len(providers) == 0 {
		return ExplainResult{}, errors.New("no AI providers configured")
	}
	if startProviderIdx < 0 || startProviderIdx >= len(providers) {
		startProviderIdx = 0
	}

	startProvider := providers[startProviderIdx]
	startedLocal := startProvider.Local

	var failoverTrace []string
	var lastErr error

	for offset := 0; offset < len(providers); offset++ {
		idx := (startProviderIdx + offset) % len(providers)
		p := providers[idx]

		// Strict privacy trust boundary: never auto-failover from a Local
		// provider to a Cloud provider. Allowed paths: Cloud->Cloud, Cloud->Local, Local->Local.
		if startedLocal && !p.Local {
			continue
		}

		if err := ctx.Err(); err != nil {
			return ExplainResult{}, err
		}

		now := r.currentTime()
		if reason := r.checkUnavailable(p.Name, now); reason != "" {
			failoverTrace = append(failoverTrace, fmt.Sprintf("%s: %s", p.Name, reason))
			lastErr = fmt.Errorf("%s: %s", p.Name, reason)
			continue
		}

		apiKey := p.EffectiveAPIKey()
		if !p.Local && apiKey == "" {
			reason := "missing API key"
			r.markDisabled(p.Name, reason)
			failoverTrace = append(failoverTrace, fmt.Sprintf("%s: %s", p.Name, reason))
			lastErr = fmt.Errorf("%s: %s", p.Name, reason)
			continue
		}

		callStart := r.currentTime()
		content, err := callChatCompletions(ctx, r.client, p, apiKey, prepared, callStart)
		dur := r.currentTime().Sub(callStart)
		if dur < 0 {
			dur = 0
		}

		if err == nil {
			res := ExplainResult{
				Content:        content,
				ProviderName:   p.Name,
				Model:          p.Model,
				IsLocal:        p.Local,
				Duration:       dur,
				FailoverTrace:  append([]string(nil), failoverTrace...),
				RedactionStats: cloneStats(prepared.RedactionStats),
				FromCache:      false,
			}
			if prepared.TargetSeq != 0 {
				r.mu.Lock()
				r.cache[prepared.TargetSeq] = cloneResult(res)
				r.mu.Unlock()
			}
			return res, nil
		}

		// User cancellation must stop immediately without failing over.
		if ctx.Err() != nil {
			return ExplainResult{}, ctx.Err()
		}

		var ae *apiError
		if errors.As(err, &ae) {
			switch {
			case ae.StatusCode == http.StatusBadRequest:
				// 400 Bad Request indicates a malformed/unsupported payload; do not loop providers.
				return ExplainResult{}, fmt.Errorf("%s: %w", p.Name, ae)

			case ae.StatusCode == http.StatusTooManyRequests:
				cd := ae.RetryAfter
				if cd <= 0 {
					cd = defaultRateLimitCooldown
				}
				r.setCooldown(p.Name, r.currentTime().Add(cd))
				failoverTrace = append(failoverTrace, fmt.Sprintf("%s: 429 rate limited", p.Name))
				lastErr = fmt.Errorf("%s: %w", p.Name, ae)
				continue

			case ae.StatusCode == http.StatusUnauthorized || ae.StatusCode == http.StatusForbidden:
				reason := fmt.Sprintf("%d auth failed", ae.StatusCode)
				if ae.Message != "" {
					reason = fmt.Sprintf("%d: %s", ae.StatusCode, ae.Message)
				}
				r.markDisabled(p.Name, reason)
				failoverTrace = append(failoverTrace, fmt.Sprintf("%s: %s", p.Name, reason))
				lastErr = fmt.Errorf("%s: %w", p.Name, ae)
				continue

			case ae.StatusCode == http.StatusNotFound:
				// 404 typically indicates an unavailable or deprecated model; disable
				// the provider for this session and fail over (within trust boundary).
				reason := "404 not found"
				if ae.Message != "" {
					reason = fmt.Sprintf("404: %s", ae.Message)
				}
				r.markDisabled(p.Name, reason)
				failoverTrace = append(failoverTrace, fmt.Sprintf("%s: %s", p.Name, reason))
				lastErr = fmt.Errorf("%s: %w", p.Name, ae)
				continue

			default:
				failoverTrace = append(failoverTrace, fmt.Sprintf("%s: HTTP %d", p.Name, ae.StatusCode))
				lastErr = fmt.Errorf("%s: %w", p.Name, ae)
				continue
			}
		}

		// Network error, connection refused, or timeout.
		failoverTrace = append(failoverTrace, fmt.Sprintf("%s: %v", p.Name, err))
		lastErr = err
	}

	if startedLocal {
		return ExplainResult{}, fmt.Errorf(
			"local provider %s failed (%v); automatic failover to cloud providers is blocked for privacy (press 'p' to switch provider)",
			startProvider.Name,
			lastErr,
		)
	}

	if len(failoverTrace) > 0 {
		return ExplainResult{}, fmt.Errorf("all AI providers failed (%s)", strings.Join(failoverTrace, "; "))
	}
	return ExplainResult{}, fmt.Errorf("AI request failed: %v", lastErr)
}

func (r *Router) currentTime() time.Time {
	r.mu.Lock()
	fn := r.now
	r.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

func (r *Router) checkUnavailable(name string, now time.Time) string {
	r.mu.Lock()
	defer r.mu.Unlock()

	if reason, ok := r.disabledReason[name]; ok {
		return "disabled (" + reason + ")"
	}
	if until, ok := r.cooldownUntil[name]; ok {
		if now.Before(until) {
			rem := int(until.Sub(now).Seconds())
			if rem < 1 {
				rem = 1
			}
			return fmt.Sprintf("rate-limit cooldown (%ds remaining)", rem)
		}
		delete(r.cooldownUntil, name)
	}
	return ""
}

func (r *Router) setCooldown(name string, until time.Time) {
	r.mu.Lock()
	r.cooldownUntil[name] = until
	r.mu.Unlock()
}

func (r *Router) markDisabled(name, reason string) {
	r.mu.Lock()
	r.disabledReason[name] = reason
	r.mu.Unlock()
}

func cloneStats(in redact.Stats) redact.Stats {
	if len(in) == 0 {
		return make(redact.Stats)
	}
	out := make(redact.Stats, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneResult(in ExplainResult) ExplainResult {
	out := in
	out.FailoverTrace = append([]string(nil), in.FailoverTrace...)
	out.RedactionStats = cloneStats(in.RedactionStats)
	return out
}
