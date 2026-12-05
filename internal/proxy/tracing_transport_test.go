package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func TestTracingTransport_InjectsTraceContext(t *testing.T) {
	previousPropagator := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	defer otel.SetTextMapPropagator(previousPropagator)

	traceID, err := trace.TraceIDFromHex(
		"4bf92f3577b34da6a3ce929d0e0e4736",
	)
	if err != nil {
		t.Fatalf("invalid trace ID: %v", err)
	}

	spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatalf("invalid span ID: %v", err)
	}

	spanContext := trace.NewSpanContext(
		trace.SpanContextConfig{
			TraceID:    traceID,
			SpanID:     spanID,
			TraceFlags: trace.FlagsSampled,
		},
	)

	ctx := trace.ContextWithSpanContext(
		context.Background(),
		spanContext,
	)

	var receivedTraceparent string

	base := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			receivedTraceparent = req.Header.Get("traceparent")

			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(http.NoBody),
				Request:    req,
			}, nil
		},
	)

	transport := NewTracingTransport(base)

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	).WithContext(ctx)

	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected response, got nil")
	}

	resp.Body.Close()

	expected := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

	if receivedTraceparent != expected {
		t.Errorf(
			"expected traceparent %q, got %q",
			expected,
			receivedTraceparent,
		)
	}
}

func TestTracingTransport_DoesNotModifyOriginalRequest(t *testing.T) {
	previousPropagator := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	defer otel.SetTextMapPropagator(previousPropagator)

	traceID, _ := trace.TraceIDFromHex(
		"4bf92f3577b34da6a3ce929d0e0e4736",
	)

	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")

	spanContext := trace.NewSpanContext(
		trace.SpanContextConfig{
			TraceID:    traceID,
			SpanID:     spanID,
			TraceFlags: trace.FlagsSampled,
		},
	)

	ctx := trace.ContextWithSpanContext(
		context.Background(),
		spanContext,
	)

	var receivedClone bool

	var originalRequest *http.Request

	base := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			receivedClone = req != originalRequest

			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(http.NoBody),
				Request:    req,
			}, nil
		},
	)

	transport := NewTracingTransport(base)

	originalRequest = httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	).WithContext(ctx)

	resp, err := transport.RoundTrip(originalRequest)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected response, got nil")
	}

	resp.Body.Close()

	if !receivedClone {
		t.Error("expected transport to receive a cloned request")
	}

	if originalRequest.Header.Get("traceparent") != "" {
		t.Error("original request was modified with traceparent header")
	}
}

func TestTracingTransport_PreservesExistingHeaders(t *testing.T) {
	var receivedHeader string

	base := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			receivedHeader = req.Header.Get("X-Custom-Header")

			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(http.NoBody),
				Request:    req,
			}, nil
		},
	)

	transport := NewTracingTransport(base)

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	)

	req.Header.Set("X-Custom-Header", "janusgate-test")

	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected response, got nil")
	}

	resp.Body.Close()

	if receivedHeader != "janusgate-test" {
		t.Errorf(
			"expected header %q, got %q",
			"janusgate-test",
			receivedHeader,
		)
	}

	if req.Header.Get("X-Custom-Header") != "janusgate-test" {
		t.Error("original custom header was modified")
	}
}

func TestTracingTransport_PropagatesBaseError(t *testing.T) {
	expectedErr := errors.New("upstream connection failed")

	base := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			return nil, expectedErr
		},
	)

	transport := NewTracingTransport(base)

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	)

	resp, err := transport.RoundTrip(req)

	if resp != nil {
		t.Errorf("expected nil response, got %v", resp)
	}

	if !errors.Is(err, expectedErr) {
		t.Errorf(
			"expected error %v, got %v",
			expectedErr,
			err,
		)
	}
}

func TestTracingTransport_NilBaseUsesDefaultTransport(t *testing.T) {
	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
	)
	defer server.Close()

	transport := NewTracingTransport(nil)

	req, err := http.NewRequest(
		http.MethodGet,
		server.URL,
		nil,
	)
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

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		t.Errorf(
			"expected status %d, got %d",
			http.StatusNoContent,
			resp.StatusCode,
		)
	}
}

func TestTracingTransport_PreservesRequestContext(t *testing.T) {
	type contextKey string

	key := contextKey("trace-test")
	expectedValue := "janusgate-context"

	ctx := context.WithValue(
		context.Background(),
		key,
		expectedValue,
	)

	base := retryRoundTripperFunc(
		func(req *http.Request) (*http.Response, error) {
			got := req.Context().Value(key)

			if got != expectedValue {
				t.Errorf(
					"expected context value %q, got %v",
					expectedValue,
					got,
				)
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(http.NoBody),
				Request:    req,
			}, nil
		},
	)

	transport := NewTracingTransport(base)

	req := httptest.NewRequest(
		http.MethodGet,
		"http://example.com/users",
		nil,
	).WithContext(ctx)

	resp, err := transport.RoundTrip(req)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if resp == nil {
		t.Fatal("expected response, got nil")
	}

	resp.Body.Close()
}
