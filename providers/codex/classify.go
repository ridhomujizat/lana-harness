package codex

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/router"
)

// contextLengthPhrases are the provider messages that mean the request did
// not fit the model context window.
var contextLengthPhrases = []string{
	"maximum context length",
	"context length",
	"context window",
	"too many tokens",
	"prompt is too long",
}

// apiEnvelope is the error envelope of the Codex backend: {"detail": ...} on
// a 401, or {"error": {...}}.
type apiEnvelope struct {
	Detail string          `json:"detail"`
	Error  json.RawMessage `json:"error"`
}

type apiErrorBody struct {
	Type               string  `json:"type"`
	Code               string  `json:"code"`
	Message            string  `json:"message"`
	PlanType           string  `json:"plan_type"`
	ResetsAt           float64 `json:"resets_at"`
	LimitWindowMinutes int     `json:"limit_window_minutes"`
}

// classifyHTTP maps an HTTP error answer to a provider error (REQ-CDX-005).
// A usage limit is the quota class with the reset time from resets_at; a 400
// model_not_found is the not_found class; a 5xx is retryable. The body is
// never copied into the message, so no token can leak into an error.
func classifyHTTP(status int, body []byte, now time.Time, secrets ...string) *core.ProviderError {
	var envelope apiEnvelope
	_ = json.Unmarshal(body, &envelope)
	detail := apiErrorBody{}
	if len(envelope.Error) > 0 {
		if err := json.Unmarshal(envelope.Error, &detail); err != nil {
			// {"error":"invalid_grant"}: keep the code, not the text.
			var code string
			if json.Unmarshal(envelope.Error, &code) == nil {
				detail.Code = code
			}
		}
	}
	code := firstNonEmpty(detail.Code, detail.Type)
	message := firstNonEmpty(detail.Message, envelope.Detail)

	class := "client"
	switch {
	case router.IsQuotaError(status, string(body)):
		class = core.ErrorClassQuota
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		class = "auth"
	case status == http.StatusNotFound:
		class = core.ErrorClassNotFound
	case status == http.StatusTooManyRequests:
		switch code {
		case "usage_limit_reached":
			class = core.ErrorClassQuota
		case "usage_not_included":
			// The subscription does not include the model: the account is
			// the problem, not the quota (wire facts, REQ-CDX-005).
			class = "auth"
		case "insufficient_quota":
			class = core.ErrorClassQuota
		default:
			class = "rate_limit"
		}
	case status >= 500:
		class = "server"
	case status == http.StatusBadRequest:
		lower := strings.ToLower(string(body))
		switch {
		case code == "model_not_found",
			strings.Contains(lower, "model_not_found"),
			strings.Contains(lower, "not supported when using codex"):
			class = core.ErrorClassNotFound
		case code == "context_length_exceeded", isContextLengthMessage(message):
			class = "context_length"
		}
	}

	msg := fmt.Sprintf("HTTP %d", status)
	if code != "" {
		msg += ": " + code
	}
	if message != "" {
		msg += ": " + message
	}
	pe := &core.ProviderError{Class: class, Status: status, Message: clip(router.Redact(msg, secrets...))}
	if class == core.ErrorClassQuota || class == "rate_limit" {
		pe.RetryAfter = untilUnix(detail.ResetsAt, now)
	}
	return pe
}

// classifyStreamError maps a response.failed or error event (REQ-CDX-005).
func classifyStreamError(event streamErr, now time.Time, secrets ...string) *core.ProviderError {
	class := "server"
	switch strings.ToLower(event.Code) {
	case "usage_limit_reached":
		class = core.ErrorClassQuota
	case "usage_not_included":
		class = "auth"
	case "insufficient_quota":
		class = core.ErrorClassQuota
	case "rate_limit_exceeded", "rate_limit":
		class = "rate_limit"
	case "model_not_found":
		class = core.ErrorClassNotFound
	case "authentication_error", "unauthorized":
		class = "auth"
	case "context_length_exceeded":
		class = "context_length"
	case "invalid_request_error":
		class = "client"
	}
	if class == "server" && strings.Contains(strings.ToLower(event.Message), "usage limit") {
		class = core.ErrorClassQuota
	}
	msg := "stream error"
	if event.Code != "" {
		msg += ": " + event.Code
	}
	if event.Message != "" {
		msg += ": " + event.Message
	}
	pe := &core.ProviderError{Class: class, Message: clip(router.Redact(msg, secrets...))}
	if class == core.ErrorClassQuota || class == "rate_limit" {
		pe.RetryAfter = untilUnix(event.ResetsAt, now)
	}
	return pe
}

// isContextLengthMessage reports whether an error message means the request
// overflowed the context window.
func isContextLengthMessage(message string) bool {
	lower := strings.ToLower(message)
	for _, phrase := range contextLengthPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// parseRetryAfter reads a Retry-After header value: either delta-seconds or
// an HTTP-date. It returns zero when the header is absent or already past.
func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds * float64(time.Second))
	}
	if when, err := http.ParseTime(value); err == nil {
		if delay := time.Until(when); delay > 0 {
			return delay
		}
	}
	return 0
}

// untilUnix returns the wait until a Unix reset time: seconds, or
// milliseconds when the value is that large. A past or zero time is zero.
func untilUnix(value float64, now time.Time) time.Duration {
	if value <= 0 {
		return 0
	}
	var at time.Time
	switch {
	case value >= 1e12:
		at = time.UnixMilli(int64(value))
	case value >= 1e9:
		at = time.Unix(int64(value), 0)
	default:
		return 0
	}
	wait := at.Sub(now)
	if wait <= 0 {
		return 0
	}
	return wait
}

// classifyNetwork maps a transport error to the retryable network class.
func classifyNetwork(err error, secrets ...string) *core.ProviderError {
	if err == nil {
		return nil
	}
	return &core.ProviderError{Class: "network", Message: router.Redact(err.Error(), secrets...)}
}

func clip(message string) string {
	const limit = 600
	if len(message) > limit {
		return message[:limit]
	}
	return message
}
