package middleware

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	"janusgate/internal/metrics"
)

func newMiddlewareMetricsForTest(
	t *testing.T,
) (*metrics.Metrics, *prometheus.Registry) {
	t.Helper()

	registry := prometheus.NewRegistry()

	m := &metrics.Metrics{
		RequestsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "test_requests_total",
				Help: "Test HTTP requests total.",
			},
			[]string{"method", "route_id", "status"},
		),

		RequestDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name: "test_request_duration_seconds",
				Help: "Test HTTP request duration.",
			},
			[]string{"method", "route_id"},
		),

		ActiveRequests: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "test_active_requests",
				Help: "Test active requests.",
			},
		),
	}

	registry.MustRegister(
		m.RequestsTotal,
		m.RequestDuration,
		m.ActiveRequests,
	)

	return m, registry
}

func findTestMetric(
	t *testing.T,
	registry *prometheus.Registry,
	name string,
	expectedLabels map[string]string,
) *dto.Metric {
	t.Helper()

	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("failed to gather metrics: %v", err)
	}

	for _, family := range families {
		if family.GetName() != name {
			continue
		}

		for _, metric := range family.GetMetric() {
			matches := true
			actualLabels := make(map[string]string)

			for _, label := range metric.GetLabel() {
				actualLabels[label.GetName()] = label.GetValue()
			}

			if len(actualLabels) != len(expectedLabels) {
				continue
			}

			for key, expected := range expectedLabels {
				if actualLabels[key] != expected {
					matches = false
					break
				}
			}

			if matches {
				return metric
			}
		}
	}

	t.Fatalf(
		"metric %q with labels %v was not found",
		name,
		expectedLabels,
	)

	return nil
}

func getTestGaugeValue(
	t *testing.T,
	gauge prometheus.Gauge,
) float64 {
	t.Helper()

	metric := &dto.Metric{}

	if err := gauge.Write(metric); err != nil {
		t.Fatalf("failed to read gauge: %v", err)
	}

	return metric.GetGauge().GetValue()
}

func TestMetrics_RecordsRequestMetrics(t *testing.T) {
	m, registry := newMiddlewareMetricsForTest(t)

	var activeDuringRequest float64

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		activeDuringRequest = getTestGaugeValue(t, m.ActiveRequests)

		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("created"))
	})

	handler := Metrics(m)(next)

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/users/42",
		nil,
	)

	req.Pattern = "/api/users/{id}"

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusCreated {
		t.Fatalf(
			"expected status 201, got %d",
			recorder.Code,
		)
	}

	if activeDuringRequest != 1 {
		t.Errorf(
			"expected 1 active request during execution, got %v",
			activeDuringRequest,
		)
	}

	if got := getTestGaugeValue(t, m.ActiveRequests); got != 0 {
		t.Errorf(
			"expected 0 active requests after execution, got %v",
			got,
		)
	}

	counter := findTestMetric(
		t,
		registry,
		"test_requests_total",
		map[string]string{
			"method":   http.MethodPost,
			"route_id": "/api/users/{id}",
			"status":   "201",
		},
	)

	if got := counter.GetCounter().GetValue(); got != 1 {
		t.Errorf("expected request counter 1, got %v", got)
	}

	histogram := findTestMetric(
		t,
		registry,
		"test_request_duration_seconds",
		map[string]string{
			"method":   http.MethodPost,
			"route_id": "/api/users/{id}",
		},
	)

	if got := histogram.GetHistogram().GetSampleCount(); got != 1 {
		t.Errorf("expected 1 duration observation, got %d", got)
	}
}

func TestMetrics_UsesUnknownRouteAndDefaultsStatusToOK(t *testing.T) {
	m, registry := newMiddlewareMetricsForTest(t)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// No explicit route pattern and no WriteHeader call.
	})

	handler := Metrics(m)(next)

	req := httptest.NewRequest(
		http.MethodGet,
		"/health",
		nil,
	)

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	counter := findTestMetric(
		t,
		registry,
		"test_requests_total",
		map[string]string{
			"method":   http.MethodGet,
			"route_id": "unknown_route",
			"status":   "200",
		},
	)

	if got := counter.GetCounter().GetValue(); got != 1 {
		t.Errorf("expected request counter 1, got %v", got)
	}

	histogram := findTestMetric(
		t,
		registry,
		"test_request_duration_seconds",
		map[string]string{
			"method":   http.MethodGet,
			"route_id": "unknown_route",
		},
	)

	if got := histogram.GetHistogram().GetSampleCount(); got != 1 {
		t.Errorf("expected 1 duration observation, got %d", got)
	}

	if got := getTestGaugeValue(t, m.ActiveRequests); got != 0 {
		t.Errorf("expected 0 active requests, got %v", got)
	}
}

func TestMetrics_DecrementsActiveRequestsAfterPanic(t *testing.T) {
	m, _ := newMiddlewareMetricsForTest(t)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := getTestGaugeValue(t, m.ActiveRequests); got != 1 {
			t.Errorf("expected 1 active request, got %v", got)
		}

		panic("simulated handler panic")
	})

	handler := Metrics(m)(next)

	req := httptest.NewRequest(
		http.MethodGet,
		"/panic",
		nil,
	)

	recorder := httptest.NewRecorder()

	var recovered any

	func() {
		defer func() {
			recovered = recover()
		}()

		handler.ServeHTTP(recorder, req)
	}()

	if recovered == nil {
		t.Fatal("expected handler panic to propagate")
	}

	if got := getTestGaugeValue(t, m.ActiveRequests); got != 0 {
		t.Errorf(
			"expected active requests to return to 0 after panic, got %v",
			got,
		)
	}
}

func TestMetrics_UsesGlobalMetricsWhenNil(t *testing.T) {
	const (
		route  = "/test/global-metrics"
		status = http.StatusAccepted
	)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	})

	// Passing nil should initialize and use global metrics.
	handler := Metrics(nil)(next)

	// Retrieve the global metrics after initialization.
	global := metrics.Get()

	counter := global.RequestsTotal.WithLabelValues(
		http.MethodGet,
		route,
		strconv.Itoa(status),
	)

	beforeMetric := &dto.Metric{}
	if err := counter.Write(beforeMetric); err != nil {
		t.Fatalf("failed to read counter before request: %v", err)
	}

	beforeCount := beforeMetric.GetCounter().GetValue()
	activeBefore := getTestGaugeValue(t, global.ActiveRequests)

	req := httptest.NewRequest(http.MethodGet, route, nil)
	req.Pattern = route

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if recorder.Code != status {
		t.Fatalf("expected status %d, got %d", status, recorder.Code)
	}

	afterMetric := &dto.Metric{}
	if err := counter.Write(afterMetric); err != nil {
		t.Fatalf("failed to read counter after request: %v", err)
	}

	afterCount := afterMetric.GetCounter().GetValue()

	if afterCount != beforeCount+1 {
		t.Errorf(
			"expected counter to increase by 1: before=%v after=%v",
			beforeCount,
			afterCount,
		)
	}

	if got := getTestGaugeValue(t, global.ActiveRequests); got != activeBefore {
		t.Errorf(
			"expected active requests to return to %v, got %v",
			activeBefore,
			got,
		)
	}
}
