# JanusGate

<p align="center">
  <img src="assets/janusgate-banner.png" alt="JanusGate" width="720" />
</p>

<p align="center">
  <strong>A stateless, high-performance API gateway and reverse proxy written in Go.</strong>
</p>

<p align="center">
  A shared edge layer for routing, JWT authentication, distributed rate limiting,
  upstream resilience, and observability in microservice architectures.
</p>

<p align="center">
  <a href="https://github.com/alan-shabrandi/JanusGate/actions">
    <img src="https://img.shields.io/github/actions/workflow/status/alan-shabrandi/JanusGate/ci.yml?style=flat-square&label=CI" alt="CI status" />
  </a>
  <img src="https://img.shields.io/badge/Go-1.27%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.27+" />
  <img src="https://img.shields.io/badge/License-MIT-lightgrey?style=flat-square" alt="MIT License" />
  <a href="https://codecov.io/gh/alan-shabrandi/JanusGate">
    <img src="https://codecov.io/gh/alan-shabrandi/JanusGate/graph/badge.svg" alt="Coverage" />
  </a>
</p>

<p align="center">
  <a href="#architecture">Architecture</a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#configuration">Configuration</a> ·
  <a href="#observability">Observability</a> ·
  <a href="#testing">Testing</a>
</p>

---

## Overview

Microservices often repeat the same infrastructure concerns: request routing, authentication, rate limiting, retries, health checks, and telemetry. JanusGate centralizes these cross-cutting concerns at the edge so that upstream services can focus on business logic.

JanusGate is designed around a **stateless gateway process**. Replicas can serve requests independently; Redis provides shared state only for routes that enable distributed rate limiting. Routing configuration is loaded from YAML and published as an atomically replaceable snapshot.

### Engineering highlights

- **Route-aware reverse proxying** — prefix and exact matching, allowed HTTP methods, optional path stripping, and per-route timeouts.
- **Multiple load-balancing strategies** — round-robin, weighted round-robin, least connections, and IP hash.
- **Distributed rate limiting** — Redis-backed, with an atomic Lua operation and lazy Redis initialization.
- **JWT authentication** — enabled per route, with secrets supplied through the environment.
- **Upstream resilience** — active health checks, retries for idempotent methods, and circuit-breaker protection.
- **Safe configuration reloads** — an atomic routing-table swap lets new requests use the new snapshot while in-flight requests continue on the snapshot they already received.
- **Observability** — structured request logs, request IDs, Prometheus metrics, OpenTelemetry traces over OTLP/gRPC, Jaeger, and pprof.
- **Operational controls** — configurable gateway startup flags and graceful shutdown with a bounded HTTP drain period.

## Architecture

Requests pass through global middleware before route matching. Once a route is selected, the request enters that route's configured middleware pipeline and is forwarded to a selected healthy upstream.

```mermaid
flowchart LR
    Client[Client] -->|HTTP| Gateway[JanusGate :8080]

    subgraph Global[Global middleware]
        direction TB
        Recovery[Recovery] --> RequestID[Request ID]
        RequestID --> Trace[OpenTelemetry tracing]
        Trace --> Logger[Structured logging]
        Logger --> Metrics[Prometheus metrics]
    end

    Gateway --> Recovery
    Metrics --> Match[Route matching\nAtomic routing snapshot]

    subgraph Route[Per-route pipeline]
        direction TB
        Timeout[Timeout] --> Limit{Rate limit enabled?}
        Limit -->|Rejected| TooMany[429 Too Many Requests]
        Limit -->|Allowed or disabled| Auth{JWT required?}
        Auth -->|Invalid| Unauthorized[401 Unauthorized]
        Auth -->|Valid or disabled| Proxy[Reverse proxy\nLoad balancing and resilience]
    end

    Match --> Timeout
    Proxy --> Upstreams[Upstream services]
    Health[Active health checker] -.-> Upstreams
    Limit <-->|Atomic Lua operation| Redis[(Redis)]
    Trace -.->|OTLP/gRPC| Jaeger[Jaeger]
    Metrics -.->|Scrape| Prometheus[Prometheus]
    Prometheus --> Grafana[Grafana]
```

### Request lifecycle

1. Global middleware handles recovery, request IDs, tracing, logging, and metrics.
2. The router matches the request using the configured exact or prefix rule.
3. The selected route applies its timeout and any enabled rate-limit and authentication middleware.
4. The load balancer selects a healthy upstream.
5. The reverse proxy forwards the request and applies the configured retry behavior and circuit-breaker protection.
6. The response is returned through the gateway middleware chain.

## Features

| Area           | Capability                                                                                                                    |
| -------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Routing        | Exact and prefix matching, per-route methods, optional path stripping, and per-route timeouts                                 |
| Configuration  | YAML configuration, file watching, SIGHUP-triggered reload on supported Unix-like systems, and atomic route-table replacement |
| Load balancing | Round-robin, weighted round-robin, least connections, and IP hash                                                             |
| Rate limiting  | Distributed Redis-backed limiter using an atomic Lua operation; initialized only when a route requires it                     |
| Authentication | Per-route JWT validation; secret supplied through `JANUS_AUTH_JWT_SECRET`                                                     |
| Resilience     | Active upstream health checks, idempotent-method retries, and circuit-breaker protection                                      |
| Observability  | Structured logs, `X-Request-Id`, Prometheus metrics, OpenTelemetry/OTLP tracing, Jaeger, Grafana, and pprof                   |
| Operations     | `-config` and `-pprof` flags; graceful shutdown with a five-second HTTP drain timeout                                         |

## Design decisions and trade-offs

| Decision                       | Why                                                                                  | Trade-off                                                                                                                                 |
| ------------------------------ | ------------------------------------------------------------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------- |
| Stateless gateway replicas     | Any replica can handle any request; shared rate-limit state lives in Redis           | Redis is an operational dependency for routes that enable rate limiting                                                                   |
| Lazy Redis initialization      | A gateway with no rate-limited routes does not need to connect to Redis              | Enabling rate limiting later requires a successful Redis initialization before the new routes can be activated                            |
| Atomic Redis Lua operation     | The rate-limit check and update happen together, avoiding cross-replica races        | Adds a Redis network round trip to rate-limited requests                                                                                  |
| Fail-open at runtime           | A Redis failure does not automatically take the API offline                          | Rate limits are not enforced while Redis is unavailable                                                                                   |
| Per-route middleware pipelines | Routes only pay for the middleware they enable                                       | Pipelines are rebuilt when configuration is reloaded                                                                                      |
| Atomic routing snapshot        | Request handlers can read the active routing table without taking a route-table lock | Reload replaces the complete routing snapshot rather than patching it in place                                                            |
| Idempotent-only retries        | Avoids automatically replaying common state-changing requests                        | Failed `POST` and `PATCH` requests are not retried automatically                                                                          |
| Environment-based JWT secret   | Secrets do not need to be committed with configuration                               | Enabling authentication requires a valid secret; adding authentication to a process that started without a JWT manager requires a restart |

## Quick Start

### Prerequisites

- Go **1.27 or later**.
- Git.
- `curl` for the example requests.
- Docker with Docker Compose **only** for the full observability and Redis stack.

The gateway and mock upstreams run locally. Docker Compose provides Redis, Prometheus, Grafana, and Jaeger for the full-stack setup.

### Fastest way to try it — no Docker, no Redis

This path uses `config.no-redis.yaml`, whose routes do not enable rate limiting. No Redis connection is opened.

**Terminal 1 — start the mock upstream services:**

```bash
git clone https://github.com/alan-shabrandi/JanusGate.git
cd JanusGate
go run ./cmd/mockserver
```

**Terminal 2 — start the gateway:**

```bash
cd JanusGate
go run ./cmd/gateway -config config.no-redis.yaml
```

**Terminal 3 — send requests:**

```bash
curl -i http://localhost:8080/api/v1/users
curl -i http://localhost:8080/api/v1/payments
```

Expected responses are `HTTP 200 OK` with a small JSON body identifying the upstream port that handled the request.

> **Redis behavior:** Redis is initialized only when at least one route enables `rate_limit`. If a configuration reload introduces rate limiting while Redis is unavailable, the reload is rejected and the currently active routing table remains in place. At startup, the gateway exits if the initial configuration requires rate limiting but Redis cannot be initialized.

This quick-start path does not start Jaeger. The gateway can still serve requests, but traces require a reachable OTLP collector to be exported and viewed.

### Full-stack setup — Redis and observability

**Terminal 1 — start infrastructure:**

```bash
git clone https://github.com/alan-shabrandi/JanusGate.git
cd JanusGate
docker compose up -d
```

This starts Redis, Prometheus, Grafana, and Jaeger.

**Terminal 2 — start mock upstream services:**

```bash
cd JanusGate
go run ./cmd/mockserver
```

**Terminal 3 — start the gateway:**

```bash
cd JanusGate
go run ./cmd/gateway -config config.yaml
```

If any route in `config.yaml` sets `requires_auth: true`, provide a JWT secret before starting the gateway. For local development, generate one with:

```bash
export JANUS_AUTH_JWT_SECRET="$(openssl rand -hex 32)"
```

In PowerShell, use:

```powershell
$env:JANUS_AUTH_JWT_SECRET = (openssl rand -hex 32)
```

The secret must be at least 32 characters. For production, inject it from a secret manager rather than generating or storing it in a shell script.

**Terminal 4 — test the gateway:**

```bash
curl -i http://localhost:8080/healthz
curl -i http://localhost:8080/api/v1/users
curl -i http://localhost:8080/api/v1/payments
```

### Local service endpoints

| Service         | URL                                  | Purpose                                              |
| --------------- | ------------------------------------ | ---------------------------------------------------- |
| Gateway         | `http://localhost:8080`              | Reverse proxy and health endpoints                   |
| Gateway health  | `http://localhost:8080/healthz`      | Gateway health check                                 |
| Gateway metrics | `http://localhost:9090/metrics`      | Prometheus scrape endpoint                           |
| Prometheus      | `http://localhost:9091`              | Metrics UI                                           |
| Grafana         | `http://localhost:3000`              | Dashboards; local default login is `admin` / `admin` |
| Jaeger          | `http://localhost:16686`             | Trace search and inspection                          |
| OTLP/gRPC       | `localhost:4317`                     | Trace ingestion endpoint                             |
| OTLP/HTTP       | `localhost:4318`                     | Trace ingestion endpoint                             |
| pprof           | `http://localhost:6060/debug/pprof/` | Local Go profiling                                   |

The Grafana credentials shown above are development defaults. Change them before exposing Grafana beyond a local environment. Keep pprof bound to a trusted local interface.

## Configuration

The gateway reads `config.yaml` by default. Use `-config` to select another file:

```bash
go run ./cmd/gateway -config config.no-redis.yaml
```

### Example configuration

The following example illustrates a protected, rate-limited user route and a public payment route. It assumes Redis is available and that `JANUS_AUTH_JWT_SECRET` is set.

```yaml
server:
  port: 8080
  read_timeout: 15s
  write_timeout: 60s
  idle_timeout: 120s

redis:
  addr: "localhost:6379"
  password: ""
  db: 0

routes:
  - id: "user-service"
    path_prefix: "/api/v1/users"
    match_type: "prefix"
    strip_prefix: true
    requires_auth: true
    timeout: 3s
    lb_strategy: "weighted_round_robin"

    rate_limit:
      enabled: true
      requests_per_second: 100

    retry:
      attempts: 2
      initial_interval: 100ms
      max_interval: 1s

    upstreams:
      - url: "http://localhost:8081"
        weight: 3
      - url: "http://localhost:8082"
        weight: 1

  - id: "payment-service"
    path_prefix: "/api/v1/payments"
    match_type: "prefix"
    strip_prefix: false
    requires_auth: false
    timeout: 5s
    upstreams:
      - url: "http://localhost:8084"
        weight: 1
```

### Server settings

| Setting                | Default | Description                                                                |
| ---------------------- | ------: | -------------------------------------------------------------------------- |
| `server.port`          |  `8080` | Gateway listen port                                                        |
| `server.read_timeout`  |   `15s` | Maximum time allowed to read the full request                              |
| `server.write_timeout` |   `60s` | Maximum duration before a response write times out                         |
| `server.idle_timeout`  |  `120s` | Maximum time to wait for the next request on an idle keep-alive connection |
| Read header timeout    |    `5s` | Fixed in the HTTP server; not currently exposed as a YAML setting          |

Server-level HTTP timeouts are applied when the gateway starts. Changing them in YAML does not change the running `http.Server`; restart the gateway to apply new values. Route-level timeout settings are part of the route configuration and are applied when routes are reloaded.

### Environment variable overrides

JanusGate uses the `JANUS_` prefix and maps nested configuration keys to uppercase environment variables. Environment variables override scalar values from YAML.

| Environment variable         | Configuration key      |
| ---------------------------- | ---------------------- |
| `JANUS_SERVER_PORT`          | `server.port`          |
| `JANUS_SERVER_READ_TIMEOUT`  | `server.read_timeout`  |
| `JANUS_SERVER_WRITE_TIMEOUT` | `server.write_timeout` |
| `JANUS_SERVER_IDLE_TIMEOUT`  | `server.idle_timeout`  |
| `JANUS_REDIS_ADDR`           | `redis.addr`           |
| `JANUS_REDIS_PASSWORD`       | `redis.password`       |
| `JANUS_REDIS_DB`             | `redis.db`             |
| `JANUS_AUTH_JWT_SECRET`      | `auth.jwt_secret`      |
| `JANUS_AUTH_TOKEN_EXPIRY`    | `auth.token_expiry`    |

Use YAML for route definitions and other structured route configuration. The environment override mechanism is intended for scalar settings, not for defining route arrays. When any route sets `requires_auth: true`, `JANUS_AUTH_JWT_SECRET` must contain at least 32 characters. Known public example secrets are rejected; use a newly generated secret and keep it outside the repository.

### Load-balancing strategies

| `lb_strategy`          | Alias        | Behavior                                                      |
| ---------------------- | ------------ | ------------------------------------------------------------- |
| `round_robin`          | —            | Distributes requests evenly across healthy upstreams          |
| `weighted_round_robin` | `wrr`        | Distributes requests according to configured upstream weights |
| `least_connections`    | `least_conn` | Selects the upstream with the fewest active connections       |
| `ip_hash`              | `iphash`     | Uses the client IP to provide affinity to an upstream         |

If `lb_strategy` is omitted, the default is `round_robin`.

### Command-line flags

| Flag      | Default          | Description                         |
| --------- | ---------------- | ----------------------------------- |
| `-config` | `config.yaml`    | Path to the YAML configuration file |
| `-pprof`  | `localhost:6060` | Address for the pprof HTTP server   |

Example:

```bash
go run ./cmd/gateway -config config.yaml -pprof localhost:6061
```

### Configuration reload

JanusGate supports file-based configuration watching. When a valid configuration update is detected, the gateway builds and atomically publishes a new routing table. In-flight requests can continue using the routing snapshot they started with.

On supported Unix-like systems, the process can also receive `SIGHUP` to request a reload:

```bash
kill -HUP <gateway-pid>
```

If validation, route construction, or required Redis initialization fails, the new configuration is not committed and the active routing table remains in place. Adding an authenticated route to a process that started without a JWT manager requires a restart.

**Reload boundaries:** route configuration is reloadable. Server-level HTTP timeouts, command-line flags, and the current tracing exporter settings are established at process startup and require a restart or code/configuration change as applicable.

## Resilience and failure behavior

| Situation                                                        | Behavior                                                             |
| ---------------------------------------------------------------- | -------------------------------------------------------------------- |
| Rate limit exceeded                                              | `429 Too Many Requests`                                              |
| Missing or invalid JWT on a protected route                      | `401 Unauthorized`                                                   |
| Upstream fails active health checks                              | Upstream is marked `DOWN` and excluded from healthy-server selection |
| No healthy upstream is available                                 | `503 Service Unavailable`                                            |
| Upstream error on a retryable idempotent request                 | Retried according to the route retry settings                        |
| `POST` or `PATCH` fails                                          | Not automatically retried                                            |
| Circuit breaker is open                                          | Fails fast rather than forwarding to the protected upstream          |
| All retry attempts fail                                          | `502 Bad Gateway`                                                    |
| Redis fails during runtime rate limiting                         | Fail-open: the error is logged and the request proceeds              |
| Redis cannot initialize at startup when rate limiting is enabled | Gateway startup fails                                                |
| Redis is not needed by any route                                 | Redis is not initialized or contacted                                |

The active health checker runs every 10 seconds and updates the upstream health state used by load balancing. Retries are limited to the idempotent methods `GET`, `HEAD`, `OPTIONS`, `PUT`, `DELETE`, and `TRACE`; `POST` and `PATCH` are not automatically retried.

> **Circuit-breaker configuration note:** the circuit breaker is configured per route with `circuit_breaker` and is off unless `enabled: true` is set. `max_requests` is the number of trial requests allowed while the breaker is half-open, and must be greater than 0 when the breaker is enabled. The open timeout (10 seconds) and trip thresholds (at least 5 requests with 50% or more failing) are fixed in code.

## Observability

### Structured logs and request IDs

The gateway uses Go's structured `slog` logger. Requests are logged with client IP, HTTP method, path, status, and latency. Responses include an `X-Request-Id` header.

### Prometheus and Grafana

The gateway exposes Prometheus metrics on `:9090/metrics`. Prometheus is configured in the Compose stack and Grafana is provisioned with the project's dashboard and data source configuration.

The metrics listener port (`9090`) is currently fixed in the gateway entry point; it is not a YAML or command-line setting.

### OpenTelemetry and Jaeger

The gateway creates server spans for incoming HTTP requests and exports them using OTLP over gRPC. The local Compose stack provides Jaeger with its OTLP receiver on `localhost:4317`.

The verified local setup records attributes including:

- `http.request.method`
- `http.route`
- `http.response.status_code`
- `url.path`
- `client.address`
- `user_agent.original`
- `deployment.environment.name`

Matched routes are reflected in span names, for example:

```text
HTTP GET /api/v1/users
HTTP GET /api/v1/payments
```

The gateway configures W3C Trace Context and Baggage propagation and extracts incoming trace context before creating the server span. Development sampling is set to 100% in the current gateway entry point. Tracing initialization is fail-open: if the tracer cannot be initialized, the gateway logs the error and continues serving requests without an active exporter.

**Current deployment settings:** the gateway entry point currently uses service name `janusgate`, environment `development`, an insecure local OTLP/gRPC endpoint of `localhost:4317`, and 100% sampling. These values are currently set in code rather than exposed as environment or YAML settings. For a remote or production collector, configure a secure endpoint and an appropriate sampling policy before deployment.

### pprof

The Go profiler is available at `http://localhost:6060/debug/pprof/` by default. Its bind address can be changed with `-pprof`. Keep profiling endpoints on trusted interfaces; do not expose them publicly without appropriate access controls.

## Performance

A reproducible benchmark script is provided at `scripts/bench.sh`. It uses `wrk` and compares direct upstream requests with requests passing through JanusGate.

Run the benchmark against the current revision after starting the mock upstreams and gateway:

```bash
./scripts/bench.sh
```

The script requires `wrk`. Benchmark results depend on CPU scheduling, runtime settings, concurrency, upstream behavior, and whether optional middleware such as authentication and rate limiting is enabled.

> **Benchmark reporting note:** Earlier README figures were measured before the OTLP exporter was initialized by the gateway. They are not presented here as current performance claims because the tracing-enabled revision has not yet been re-benchmarked under the same methodology. Publish new throughput and latency figures only after running the benchmark against the current revision, with the tracing configuration and workload clearly stated.

## Testing

JanusGate includes unit tests for its core packages and integration tests covering gateway behavior and Redis-backed rate limiting. Integration tests use Testcontainers and require Docker.

### Run checks locally

```bash
# Unit and integration tests
go test ./... -count=1

# Full test suite with the race detector
go test -race ./... -count=1

# Static analysis
go vet ./...

# Lint
golangci-lint run ./...

# Coverage across all packages
go test -coverpkg=./... -coverprofile=coverage-all.out -count=1 ./...

# Total statement coverage
go tool cover -func=coverage-all.out | tail -n 1
```

GitHub Actions runs linting, tests with the race detector and coverage collection, and a gateway build for pushes and pull requests targeting `main`. Coverage is uploaded to Codecov.

## Deployment

Kubernetes manifests for the ConfigMap, Redis, Deployment, and Service are available in `deployments/k8s/`.

Apply the manifests with:

```bash
kubectl apply -f deployments/k8s/
kubectl get pods -w
kubectl port-forward service/janusgate-service 8080:8080
```

The Kubernetes Service exposes the gateway on port `8080` and Prometheus metrics on port `9090`.

Build the gateway container image locally with:

```bash
docker build -t janusgate:local .
```

For production deployments, provide secrets through a secret manager, use a secured OTLP endpoint, replace development credentials, and restrict access to metrics and profiling endpoints.

## Project structure

```text
.
├── cmd/
│   ├── gateway/              # Gateway entry point
│   └── mockserver/           # Mock upstreams on :8081-:8084
├── internal/
│   ├── auth/                 # JWT token management
│   ├── circuitbreaker/       # Circuit-breaker implementation
│   ├── config/               # Configuration loading and reload
│   ├── health/               # Active upstream health checks
│   ├── loadbalance/          # Upstream balancing strategies
│   ├── metrics/              # Prometheus metrics and server
│   ├── middleware/           # Recovery, tracing, logging, auth, rate limit, timeout
│   ├── proxy/                # Reverse proxy, retry transport, path stripping
│   ├── ratelimit/            # Redis-backed distributed rate limiter
│   ├── router/               # Route matching and per-route pipelines
│   ├── server/               # HTTP server components
│   ├── trace/                # OpenTelemetry and OTLP setup
│   └── upstream/             # Upstream registry and health state
├── tests/
│   ├── integration/          # Testcontainers-based integration tests
│   └── load/                 # k6 load test
├── deployments/
│   ├── k8s/                  # Kubernetes manifests
│   └── observability/        # Prometheus, Grafana provisioning and dashboard
├── scripts/bench.sh          # Reproducible wrk benchmark
├── assets/                   # README branding assets
├── config.yaml               # Full-stack gateway configuration
├── config.no-redis.yaml      # Local configuration without rate limiting
├── docker-compose.yml        # Redis, Prometheus, Grafana, Jaeger
├── Dockerfile
└── Makefile
```

## Roadmap and known limitations

- [x] Kubernetes manifests
- [x] Run without Redis when no route enables rate limiting
- [x] Unit and integration tests for core gateway packages
- [x] OTLP tracing initialization and Jaeger verification
- [x] Wire per-route circuit-breaker YAML settings into runtime thresholds
- [ ] Make OTLP endpoint, environment, and sampling policy configurable
- [ ] Expand direct unit-test coverage for `health`, `server`, `trace`, and `upstream`
- [ ] API-key authentication
- [ ] Admin API for runtime configuration
- [ ] mTLS between the gateway and upstream services
- [ ] Gateway-level response caching
- [ ] WebSocket and gRPC support
- [ ] Distributed configuration storage

Configuration is currently file-based. Route-level features and runtime behavior should be checked against the implemented configuration fields; see the circuit-breaker configuration note above.

## Contributing

Issues and pull requests are welcome.

Before opening a pull request, run:

```bash
go test ./... -count=1
go test -race ./... -count=1
go vet ./...
golangci-lint run ./...
```

Integration tests require Docker.

## License

JanusGate is released under the MIT License. See [LICENSE](LICENSE).

---

<p align="center">
  Built by <a href="https://github.com/alan-shabrandi">Alan Shabrandi</a> ·
  <a href="https://linkedin.com/in/alan-shabrandi">LinkedIn</a>
</p>
