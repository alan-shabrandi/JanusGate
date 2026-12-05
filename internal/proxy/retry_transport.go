package proxy

import (
	"errors"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"time"

	"janusgate/internal/circuitbreaker"
	"janusgate/internal/config"
)

type RetryTransport struct {
	base   http.RoundTripper
	config config.RetryConfig
}

func NewRetryTransport(base http.RoundTripper, cfg config.RetryConfig) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &RetryTransport{
		base:   base,
		config: cfg,
	}
}

func (t *RetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.config.Attempts <= 0 {
		return t.base.RoundTrip(req)
	}

	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		return t.base.RoundTrip(req)
	}
	// Close the original request body after retries.
	// Each retry uses a separately recreated body through GetBody.
	if req.Body != nil {
		defer req.Body.Close()
	}
	var resp *http.Response
	var err error

	for attempt := 0; attempt <= t.config.Attempts; attempt++ {
		ctx := req.Context()
		reqClone := req.Clone(ctx)

		if reqClone.Body != nil && req.GetBody != nil {
			reqClone.Body, err = req.GetBody()
			if err != nil {
				return nil, err
			}
		}

		resp, err = t.base.RoundTrip(reqClone)

		shouldRetry := t.isRetryable(reqClone.Method, resp, err)

		if !shouldRetry || attempt == t.config.Attempts {
			break
		}

		if resp != nil && resp.Body != nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}

		backoffDuration := t.calculateBackoff(attempt)

		slog.Warn("retrying request to upstream",
			"path", req.URL.Path,
			"method", req.Method,
			"attempt", attempt+1,
			"max_attempts", t.config.Attempts,
			"backoff", backoffDuration.String(),
			"error", err,
		)

		timer := time.NewTimer(backoffDuration)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}

	return resp, err
}

func (t *RetryTransport) isRetryable(method string, resp *http.Response, err error) bool {
	if errors.Is(err, circuitbreaker.ErrCircuitOpen) {
		return false
	}

	if !isIdempotent(method) {
		return false
	}

	if err != nil {
		return true
	}

	if resp != nil && resp.StatusCode >= 500 {
		return true
	}

	return false
}

func (t *RetryTransport) calculateBackoff(attempt int) time.Duration {
	initialInterval := t.config.InitialInterval
	maxInterval := t.config.MaxInterval

	if attempt < 0 || initialInterval <= 0 || maxInterval <= 0 {
		return 0
	}

	backoff := initialInterval

	if backoff > maxInterval {
		backoff = maxInterval
	}

	// Calculate exponential backoff without integer overflow.
	for i := 0; i < attempt && backoff < maxInterval; i++ {
		if backoff > maxInterval/2 {
			backoff = maxInterval
		} else {
			backoff *= 2
		}
	}

	// Apply up to 10% jitter while preventing duration overflow.
	const maxDuration = time.Duration(1<<63 - 1)

	maxJitter := backoff / 10
	remaining := maxDuration - backoff

	if maxJitter > remaining {
		maxJitter = remaining
	}

	jitter := time.Duration(
		rand.Int63n(int64(maxJitter) + 1),
	)

	return backoff + jitter
}

func isIdempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete, http.MethodTrace:
		return true
	default:
		return false
	}
}
