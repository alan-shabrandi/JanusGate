package router

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync/atomic"
	"time"

	"janusgate/internal/auth"
	"janusgate/internal/circuitbreaker"
	"janusgate/internal/config"
	"janusgate/internal/loadbalance"
	"janusgate/internal/middleware"
	"janusgate/internal/proxy"
	"janusgate/internal/ratelimit"
	"janusgate/internal/upstream"

	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	oteltrace "go.opentelemetry.io/otel/trace"
)

var (
	ErrRouteNotFound = errors.New("route not found")
	ErrInvalidPath   = errors.New("invalid route path")
)

const (
	cbTimeout            = 10 * time.Second
	cbMinRequestsToTrip  = 5
	cbFailureRatioToTrip = 0.5
)

type ErrorResponse struct {
	Error     string    `json:"error"`
	Message   string    `json:"message"`
	Path      string    `json:"path"`
	Code      int       `json:"code"`
	Timestamp time.Time `json:"timestamp"`
}

type Router interface {
	LoadRoutes(routes []config.RouteConfig) error
	http.Handler
}

type routeEntry struct {
	config  config.RouteConfig
	handler http.Handler
}

type memoryRouter struct {
	routes   atomic.Pointer[[]routeEntry]
	tokenMgr auth.TokenManager
	registry *upstream.Registry
	limiter  ratelimit.RateLimiter
}

func NewRouter(
	routes []config.RouteConfig,
	tokenMgr auth.TokenManager,
	reg *upstream.Registry,
	limiter ratelimit.RateLimiter,
) Router {
	r := &memoryRouter{
		tokenMgr: tokenMgr,
		registry: reg,
		limiter:  limiter,
	}

	if err := r.LoadRoutes(routes); err != nil {
		slog.Error("Failed to load initial routes", "error", err)
	}

	return r
}

func circuitBreakerConfig(route config.RouteConfig) *circuitbreaker.Config {
	if !route.CircuitBreaker.Enabled {
		return nil
	}

	maxRequests := route.CircuitBreaker.MaxRequests
	if maxRequests <= 0 {
		maxRequests = 1
	}

	return &circuitbreaker.Config{
		Name:               route.ID,
		MaxRequests:        uint32(maxRequests),
		Timeout:            cbTimeout,
		MinRequestsToTrip:  cbMinRequestsToTrip,
		FailureRatioToTrip: cbFailureRatioToTrip,
	}
}

func (r *memoryRouter) LoadRoutes(routes []config.RouteConfig) error {
	newRoutes := make([]routeEntry, 0, len(routes))
	registryRoutes := make([]upstream.RouteRegistration, 0, len(routes))

	for _, route := range routes {
		if len(route.Upstreams) == 0 {
			slog.Warn(
				"Route has no upstreams configured, skipping...",
				"route_id", route.ID,
			)
			continue
		}

		if route.PathPrefix == "" {
			return fmt.Errorf(
				"route %s has empty path_prefix",
				route.ID,
			)
		}

		if route.RequiresAuth && r.tokenMgr == nil {
			return fmt.Errorf(
				"route %s requires authentication but token manager is nil",
				route.ID,
			)
		}

		if route.MatchType == "" {
			route.MatchType = "prefix"
		}

		cbConfig := circuitBreakerConfig(route)

		upstreamProxies := make(map[string]http.Handler, len(route.Upstreams))

		for _, u := range route.Upstreams {
			revProxy, err := proxy.NewProxy(
				u.URL,
				cbConfig,
				route.Retry,
				r.registry,
			)
			if err != nil {
				return fmt.Errorf(
					"failed to create proxy for route %s (upstream %s): %w",
					route.ID,
					u.URL,
					err,
				)
			}

			upstreamProxies[u.URL] = revProxy
		}

		balancer := loadbalance.NewBalancer(route.LBStrategy)
		routeID := route.ID

		var dynamicHandler http.Handler = http.HandlerFunc(
			func(w http.ResponseWriter, req *http.Request) {
				if r.registry == nil {
					if primary, ok := upstreamProxies[route.Upstreams[0].URL]; ok {
						primary.ServeHTTP(w, req)
						return
					}

					writeJSONError(
						w,
						http.StatusServiceUnavailable,
						"Service Unavailable",
						"No upstream available",
						req.URL.Path,
					)
					return
				}

				maxAttempts := 1
				if route.Retry.Attempts > 0 {
					maxAttempts = route.Retry.Attempts + 1
				}

				triedServers := make(map[string]bool)

				for attempt := 0; attempt < maxAttempts; attempt++ {
					healthyServers := r.registry.GetHealthyServers(routeID)

					var availableServers []*upstream.Server

					for _, srv := range healthyServers {
						if !triedServers[srv.URL] {
							availableServers = append(
								availableServers,
								srv,
							)
						}
					}

					if len(availableServers) == 0 {
						if attempt > 0 {
							break
						}

						writeJSONError(
							w,
							http.StatusServiceUnavailable,
							"Service Unavailable",
							"No healthy upstream servers available for this route",
							req.URL.Path,
						)
						return
					}

					var selectedServer *upstream.Server
					var err error

					if keyedBalancer, ok := balancer.(loadbalance.KeyedBalancer); ok {
						clientIP := getClientIP(req)

						selectedServer, err = keyedBalancer.NextWithKey(
							availableServers,
							clientIP,
						)
					} else {
						selectedServer, err = balancer.Next(availableServers)
					}

					if err != nil || selectedServer == nil {
						writeJSONError(
							w,
							http.StatusServiceUnavailable,
							"Service Unavailable",
							"Failed to select healthy upstream server",
							req.URL.Path,
						)
						return
					}

					handler, ok := upstreamProxies[selectedServer.URL]
					if !ok {
						writeJSONError(
							w,
							http.StatusBadGateway,
							"Bad Gateway",
							"Selected upstream handler not found",
							req.URL.Path,
						)
						return
					}

					triedServers[selectedServer.URL] = true

					selectedServer.ActiveConns.Add(1)

					if maxAttempts == 1 {
						func() {
							defer selectedServer.ActiveConns.Add(-1)
							handler.ServeHTTP(w, req)
						}()
						return
					}

					rec := httptest.NewRecorder()

					func() {
						defer selectedServer.ActiveConns.Add(-1)
						handler.ServeHTTP(rec, req)
					}()

					if rec.Code < 500 || attempt == maxAttempts-1 {
						for k, v := range rec.Header() {
							w.Header()[k] = v
						}

						w.WriteHeader(rec.Code)
						_, _ = w.Write(rec.Body.Bytes())
						return
					}

					if route.Retry.InitialInterval > 0 {
						time.Sleep(route.Retry.InitialInterval)
					}
				}

				writeJSONError(
					w,
					http.StatusBadGateway,
					"Bad Gateway",
					"All retries to upstream servers failed",
					req.URL.Path,
				)
			},
		)

		if route.StripPrefix {
			dynamicHandler = proxy.StripPrefix(
				route.PathPrefix,
				dynamicHandler,
			)
		}

		pipeline := middleware.New()
		pipeline = pipeline.Use(middleware.Timeout(route.Timeout))

		if r.limiter != nil &&
			route.RateLimit.Enabled &&
			route.RateLimit.RequestsPerSecond > 0 {

			pipeline = pipeline.Use(
				middleware.RateLimit(
					r.limiter,
					route.RateLimit.RequestsPerSecond,
					time.Second,
				),
			)
		}

		if route.RequiresAuth {
			pipeline = pipeline.Use(
				middleware.Authenticate(r.tokenMgr),
			)

			slog.Info(
				"Route loaded [PRIVATE]",
				"id", route.ID,
				"path", route.PathPrefix,
				"upstreams_count", len(route.Upstreams),
				"lb_strategy", route.LBStrategy,
			)
		} else {
			slog.Info(
				"Route loaded [PUBLIC]",
				"id", route.ID,
				"path", route.PathPrefix,
				"upstreams_count", len(route.Upstreams),
				"lb_strategy", route.LBStrategy,
			)
		}

		finalHandler := pipeline.Then(dynamicHandler)

		newRoutes = append(newRoutes, routeEntry{
			config:  route,
			handler: finalHandler,
		})

		if r.registry != nil {
			registrations := make(
				[]upstream.ServerRegistration,
				0,
				len(route.Upstreams),
			)

			for _, u := range route.Upstreams {
				registrations = append(
					registrations,
					upstream.ServerRegistration{
						URL:    u.URL,
						Weight: u.Weight,
					},
				)
			}

			registryRoutes = append(
				registryRoutes,
				upstream.RouteRegistration{
					RouteID:   route.ID,
					Upstreams: registrations,
				},
			)
		}
	}

	if r.registry != nil {
		r.registry.ReplaceRoutes(registryRoutes)
	}

	r.routes.Store(&newRoutes)

	slog.Info(
		"Router state atomically updated with new routing table and load balancers",
		"total_routes",
		len(newRoutes),
	)

	return nil
}

func (r *memoryRouter) ServeHTTP(
	w http.ResponseWriter,
	req *http.Request,
) {
	if req.URL.Path == "/healthz" || req.URL.Path == "/health" {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
		return
	}

	routesPtr := r.routes.Load()

	if routesPtr == nil {
		writeJSONError(
			w,
			http.StatusServiceUnavailable,
			"Service Unavailable",
			"Gateway is initializing",
			req.URL.Path,
		)
		return
	}

	currentRoutes := *routesPtr

	cleanPath := path.Clean(req.URL.Path)

	var matchedHandler http.Handler
	var matchedRoute string

	methodMatched := false
	pathMatched := false
	longestPrefix := -1

	// Exact path matching.
	for _, entry := range currentRoutes {
		if entry.config.MatchType == "exact" &&
			entry.config.PathPrefix == cleanPath {

			pathMatched = true

			if isMethodAllowed(entry.config.Methods, req.Method) {
				matchedHandler = entry.handler
				matchedRoute = entry.config.PathPrefix
				methodMatched = true
				break
			}
		}
	}

	// Prefix path matching.
	// The longest matching prefix takes precedence.
	if matchedHandler == nil {
		for _, entry := range currentRoutes {
			if entry.config.MatchType == "prefix" {
				prefix := entry.config.PathPrefix

				if strings.HasPrefix(cleanPath, prefix) &&
					(len(cleanPath) == len(prefix) ||
						cleanPath[len(prefix)] == '/' ||
						prefix[len(prefix)-1] == '/') {

					if len(prefix) > longestPrefix {
						pathMatched = true

						if isMethodAllowed(entry.config.Methods, req.Method) {
							longestPrefix = len(prefix)
							matchedHandler = entry.handler
							matchedRoute = prefix
							methodMatched = true
						}
					}
				}
			}
		}
	}

	if matchedHandler != nil {
		// Update the active OpenTelemetry span with the matched route.
		// The tracing middleware creates the span before the router
		// matches the request, so the route is added here.
		span := oteltrace.SpanFromContext(req.Context())

		if span.SpanContext().IsValid() {
			span.SetName(
				fmt.Sprintf(
					"HTTP %s %s",
					req.Method,
					matchedRoute,
				),
			)

			span.SetAttributes(
				semconv.HTTPRouteKey.String(matchedRoute),
			)
		}

		matchedHandler.ServeHTTP(w, req)
		return
	}

	if pathMatched && !methodMatched {
		writeJSONError(
			w,
			http.StatusMethodNotAllowed,
			"Method Not Allowed",
			fmt.Sprintf(
				"HTTP method %s is not allowed for this route",
				req.Method,
			),
			cleanPath,
		)
		return
	}

	writeJSONError(
		w,
		http.StatusNotFound,
		"Not Found",
		"No matching route found for the requested path",
		cleanPath,
	)
}

func getClientIP(req *http.Request) string {
	if xff := req.Header.Get("X-Forwarded-For"); xff != "" {
		if idx := strings.IndexByte(xff, ','); idx != -1 {
			return strings.TrimSpace(xff[:idx])
		}

		return strings.TrimSpace(xff)
	}

	if xreal := req.Header.Get("X-Real-IP"); xreal != "" {
		return strings.TrimSpace(xreal)
	}

	return req.RemoteAddr
}

func isMethodAllowed(
	allowedMethods []string,
	reqMethod string,
) bool {
	if len(allowedMethods) == 0 {
		return true
	}

	for _, m := range allowedMethods {
		if m == reqMethod || strings.EqualFold(m, reqMethod) {
			return true
		}
	}

	return false
}

func writeJSONError(
	w http.ResponseWriter,
	statusCode int,
	errType string,
	message string,
	path string,
) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)

	resp := ErrorResponse{
		Error:     errType,
		Message:   message,
		Path:      path,
		Code:      statusCode,
		Timestamp: time.Now().UTC(),
	}

	_ = json.NewEncoder(w).Encode(resp)
}
