package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type middlewareTestRateLimiter struct {
	allowed   bool
	remaining int
	err       error

	calls  int
	key    string
	limit  int
	window time.Duration
}

func (l *middlewareTestRateLimiter) Allow(
	ctx context.Context,
	key string,
	limit int,
	window time.Duration,
) (bool, int, error) {
	l.calls++
	l.key = key
	l.limit = limit
	l.window = window

	return l.allowed, l.remaining, l.err
}

func (l *middlewareTestRateLimiter) Close() error {
	return nil
}

func TestRateLimit_BypassesWhenLimiterIsNil(t *testing.T) {
	called := false

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	})

	handler := RateLimit(nil, 5, time.Second)(next)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	handler.ServeHTTP(recorder, req)

	if !called {
		t.Fatal("expected next handler to be called")
	}

	if recorder.Code != http.StatusNoContent {
		t.Fatalf("expected status 204, got %d", recorder.Code)
	}
}

func TestRateLimit_BypassesWhenLimitIsNonPositive(t *testing.T) {
	tests := []struct {
		name  string
		limit int
	}{
		{
			name:  "zero limit",
			limit: 0,
		},
		{
			name:  "negative limit",
			limit: -1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limiter := &middlewareTestRateLimiter{
				allowed: false,
			}

			called := false

			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			})

			handler := RateLimit(limiter, tt.limit, time.Second)(next)

			recorder := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/test", nil)

			handler.ServeHTTP(recorder, req)

			if !called {
				t.Fatal("expected next handler to be called")
			}

			if limiter.calls != 0 {
				t.Errorf("expected limiter not to be called, got %d calls", limiter.calls)
			}

			if recorder.Code != http.StatusNoContent {
				t.Errorf("expected status 204, got %d", recorder.Code)
			}
		})
	}
}

func TestRateLimit_AllowsRequestAndSetsHeaders(t *testing.T) {
	limiter := &middlewareTestRateLimiter{
		allowed:   true,
		remaining: 4,
	}

	var nextCalled bool

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusNoContent)
	})

	const limit = 5
	const window = 10 * time.Second

	handler := RateLimit(limiter, limit, window)(next)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.RemoteAddr = "203.0.113.10:4321"

	handler.ServeHTTP(recorder, req)

	if !nextCalled {
		t.Fatal("expected next handler to be called")
	}

	if recorder.Code != http.StatusNoContent {
		t.Fatalf("expected status 204, got %d", recorder.Code)
	}

	if limiter.calls != 1 {
		t.Fatalf("expected 1 limiter call, got %d", limiter.calls)
	}

	if !strings.HasPrefix(limiter.key, "ip:") {
		t.Errorf("expected IP-based limiter key, got %q", limiter.key)
	}

	if limiter.limit != limit {
		t.Errorf("expected limit %d, got %d", limit, limiter.limit)
	}

	if limiter.window != window {
		t.Errorf("expected window %v, got %v", window, limiter.window)
	}

	if got := recorder.Header().Get("X-RateLimit-Limit"); got != "5" {
		t.Errorf("expected X-RateLimit-Limit 5, got %q", got)
	}

	if got := recorder.Header().Get("X-RateLimit-Remaining"); got != "4" {
		t.Errorf("expected X-RateLimit-Remaining 4, got %q", got)
	}
}

func TestRateLimit_RejectsExceededRequest(t *testing.T) {
	limiter := &middlewareTestRateLimiter{
		allowed:   false,
		remaining: 0,
	}

	var nextCalled bool

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
	})

	const limit = 2
	const window = 5 * time.Second

	handler := RateLimit(limiter, limit, window)(next)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/users", nil)

	handler.ServeHTTP(recorder, req)

	if nextCalled {
		t.Fatal("next handler should not be called when rate limit is exceeded")
	}

	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf(
			"expected status 429, got %d",
			recorder.Code,
		)
	}

	if got := recorder.Header().Get("X-RateLimit-Limit"); got != "2" {
		t.Errorf("expected X-RateLimit-Limit 2, got %q", got)
	}

	if got := recorder.Header().Get("X-RateLimit-Remaining"); got != "0" {
		t.Errorf("expected X-RateLimit-Remaining 0, got %q", got)
	}

	// 1 token requires 5/2 = 2.5 seconds, rounded up to 3.
	if got := recorder.Header().Get("Retry-After"); got != "3" {
		t.Errorf("expected Retry-After 3, got %q", got)
	}

	if contentType := recorder.Header().Get("Content-Type"); !strings.Contains(
		contentType,
		"application/json",
	) {
		t.Errorf("expected JSON content type, got %q", contentType)
	}

	if !strings.Contains(
		recorder.Body.String(),
		"Rate limit exceeded",
	) {
		t.Errorf(
			"expected rate limit error response, got %q",
			recorder.Body.String(),
		)
	}
}

func TestRateLimit_FailsOpenOnLimiterError(t *testing.T) {
	limiter := &middlewareTestRateLimiter{
		allowed: false,
		err:     errors.New("Redis connection failed"),
	}

	var nextCalled bool

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
	})

	handler := RateLimit(limiter, 5, time.Second)(next)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	handler.ServeHTTP(recorder, req)

	if !nextCalled {
		t.Fatal("expected request to pass through on limiter error")
	}

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", recorder.Code)
	}

	if limiter.calls != 1 {
		t.Errorf("expected 1 limiter call, got %d", limiter.calls)
	}

	if got := recorder.Header().Get("X-RateLimit-Limit"); got != "" {
		t.Errorf("expected no rate limit headers on limiter error, got %q", got)
	}

	if got := recorder.Header().Get("Retry-After"); got != "" {
		t.Errorf("expected no Retry-After header, got %q", got)
	}
}

func TestRateLimit_EnforcesMinimumRetryAfter(t *testing.T) {
	tests := []struct {
		name   string
		window time.Duration
	}{
		{
			name:   "zero window",
			window: 0,
		},
		{
			name:   "negative window",
			window: -time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limiter := &middlewareTestRateLimiter{
				allowed:   false,
				remaining: 0,
			}

			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Error("next handler should not be called")
			})

			handler := RateLimit(limiter, 5, tt.window)(next)

			recorder := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/test", nil)

			handler.ServeHTTP(recorder, req)

			if recorder.Code != http.StatusTooManyRequests {
				t.Fatalf(
					"expected status 429, got %d",
					recorder.Code,
				)
			}

			if got := recorder.Header().Get("Retry-After"); got != "1" {
				t.Errorf(
					"expected Retry-After 1, got %q",
					got,
				)
			}
		})
	}
}
