package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"janusgate/internal/config"
	"janusgate/internal/upstream"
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

func TestRouter_SkipsRoutesWithoutUpstreams(t *testing.T) {
	router := &memoryRouter{}

	route := newRouterTestRoute(
		"empty-upstream-route",
		"/empty",
		"prefix",
		"http://127.0.0.1:8081",
	)

	route.Upstreams = nil

	err := router.LoadRoutes([]config.RouteConfig{route})
	if err != nil {
		t.Fatalf("LoadRoutes returned unexpected error: %v", err)
	}

	routes := router.routes.Load()
	if routes == nil {
		t.Fatal("expected routing table to be initialized")
	}

	if len(*routes) != 0 {
		t.Fatalf("expected 0 routes, got %d", len(*routes))
	}
}

func TestRouter_DefaultsEmptyMatchTypeToPrefix(t *testing.T) {
	router := &memoryRouter{}

	route := newRouterTestRoute(
		"default-match-route",
		"/api",
		"",
		"http://127.0.0.1:8081",
	)

	route.MatchType = ""

	err := router.LoadRoutes([]config.RouteConfig{route})
	if err != nil {
		t.Fatalf("LoadRoutes returned unexpected error: %v", err)
	}

	routes := router.routes.Load()
	if routes == nil || len(*routes) != 1 {
		t.Fatal("expected exactly one loaded route")
	}

	if (*routes)[0].config.MatchType != "prefix" {
		t.Fatalf(
			"expected MatchType to be prefix, got %q",
			(*routes)[0].config.MatchType,
		)
	}
}

func TestRouter_PreservesRoutesWhenUpstreamProxyCreationFails(t *testing.T) {
	router := &memoryRouter{}

	validRoute := newRouterTestRoute(
		"valid-route",
		"/valid",
		"prefix",
		"http://127.0.0.1:8081",
	)

	if err := router.LoadRoutes([]config.RouteConfig{validRoute}); err != nil {
		t.Fatalf("failed to load valid route: %v", err)
	}

	previousRoutes := router.routes.Load()
	if previousRoutes == nil || len(*previousRoutes) != 1 {
		t.Fatal("expected one previously loaded route")
	}

	invalidRoute := newRouterTestRoute(
		"invalid-route",
		"/invalid",
		"prefix",
		"://invalid-url",
	)

	err := router.LoadRoutes([]config.RouteConfig{invalidRoute})
	if err == nil {
		t.Fatal("expected error for invalid upstream URL")
	}

	currentRoutes := router.routes.Load()
	if currentRoutes != previousRoutes {
		t.Fatal("routing table changed after proxy creation failure")
	}

	if len(*currentRoutes) != 1 || (*currentRoutes)[0].config.ID != "valid-route" {
		t.Fatal("previous valid route was not preserved")
	}
}

func TestRouter_RegistersUpstreamsInRegistry(t *testing.T) {
	registry := upstream.NewRegistry()
	router := &memoryRouter{
		registry: registry,
	}

	route := newRouterTestRoute(
		"registry-route",
		"/api",
		"prefix",
		"http://127.0.0.1:8081",
	)

	route.Upstreams = append(route.Upstreams, config.UpstreamConfig{
		URL:    "http://127.0.0.1:8082",
		Weight: 3,
	})

	route.Upstreams[0].Weight = 2

	err := router.LoadRoutes([]config.RouteConfig{route})
	if err != nil {
		t.Fatalf("LoadRoutes returned unexpected error: %v", err)
	}

	servers := registry.GetServers("registry-route")
	if len(servers) != 2 {
		t.Fatalf("expected 2 registered upstreams, got %d", len(servers))
	}

	statuses := registry.GetAllStatuses()

	expected := map[string]int{
		"http://127.0.0.1:8081": 2,
		"http://127.0.0.1:8082": 3,
	}

	for url, weight := range expected {
		status, ok := statuses[url]
		if !ok {
			t.Errorf("upstream %s was not registered", url)
			continue
		}

		if status.Weight != weight {
			t.Errorf(
				"upstream %s: expected weight %d, got %d",
				url,
				weight,
				status.Weight,
			)
		}

		if !status.IsHealthy {
			t.Errorf("upstream %s should initially be healthy", url)
		}
	}
}

func TestRouter_RegistersInvalidUpstreamWeightAsDefault(t *testing.T) {
	registry := upstream.NewRegistry()
	router := &memoryRouter{
		registry: registry,
	}

	route := newRouterTestRoute(
		"default-weight-route",
		"/api",
		"prefix",
		"http://127.0.0.1:8081",
	)

	route.Upstreams[0].Weight = 0

	err := router.LoadRoutes([]config.RouteConfig{route})
	if err != nil {
		t.Fatalf("LoadRoutes returned unexpected error: %v", err)
	}

	servers := registry.GetServers("default-weight-route")
	if len(servers) != 1 {
		t.Fatalf("expected 1 registered upstream, got %d", len(servers))
	}

	if servers[0].Weight != 1 {
		t.Fatalf("expected default weight 1, got %d", servers[0].Weight)
	}
}

func TestNewRouter_ReturnsInitializingRouterWhenInitialLoadFails(t *testing.T) {
	invalidRoute := newRouterTestRoute(
		"invalid-route",
		"/invalid",
		"prefix",
		"://invalid-url",
	)

	router := NewRouter(
		[]config.RouteConfig{invalidRoute},
		nil,
		nil,
		nil,
	)

	if router == nil {
		t.Fatal("expected NewRouter to return a router")
	}

	recorder := performRouterRequest(
		router,
		"GET",
		"/invalid",
	)

	if recorder.Code != 503 {
		t.Fatalf(
			"expected status 503, got %d",
			recorder.Code,
		)
	}
}

func TestRouter_LoadRoutesReplacesRegistryUpstreamsOnReload(t *testing.T) {
	const (
		routeID   = "shared-route"
		upstreamA = "http://127.0.0.1:8081"
		upstreamB = "http://127.0.0.1:8082"
	)

	registry := upstream.NewRegistry()

	routeA := newRouterTestRoute(
		routeID,
		"/api",
		"prefix",
		upstreamA,
	)

	router := NewRouter(
		[]config.RouteConfig{routeA},
		nil,
		registry,
		nil,
	)

	// Initially, only upstream A should be registered.
	initialServers := registry.GetServers(routeID)

	if len(initialServers) != 1 {
		t.Fatalf(
			"expected one initial upstream, got %d",
			len(initialServers),
		)
	}

	routeB := newRouterTestRoute(
		routeID,
		"/api",
		"prefix",
		upstreamB,
	)

	// Reload the route with upstream B replacing upstream A.
	if err := router.LoadRoutes([]config.RouteConfig{routeB}); err != nil {
		t.Fatalf("failed to reload routes: %v", err)
	}

	servers := registry.GetServers(routeID)

	if len(servers) != 1 {
		t.Fatalf(
			"expected exactly one upstream after reload, got %d",
			len(servers),
		)
	}

	if servers[0].URL != upstreamB {
		t.Fatalf(
			"expected upstream %s after reload, got %s",
			upstreamB,
			servers[0].URL,
		)
	}

	statuses := registry.GetAllStatuses()

	if _, exists := statuses[upstreamA]; exists {
		t.Error("removed upstream A must not remain in the registry")
	}

	if _, exists := statuses[upstreamB]; !exists {
		t.Error("new upstream B must exist in the registry")
	}
}
