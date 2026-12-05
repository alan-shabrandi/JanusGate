package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTimeout_NonPositivePassesThrough(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
	}{
		{
			name:    "zero timeout",
			timeout: 0,
		},
		{
			name:    "negative timeout",
			timeout: -time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			recorder := httptest.NewRecorder()

			called := false
			originalRequestPassed := false

			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				originalRequestPassed = r == req

				if _, ok := r.Context().Deadline(); ok {
					t.Error("expected no deadline")
				}

				w.WriteHeader(http.StatusNoContent)
			})

			Timeout(tt.timeout)(next).ServeHTTP(recorder, req)

			if !called {
				t.Fatal("expected next handler to be called")
			}

			if !originalRequestPassed {
				t.Error("expected original request to be passed unchanged")
			}

			if recorder.Code != http.StatusNoContent {
				t.Errorf("expected status 204, got %d", recorder.Code)
			}
		})
	}
}

func TestTimeout_AddsDeadlineAndCancelsContext(t *testing.T) {
	const timeout = 30 * time.Millisecond

	var deadlineReceived bool
	var contextErr error

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, deadlineReceived = r.Context().Deadline()

		// Wait until the timeout expires.
		<-r.Context().Done()

		contextErr = r.Context().Err()

		w.WriteHeader(http.StatusNoContent)
	})

	handler := Timeout(timeout)(next)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)

	handler.ServeHTTP(recorder, req)

	if !deadlineReceived {
		t.Fatal("expected request context to have a deadline")
	}

	if contextErr != context.DeadlineExceeded {
		t.Errorf(
			"expected context.DeadlineExceeded, got %v",
			contextErr,
		)
	}

	if recorder.Code != http.StatusNoContent {
		t.Errorf(
			"expected status 204, got %d",
			recorder.Code,
		)
	}
}

func TestTimeout_PropagatesParentCancellation(t *testing.T) {
	parentCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var contextErr error

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		contextErr = r.Context().Err()
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req = req.WithContext(parentCtx)

	recorder := httptest.NewRecorder()

	handler := Timeout(time.Hour)(next)

	// Cancel the parent context before executing the handler.
	cancel()

	handler.ServeHTTP(recorder, req)

	if contextErr != context.Canceled {
		t.Errorf(
			"expected context.Canceled, got %v",
			contextErr,
		)
	}
}
