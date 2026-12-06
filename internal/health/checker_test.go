package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"janusgate/internal/upstream"
)

func TestCheckerRecoversRegistryMarkedDownByPassiveHealth(t *testing.T) {
	const targetURL = "http://127.0.0.1:8081"

	registry := upstream.NewRegistry()
	registry.RegisterServer("benchmark-users", targetURL, 1)

	checker := NewChecker(registry, time.Minute)

	// Simulate a transient failure detected by Passive Health Checking.
	registry.SetHealth(targetURL, false)

	if registry.IsHealthy(targetURL) {
		t.Fatal("expected upstream to be DOWN initially")
	}

	// First successful active health check must not recover the upstream yet.
	checker.updateState(targetURL, true, "200 OK")

	if registry.IsHealthy(targetURL) {
		t.Fatal("upstream recovered before reaching rise threshold")
	}

	// Second consecutive successful check must restore the upstream.
	checker.updateState(targetURL, true, "200 OK")

	if !registry.IsHealthy(targetURL) {
		t.Fatal("expected active health checker to recover upstream after two successful checks")
	}
}

func TestCheckerRequiresTwoSuccessesAfterPassiveDown(t *testing.T) {
	const targetURL = "http://127.0.0.1:8081"

	registry := upstream.NewRegistry()
	registry.RegisterServer("benchmark-users", targetURL, 1)

	checker := NewChecker(registry, time.Minute)

	// A successful active check occurs while the upstream is healthy.
	checker.updateState(targetURL, true, "200 OK")

	if !registry.IsHealthy(targetURL) {
		t.Fatal("expected upstream to remain healthy")
	}

	// Simulate three consecutive passive failures.
	for i := 0; i < 3; i++ {
		registry.RecordPassiveResult(
			targetURL,
			upstream.PassiveResultFailure,
			3,
		)
	}

	if registry.IsHealthy(targetURL) {
		t.Fatal("expected passive health to mark upstream DOWN")
	}

	// The first successful active check AFTER DOWN
	// must not recover the upstream.
	checker.updateState(targetURL, true, "200 OK")

	if registry.IsHealthy(targetURL) {
		t.Fatal(
			"upstream recovered after only one successful check following DOWN",
		)
	}

	// The second consecutive successful active check should recover it.
	checker.updateState(targetURL, true, "200 OK")

	if !registry.IsHealthy(targetURL) {
		t.Fatal(
			"expected upstream to recover after two successful checks following DOWN",
		)
	}
}

func TestCheckerRejectsStaleActiveResultAfterPassiveDown(t *testing.T) {
	const timeout = 2 * time.Second

	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})

	var startedOnce sync.Once
	var releaseOnce sync.Once

	releaseHandler := func() {
		releaseOnce.Do(func() {
			close(release)
		})
	}
	defer releaseHandler()

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			startedOnce.Do(func() {
				close(started)
			})

			<-release

			w.WriteHeader(http.StatusOK)
		}),
	)
	defer server.Close()

	registry := upstream.NewRegistry()
	registry.RegisterServer("test-route", server.URL, 1)

	checker := NewChecker(registry, time.Minute)
	checker.client = server.Client()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		timeout,
	)
	defer cancel()

	// Start an active check and wait until the HTTP request
	// reaches the test server.
	go func() {
		checker.checkUpstream(ctx, server.URL)
		close(done)
	}()

	select {
	case <-started:
		// The active check has started.
	case <-time.After(timeout):
		t.Fatal("active health check did not reach test server")
	}

	// Simulate three consecutive passive failures while
	// the active health check is still waiting for its response.
	for i := 0; i < 3; i++ {
		registry.RecordPassiveResult(
			server.URL,
			upstream.PassiveResultFailure,
			3,
		)
	}

	if registry.IsHealthy(server.URL) {
		t.Fatal("expected passive health to mark upstream DOWN")
	}

	// Release the old active request with HTTP 200.
	releaseHandler()

	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("active health check did not finish")
	}

	// Its successful result must be rejected because
	// it belongs to the previous health generation.
	if registry.IsHealthy(server.URL) {
		t.Fatal("stale active result unexpectedly recovered upstream")
	}
}

func TestCheckerDoesNotRunOverlappingChecksForSameUpstream(t *testing.T) {
	const timeout = 2 * time.Second

	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})

	var requestCount atomic.Int32
	var startedOnce sync.Once
	var releaseOnce sync.Once

	releaseHandler := func() {
		releaseOnce.Do(func() {
			close(release)
		})
	}
	defer releaseHandler()

	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestCount.Add(1)

			startedOnce.Do(func() {
				close(started)
			})

			<-release

			w.WriteHeader(http.StatusOK)
		}),
	)
	defer server.Close()

	registry := upstream.NewRegistry()
	registry.RegisterServer("test-route", server.URL, 1)

	checker := NewChecker(registry, time.Minute)
	checker.client = server.Client()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		timeout,
	)
	defer cancel()

	// Start the first health check.
	go func() {
		checker.checkUpstream(ctx, server.URL)
		close(done)
	}()

	select {
	case <-started:
		// First request is now blocked in the HTTP handler.
	case <-time.After(timeout):
		t.Fatal("first health check did not start")
	}

	// Attempt a second health check for the same upstream.
	// It must be rejected while the first one is in-flight.
	checker.checkUpstream(ctx, server.URL)

	if got := requestCount.Load(); got != 1 {
		t.Fatalf(
			"expected exactly one concurrent health request, got %d",
			got,
		)
	}

	releaseHandler()

	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatal("first health check did not finish")
	}

	if got := requestCount.Load(); got != 1 {
		t.Fatalf(
			"expected one total health request, got %d",
			got,
		)
	}
}
