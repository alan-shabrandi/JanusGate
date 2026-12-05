package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"janusgate/internal/circuitbreaker"
	"janusgate/internal/config"
)

type retryRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f retryRoundTripperFunc) RoundTrip(
	req *http.Request,
) (*http.Response, error) {
	return f(req)
}

type retryTrackingBody struct {
	reader *strings.Reader
	closed bool
}

func (b *retryTrackingBody) Read(p []byte) (int, error) {
	return b.reader.Read(p)
}

func (b *retryTrackingBody) Close() error {
	b.closed = true
	return nil
}

func newRetryTestResponse(
	req *http.Request,
	statusCode int,
	body io.ReadCloser,
) *http.Response {
	if body == nil {
		body = io.NopCloser(strings.NewReader("upstream response"))
	}

	return &http.Response{
		StatusCode: statusCode,
		Header:     make(http.Header),
		Body:       body,
		Request:    req,
	}
}

func TestRetryTransport_RetriesTransportError(t *testing.T) {
	var calls int

	upstreamErr := errors.New("connection refused")

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++

			if calls == 1 {
				return nil, upstreamErr
			}

			return newRetryTestResponse(
				req,
				http.StatusOK,
				nil,
			), nil
		},
	)

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts:        2,
		InitialInterval: 0,
		MaxInterval:     time.Second,
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	)

	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected response, got nil")
	}

	defer func() {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("failed to close response body: %v", closeErr)
			}
		}
	}()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected status 200, got %d", resp.StatusCode)
	}

	if calls != 2 {
		t.Errorf("expected 2 attempts, got %d", calls)
	}
}

func TestRetryTransport_Retries5xxAndClosesPreviousResponse(t *testing.T) {
	var calls int

	firstBody := &retryTrackingBody{
		reader: strings.NewReader("server error"),
	}

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++

			if calls == 1 {
				return newRetryTestResponse(
					req,
					http.StatusServiceUnavailable,
					firstBody,
				), nil
			}

			return newRetryTestResponse(
				req,
				http.StatusOK,
				nil,
			), nil
		},
	)

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts:        1,
		InitialInterval: 0,
		MaxInterval:     time.Second,
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	)

	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected response, got nil")
	}

	defer func() {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("failed to close response body: %v", closeErr)
			}
		}
	}()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected status 200, got %d", resp.StatusCode)
	}

	if !firstBody.closed {
		t.Error("expected previous response body to be closed")
	}

	if calls != 2 {
		t.Errorf("expected 2 attempts, got %d", calls)
	}
}

func TestRetryTransport_DoesNotRetryNonIdempotentMethods(t *testing.T) {
	tests := []struct {
		name   string
		method string
	}{
		{
			name:   "POST",
			method: http.MethodPost,
		},
		{
			name:   "PATCH",
			method: http.MethodPatch,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls int

			next := retryRoundTripperFunc(
				func(req *http.Request) (*http.Response, error) {
					calls++

					return newRetryTestResponse(
						req,
						http.StatusInternalServerError,
						nil,
					), nil
				},
			)

			transport := NewRetryTransport(next, config.RetryConfig{
				Attempts:        3,
				InitialInterval: 0,
				MaxInterval:     time.Second,
			})

			req := httptest.NewRequest(
				tt.method,
				"http://example.com/users",
				nil,
			)

			resp, err := transport.RoundTrip(req)

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if resp == nil {
				t.Fatal("expected response, got nil")
			}

			defer func() {
				if resp.Body != nil {
					if closeErr := resp.Body.Close(); closeErr != nil {
						t.Errorf("failed to close response body: %v", closeErr)
					}
				}
			}()

			if resp.StatusCode != http.StatusInternalServerError {
				t.Errorf(
					"expected status 500, got %d",
					resp.StatusCode,
				)
			}

			if calls != 1 {
				t.Errorf("expected 1 attempt, got %d", calls)
			}
		})
	}
}

func TestRetryTransport_DoesNotRetryWhenCircuitIsOpen(t *testing.T) {
	var calls int

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++
			return nil, circuitbreaker.ErrCircuitOpen
		},
	)

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts:        3,
		InitialInterval: 0,
		MaxInterval:     time.Second,
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	)

	resp, err := transport.RoundTrip(req)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Errorf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, circuitbreaker.ErrCircuitOpen) {
		t.Errorf("expected ErrCircuitOpen, got %v", err)
	}

	if calls != 1 {
		t.Errorf("expected 1 attempt, got %d", calls)
	}
}

func TestRetryTransport_DoesNotRetryNonReplayableBody(t *testing.T) {
	var calls int

	upstreamErr := errors.New("connection reset")

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++
			return nil, upstreamErr
		},
	)

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts:        3,
		InitialInterval: 0,
		MaxInterval:     time.Second,
	})

	req := httptest.NewRequest(
		http.MethodPost,
		"http://example.com/users",
		nil,
	)

	req.Body = io.NopCloser(strings.NewReader("payload"))
	req.GetBody = nil

	resp, err := transport.RoundTrip(req)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Errorf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, upstreamErr) {
		t.Errorf("expected upstream error, got %v", err)
	}

	if calls != 1 {
		t.Errorf("expected 1 attempt, got %d", calls)
	}
}

func TestRetryTransport_ReplaysRequestBody(t *testing.T) {
	var calls int
	var receivedBodies []string

	upstreamErr := errors.New("temporary upstream failure")

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++

			body, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}

			receivedBodies = append(receivedBodies, string(body))

			if calls == 1 {
				return nil, upstreamErr
			}

			return newRetryTestResponse(
				req,
				http.StatusOK,
				nil,
			), nil
		},
	)

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts:        1,
		InitialInterval: 0,
		MaxInterval:     time.Second,
	})

	req, err := http.NewRequest(
		http.MethodPut,
		"http://example.com/users",
		strings.NewReader("test-payload"),
	)

	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}

	if req.GetBody == nil {
		t.Fatal("expected GetBody to be available")
	}

	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected response, got nil")
	}

	defer func() {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("failed to close response body: %v", closeErr)
			}
		}
	}()

	if calls != 2 {
		t.Errorf("expected 2 attempts, got %d", calls)
	}

	if len(receivedBodies) != 2 {
		t.Fatalf(
			"expected 2 received bodies, got %d",
			len(receivedBodies),
		)
	}

	for i, body := range receivedBodies {
		if body != "test-payload" {
			t.Errorf(
				"attempt %d: expected payload %q, got %q",
				i+1,
				"test-payload",
				body,
			)
		}
	}
}

func TestRetryTransport_StopsWhenContextIsCanceled(t *testing.T) {
	var calls int

	upstreamErr := errors.New("temporary failure")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++
			cancel()
			return nil, upstreamErr
		},
	)

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts:        3,
		InitialInterval: time.Second,
		MaxInterval:     2 * time.Second,
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	).WithContext(ctx)

	resp, err := transport.RoundTrip(req)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Errorf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled, got %v", err)
	}

	if calls != 1 {
		t.Errorf("expected 1 attempt, got %d", calls)
	}
}

func TestRetryTransport_DoesNotRetryWhenAttemptsIsZero(t *testing.T) {
	var calls int

	upstreamErr := errors.New("upstream unavailable")

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++
			return nil, upstreamErr
		},
	)

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts: 0,
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	)

	resp, err := transport.RoundTrip(req)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Errorf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, upstreamErr) {
		t.Errorf("expected upstream error, got %v", err)
	}

	if calls != 1 {
		t.Errorf("expected 1 attempt, got %d", calls)
	}
}

func TestRetryTransport_GetBodyError(t *testing.T) {
	var calls int

	getBodyErr := errors.New("failed to recreate request body")

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++
			return newRetryTestResponse(req, http.StatusOK, nil), nil
		},
	)

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts: 1,
	})

	req := httptest.NewRequest(
		http.MethodPut,
		"http://example.com/users",
		nil,
	)

	req.Body = io.NopCloser(strings.NewReader("payload"))
	req.GetBody = func() (io.ReadCloser, error) {
		return nil, getBodyErr
	}

	resp, err := transport.RoundTrip(req)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Errorf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, getBodyErr) {
		t.Errorf("expected GetBody error, got %v", err)
	}

	if calls != 0 {
		t.Errorf("expected no upstream calls, got %d", calls)
	}
}

func TestIsIdempotent(t *testing.T) {
	tests := []struct {
		method string
		want   bool
	}{
		{method: http.MethodGet, want: true},
		{method: http.MethodHead, want: true},
		{method: http.MethodOptions, want: true},
		{method: http.MethodPut, want: true},
		{method: http.MethodDelete, want: true},
		{method: http.MethodTrace, want: true},
		{method: http.MethodPost, want: false},
		{method: http.MethodPatch, want: false},
		{method: "CUSTOM", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			got := isIdempotent(tt.method)

			if got != tt.want {
				t.Errorf(
					"isIdempotent(%q) = %v, want %v",
					tt.method,
					got,
					tt.want,
				)
			}
		})
	}
}

func TestRetryTransport_StopsAfterConfiguredAttemptsOnTransportError(t *testing.T) {
	const maxRetries = 2

	var calls int

	upstreamErr := errors.New("upstream unavailable")

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++
			return nil, upstreamErr
		},
	)

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts:        maxRetries,
		InitialInterval: 0,
		MaxInterval:     time.Second,
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	)

	resp, err := transport.RoundTrip(req)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Errorf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, upstreamErr) {
		t.Errorf("expected upstream error, got %v", err)
	}

	expectedCalls := maxRetries + 1

	if calls != expectedCalls {
		t.Errorf(
			"expected %d total attempts, got %d",
			expectedCalls,
			calls,
		)
	}
}

func TestRetryTransport_StopsAfterConfiguredAttemptsOn5xx(t *testing.T) {
	const maxRetries = 2

	var calls int
	var bodies []*retryTrackingBody

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++

			body := &retryTrackingBody{
				reader: strings.NewReader("upstream error"),
			}

			bodies = append(bodies, body)

			return newRetryTestResponse(
				req,
				http.StatusServiceUnavailable,
				body,
			), nil
		},
	)

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts:        maxRetries,
		InitialInterval: 0,
		MaxInterval:     time.Second,
	})

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	)

	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected final response, got nil")
	}

	defer func() {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("failed to close final response body: %v", closeErr)
			}
		}
	}()

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf(
			"expected status 503, got %d",
			resp.StatusCode,
		)
	}

	if calls != maxRetries+1 {
		t.Errorf(
			"expected %d attempts, got %d",
			maxRetries+1,
			calls,
		)
	}

	if len(bodies) != maxRetries+1 {
		t.Fatalf(
			"expected %d response bodies, got %d",
			maxRetries+1,
			len(bodies),
		)
	}

	for i := 0; i < maxRetries; i++ {
		if !bodies[i].closed {
			t.Errorf("response body of attempt %d was not closed", i+1)
		}
	}

	if bodies[maxRetries].closed {
		t.Error("final response body must remain open for the caller")
	}
}

func TestRetryTransport_DoesNotRetryNon5xxResponses(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
	}{
		{
			name:       "Moved Permanently",
			statusCode: http.StatusMovedPermanently,
		},
		{
			name:       "Bad Request",
			statusCode: http.StatusBadRequest,
		},
		{
			name:       "Not Found",
			statusCode: http.StatusNotFound,
		},
		{
			name:       "Too Many Requests",
			statusCode: http.StatusTooManyRequests,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls int

			next := retryRoundTripperFunc(
				func(req *http.Request) (*http.Response, error) {
					calls++

					return newRetryTestResponse(
						req,
						tt.statusCode,
						nil,
					), nil
				},
			)

			transport := NewRetryTransport(next, config.RetryConfig{
				Attempts:        3,
				InitialInterval: 0,
				MaxInterval:     time.Second,
			})

			req := httptest.NewRequest(
				http.MethodGet,
				"http://example.com/users",
				nil,
			)

			resp, err := transport.RoundTrip(req)

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if resp == nil {
				t.Fatal("expected response, got nil")
			}

			if resp.StatusCode != tt.statusCode {
				t.Errorf(
					"expected status %d, got %d",
					tt.statusCode,
					resp.StatusCode,
				)
			}

			if calls != 1 {
				t.Errorf("expected 1 attempt, got %d", calls)
			}

			if resp.Body != nil {
				if closeErr := resp.Body.Close(); closeErr != nil {
					t.Errorf("failed to close response body: %v", closeErr)
				}
			}
		})
	}
}

func TestRetryTransport_CalculateBackoffUsesExponentialGrowthAndJitter(t *testing.T) {
	initialInterval := 100 * time.Millisecond
	maxInterval := 800 * time.Millisecond

	transport := &RetryTransport{
		config: config.RetryConfig{
			InitialInterval: initialInterval,
			MaxInterval:     maxInterval,
		},
	}

	tests := []struct {
		name         string
		attempt      int
		expectedBase time.Duration
	}{
		{
			name:         "first attempt",
			attempt:      0,
			expectedBase: 100 * time.Millisecond,
		},
		{
			name:         "second attempt",
			attempt:      1,
			expectedBase: 200 * time.Millisecond,
		},
		{
			name:         "third attempt",
			attempt:      2,
			expectedBase: 400 * time.Millisecond,
		},
		{
			name:         "fourth attempt",
			attempt:      3,
			expectedBase: 800 * time.Millisecond,
		},
		{
			name:         "interval is capped",
			attempt:      4,
			expectedBase: 800 * time.Millisecond,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for i := 0; i < 100; i++ {
				got := transport.calculateBackoff(tt.attempt)

				minExpected := tt.expectedBase
				maxExpected := tt.expectedBase +
					tt.expectedBase/10

				if got < minExpected || got > maxExpected {
					t.Fatalf(
						"attempt %d: expected duration between %v and %v, got %v",
						tt.attempt,
						minExpected,
						maxExpected,
						got,
					)
				}
			}
		})
	}
}

func TestRetryTransport_CalculateBackoffCapsBaseIntervalBeforeJitter(t *testing.T) {
	maxInterval := 250 * time.Millisecond

	transport := &RetryTransport{
		config: config.RetryConfig{
			InitialInterval: 500 * time.Millisecond,
			MaxInterval:     maxInterval,
		},
	}

	for i := 0; i < 100; i++ {
		got := transport.calculateBackoff(0)

		maxExpected := maxInterval + maxInterval/10

		if got < maxInterval || got > maxExpected {
			t.Errorf(
				"expected duration between %v and %v, got %v",
				maxInterval,
				maxExpected,
				got,
			)
		}
	}
}

func TestRetryTransport_CalculateBackoffZeroInitialInterval(t *testing.T) {
	transport := &RetryTransport{
		config: config.RetryConfig{
			InitialInterval: 0,
			MaxInterval:     time.Second,
		},
	}

	for attempt := 0; attempt < 5; attempt++ {
		got := transport.calculateBackoff(attempt)

		if got != 0 {
			t.Errorf(
				"attempt %d: expected zero backoff, got %v",
				attempt,
				got,
			)
		}
	}
}

func TestRetryTransport_CalculateBackoffDoesNotOverflow(t *testing.T) {
	transport := &RetryTransport{
		config: config.RetryConfig{
			InitialInterval: 100 * time.Millisecond,
			MaxInterval:     800 * time.Millisecond,
		},
	}

	for i := 0; i < 10; i++ {
		got := transport.calculateBackoff(100)

		minExpected := 800 * time.Millisecond
		maxExpected := 880 * time.Millisecond

		if got < minExpected || got > maxExpected {
			t.Errorf(
				"expected backoff between %v and %v for large attempt, got %v",
				minExpected,
				maxExpected,
				got,
			)
		}
	}
}

func TestRetryTransport_ClosesOriginalRequestBody(t *testing.T) {
	var calls int

	originalBody := &retryTrackingBody{
		reader: strings.NewReader("test-payload"),
	}

	var replayBodies []*retryTrackingBody

	upstreamErr := errors.New("temporary upstream failure")

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++

			defer func() {
				_ = req.Body.Close()
			}()

			body, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}

			if string(body) != "test-payload" {
				return nil, errors.New("unexpected request body")
			}

			if calls == 1 {
				return nil, upstreamErr
			}

			return newRetryTestResponse(
				req,
				http.StatusOK,
				nil,
			), nil
		},
	)

	req := httptest.NewRequest(
		http.MethodPut,
		"http://example.com/users",
		nil,
	)

	req.Body = originalBody
	req.ContentLength = int64(len("test-payload"))

	req.GetBody = func() (io.ReadCloser, error) {
		body := &retryTrackingBody{
			reader: strings.NewReader("test-payload"),
		}

		replayBodies = append(replayBodies, body)

		return body, nil
	}

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts:        1,
		InitialInterval: 0,
		MaxInterval:     time.Second,
	})

	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected response, got nil")
	}

	defer func() {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("failed to close response body: %v", closeErr)
			}
		}
	}()

	if calls != 2 {
		t.Errorf("expected 2 attempts, got %d", calls)
	}

	if !originalBody.closed {
		t.Error("original request body was not closed")
	}

	if len(replayBodies) != 2 {
		t.Fatalf("expected 2 replay bodies, got %d", len(replayBodies))
	}

	for i, body := range replayBodies {
		if !body.closed {
			t.Errorf("replay body %d was not closed", i+1)
		}
	}
}

func TestRetryTransport_NilBaseUsesDefaultTransport(t *testing.T) {
	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
	)
	defer server.Close()

	transport := NewRetryTransport(nil, config.RetryConfig{
		Attempts: 0,
	})

	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}

	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected response, got nil")
	}

	defer func() {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("failed to close response body: %v", closeErr)
			}
		}
	}()

	if resp.StatusCode != http.StatusNoContent {
		t.Errorf(
			"expected status %d, got %d",
			http.StatusNoContent,
			resp.StatusCode,
		)
	}
}

func TestRetryTransport_ClosesOriginalBodyWhenGetBodyFails(t *testing.T) {
	originalBody := &retryTrackingBody{
		reader: strings.NewReader("test-payload"),
	}

	getBodyErr := errors.New("cannot recreate request body")

	var calls int

	next := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++
			return newRetryTestResponse(req, http.StatusOK, nil), nil
		},
	)

	req := httptest.NewRequest(
		http.MethodPut,
		"http://example.com/users",
		nil,
	)

	req.Body = originalBody
	req.GetBody = func() (io.ReadCloser, error) {
		return nil, getBodyErr
	}

	transport := NewRetryTransport(next, config.RetryConfig{
		Attempts: 1,
	})

	resp, err := transport.RoundTrip(req)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf("failed to close unexpected response body: %v", closeErr)
			}
		}

		t.Errorf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, getBodyErr) {
		t.Errorf("expected GetBody error, got %v", err)
	}

	if !originalBody.closed {
		t.Error("original request body was not closed")
	}

	if calls != 0 {
		t.Errorf("expected no upstream calls, got %d", calls)
	}
}

func TestRetryTransport_CalculateBackoffReturnsZeroForInvalidInputs(t *testing.T) {
	tests := []struct {
		name    string
		attempt int
		initial time.Duration
		max     time.Duration
	}{
		{
			name:    "negative attempt",
			attempt: -1,
			initial: 100 * time.Millisecond,
			max:     time.Second,
		},
		{
			name:    "zero initial interval",
			attempt: 1,
			initial: 0,
			max:     time.Second,
		},
		{
			name:    "negative initial interval",
			attempt: 1,
			initial: -100 * time.Millisecond,
			max:     time.Second,
		},
		{
			name:    "zero maximum interval",
			attempt: 1,
			initial: 100 * time.Millisecond,
			max:     0,
		},
		{
			name:    "negative maximum interval",
			attempt: 1,
			initial: 100 * time.Millisecond,
			max:     -time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &RetryTransport{
				config: config.RetryConfig{
					InitialInterval: tt.initial,
					MaxInterval:     tt.max,
				},
			}

			got := transport.calculateBackoff(tt.attempt)

			if got != 0 {
				t.Errorf("expected zero backoff, got %v", got)
			}
		})
	}
}
