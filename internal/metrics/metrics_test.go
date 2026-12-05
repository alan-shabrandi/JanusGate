package metrics

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func TestSetUpstreamHealth(t *testing.T) {
	gauge := prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "test_upstream_health",
			Help: "Test upstream health.",
		},
		[]string{"route_id", "target_url"},
	)

	m := &Metrics{
		UpstreamHealthy: gauge,
	}

	tests := []struct {
		name     string
		healthy  bool
		expected float64
	}{
		{
			name:     "healthy upstream",
			healthy:  true,
			expected: 1,
		},
		{
			name:     "unhealthy upstream",
			healthy:  false,
			expected: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m.SetUpstreamHealth(
				"user-service",
				"http://127.0.0.1:8081",
				tt.healthy,
			)

			metric, err := gauge.GetMetricWithLabelValues(
				"user-service",
				"http://127.0.0.1:8081",
			)
			if err != nil {
				t.Fatalf("failed to get metric: %v", err)
			}

			result := &dto.Metric{}
			if err := metric.Write(result); err != nil {
				t.Fatalf("failed to read metric: %v", err)
			}

			if got := result.GetGauge().GetValue(); got != tt.expected {
				t.Errorf(
					"expected health value %v, got %v",
					tt.expected,
					got,
				)
			}
		})
	}
}

func TestSetUpstreamHealth_NilMetrics(t *testing.T) {
	var m *Metrics

	// Must safely return without panicking.
	m.SetUpstreamHealth("route", "http://localhost", true)
}

func TestSetUpstreamHealth_NilGauge(t *testing.T) {
	m := &Metrics{}

	// Must safely return when the gauge is not initialized.
	m.SetUpstreamHealth("route", "http://localhost", true)
}

func readTestMetric(t *testing.T, metric prometheus.Metric) *dto.Metric {
	t.Helper()

	result := &dto.Metric{}

	if err := metric.Write(result); err != nil {
		t.Fatalf("failed to read metric: %v", err)
	}

	return result
}

func readTestObserver(
	t *testing.T,
	observer prometheus.Observer,
) *dto.Metric {
	t.Helper()

	metric, ok := observer.(prometheus.Metric)
	if !ok {
		t.Fatal("expected observer to implement prometheus.Metric")
	}

	return readTestMetric(t, metric)
}
func TestMetrics_IncRequestsTotal(t *testing.T) {
	counter := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "test_requests_total",
			Help: "Test requests.",
		},
		[]string{"method", "route_id", "status"},
	)

	m := &Metrics{
		RequestsTotal: counter,
	}

	m.IncRequestsTotal("GET", "users", 200)
	m.IncRequestsTotal("GET", "users", 200)

	metric, err := counter.GetMetricWithLabelValues("GET", "users", "200")
	if err != nil {
		t.Fatal(err)
	}

	if got := readTestMetric(t, metric).GetCounter().GetValue(); got != 2 {
		t.Errorf("expected counter 2, got %v", got)
	}
}

func TestMetrics_IncRequestsTotalUsesUnknownRoute(t *testing.T) {
	counter := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "test_unknown_requests_total",
			Help: "Test requests.",
		},
		[]string{"method", "route_id", "status"},
	)

	m := &Metrics{
		RequestsTotal: counter,
	}

	m.IncRequestsTotal("POST", "", 201)

	metric, err := counter.GetMetricWithLabelValues("POST", "unknown", "201")
	if err != nil {
		t.Fatal(err)
	}

	if got := readTestMetric(t, metric).GetCounter().GetValue(); got != 1 {
		t.Errorf("expected counter 1, got %v", got)
	}
}

func TestMetrics_ObserveRequestDuration(t *testing.T) {
	histogram := prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "test_request_duration",
			Help:    "Test request duration.",
			Buckets: []float64{0.1, 0.5, 1},
		},
		[]string{"method", "route_id"},
	)

	m := &Metrics{
		RequestDuration: histogram,
	}

	duration := 250 * time.Millisecond

	m.ObserveRequestDuration("GET", "users", duration)

	metric, err := histogram.GetMetricWithLabelValues("GET", "users")
	if err != nil {
		t.Fatal(err)
	}

	result := readTestObserver(t, metric).GetHistogram()

	if result.GetSampleCount() != 1 {
		t.Errorf("expected sample count 1, got %d", result.GetSampleCount())
	}

	expectedSum := duration.Seconds()

	if result.GetSampleSum() != expectedSum {
		t.Errorf(
			"expected sample sum %v, got %v",
			expectedSum,
			result.GetSampleSum(),
		)
	}
}

func TestMetrics_ObserveRequestDurationUsesUnknownRoute(t *testing.T) {
	histogram := prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name: "test_unknown_duration",
			Help: "Test duration.",
		},
		[]string{"method", "route_id"},
	)

	m := &Metrics{
		RequestDuration: histogram,
	}

	m.ObserveRequestDuration("GET", "", 100*time.Millisecond)

	metric, err := histogram.GetMetricWithLabelValues("GET", "unknown")
	if err != nil {
		t.Fatal(err)
	}

	result := readTestObserver(t, metric).GetHistogram()

	if result.GetSampleCount() != 1 {
		t.Errorf("expected sample count 1, got %d", result.GetSampleCount())
	}
}

func TestMetrics_ActiveRequests(t *testing.T) {
	gauge := prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "test_active_requests",
			Help: "Test active requests.",
		},
	)

	m := &Metrics{
		ActiveRequests: gauge,
	}

	m.IncActiveRequests()
	m.IncActiveRequests()

	if got := readTestMetric(t, gauge).GetGauge().GetValue(); got != 2 {
		t.Errorf("expected active requests 2, got %v", got)
	}

	m.DecActiveRequests()

	if got := readTestMetric(t, gauge).GetGauge().GetValue(); got != 1 {
		t.Errorf("expected active requests 1, got %v", got)
	}
}

func TestMetrics_NilReceiverAndCollectors(t *testing.T) {
	t.Run("nil receiver", func(t *testing.T) {
		var m *Metrics

		m.IncRequestsTotal("GET", "users", 200)
		m.ObserveRequestDuration("GET", "users", time.Second)
		m.IncActiveRequests()
		m.DecActiveRequests()
		m.SetUpstreamHealth("users", "http://localhost", true)
	})

	t.Run("nil collectors", func(t *testing.T) {
		m := &Metrics{}

		m.IncRequestsTotal("GET", "users", 200)
		m.ObserveRequestDuration("GET", "users", time.Second)
		m.IncActiveRequests()
		m.DecActiveRequests()
		m.SetUpstreamHealth("users", "http://localhost", true)
	})
}

func TestMetrics_InitAndGet(t *testing.T) {
	// Use a private registry to avoid polluting the default registry.
	registry := prometheus.NewRegistry()

	originalRegisterer := prometheus.DefaultRegisterer
	prometheus.DefaultRegisterer = registry

	t.Cleanup(func() {
		prometheus.DefaultRegisterer = originalRegisterer
	})

	// Get should lazily initialize global metrics.
	m := Get()

	if m == nil {
		t.Fatal("expected initialized Metrics, got nil")
	}

	if m.RequestsTotal == nil ||
		m.RequestDuration == nil ||
		m.ActiveRequests == nil ||
		m.UpstreamHealthy == nil {
		t.Fatal("expected all metrics collectors to be initialized")
	}

	// Init must return the already initialized singleton.
	if got := Init(prometheus.NewRegistry()); got != m {
		t.Error("Init should return the existing global Metrics instance")
	}

	// Get must return the same singleton.
	if got := Get(); got != m {
		t.Error("Get should return the existing global Metrics instance")
	}
}
