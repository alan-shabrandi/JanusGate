package circuitbreaker

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newTestResponse(req *http.Request, statusCode int) *http.Response {
	return &http.Response{
		StatusCode: statusCode,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("upstream response")),
		Request:    req,
	}
}

func TestTransport_RoundTripPassesThroughNon5xxResponses(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
	}{
		{
			name:       "OK",
			statusCode: http.StatusOK,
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
			next := roundTripperFunc(
				func(req *http.Request) (*http.Response, error) {
					return newTestResponse(req, tt.statusCode), nil
				},
			)

			transport := NewTransport(Config{
				Name:               "test-circuit",
				MinRequestsToTrip:  1,
				FailureRatioToTrip: 1,
			}, next)

			for i := 0; i < 2; i++ {
				req := httptest.NewRequest(
					http.MethodGet,
					"http://example.com",
					nil,
				)

				resp, err := transport.RoundTrip(req)

				if err != nil {
					t.Fatalf(
						"call %d: unexpected error: %v",
						i,
						err,
					)
				}

				if resp == nil {
					t.Fatalf("call %d: expected response, got nil", i)
				}

				if resp.StatusCode != tt.statusCode {
					t.Errorf(
						"expected status %d, got %d",
						tt.statusCode,
						resp.StatusCode,
					)
				}

				if err := resp.Body.Close(); err != nil {
					t.Errorf(
						"call %d: failed to close response body: %v",
						i,
						err,
					)
				}
			}
		})
	}
}

func TestTransport_RoundTripServerErrorTripsCircuit(t *testing.T) {
	var calls int

	next := roundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++

			return newTestResponse(
				req,
				http.StatusInternalServerError,
			), nil
		},
	)

	transport := NewTransport(Config{
		Name:               "test-circuit",
		MinRequestsToTrip:  1,
		FailureRatioToTrip: 1,
	}, next)

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com",
		nil,
	)

	// The first 5xx response should be returned to the caller
	// without exposing a Go transport error.
	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("unexpected error for first 500 response: %v", err)
	}

	if resp == nil {
		t.Fatal("expected 500 response, got nil")
	}

	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf(
			"expected status 500, got %d",
			resp.StatusCode,
		)
	}

	if err := resp.Body.Close(); err != nil {
		t.Errorf("failed to close response body: %v", err)
	}

	// The first failure should have opened the circuit.
	// The next request must be rejected.
	req2 := httptest.NewRequest(
		http.MethodGet,
		"http://example.com",
		nil,
	)

	resp, err = transport.RoundTrip(req2)

	if resp != nil {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Errorf(
				"failed to close unexpected response body: %v",
				closeErr,
			)
		}

		t.Error("expected nil response when circuit is open")
	}

	if !errors.Is(err, ErrCircuitOpen) {
		t.Errorf(
			"expected ErrCircuitOpen, got %v",
			err,
		)
	}

	if calls != 1 {
		t.Errorf(
			"expected upstream to be called once, got %d calls",
			calls,
		)
	}
}

func TestTransport_RoundTripPropagatesTransportError(t *testing.T) {
	upstreamErr := errors.New("upstream connection failed")

	next := roundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			return nil, upstreamErr
		},
	)

	transport := NewTransport(Config{
		Name: "test-circuit",
	}, next)

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com",
		nil,
	)

	resp, err := transport.RoundTrip(req)

	if resp != nil {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Errorf(
				"failed to close unexpected response body: %v",
				closeErr,
			)
		}

		t.Errorf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, upstreamErr) {
		t.Errorf(
			"expected upstream error %v, got %v",
			upstreamErr,
			err,
		)
	}
}

func TestTransport_HalfOpenLimitsRequestsAndClosesAfterSuccess(t *testing.T) {
	const timeout = 40 * time.Millisecond

	var calls atomic.Int32

	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})

	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			close(releaseProbe)
		})
	}
	defer release()

	next := roundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			switch calls.Add(1) {
			case 1:
				// First request fails and opens the circuit.
				return newTestResponse(req, http.StatusInternalServerError), nil

			case 2:
				// First half-open probe remains in-flight.
				close(probeStarted)
				<-releaseProbe

				return newTestResponse(req, http.StatusOK), nil

			default:
				return newTestResponse(req, http.StatusOK), nil
			}
		},
	)

	transport := NewTransport(Config{
		Name:               "half-open-success-test",
		MaxRequests:        1,
		Timeout:            timeout,
		MinRequestsToTrip:  1,
		FailureRatioToTrip: 1,
	}, next)

	// Step 1: Open the circuit.
	resp, err := transport.RoundTrip(
		httptest.NewRequest(http.MethodGet, "http://example.com", nil),
	)

	if err != nil {
		t.Fatalf("unexpected error on initial request: %v", err)
	}

	if resp == nil {
		t.Fatal("expected initial 500 response, got nil")
	}

	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf(
			"expected initial status 500, got %d",
			resp.StatusCode,
		)
	}

	if err := resp.Body.Close(); err != nil {
		t.Errorf("failed to close initial response body: %v", err)
	}

	// Step 2: Wait until the circuit transitions to half-open.
	time.Sleep(timeout + 20*time.Millisecond)

	type result struct {
		statusCode  int
		hasResponse bool
		err         error
		closeErr    error
	}

	probeResult := make(chan result, 1)

	// Step 3: Start the first half-open probe.
	// The response body is closed in this goroutine before
	// the result is sent through the channel.
	go func() {
		resp, err := transport.RoundTrip(
			httptest.NewRequest(http.MethodGet, "http://example.com", nil),
		)

		probe := result{
			err: err,
		}

		if resp != nil {
			probe.hasResponse = true
			probe.statusCode = resp.StatusCode

			if resp.Body != nil {
				probe.closeErr = resp.Body.Close()
			}
		}

		probeResult <- probe
	}()

	select {
	case <-probeStarted:
		// The first probe has reached the upstream.
	case <-time.After(time.Second):
		t.Fatal("half-open probe did not start")
	}

	// Step 4: A second request must be rejected because MaxRequests = 1.
	resp, err = transport.RoundTrip(
		httptest.NewRequest(http.MethodGet, "http://example.com", nil),
	)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Error("expected nil response while half-open limit is reached")
	}

	if !errors.Is(err, ErrCircuitOpen) {
		t.Errorf("expected ErrCircuitOpen, got %v", err)
	}

	// Step 5: Release the first probe and let it succeed.
	release()

	select {
	case probe := <-probeResult:
		if probe.err != nil {
			t.Fatalf("unexpected error from half-open probe: %v", probe.err)
		}

		if !probe.hasResponse {
			t.Fatal("expected successful half-open response")
		}

		if probe.statusCode != http.StatusOK {
			t.Errorf("expected status 200, got %d", probe.statusCode)
		}

		if probe.closeErr != nil {
			t.Errorf(
				"failed to close probe response body: %v",
				probe.closeErr,
			)
		}

	case <-time.After(time.Second):
		t.Fatal("half-open probe did not finish")
	}

	// Step 6: The successful probe should have closed the circuit.
	resp, err = transport.RoundTrip(
		httptest.NewRequest(http.MethodGet, "http://example.com", nil),
	)

	if err != nil {
		t.Fatalf("expected circuit to be closed, got error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected successful response after circuit recovery")
	}

	if resp.StatusCode != http.StatusOK {
		t.Errorf(
			"expected status 200 after recovery, got %d",
			resp.StatusCode,
		)
	}

	if err := resp.Body.Close(); err != nil {
		t.Errorf("failed to close recovery response body: %v", err)
	}

	if got := calls.Load(); got != 3 {
		t.Errorf("expected 3 upstream calls, got %d", got)
	}
}

func TestTransport_HalfOpenFailureReopensCircuit(t *testing.T) {
	const timeout = 40 * time.Millisecond

	var calls int

	next := roundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++

			return newTestResponse(
				req,
				http.StatusInternalServerError,
			), nil
		},
	)

	transport := NewTransport(Config{
		Name:               "half-open-failure-test",
		MaxRequests:        1,
		Timeout:            timeout,
		MinRequestsToTrip:  1,
		FailureRatioToTrip: 1,
	}, next)

	// Step 1: Initial failure opens the circuit.
	resp, err := transport.RoundTrip(
		httptest.NewRequest(http.MethodGet, "http://example.com", nil),
	)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected initial 500 response, got nil")
	}

	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("expected initial status 500, got %d", resp.StatusCode)
	}

	if err := resp.Body.Close(); err != nil {
		t.Errorf("failed to close initial response body: %v", err)
	}

	// Step 2: Wait for the half-open transition.
	time.Sleep(timeout + 20*time.Millisecond)

	// Step 3: The half-open probe also fails.
	resp, err = transport.RoundTrip(
		httptest.NewRequest(http.MethodGet, "http://example.com", nil),
	)

	if err != nil {
		t.Fatalf("unexpected error from half-open probe: %v", err)
	}

	if resp == nil {
		t.Fatal("expected 500 response from half-open probe, got nil")
	}

	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf(
			"expected 500 response from half-open probe, got %d",
			resp.StatusCode,
		)
	}

	if err := resp.Body.Close(); err != nil {
		t.Errorf("failed to close half-open response body: %v", err)
	}

	// Step 4: Circuit should be open again.
	resp, err = transport.RoundTrip(
		httptest.NewRequest(http.MethodGet, "http://example.com", nil),
	)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Error("expected nil response after circuit reopened")
	}

	if !errors.Is(err, ErrCircuitOpen) {
		t.Errorf("expected ErrCircuitOpen, got %v", err)
	}

	if calls != 2 {
		t.Errorf("expected 2 upstream calls, got %d", calls)
	}
}

func TestTransport_OpensAfterMinimumRequests(t *testing.T) {
	const minRequests = 3

	var calls int

	next := roundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++
			return newTestResponse(req, http.StatusInternalServerError), nil
		},
	)

	transport := NewTransport(Config{
		Name:               "minimum-requests-test",
		MinRequestsToTrip:  minRequests,
		FailureRatioToTrip: 1,
	}, next)

	// The circuit must remain closed until the minimum
	// request count is reached.
	for i := 0; i < int(minRequests); i++ {
		resp, err := transport.RoundTrip(
			httptest.NewRequest(http.MethodGet, "http://example.com", nil),
		)

		if err != nil {
			t.Fatalf("call %d: unexpected error: %v", i, err)
		}

		if resp == nil {
			t.Fatalf("call %d: expected 500 response, got nil", i)
		}

		if resp.StatusCode != http.StatusInternalServerError {
			t.Errorf(
				"call %d: expected 500 response, got %d",
				i,
				resp.StatusCode,
			)
		}

		if err := resp.Body.Close(); err != nil {
			t.Errorf("call %d: failed to close response body: %v", i, err)
		}
	}

	// The minimum request count has been reached
	// and all requests failed, so the circuit must be open.
	resp, err := transport.RoundTrip(
		httptest.NewRequest(http.MethodGet, "http://example.com", nil),
	)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Error("expected nil response because circuit is open")
	}

	if !errors.Is(err, ErrCircuitOpen) {
		t.Errorf("expected ErrCircuitOpen, got %v", err)
	}

	if calls != int(minRequests) {
		t.Errorf("expected %d upstream calls, got %d", minRequests, calls)
	}
}

func TestTransport_OpensWhenFailureRatioReachesThreshold(t *testing.T) {
	statusCodes := []int{
		http.StatusOK,
		http.StatusInternalServerError,
		http.StatusOK,
		http.StatusInternalServerError,
	}

	var calls int

	next := roundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			if calls >= len(statusCodes) {
				return nil, errors.New("unexpected upstream call after circuit opened")
			}

			status := statusCodes[calls]
			calls++

			return newTestResponse(req, status), nil
		},
	)

	transport := NewTransport(Config{
		Name:               "failure-ratio-test",
		MinRequestsToTrip:  4,
		FailureRatioToTrip: 0.5,
	}, next)

	// Two failures out of four requests produce
	// a failure ratio of exactly 50%.
	for i, expectedStatus := range statusCodes {
		resp, err := transport.RoundTrip(
			httptest.NewRequest(http.MethodGet, "http://example.com", nil),
		)

		if err != nil {
			t.Fatalf("call %d: unexpected error: %v", i, err)
		}

		if resp == nil {
			t.Fatalf("call %d: expected response, got nil", i)
		}

		if resp.StatusCode != expectedStatus {
			t.Errorf(
				"call %d: expected status %d, got %d",
				i,
				expectedStatus,
				resp.StatusCode,
			)
		}

		if err := resp.Body.Close(); err != nil {
			t.Errorf("call %d: failed to close response body: %v", i, err)
		}
	}

	// The failure ratio has reached the configured threshold.
	resp, err := transport.RoundTrip(
		httptest.NewRequest(http.MethodGet, "http://example.com", nil),
	)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Error("expected nil response because circuit is open")
	}

	if !errors.Is(err, ErrCircuitOpen) {
		t.Errorf("expected ErrCircuitOpen, got %v", err)
	}

	if calls != 4 {
		t.Errorf("expected 4 upstream calls, got %d", calls)
	}
}

func TestTransport_RemainsClosedBelowFailureRatioThreshold(t *testing.T) {
	statusCodes := []int{
		http.StatusInternalServerError,
		http.StatusOK,
		http.StatusOK,
		http.StatusOK,
		http.StatusOK,
	}

	var calls int

	next := roundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			status := statusCodes[calls]
			calls++

			return newTestResponse(req, status), nil
		},
	)

	transport := NewTransport(Config{
		Name:               "below-threshold-test",
		MinRequestsToTrip:  4,
		FailureRatioToTrip: 0.5,
	}, next)

	for i, expectedStatus := range statusCodes {
		resp, err := transport.RoundTrip(
			httptest.NewRequest(http.MethodGet, "http://example.com", nil),
		)

		if err != nil {
			t.Fatalf("call %d: unexpected error: %v", i, err)
		}

		if resp == nil {
			t.Fatalf("call %d: expected response, got nil", i)
		}

		if resp.StatusCode != expectedStatus {
			t.Errorf(
				"call %d: expected status %d, got %d",
				i,
				expectedStatus,
				resp.StatusCode,
			)
		}

		if err := resp.Body.Close(); err != nil {
			t.Errorf("call %d: failed to close response body: %v", i, err)
		}
	}

	if calls != 5 {
		t.Errorf("expected 5 upstream calls, got %d", calls)
	}
}

func TestTransport_ContextErrorsDoNotTripCircuit(t *testing.T) {
	var calls int

	next := roundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			calls++

			switch calls {
			case 1:
				return nil, context.Canceled
			case 2:
				return nil, context.DeadlineExceeded
			default:
				return newTestResponse(req, http.StatusOK), nil
			}
		},
	)

	transport := NewTransport(Config{
		Name:               "context-errors-test",
		MinRequestsToTrip:  2,
		FailureRatioToTrip: 1,
	}, next)

	tests := []struct {
		name        string
		expectedErr error
	}{
		{
			name:        "context canceled",
			expectedErr: context.Canceled,
		},
		{
			name:        "context deadline exceeded",
			expectedErr: context.DeadlineExceeded,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := transport.RoundTrip(
				httptest.NewRequest(http.MethodGet, "http://example.com", nil),
			)

			if resp != nil {
				if resp.Body != nil {
					if closeErr := resp.Body.Close(); closeErr != nil {
						t.Errorf(
							"failed to close unexpected response body: %v",
							closeErr,
						)
					}
				}

				t.Error("expected nil response")
			}

			if !errors.Is(err, tt.expectedErr) {
				t.Errorf(
					"expected error %v, got %v",
					tt.expectedErr,
					err,
				)
			}
		})
	}

	// Neither context error should count as a circuit failure.
	// The next request must still reach the upstream.
	resp, err := transport.RoundTrip(
		httptest.NewRequest(http.MethodGet, "http://example.com", nil),
	)

	if err != nil {
		t.Fatalf("expected circuit to remain closed, got %v", err)
	}

	if resp == nil {
		t.Fatal("expected successful response")
	}

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected status 200, got %d", resp.StatusCode)
	}

	if err := resp.Body.Close(); err != nil {
		t.Errorf("failed to close response body: %v", err)
	}

	if calls != 3 {
		t.Errorf("expected 3 upstream calls, got %d", calls)
	}
}

func TestTransport_DefaultConfigUsesDefaultTripThreshold(t *testing.T) {
	statusCodes := []int{
		http.StatusInternalServerError,
		http.StatusOK,
		http.StatusInternalServerError,
		http.StatusOK,
		http.StatusInternalServerError,
		http.StatusOK,
		http.StatusInternalServerError,
		http.StatusOK,
		http.StatusOK,
		http.StatusInternalServerError,
	}

	var calls atomic.Int32

	next := roundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			index := int(calls.Add(1)) - 1

			if index >= len(statusCodes) {
				return nil, errors.New("unexpected upstream call")
			}

			return newTestResponse(req, statusCodes[index]), nil
		},
	)

	// All configuration fields intentionally use their defaults.
	transport := NewTransport(Config{}, next)

	// Default MinRequestsToTrip = 10
	// Default FailureRatioToTrip = 0.5
	for i, expectedStatus := range statusCodes {
		resp, err := transport.RoundTrip(
			httptest.NewRequest(http.MethodGet, "http://example.com", nil),
		)

		if err != nil {
			t.Fatalf("call %d: unexpected error: %v", i+1, err)
		}

		if resp == nil {
			t.Fatalf("call %d: expected response, got nil", i+1)
		}

		if resp.StatusCode != expectedStatus {
			t.Errorf(
				"call %d: expected status %d, got %d",
				i+1,
				expectedStatus,
				resp.StatusCode,
			)
		}

		if err := resp.Body.Close(); err != nil {
			t.Errorf("call %d: failed to close response body: %v", i+1, err)
		}
	}

	// After 10 requests, exactly 5 failures have occurred.
	// The circuit should now be open.
	resp, err := transport.RoundTrip(
		httptest.NewRequest(http.MethodGet, "http://example.com", nil),
	)

	if resp != nil {
		if resp.Body != nil {
			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					closeErr,
				)
			}
		}

		t.Error("expected nil response because circuit should be open")
	}

	if !errors.Is(err, ErrCircuitOpen) {
		t.Errorf("expected ErrCircuitOpen, got %v", err)
	}

	if got := calls.Load(); got != 10 {
		t.Errorf("expected 10 upstream calls, got %d", got)
	}
}

func TestTransport_HalfOpenConcurrentRequestsRespectMaxRequests(t *testing.T) {
	const (
		timeout     = 50 * time.Millisecond
		maxRequests = 2
		workers     = 8
	)

	var calls atomic.Int32

	probesStarted := make(chan struct{}, maxRequests)
	releaseProbes := make(chan struct{})

	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			close(releaseProbes)
		})
	}
	defer release()

	next := roundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			call := calls.Add(1)

			if call == 1 {
				// First request opens the circuit.
				return newTestResponse(
					req,
					http.StatusInternalServerError,
				), nil
			}

			// Half-open probes block until the test releases them.
			probesStarted <- struct{}{}
			<-releaseProbes

			return newTestResponse(req, http.StatusOK), nil
		},
	)

	transport := NewTransport(Config{
		Name:               "half-open-concurrency-test",
		MaxRequests:        maxRequests,
		Timeout:            timeout,
		MinRequestsToTrip:  1,
		FailureRatioToTrip: 1,
	}, next)

	// Step 1: Open the circuit.
	resp, err := transport.RoundTrip(
		httptest.NewRequest(http.MethodGet, "http://example.com", nil),
	)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected initial 500 response")
	}

	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("expected initial status 500, got %d", resp.StatusCode)
	}

	if err := resp.Body.Close(); err != nil {
		t.Errorf("failed to close initial response body: %v", err)
	}

	// Step 2: Wait for the circuit to enter half-open state.
	time.Sleep(timeout + 30*time.Millisecond)

	type result struct {
		statusCode  int
		hasResponse bool
		err         error
		closeErr    error
	}

	results := make(chan result, workers)

	var wg sync.WaitGroup

	// Step 3: Start concurrent requests.
	// Each goroutine closes its own response body before
	// sending the result through the channel.
	for i := 0; i < workers; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			resp, err := transport.RoundTrip(
				httptest.NewRequest(
					http.MethodGet,
					"http://example.com",
					nil,
				),
			)

			item := result{
				err: err,
			}

			if resp != nil {
				item.hasResponse = true
				item.statusCode = resp.StatusCode

				if resp.Body != nil {
					item.closeErr = resp.Body.Close()
				}
			}

			results <- item
		}()
	}

	// Step 4: Wait until exactly MaxRequests probes reach upstream.
	for i := 0; i < maxRequests; i++ {
		select {
		case <-probesStarted:
		case <-time.After(time.Second):
			t.Fatal("expected half-open probes did not reach upstream")
		}
	}

	// Step 5: All remaining requests must be rejected.
	rejected := 0

	for rejected < workers-maxRequests {
		select {
		case item := <-results:
			if item.hasResponse {
				t.Errorf(
					"expected no response for rejected request, got status %d",
					item.statusCode,
				)
			}

			if item.closeErr != nil {
				t.Errorf(
					"failed to close unexpected response body: %v",
					item.closeErr,
				)
			}

			if !errors.Is(item.err, ErrCircuitOpen) {
				t.Fatalf(
					"expected ErrCircuitOpen for rejected request, got %v",
					item.err,
				)
			}

			rejected++

		case <-time.After(time.Second):
			t.Fatalf(
				"expected %d rejected requests, got %d",
				workers-maxRequests,
				rejected,
			)
		}
	}

	// Step 6: Allow the two accepted probes to succeed.
	release()

	for i := 0; i < maxRequests; i++ {
		select {
		case item := <-results:
			if item.err != nil {
				t.Errorf("unexpected probe error: %v", item.err)
				continue
			}

			if !item.hasResponse {
				t.Error("expected successful probe response")
				continue
			}

			if item.statusCode != http.StatusOK {
				t.Errorf(
					"expected status 200, got %d",
					item.statusCode,
				)
			}

			if item.closeErr != nil {
				t.Errorf(
					"failed to close successful probe response body: %v",
					item.closeErr,
				)
			}

		case <-time.After(time.Second):
			t.Fatal("half-open probe did not finish")
		}
	}

	wg.Wait()

	// One initial failed request plus two accepted probes.
	if got := calls.Load(); got != 1+maxRequests {
		t.Errorf(
			"expected %d upstream calls, got %d",
			1+maxRequests,
			got,
		)
	}
}

func TestTransport_UsesDefaultTransportWhenNextIsNil(t *testing.T) {
	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
	)
	defer server.Close()

	transport := NewTransport(Config{
		Name: "default-transport-test",
	}, nil)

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
		if err := resp.Body.Close(); err != nil {
			t.Errorf("failed to close response body: %v", err)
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
