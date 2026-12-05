package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"janusgate/internal/auth"
	"janusgate/internal/config"
	"janusgate/internal/middleware"
)

type routerTestRateLimiter struct {
	allowed   bool
	remaining int
	err       error

	calls      int
	lastKey    string
	lastLimit  int
	lastWindow time.Duration
}

func (l *routerTestRateLimiter) Allow(
	ctx context.Context,
	key string,
	limit int,
	window time.Duration,
) (bool, int, error) {
	l.calls++
	l.lastKey = key
	l.lastLimit = limit
	l.lastWindow = window

	return l.allowed, l.remaining, l.err
}

func (l *routerTestRateLimiter) Close() error {
	return nil
}

type routerTestTokenManager struct {
	claims auth.Claims
}

func (m *routerTestTokenManager) ValidateToken(
	ctx context.Context,
	tokenStr string,
) (auth.Claims, error) {
	if tokenStr != "valid-token" {
		return auth.Claims{}, auth.ErrInvalidToken
	}

	return m.claims, nil
}

func (m *routerTestTokenManager) GenerateToken(
	ctx context.Context,
	userID string,
	username string,
	roles []string,
	duration time.Duration,
) (string, error) {
	return "valid-token", nil
}

func newRateLimitTestRoute(upstreamURL string) config.RouteConfig {
	route := newRouterTestRoute(
		"rate-limit-route",
		"/api",
		"prefix",
		upstreamURL,
	)

	route.RateLimit.Enabled = true
	route.RateLimit.RequestsPerSecond = 5

	return route
}

func newRateLimitTestRequest(
	path string,
) *http.Request {
	req := httptest.NewRequest(
		http.MethodGet,
		path,
		nil,
	)

	req.RemoteAddr = "203.0.113.10:4321"

	return req
}

func TestRouter_RateLimitRejectsExceededRequests(t *testing.T) {
	var upstreamCalls atomic.Int32

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			w.WriteHeader(http.StatusOK)
		}),
	)
	defer server.Close()

	route := newRateLimitTestRoute(server.URL)

	limiter := &routerTestRateLimiter{
		allowed:   false,
		remaining: 0,
	}

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		nil,
		limiter,
	)

	req := newRateLimitTestRequest("/api/users")
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf(
			"expected status 429, got %d",
			recorder.Code,
		)
	}

	if limiter.calls != 1 {
		t.Errorf(
			"expected 1 limiter call, got %d",
			limiter.calls,
		)
	}

	if limiter.lastKey != "ip:203.0.113.10" {
		t.Errorf(
			"expected limiter key %q, got %q",
			"ip:203.0.113.10",
			limiter.lastKey,
		)
	}

	if limiter.lastLimit != 5 {
		t.Errorf(
			"expected limit 5, got %d",
			limiter.lastLimit,
		)
	}

	if limiter.lastWindow != time.Second {
		t.Errorf(
			"expected window 1s, got %v",
			limiter.lastWindow,
		)
	}

	if recorder.Header().Get("X-RateLimit-Limit") != "5" {
		t.Errorf(
			"expected X-RateLimit-Limit 5, got %q",
			recorder.Header().Get("X-RateLimit-Limit"),
		)
	}

	if recorder.Header().Get("X-RateLimit-Remaining") != "0" {
		t.Errorf(
			"expected X-RateLimit-Remaining 0, got %q",
			recorder.Header().Get("X-RateLimit-Remaining"),
		)
	}

	if recorder.Header().Get("Retry-After") != "1" {
		t.Errorf(
			"expected Retry-After 1, got %q",
			recorder.Header().Get("Retry-After"),
		)
	}

	var response middleware.APIErrorResponse

	if err := json.Unmarshal(
		recorder.Body.Bytes(),
		&response,
	); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if response.Code != http.StatusTooManyRequests {
		t.Errorf(
			"expected response code 429, got %d",
			response.Code,
		)
	}

	if response.Error != "Too Many Requests" {
		t.Errorf(
			"expected Too Many Requests, got %q",
			response.Error,
		)
	}

	if response.Path != "/api/users" {
		t.Errorf(
			"expected path /api/users, got %q",
			response.Path,
		)
	}

	if upstreamCalls.Load() != 0 {
		t.Errorf(
			"expected no upstream calls, got %d",
			upstreamCalls.Load(),
		)
	}
}

func TestRouter_RateLimitAllowsRequests(t *testing.T) {
	var upstreamCalls atomic.Int32

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			_, _ = w.Write([]byte("allowed"))
		}),
	)
	defer server.Close()

	route := newRateLimitTestRoute(server.URL)

	limiter := &routerTestRateLimiter{
		allowed:   true,
		remaining: 4,
	}

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		nil,
		limiter,
	)

	req := newRateLimitTestRequest("/api/users")
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf(
			"expected status 200, got %d",
			recorder.Code,
		)
	}

	if strings.TrimSpace(recorder.Body.String()) != "allowed" {
		t.Errorf(
			"expected body allowed, got %q",
			recorder.Body.String(),
		)
	}

	if limiter.calls != 1 {
		t.Errorf(
			"expected 1 limiter call, got %d",
			limiter.calls,
		)
	}

	if recorder.Header().Get("X-RateLimit-Limit") != "5" {
		t.Error("expected X-RateLimit-Limit header")
	}

	if recorder.Header().Get("X-RateLimit-Remaining") != "4" {
		t.Error("expected X-RateLimit-Remaining header")
	}

	if upstreamCalls.Load() != 1 {
		t.Errorf(
			"expected 1 upstream call, got %d",
			upstreamCalls.Load(),
		)
	}
}

func TestRouter_RateLimitFailsOpenOnLimiterError(t *testing.T) {
	var upstreamCalls atomic.Int32

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			_, _ = w.Write([]byte("fail-open"))
		}),
	)
	defer server.Close()

	route := newRateLimitTestRoute(server.URL)

	limiter := &routerTestRateLimiter{
		allowed: false,
		err:     errors.New("Redis connection failed"),
	}

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		nil,
		limiter,
	)

	req := newRateLimitTestRequest("/api/users")
	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf(
			"expected status 200 with fail-open, got %d",
			recorder.Code,
		)
	}

	if strings.TrimSpace(recorder.Body.String()) != "fail-open" {
		t.Errorf(
			"expected body fail-open, got %q",
			recorder.Body.String(),
		)
	}

	if limiter.calls != 1 {
		t.Errorf(
			"expected 1 limiter call, got %d",
			limiter.calls,
		)
	}

	if upstreamCalls.Load() != 1 {
		t.Errorf(
			"expected 1 upstream call, got %d",
			upstreamCalls.Load(),
		)
	}
}

func TestRouter_RateLimitRunsBeforeAuthentication(t *testing.T) {
	var upstreamUserID string

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamUserID = r.Header.Get("X-User-Id")
			w.WriteHeader(http.StatusNoContent)
		}),
	)
	defer server.Close()

	route := newRateLimitTestRoute(server.URL)
	route.RequiresAuth = true

	tokenManager := &routerTestTokenManager{
		claims: auth.Claims{
			UserID:   "authenticated-user",
			Username: "test-user",
			Roles:    []string{"user"},
		},
	}

	limiter := &routerTestRateLimiter{
		allowed:   true,
		remaining: 4,
	}

	router := NewRouter(
		[]config.RouteConfig{route},
		tokenManager,
		nil,
		limiter,
	)

	req := newRateLimitTestRequest("/api/users")

	req.Header.Set(
		"X-Forwarded-For",
		"198.51.100.10, 203.0.113.20",
	)

	req.Header.Set(
		middleware.HeaderAuthorization,
		"Bearer valid-token",
	)

	recorder := httptest.NewRecorder()

	router.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusNoContent {
		t.Fatalf(
			"expected status 204, got %d",
			recorder.Code,
		)
	}

	if limiter.calls != 1 {
		t.Errorf(
			"expected 1 limiter call, got %d",
			limiter.calls,
		)
	}

	// Rate Limit executes before Authentication,
	// so the limiter must use the client IP.
	expectedKey := "ip:198.51.100.10"

	if limiter.lastKey != expectedKey {
		t.Errorf(
			"expected limiter key %q, got %q",
			expectedKey,
			limiter.lastKey,
		)
	}

	// Authentication must subsequently populate the trusted identity.
	if upstreamUserID != "authenticated-user" {
		t.Errorf(
			"expected authenticated user ID, got %q",
			upstreamUserID,
		)
	}
}

func TestRouter_RateLimitDisabledDoesNotCallLimiter(t *testing.T) {
	var upstreamCalls atomic.Int32

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamCalls.Add(1)
			w.WriteHeader(http.StatusOK)
		}),
	)
	defer server.Close()

	route := newRouterTestRoute(
		"public-route",
		"/api",
		"prefix",
		server.URL,
	)

	route.RateLimit.Enabled = false

	limiter := &routerTestRateLimiter{
		allowed:   false,
		remaining: 0,
	}

	router := NewRouter(
		[]config.RouteConfig{route},
		nil,
		nil,
		limiter,
	)

	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/api/users",
	)

	if recorder.Code != http.StatusOK {
		t.Errorf(
			"expected status 200, got %d",
			recorder.Code,
		)
	}

	if limiter.calls != 0 {
		t.Errorf(
			"expected limiter not to be called, got %d calls",
			limiter.calls,
		)
	}

	if upstreamCalls.Load() != 1 {
		t.Errorf(
			"expected 1 upstream call, got %d",
			upstreamCalls.Load(),
		)
	}
}

func TestRouter_RateLimitSkipsNonPositiveRequestsPerSecond(t *testing.T) {
	tests := []struct {
		name  string
		limit int
	}{
		{
			name:  "zero",
			limit: 0,
		},
		{
			name:  "negative",
			limit: -1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var upstreamCalls atomic.Int32

			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					upstreamCalls.Add(1)
					w.WriteHeader(http.StatusOK)
				}),
			)
			defer server.Close()

			route := newRateLimitTestRoute(server.URL)
			route.RateLimit.Enabled = true
			route.RateLimit.RequestsPerSecond = tt.limit

			limiter := &routerTestRateLimiter{
				allowed: false,
			}

			router := NewRouter(
				[]config.RouteConfig{route},
				nil,
				nil,
				limiter,
			)

			recorder := httptest.NewRecorder()
			req := newRateLimitTestRequest("/api/users")

			router.ServeHTTP(recorder, req)

			if recorder.Code != http.StatusOK {
				t.Fatalf(
					"expected status 200, got %d",
					recorder.Code,
				)
			}

			if limiter.calls != 0 {
				t.Errorf(
					"expected limiter not to be called, got %d calls",
					limiter.calls,
				)
			}

			if upstreamCalls.Load() != 1 {
				t.Errorf(
					"expected 1 upstream call, got %d",
					upstreamCalls.Load(),
				)
			}
		})
	}
}
