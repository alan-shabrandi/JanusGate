package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	oteltrace "go.opentelemetry.io/otel/trace"
)

var (
	traceTestOnce     sync.Once
	traceTestRecorder *tracetest.SpanRecorder
)

func setupTraceTest(t *testing.T) (*tracetest.SpanRecorder, int) {
	t.Helper()

	traceTestOnce.Do(func() {
		traceTestRecorder = tracetest.NewSpanRecorder()

		provider := sdktrace.NewTracerProvider(
			sdktrace.WithSpanProcessor(traceTestRecorder),
		)

		otel.SetTracerProvider(provider)
		otel.SetTextMapPropagator(propagation.TraceContext{})
	})

	// Keep only spans created by the current test.
	startIndex := len(traceTestRecorder.Ended())

	return traceTestRecorder, startIndex
}

func findTraceAttribute(
	span sdktrace.ReadOnlySpan,
	key attribute.Key,
) (attribute.Value, bool) {
	for _, attr := range span.Attributes() {
		if attr.Key == key {
			return attr.Value, true
		}
	}

	return attribute.Value{}, false
}

func TestTrace_CreatesServerSpanWithHTTPAttributes(t *testing.T) {
	recorder, startIndex := setupTraceTest(t)

	handler := Trace()(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusCreated)
		},
	))

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/users/42",
		nil,
	)

	req.Pattern = "/api/users/{id}"
	req.Header.Set("User-Agent", "janusgate-test/1.0")

	// Provide a remote parent span through traceparent.
	traceID, err := oteltrace.TraceIDFromHex(
		"0123456789abcdef0123456789abcdef",
	)
	if err != nil {
		t.Fatal(err)
	}

	parentSpanID, err := oteltrace.SpanIDFromHex("0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}

	parentSpanContext := oteltrace.NewSpanContext(
		oteltrace.SpanContextConfig{
			TraceID:    traceID,
			SpanID:     parentSpanID,
			TraceFlags: oteltrace.FlagsSampled,
		},
	)

	parentContext := oteltrace.ContextWithSpanContext(
		context.Background(),
		parentSpanContext,
	)

	propagation.TraceContext{}.Inject(
		parentContext,
		propagation.HeaderCarrier(req.Header),
	)

	recorderHTTP := httptest.NewRecorder()
	handler.ServeHTTP(recorderHTTP, req)

	if recorderHTTP.Code != http.StatusCreated {
		t.Fatalf(
			"expected status 201, got %d",
			recorderHTTP.Code,
		)
	}

	allSpans := recorder.Ended()
	spans := allSpans[startIndex:]

	if len(spans) != 1 {
		t.Fatalf("expected 1 ended span, got %d", len(spans))
	}

	span := spans[0]

	expectedName := "HTTP POST /api/users/{id}"

	if span.Name() != expectedName {
		t.Errorf(
			"expected span name %q, got %q",
			expectedName,
			span.Name(),
		)
	}

	if span.SpanKind() != oteltrace.SpanKindServer {
		t.Errorf(
			"expected server span kind, got %v",
			span.SpanKind(),
		)
	}

	if span.Parent().SpanID() != parentSpanID {
		t.Errorf(
			"expected parent span ID %s, got %s",
			parentSpanID,
			span.Parent().SpanID(),
		)
	}

	if span.SpanContext().TraceID() != traceID {
		t.Errorf(
			"expected propagated trace ID %s, got %s",
			traceID,
			span.SpanContext().TraceID(),
		)
	}

	if span.Status().Code != codes.Ok {
		t.Errorf(
			"expected span status OK, got %v",
			span.Status().Code,
		)
	}

	tests := []struct {
		name string
		key  attribute.Key
		want string
	}{
		{
			name: "HTTP method",
			key:  semconv.HTTPRequestMethodKey,
			want: http.MethodPost,
		},
		{
			name: "URL path",
			key:  semconv.URLPathKey,
			want: "/api/users/42",
		},
		{
			name: "route pattern",
			key:  semconv.HTTPRouteKey,
			want: "/api/users/{id}",
		},
		{
			name: "user agent",
			key:  semconv.UserAgentOriginalKey,
			want: "janusgate-test/1.0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, ok := findTraceAttribute(span, tt.key)

			if !ok {
				t.Fatalf("expected attribute %q to exist", tt.key)
			}

			if got := value.AsString(); got != tt.want {
				t.Errorf(
					"expected attribute %q, got %q",
					tt.want,
					got,
				)
			}
		})
	}

	statusValue, ok := findTraceAttribute(
		span,
		semconv.HTTPResponseStatusCodeKey,
	)

	if !ok {
		t.Fatal("expected HTTP response status attribute")
	}

	if got := statusValue.AsInt64(); got != http.StatusCreated {
		t.Errorf(
			"expected response status 201, got %d",
			got,
		)
	}
}

func TestTrace_RecordsUnknownRouteAndServerError(t *testing.T) {
	recorder, startIndex := setupTraceTest(t)

	handler := Trace()(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		},
	))

	req := httptest.NewRequest(
		http.MethodGet,
		"/unknown",
		nil,
	)

	// Pattern intentionally remains empty.
	recorderHTTP := httptest.NewRecorder()
	handler.ServeHTTP(recorderHTTP, req)

	allSpans := recorder.Ended()
	spans := allSpans[startIndex:]

	if len(spans) != 1 {
		t.Fatalf("expected 1 ended span, got %d", len(spans))
	}

	span := spans[0]

	expectedName := "HTTP GET unknown_route"

	if span.Name() != expectedName {
		t.Errorf(
			"expected span name %q, got %q",
			expectedName,
			span.Name(),
		)
	}

	if span.Status().Code != codes.Error {
		t.Errorf(
			"expected error span status, got %v",
			span.Status().Code,
		)
	}

	if span.Status().Description != "HTTP 503 error" {
		t.Errorf(
			"expected status description %q, got %q",
			"HTTP 503 error",
			span.Status().Description,
		)
	}

	statusValue, ok := findTraceAttribute(
		span,
		semconv.HTTPResponseStatusCodeKey,
	)

	if !ok {
		t.Fatal("expected HTTP response status attribute")
	}

	if got := statusValue.AsInt64(); got != http.StatusServiceUnavailable {
		t.Errorf(
			"expected status 503, got %d",
			got,
		)
	}
}

func TestTrace_DefaultsResponseStatusToOK(t *testing.T) {
	recorder, startIndex := setupTraceTest(t)

	handler := Trace()(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			// Intentionally do not call WriteHeader or Write.
		},
	))

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	recorderHTTP := httptest.NewRecorder()

	handler.ServeHTTP(recorderHTTP, req)

	allSpans := recorder.Ended()
	spans := allSpans[startIndex:]

	if len(spans) != 1 {
		t.Fatalf("expected 1 ended span, got %d", len(spans))
	}

	span := spans[0]

	if span.Status().Code != codes.Ok {
		t.Errorf(
			"expected status OK, got %v",
			span.Status().Code,
		)
	}

	statusValue, ok := findTraceAttribute(
		span,
		semconv.HTTPResponseStatusCodeKey,
	)

	if !ok {
		t.Fatal("expected HTTP response status attribute")
	}

	if got := statusValue.AsInt64(); got != http.StatusOK {
		t.Errorf(
			"expected default status 200, got %d",
			got,
		)
	}
}
