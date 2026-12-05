package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"janusgate/internal/auth"
)

func TestRateLimit_UsesAuthenticatedUserID(t *testing.T) {
	limiter := &middlewareTestRateLimiter{
		allowed:   true,
		remaining: 4,
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	handler := RateLimit(limiter, 5, time.Second)(next)

	req := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	req.RemoteAddr = "203.0.113.10:4321"

	claims := auth.Claims{
		UserID: "user-42",
	}

	ctx := auth.InjectClaims(req.Context(), claims)
	req = req.WithContext(ctx)

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusNoContent {
		t.Fatalf("expected status 204, got %d", recorder.Code)
	}

	if limiter.calls != 1 {
		t.Fatalf("expected 1 limiter call, got %d", limiter.calls)
	}

	expectedKey := "user:user-42"

	if limiter.key != expectedKey {
		t.Errorf(
			"expected limiter key %q, got %q",
			expectedKey,
			limiter.key,
		)
	}

	if limiter.key == "ip:203.0.113.10" {
		t.Error("authenticated user should be rate limited by user ID, not IP")
	}
}
