package metrics

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type serverTestLogHandler struct {
	messages chan string
}

func (h *serverTestLogHandler) Enabled(
	context.Context,
	slog.Level,
) bool {
	return true
}

func (h *serverTestLogHandler) Handle(
	_ context.Context,
	record slog.Record,
) error {
	select {
	case h.messages <- record.Message:
	default:
	}
	return nil
}

func (h *serverTestLogHandler) WithAttrs([]slog.Attr) slog.Handler {
	return h
}

func (h *serverTestLogHandler) WithGroup(string) slog.Handler {
	return h
}

// metricsTestListenerPort extracts and validates the TCP listener port.
func metricsTestListenerPort(t *testing.T, listener net.Listener) int {
	t.Helper()

	_, portText, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatalf("failed to parse listener address: %v", err)
	}

	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("failed to convert listener port: %v", err)
	}

	return port
}

func TestNewServer_ConfiguresMetricsEndpoint(t *testing.T) {
	registry := prometheus.NewRegistry()

	gauge := prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "test_server_metric",
			Help: "Test metric exposed by metrics server.",
		},
	)

	gauge.Set(7)
	registry.MustRegister(gauge)

	server := NewServer(9090, registry)

	if server == nil || server.server == nil {
		t.Fatal("expected initialized metrics server")
	}

	if server.server.Addr != ":9090" {
		t.Errorf(
			"expected address :9090, got %q",
			server.server.Addr,
		)
	}

	if server.server.ReadHeaderTimeout != 3*time.Second {
		t.Errorf(
			"unexpected ReadHeaderTimeout: %v",
			server.server.ReadHeaderTimeout,
		)
	}

	if server.server.ReadTimeout != 5*time.Second {
		t.Errorf(
			"unexpected ReadTimeout: %v",
			server.server.ReadTimeout,
		)
	}

	if server.server.WriteTimeout != 10*time.Second {
		t.Errorf(
			"unexpected WriteTimeout: %v",
			server.server.WriteTimeout,
		)
	}

	if server.server.IdleTimeout != 30*time.Second {
		t.Errorf(
			"unexpected IdleTimeout: %v",
			server.server.IdleTimeout,
		)
	}

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)

	server.server.Handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf(
			"expected status 200, got %d",
			recorder.Code,
		)
	}

	if !containsMetric(recorder.Body.String(), "test_server_metric") {
		t.Errorf(
			"expected metrics endpoint to expose test_server_metric, got:\n%s",
			recorder.Body.String(),
		)
	}

	notFoundRecorder := httptest.NewRecorder()
	notFoundReq := httptest.NewRequest(http.MethodGet, "/unknown", nil)

	server.server.Handler.ServeHTTP(notFoundRecorder, notFoundReq)

	if notFoundRecorder.Code != http.StatusNotFound {
		t.Errorf(
			"expected status 404 for unknown path, got %d",
			notFoundRecorder.Code,
		)
	}
}

func containsMetric(body, name string) bool {
	return len(body) > 0 && contains(body, name)
}

func contains(body, value string) bool {
	return len(body) >= len(value) &&
		findSubstring(body, value)
}

func findSubstring(body, value string) bool {
	for i := 0; i+len(value) <= len(body); i++ {
		if body[i:i+len(value)] == value {
			return true
		}
	}
	return false
}

func TestNewServer_UsesDefaultGathererWhenNil(t *testing.T) {
	server := NewServer(9090, nil)

	if server == nil {
		t.Fatal("expected server, got nil")
	}

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)

	server.server.Handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf(
			"expected status 200, got %d",
			recorder.Code,
		)
	}
}

func TestMetricsServer_StartAndShutdown(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to reserve port: %v", err)
	}

	port := metricsTestListenerPort(t, listener)

	if err := listener.Close(); err != nil {
		t.Fatalf("failed to release port: %v", err)
	}

	registry := prometheus.NewRegistry()
	server := NewServer(port, registry)

	server.Start()

	client := &http.Client{
		Timeout: 500 * time.Millisecond,
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/metrics", port)

	deadline := time.Now().Add(3 * time.Second)

	started := false

	for time.Now().Before(deadline) {
		resp, err := client.Get(url)

		if err == nil {
			if resp.StatusCode != http.StatusOK {
				if closeErr := resp.Body.Close(); closeErr != nil {
					t.Errorf(
						"failed to close response body: %v",
						closeErr,
					)
				}

				t.Fatalf(
					"expected status 200, got %d",
					resp.StatusCode,
				)
			}

			if closeErr := resp.Body.Close(); closeErr != nil {
				t.Errorf(
					"failed to close response body: %v",
					closeErr,
				)
			}

			started = true
			break
		}

		time.Sleep(10 * time.Millisecond)
	}

	if !started {
		t.Fatal("metrics server did not start")
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		2*time.Second,
	)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown returned unexpected error: %v", err)
	}

	// Verify that the server no longer accepts requests.
	resp, err := client.Get(url)

	if resp != nil && resp.Body != nil {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Errorf(
				"failed to close response body after shutdown: %v",
				closeErr,
			)
		}
	}

	if err == nil {
		t.Fatal("expected request to fail after server shutdown")
	}
}

func TestMetricsServer_StartLogsListenError(t *testing.T) {
	listener, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("failed to reserve port: %v", err)
	}

	defer func() {
		if err := listener.Close(); err != nil {
			t.Errorf("failed to close listener: %v", err)
		}
	}()

	port := metricsTestListenerPort(t, listener)

	messages := make(chan string, 4)

	handler := &serverTestLogHandler{
		messages: messages,
	}

	previousLogger := slog.Default()
	slog.SetDefault(slog.New(handler))

	t.Cleanup(func() {
		slog.SetDefault(previousLogger)
	})

	server := NewServer(port, prometheus.NewRegistry())
	server.Start()

	timeout := time.After(2 * time.Second)

	for {
		select {
		case message := <-messages:
			if message == "Metrics server error" {
				return
			}

		case <-timeout:
			t.Fatal("expected metrics server listen error to be logged")
		}
	}
}

func TestMetricsServer_ShutdownBeforeStart(t *testing.T) {
	server := NewServer(0, prometheus.NewRegistry())

	ctx, cancel := context.WithTimeout(
		context.Background(),
		time.Second,
	)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		t.Errorf(
			"expected shutdown before start to succeed, got %v",
			err,
		)
	}
}

// Ensure the test port is a valid TCP port.
func TestMetricsServer_PortFormatting(t *testing.T) {
	server := NewServer(9091, nil)

	expected := ":" + strconv.Itoa(9091)

	if server.server.Addr != expected {
		t.Errorf(
			"expected address %q, got %q",
			expected,
			server.server.Addr,
		)
	}
}
