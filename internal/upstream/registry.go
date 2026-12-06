package upstream

import (
	"sync"
	"sync/atomic"
	"time"
)

// HealthTransition represents an actual upstream health state transition.
type HealthTransition uint8

const (
	HealthTransitionNone HealthTransition = iota
	HealthTransitionDown
	HealthTransitionUp
)

// PassiveResult represents the result of a real upstream request.
type PassiveResult uint8

const (
	PassiveResultNeutral PassiveResult = iota
	PassiveResultSuccess
	PassiveResultFailure
)

// ServerRegistration describes an upstream in a route configuration.
type ServerRegistration struct {
	URL    string
	Weight int
}

// RouteRegistration describes all upstreams belonging to a route.
type RouteRegistration struct {
	RouteID   string
	Upstreams []ServerRegistration
}

// Server stores upstream state and health-check counters.
//
// All non-atomic fields, including healthGeneration and the consecutive
// counters, must only be accessed while holding Registry.mu.
type Server struct {
	URL         string
	Weight      int
	IsHealthy   atomic.Bool
	LastCheck   atomic.Int64
	ActiveConns atomic.Int64

	consecutivePassiveFailures int
	consecutiveActiveFailures  int
	consecutiveActiveSuccesses int

	healthGeneration uint64
}

type ServerSnapshot struct {
	URL         string    `json:"url"`
	Weight      int       `json:"weight"`
	IsHealthy   bool      `json:"is_healthy"`
	LastCheck   time.Time `json:"last_check"`
	ActiveConns int64     `json:"active_conns"`
}

type Registry struct {
	mu         sync.RWMutex
	servers    map[string]*Server
	routePools map[string][]*Server
}

func NewRegistry() *Registry {
	return &Registry{
		servers:    make(map[string]*Server),
		routePools: make(map[string][]*Server),
	}
}

func (r *Registry) RegisterServer(routeID, targetURL string, weight int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if weight <= 0 {
		weight = 1
	}

	srv, exists := r.servers[targetURL]
	if !exists {
		srv = &Server{
			URL:    targetURL,
			Weight: weight,
		}

		srv.IsHealthy.Store(true)
		srv.LastCheck.Store(time.Now().UnixNano())

		r.servers[targetURL] = srv
	}

	pool := r.routePools[routeID]

	for _, existing := range pool {
		if existing.URL == targetURL {
			return
		}
	}

	newPool := make([]*Server, len(pool), len(pool)+1)
	copy(newPool, pool)

	newPool = append(newPool, srv)
	r.routePools[routeID] = newPool
}

// ReplaceRoutes atomically replaces all route-to-upstream registrations.
//
// Existing Server objects are reused when their URLs remain referenced.
// This preserves health state, counters, generation and active connections.
//
// Servers no longer referenced by any route are removed from the registry.
func (r *Registry) ReplaceRoutes(routes []RouteRegistration) {
	r.mu.Lock()
	defer r.mu.Unlock()

	newServers := make(map[string]*Server)
	newRoutePools := make(map[string][]*Server)

	// Track URLs already added to each route. This also handles
	// multiple registrations with the same route ID.
	routeURLs := make(map[string]map[string]struct{})

	for _, route := range routes {
		if _, exists := routeURLs[route.RouteID]; !exists {
			routeURLs[route.RouteID] = make(map[string]struct{})
		}

		for _, registration := range route.Upstreams {
			targetURL := registration.URL

			// Avoid duplicate upstream entries in a route.
			if _, exists := routeURLs[route.RouteID][targetURL]; exists {
				continue
			}

			routeURLs[route.RouteID][targetURL] = struct{}{}

			server, exists := newServers[targetURL]

			if !exists {
				// Preserve the existing server object whenever
				// the URL is still referenced by the new configuration.
				server = r.servers[targetURL]

				if server == nil {
					weight := registration.Weight
					if weight <= 0 {
						weight = 1
					}

					server = &Server{
						URL:    targetURL,
						Weight: weight,
					}

					server.IsHealthy.Store(true)
					server.LastCheck.Store(time.Now().UnixNano())
				}

				newServers[targetURL] = server
			}

			newRoutePools[route.RouteID] = append(
				newRoutePools[route.RouteID],
				server,
			)
		}
	}

	// Publish the new registry maps while holding the same lock.
	r.servers = newServers
	r.routePools = newRoutePools
}

// SetHealth forcefully sets the health state.
//
// This method is intended for explicit administrative operations,
// initialization, tests and compatibility with existing callers.
//
// It resets all health counters and advances the generation,
// invalidating active health checks started against an older state.
func (r *Registry) SetHealth(targetURL string, isHealthy bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	server, exists := r.servers[targetURL]
	if !exists {
		return
	}

	server.consecutivePassiveFailures = 0
	server.consecutiveActiveFailures = 0
	server.consecutiveActiveSuccesses = 0

	server.IsHealthy.Store(isHealthy)
	server.healthGeneration++

	server.LastCheck.Store(time.Now().UnixNano())
}

func (r *Registry) GetServers(routeID string) []*Server {
	r.mu.RLock()
	pool := r.routePools[routeID]
	r.mu.RUnlock()

	return pool
}

func (r *Registry) GetHealthyServers(routeID string) []*Server {
	r.mu.RLock()
	pool := r.routePools[routeID]
	r.mu.RUnlock()

	if len(pool) == 0 {
		return nil
	}

	healthy := make([]*Server, 0, len(pool))

	for _, srv := range pool {
		if srv.IsHealthy.Load() {
			healthy = append(healthy, srv)
		}
	}

	return healthy
}

func (r *Registry) GetAllStatuses() map[string]ServerSnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()

	snapshot := make(map[string]ServerSnapshot, len(r.servers))

	for url, server := range r.servers {
		snapshot[url] = ServerSnapshot{
			URL:         server.URL,
			Weight:      server.Weight,
			IsHealthy:   server.IsHealthy.Load(),
			LastCheck:   time.Unix(0, server.LastCheck.Load()),
			ActiveConns: server.ActiveConns.Load(),
		}
	}

	return snapshot
}

func (r *Registry) IsHealthy(targetURL string) bool {
	r.mu.RLock()
	server, exists := r.servers[targetURL]
	r.mu.RUnlock()

	if !exists {
		return false
	}

	return server.IsHealthy.Load()
}

// RecordPassiveResult records the result of a real upstream request.
//
// Success:
//   - Resets the passive failure streak.
//   - Never recovers an unhealthy upstream.
//
// Failure:
//   - Increments consecutive passive failures.
//   - Marks a healthy upstream DOWN after failureThreshold failures.
//   - Invalidates pending active recovery progress while the upstream is DOWN.
//
// Neutral:
//   - Does not change health state or any health counter.
func (r *Registry) RecordPassiveResult(
	targetURL string,
	result PassiveResult,
	failureThreshold int,
) bool {
	if failureThreshold <= 0 {
		failureThreshold = 1
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	server, exists := r.servers[targetURL]
	if !exists {
		return false
	}

	switch result {
	case PassiveResultNeutral:
		return false

	case PassiveResultSuccess:
		server.consecutivePassiveFailures = 0
		server.LastCheck.Store(time.Now().UnixNano())

		return false

	case PassiveResultFailure:
		server.LastCheck.Store(time.Now().UnixNano())

		// Saturate the counter at the configured threshold.
		if server.consecutivePassiveFailures < failureThreshold {
			server.consecutivePassiveFailures++
		}

		// A passive failure while DOWN invalidates active recovery
		// progress and any active result started against the old state.
		if !server.IsHealthy.Load() {
			server.consecutiveActiveSuccesses = 0
			server.consecutiveActiveFailures = 0
			server.healthGeneration++

			return false
		}

		if server.consecutivePassiveFailures < failureThreshold {
			return false
		}

		// The failure threshold has been reached.
		server.IsHealthy.Store(false)

		server.consecutiveActiveFailures = 0
		server.consecutiveActiveSuccesses = 0

		// Invalidate active checks started before this transition.
		server.healthGeneration++

		return true

	default:
		return false
	}
}

// GetHealthGeneration returns the current health generation.
//
// Active health checks must capture this value before starting
// and provide it when recording their result.
func (r *Registry) GetHealthGeneration(
	targetURL string,
) (uint64, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	server, exists := r.servers[targetURL]
	if !exists {
		return 0, false
	}

	return server.healthGeneration, true
}

// RecordActiveResult records an active health-check result.
//
// Results from an older health generation are rejected.
//
// Recovery requires riseThreshold consecutive successful active checks.
// Failure requires fallThreshold consecutive unsuccessful active checks.
func (r *Registry) RecordActiveResult(
	targetURL string,
	expectedGeneration uint64,
	isHealthy bool,
	fallThreshold int,
	riseThreshold int,
) (HealthTransition, bool) {
	if fallThreshold <= 0 {
		fallThreshold = 1
	}

	if riseThreshold <= 0 {
		riseThreshold = 1
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	server, exists := r.servers[targetURL]
	if !exists {
		return HealthTransitionNone, false
	}

	// Reject a result if the health state changed after
	// the active check captured its generation.
	if server.healthGeneration != expectedGeneration {
		return HealthTransitionNone, false
	}

	server.LastCheck.Store(time.Now().UnixNano())

	if isHealthy {
		server.consecutiveActiveFailures = 0

		// The upstream is already healthy.
		// Successful active checks do not need to change its state.
		if server.IsHealthy.Load() {
			server.consecutiveActiveSuccesses = 0

			return HealthTransitionNone, true
		}

		// The upstream is DOWN. Count successful recovery checks.
		server.consecutiveActiveSuccesses++

		if server.consecutiveActiveSuccesses < riseThreshold {
			return HealthTransitionNone, true
		}

		// Recovery threshold reached.
		server.IsHealthy.Store(true)

		server.consecutiveActiveSuccesses = 0
		server.consecutiveActiveFailures = 0
		server.consecutivePassiveFailures = 0

		server.healthGeneration++

		return HealthTransitionUp, true
	}

	// A failed active check resets the recovery success streak.
	server.consecutiveActiveSuccesses = 0

	// An already unhealthy upstream does not need another
	// DOWN transition.
	if !server.IsHealthy.Load() {
		server.consecutiveActiveFailures = 0

		return HealthTransitionNone, true
	}

	server.consecutiveActiveFailures++

	if server.consecutiveActiveFailures < fallThreshold {
		return HealthTransitionNone, true
	}

	// Failure threshold reached.
	server.IsHealthy.Store(false)

	server.consecutiveActiveFailures = 0
	server.consecutiveActiveSuccesses = 0
	server.consecutivePassiveFailures = 0

	server.healthGeneration++

	return HealthTransitionDown, true
}
