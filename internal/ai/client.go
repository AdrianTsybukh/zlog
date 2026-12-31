package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultTemperature = 0.2
	defaultMaxTokens   = 600
	maxResponseBytes   = 2 << 20 // 2 MiB cap to guard against runaway responses
	maxErrorMsgChars   = 200
)

type chatCompletionRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	MaxTokens   int           `json:"max_tokens"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatCompletionResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type apiError struct {
	StatusCode int
	Message    string
	RetryAfter time.Duration
}

func (e *apiError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("HTTP %d %s", e.StatusCode, http.StatusText(e.StatusCode))
}

func callChatCompletions(
	ctx context.Context,
	client *http.Client,
	provider ProviderConfig,
	apiKey string,
	prepared PreparedPrompt,
	now time.Time,
) (string, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(provider.BaseURL), "/") + "/chat/completions"

	reqPayload := chatCompletionRequest{
		Model: provider.Model,
		Messages: []chatMessage{
			{Role: "system", Content: prepared.SystemPrompt},
			{Role: "user", Content: prepared.RedactedText},
		},
		Temperature: defaultTemperature,
		MaxTokens:   defaultMaxTokens,
	}

	bodyBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return "", fmt.Errorf("encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := extractAPIErrorMessage(respBytes)
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), now)
		return "", &apiError{
			StatusCode: resp.StatusCode,
			Message:    msg,
			RetryAfter: retryAfter,
		}
	}

	var parsed chatCompletionResponse
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("empty choices in response from %s", provider.Name)
	}
	content := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if content == "" {
		return "", fmt.Errorf("empty message content in response from %s", provider.Name)
	}
	return content, nil
}

type apiErrorEnvelope struct {
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// extractAPIErrorMessage extracts a single-line, length-capped error message
// from either OpenAI's object envelope ({"error":{"message":"..."}}), Google's
// array-wrapped envelope ([{"error":{"message":"..."}}]), or raw body text.
func extractAPIErrorMessage(body []byte) string {
	var single apiErrorEnvelope
	if err := json.Unmarshal(body, &single); err == nil && single.Error != nil && strings.TrimSpace(single.Error.Message) != "" {
		return sanitizeAPIErrorMsg(single.Error.Message)
	}

	var wrapped []apiErrorEnvelope
	if err := json.Unmarshal(body, &wrapped); err == nil {
		for _, item := range wrapped {
			if item.Error != nil && strings.TrimSpace(item.Error.Message) != "" {
				return sanitizeAPIErrorMsg(item.Error.Message)
			}
		}
	}

	return sanitizeAPIErrorMsg(string(body))
}

func sanitizeAPIErrorMsg(s string) string {
	// Collapse newlines and runs of whitespace so error details fit cleanly in
	// single-line failover traces and inspector headers.
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > maxErrorMsgChars {
		return string(runes[:maxErrorMsgChars-3]) + "..."
	}
	return s
}

// parseRetryAfter parses an HTTP Retry-After header as either integer seconds
// or an HTTP-date timestamp, returning 0 if absent or unparseable.
func parseRetryAfter(header string, now time.Time) time.Duration {
	h := strings.TrimSpace(header)
	if h == "" {
		return 0
	}
	if secs, err := strconv.Atoi(h); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}
