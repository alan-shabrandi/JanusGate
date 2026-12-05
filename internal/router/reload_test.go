package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"janusgate/internal/config"
)

func TestRouter_LoadRoutesReplacesExistingRoutes(t *testing.T) {
	oldServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("old-upstream"))
		}),
	)
	defer oldServer.Close()

	newServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("new-upstream"))
		}),
	)
	defer newServer.Close()

	oldRoute := newRouterTestRoute(
		"old-route",
		"/old",
		"prefix",
		oldServer.URL,
	)

	router := NewRouter(
		[]config.RouteConfig{oldRoute},
		nil,
		nil,
		nil,
	)

	newRoute := newRouterTestRoute(
		"new-route",
		"/new",
		"prefix",
		newServer.URL,
	)

	if err := router.LoadRoutes([]config.RouteConfig{newRoute}); err != nil {
		t.Fatalf("failed to reload routes: %v", err)
	}

	// The old route should no longer exist.
	oldResponse := performRouterRequest(
		router,
		http.MethodGet,
		"/old/users",
	)

	if oldResponse.Code != http.StatusNotFound {
		t.Errorf(
			"expected old route to return 404, got %d",
			oldResponse.Code,
		)
	}

	// The new route should work.
	newResponse := performRouterRequest(
		router,
		http.MethodGet,
		"/new/users",
	)

	if newResponse.Code != http.StatusOK {
		t.Fatalf(
			"expected new route status 200, got %d",
			newResponse.Code,
		)
	}

	if got := strings.TrimSpace(newResponse.Body.String()); got != "new-upstream" {
		t.Errorf(
			"expected new-upstream, got %q",
			got,
		)
	}
}

func TestRouter_LoadRoutesPreservesPreviousRoutesOnError(t *testing.T) {
	upstreamServer := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("stable-upstream"))
		}),
	)
	defer upstreamServer.Close()

	validRoute := newRouterTestRoute(
		"stable-route",
		"/stable",
		"prefix",
		upstreamServer.URL,
	)

	router := NewRouter(
		[]config.RouteConfig{validRoute},
		nil,
		nil,
		nil,
	)

	invalidRoute := newRouterTestRoute(
		"invalid-route",
		"",
		"prefix",
		upstreamServer.URL,
	)

	err := router.LoadRoutes([]config.RouteConfig{invalidRoute})

	if err == nil {
		t.Fatal("expected error when loading route with empty path")
	}

	// The failed reload must not replace the previous routing table.
	recorder := performRouterRequest(
		router,
		http.MethodGet,
		"/stable/users",
	)

	if recorder.Code != http.StatusOK {
		t.Fatalf(
			"expected previous route to remain available with status 200, got %d",
			recorder.Code,
		)
	}

	if got := strings.TrimSpace(recorder.Body.String()); got != "stable-upstream" {
		t.Errorf(
			"expected stable-upstream, got %q",
			got,
		)
	}
}

func TestRouter_ConcurrentRequestsDuringReload(t *testing.T) {
	const (
		workerCount       = 6
		requestsPerWorker = 30
		reloadCount       = 30
	)

	serverA := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("upstream-a"))
		}),
	)
	defer serverA.Close()

	serverB := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("upstream-b"))
		}),
	)
	defer serverB.Close()

	routeA := newRouterTestRoute(
		"shared-route",
		"/api",
		"prefix",
		serverA.URL,
	)

	routeB := newRouterTestRoute(
		"shared-route",
		"/api",
		"prefix",
		serverB.URL,
	)

	router := NewRouter(
		[]config.RouteConfig{routeA},
		nil,
		nil,
		nil,
	)

	start := make(chan struct{})

	totalRequests := workerCount * requestsPerWorker
	errorsCh := make(chan error, totalRequests+reloadCount)

	var wg sync.WaitGroup

	// Start concurrent request workers.
	for worker := 0; worker < workerCount; worker++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			<-start

			for i := 0; i < requestsPerWorker; i++ {
				recorder := performRouterRequest(
					router,
					http.MethodGet,
					"/api/users",
				)

				if recorder.Code != http.StatusOK {
					errorsCh <- fmt.Errorf(
						"unexpected HTTP status: %d",
						recorder.Code,
					)
					continue
				}

				body := strings.TrimSpace(recorder.Body.String())

				if body != "upstream-a" && body != "upstream-b" {
					errorsCh <- fmt.Errorf(
						"unexpected upstream response: %q",
						body,
					)
				}
			}
		}()
	}

	// Start route reloads concurrently with requests.
	wg.Add(1)

	go func() {
		defer wg.Done()

		<-start

		for i := 0; i < reloadCount; i++ {
			route := routeA

			if i%2 == 0 {
				route = routeB
			}

			if err := router.LoadRoutes(
				[]config.RouteConfig{route},
			); err != nil {
				errorsCh <- fmt.Errorf(
					"reload %d failed: %w",
					i,
					err,
				)
			}
		}
	}()

	// Release all workers at approximately the same time.
	close(start)

	wg.Wait()
	close(errorsCh)

	for err := range errorsCh {
		t.Error(err)
	}
}
