# JanusGate

<p align="center">
  <img src="assets/janusgate-banner.png" alt="JanusGate" width="720"/>
</p>

<p align="center">
  <strong>A stateless, high-performance API gateway and reverse proxy written in Go</strong>
</p>

<p align="center">
  Centralizes JWT authentication, distributed rate limiting, routing, and resilience for microservices,
  with built-in metrics and distributed tracing.
</p>

<p align="center">
  <a href="https://github.com/alan-shabrandi/JanusGate/actions">
    <img src="https://img.shields.io/github/actions/workflow/status/alan-shabrandi/JanusGate/ci.yml?style=flat-square&label=CI" alt="CI status"/>
  </a>
  <img src="https://img.shields.io/badge/Go-1.27%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.27+"/>
  <img src="https://img.shields.io/badge/License-MIT-lightgrey?style=flat-square" alt="MIT License"/>
  <a href="https://codecov.io/gh/alan-shabrandi/JanusGate">
    <img src="https://codecov.io/gh/alan-shabrandi/JanusGate/graph/badge.svg" alt="Coverage"/>
  </a>
</p>

<p align="center">
  <b>~22K req/s</b> at 64 connections · <b>p99 ≈ 1.3 ms</b> under light load · <b>zero-downtime config reload</b><br/>
  <sub>Measured on a single desktop machine. See <a href="#performance">methodology and caveats</a>.</sub>
</p>

<p align="center">
  <a href="#architecture">Architecture</a> ·
  <a href="#quick-start">Quick Start</a> ·
  <a href="#design-decisions--trade-offs">Design Decisions</a> ·
  <a href="#performance">Performance</a> ·
  <a href="#testing--cicd">Testing</a>
</p>

---

## Why JanusGate

In a microservice architecture, every service tends to re-implement the same cross-cutting concerns: token validation, throttling, retries, and metrics.

JanusGate moves them into a single, stateless edge layer so that services stay focused on business logic and the gateway can scale horizontally on its own.

## Features

| Area                   | Capabilities                                                                                                     |
| ---------------------- | ---------------------------------------------------------------------------------------------------------------- |
| **Routing & Proxying** | Path-prefix routing with configurable match type, per-route methods, path stripping, and per-route timeouts      |
| **Hot Reload**         | A config watcher swaps the routing table atomically, with no restart and no dropped requests                     |
| **Load Balancing**     | Round-robin, weighted round-robin, least connections, and IP hash; selectable per route                          |
| **Rate Limiting**      | Redis-backed distributed limiter, executed as one atomic Lua script, configurable per route                      |
| **Authentication**     | JWT validation, enabled per route                                                                                |
| **Resilience**         | Retries with exponential backoff and jitter (idempotent methods only), circuit breaker, and active health checks |
| **Observability**      | Structured logs with request IDs, Prometheus metrics, OpenTelemetry tracing, Grafana dashboard, and pprof        |

## Architecture

Requests pass through a global middleware chain, are matched against an atomically swappable routing table, and then run through a per-route pipeline that contains only the middleware that route needs.

```mermaid
flowchart LR
    Client["Client"] -->|"HTTP"| Entry["JanusGate :8080"]

    subgraph Global["Global middleware"]
        direction TB
        Recovery["Recovery"] --> RequestID["Request ID"] --> Trace["Tracing"] --> Logger["Logging"] --> Metrics["Metrics"]
    end

    Entry --> Recovery
    Metrics --> Match["Route matching<br/>(atomic routing table)"]

    subgraph Route["Per-route pipeline (enabled by route config)"]
        direction TB
        Timeout["Timeout"] --> RL{"Rate limit<br/>if enabled"}
        RL -->|"429"| Reject["429 Too Many Requests"]
        RL -->|"allowed"| Auth{"JWT auth<br/>if requires_auth"}
        Auth -->|"401"| Unauthorized["401 Unauthorized"]
        Auth -->|"ok"| Proxy["Reverse proxy<br/>load balancing, retries, circuit breaker"]
    end

    Match --> Timeout
    Proxy --> Upstreams["Upstream services"]

    RL <-->|"atomic Lua script"| Redis[("Redis")]
    Health["Active health checker"] -.-> Upstreams
    Trace -.->|"OTLP"| Jaeger["Jaeger / OTLP backend"]
    Metrics -.->|"scraped"| Prometheus["Prometheus"] --> Grafana["Grafana"]
```

## Design Decisions & Trade-offs

| Decision                                                                    | Why                                                                                                                                  | Trade-off                                                                                                                              |
| --------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------------- |
| **Stateless gateway, shared state in Redis**                                | Any replica can serve any request, so the gateway scales horizontally                                                                | Redis is initialized only when at least one route enables rate limiting. Once initialized, the connection remains open until shutdown. |
| **Rate limiter as one atomic Redis Lua script**                             | Check-and-update happens in a single round trip, so replicas cannot race each other                                                  | One extra network hop per rate-limited request                                                                                         |
| **Fail-open when the limiter errors**                                       | An outage in Redis does not take the API down: the error is logged and the request proceeds                                          | Limits are not enforced while Redis is unavailable                                                                                     |
| **Per-route middleware pipelines**                                          | A route pays only for what it uses: the limiter and JWT check are added only when configured                                         | Pipelines are rebuilt on every config reload                                                                                           |
| **Rate limit runs before JWT validation**                                   | Excess traffic is rejected cheaply, before any token verification                                                                    | Limits cannot be keyed on the authenticated identity                                                                                   |
| **`atomic.Pointer` for config and routing table**                           | Request handlers read the active snapshot without locks, so reloads never block traffic                                              | The whole table is replaced as a snapshot instead of being patched in place                                                            |
| **Idempotent-only retries**                                                 | Only `GET`, `HEAD`, `OPTIONS`, `PUT`, `DELETE`, and `TRACE` are retried, so state-changing calls such as `POST` are never duplicated | Failed `POST` and `PATCH` requests are never retried automatically                                                                     |
| **JWT secret from the environment, required only for authenticated routes** | No secret lives in the repository, and a gateway without protected routes needs none                                                 | Turning authentication on for a running gateway requires a restart                                                                     |

## Quick Start

**Prerequisites:** Go 1.27+. Docker with Docker Compose is required only for the full-stack setup below. The Compose file starts the supporting infrastructure; the gateway and the mock upstreams run locally.

### Full stack setup

```bash
git clone https://github.com/alan-shabrandi/JanusGate
cd JanusGate

# 1. Redis, Prometheus, Grafana, and Jaeger
docker compose up -d

# 2. Mock upstream services on :8081-:8084
go run ./cmd/mockserver &

# 3. The gateway on :8080 (reads ./config.yaml)
go run ./cmd/gateway -config config.yaml
```

In another terminal:

```bash
curl -i http://localhost:8080/healthz

# Proxied to one of the upstreams on :8081-:8083
curl -i http://localhost:8080/api/v1/users

# Proxied to the upstream on :8084
curl -i http://localhost:8080/api/v1/payments
```

Each response is a small JSON document that names the upstream port that handled it.

### Fastest way to try it (no Docker, no Redis)

For a quick local run, use the configuration that does not enable rate limiting. No Docker or Redis service is needed.

```bash
git clone https://github.com/alan-shabrandi/JanusGate
cd JanusGate

# Start the mock upstream services
go run ./cmd/mockserver &

# Start the gateway using the no-Redis configuration
go run ./cmd/gateway -config config.no-redis.yaml
```

Once the gateway has started, open another terminal in the project directory and run:

```bash
curl -i http://localhost:8080/api/v1/users
curl -i http://localhost:8080/api/v1/payments
```

Redis is connected lazily: if no route enables `rate_limit`, the gateway never opens a connection to it. If a hot reload enables rate limiting while Redis is unreachable, the reload is rejected and the current routing table stays active.

For the full stack (Redis, Prometheus, Grafana, Jaeger), follow the full-stack setup above.

**Try hot reload.** With the gateway running, change a value in `config.yaml` (for example, a route's `lb_strategy`) and save. The gateway logs `Router state atomically updated with new routing table` and applies the change without a restart.

| Service         | URL                             | Purpose                                     |
| --------------- | ------------------------------- | ------------------------------------------- |
| Gateway         | `http://localhost:8080`         | Proxy and `/healthz`                        |
| Gateway metrics | `http://localhost:9090/metrics` | Prometheus scrape endpoint                  |
| Prometheus      | `http://localhost:9091`         | Metrics UI                                  |
| Grafana         | `http://localhost:3000`         | Dashboard (`admin` / `admin` for local use) |
| Jaeger          | `http://localhost:16686`        | Trace viewer                                |

## Configuration

Gateway behavior is defined in `config.yaml` by default. Use the `-config` flag to select another configuration file; for example, `config.no-redis.yaml` provides a local setup whose routes do not enable rate limiting.

```yaml
server:
  port: 8080

redis:
  addr: "localhost:6379"

routes:
  - id: "user-service"
    path_prefix: "/api/v1/users"
    strip_prefix: true
    requires_auth: true
    timeout: 3s
    lb_strategy: "weighted_round_robin"

    rate_limit:
      enabled: true
      requests_per_second: 100

    circuit_breaker:
      enabled: true
      max_requests: 5

    retry:
      attempts: 2
      initial_interval: 100ms
      max_interval: 1s

    upstreams:
      - url: "http://localhost:8081"
        weight: 3
      - url: "http://localhost:8082"
        weight: 1
```

| `lb_strategy`                      | Behavior                                           |
| ---------------------------------- | -------------------------------------------------- |
| `round_robin` (default)            | Distributes requests evenly across upstreams       |
| `weighted_round_robin` (`wrr`)     | Distributes requests proportionally to weights     |
| `least_connections` (`least_conn`) | Routes to the upstream with the fewest connections |
| `ip_hash` (`iphash`)               | Routes the same client IP to the same upstream     |

> **Security:** The JWT secret is never read from a committed file. Provide it through the
> `JANUS_AUTH_JWT_SECRET` environment variable (at least 32 characters, for example the output of
> `openssl rand -hex 32`). It is required only when at least one route sets `requires_auth: true`. The
> gateway refuses to start without it and rejects publicly known example values. In production,
> inject it from a secret manager. Enabling authentication on a gateway that started without any
> authenticated route requires a restart: a hot reload that adds `requires_auth: true` is rejected.

## Performance

Two scenarios, each run directly against an upstream (baseline) and through the gateway, with identical `wrk` settings. Every figure is the **median of 5 runs** of 10 seconds each, after a 3-second warm-up.

**Throughput at saturation** (`wrk -t4 -c64`)

| Path               | Requests/sec |     p50 |     p99 |
| ------------------ | -----------: | ------: | ------: |
| Direct to upstream |       87,936 | 0.65 ms | 2.09 ms |
| Through JanusGate  |       22,264 | 2.85 ms | 6.45 ms |

**Latency under light load** (`wrk -t2 -c8`)

| Path                 |           p50 |           p99 |
| -------------------- | ------------: | ------------: |
| Direct to upstream   |       0.25 ms |       0.45 ms |
| Through JanusGate    |       0.73 ms |       1.32 ms |
| **Added by gateway** | **≈ 0.48 ms** | **≈ 0.87 ms** |

### Methodology and caveats

- **Hardware:** Intel Core i5-12400F (6 cores, 12 threads), 16 GB RAM, Ubuntu 24.04 on WSL2, Go 1.27.4, `wrk` 4.1.0.
- **Setup:** `wrk`, the gateway, and the mock upstreams run on the same machine and compete for the same CPU. Under saturation, much of the latency is queueing, not gateway processing, which is why the light-load scenario is the better measure of per-request overhead.
- **Route measured:** `/api/v1/users`, round-robin across three mock upstreams that return a ~70-byte JSON response with no artificial delay. Access logging stays enabled.
- **What is not in the measured path:** Authentication and rate limiting were disabled for this route, so the numbers cover routing, load balancing, and proxying only.
- **Noise:** Some individual runs showed p99 spikes of several hundred milliseconds, including when hitting the upstream directly. That points to host-level stalls (WSL2 on Windows) rather than the gateway, and the median discards them. Across all five light-load runs, the gateway's p99 stayed between 1.28 ms and 1.38 ms.
- **Confidence:** A single machine and a synthetic workload. Treat the figures as indicative, not as a production SLA.
- **Reproduce:** Start the infrastructure, the mock upstreams, and the gateway as in [Quick Start](#quick-start), then run `./scripts/bench.sh` (requires `wrk`, takes about 4 minutes).

## Resilience

| Situation                                     | Behavior                                                                        |
| --------------------------------------------- | ------------------------------------------------------------------------------- |
| Rate limit exceeded                           | `429 Too Many Requests`                                                         |
| Missing or invalid JWT on a protected route   | `401 Unauthorized`                                                              |
| Upstream error or `5xx` on an idempotent call | Retried with exponential backoff and jitter, up to the configured attempts      |
| `POST` or `PATCH` fails                       | Not retried                                                                     |
| Circuit breaker open                          | The request fails fast and is not retried                                       |
| All retries exhausted                         | `502 Bad Gateway`                                                               |
| Upstream fails repeated active health checks  | Marked `DOWN`                                                                   |
| Redis unavailable at runtime                  | Fail-open: the error is logged and the request proceeds                         |
| Redis unavailable at startup                  | The gateway exits if a route enables rate limiting; otherwise Redis is not used |

## Observability

- **Logs:** Structured (`slog`), one line per request with client IP, status, and latency. Every response carries an `X-Request-Id` header.
- **Metrics:** Served on `:9090/metrics` and scraped by Prometheus. A Grafana dashboard is provisioned from `deployments/observability/`.
- **Tracing:** OpenTelemetry middleware exports spans over OTLP. The Compose file includes Jaeger for local viewing.
- **Profiling:** `pprof` is served on `localhost:6060` for local debugging.

## Testing & CI/CD

JanusGate has unit tests across its core packages and integration tests that exercise Redis-backed rate limiting and gateway behavior.

### Run the checks locally

```bash
# Full test suite, including integration tests
go test ./... -count=1

# Full test suite with the race detector
go test -race ./... -count=1

# Static analysis
go vet ./...

# Lint
golangci-lint run ./...

# Coverage across all packages
go test -coverpkg=./... -coverprofile=coverage-all.out -count=1 ./...

# Display total statement coverage
go tool cover -func=coverage-all.out | tail -n 1
```

**Latest local verification:**

| Check                          | Result    |
| ------------------------------ | --------- |
| `go test ./... -count=1`       | Passed    |
| `go test -race ./... -count=1` | Passed    |
| `go vet ./...`                 | Passed    |
| `golangci-lint run ./...`      | 0 issues  |
| Overall statement coverage     | **73.6%** |

The 73.6% figure is the total statement coverage reported across `./...` with `-coverpkg=./...`, including the full test suite and integration tests. It is not a package-specific coverage percentage.

### Test coverage

The test suite includes coverage for:

- **Authentication:** JWT generation and validation, request authentication, and auth context handling.
- **Middleware:** Authentication, authorization errors, request IDs, logging, metrics, rate limiting, recovery, tracing, timeout handling, response writers, and middleware chains.
- **Routing:** Route matching, route configuration, security behavior, rate limiting, timeout handling, upstream selection, and configuration reload.
- **Proxying:** Reverse proxy behavior, retries, passive health handling, tracing transport, and response handling.
- **Resilience:** Circuit breaker behavior, retry behavior, and rate-limiter initialization.
- **Metrics:** Prometheus collectors, metrics middleware, and metrics HTTP server behavior.
- **Integration:** Redis-backed rate limiting using a real Redis instance started through Testcontainers.

Integration tests require Docker because they start Redis through Testcontainers.

### CI pipeline

GitHub Actions runs on pushes and pull requests to `main`. The CI workflow runs linting, tests with the race detector and coverage collection, and a gateway build.

**Releases:** Pushing a `v*.*.*` tag builds the Docker image and publishes it to GitHub Container Registry:

`ghcr.io/alan-shabrandi/janusgate`

## Deployment

Kubernetes manifests (ConfigMap, Redis, Deployment, and Service) live in `deployments/k8s/`.

```bash
kubectl apply -f deployments/k8s/
kubectl get pods -w
kubectl port-forward service/janusgate-service 8080:8080
```

The service exposes the proxy on port 8080 and the Prometheus metrics on port 9090.

Release images are published to GitHub Container Registry on version tags:

`ghcr.io/alan-shabrandi/janusgate`

## Project Structure

```text
.
├── cmd/
│   ├── gateway/              # Gateway entry point
│   └── mockserver/           # Mock upstreams on :8081-:8084 for local runs
├── internal/
│   ├── auth/                 # JWT token management
│   ├── circuitbreaker/       # Circuit breaker
│   ├── config/               # Configuration loading and hot reload
│   ├── health/               # Active upstream health checks
│   ├── loadbalance/          # Balancing strategies
│   ├── metrics/              # Prometheus metrics
│   ├── middleware/           # Recovery, request ID, tracing, logging, auth, rate limit, timeout
│   ├── proxy/                # Reverse proxy, retry transport, path stripping
│   ├── ratelimit/            # Redis-backed rate limiter
│   ├── router/               # Route matching and per-route pipelines
│   ├── server/               # HTTP server
│   ├── trace/                # OpenTelemetry setup
│   └── upstream/             # Upstream registry
├── tests/
│   ├── integration/          # Integration tests (Testcontainers)
│   └── load/                 # k6 load test
├── deployments/
│   ├── k8s/                  # Kubernetes manifests
│   └── observability/        # Prometheus config, Grafana provisioning, dashboard
├── scripts/bench.sh          # Reproducible benchmark
├── config.yaml               # Full-stack gateway configuration
├── config.no-redis.yaml      # Local configuration that does not enable rate limiting
├── docker-compose.yml        # Redis, Prometheus, Grafana, Jaeger
├── Dockerfile
└── Makefile
```

## Roadmap & Known Limitations

Redis is initialized on startup only when at least one route enables rate limiting. Routes can also enable rate limiting through hot reload, which initializes Redis before applying the new routing table.

Configuration is file-based. API-key authentication, mTLS, response caching, and an admin API are not yet supported.

- [x] Kubernetes manifests
- [x] Start without Redis when no route uses rate limiting
- [x] Unit and integration tests for core gateway packages
- [ ] Expand direct unit-test coverage for the remaining packages (`health`, `server`, `trace`, and `upstream`)
- [ ] API-key authentication
- [ ] Admin API for runtime configuration
- [ ] mTLS between the gateway and upstreams
- [ ] Gateway-level response caching
- [ ] WebSocket and gRPC support
- [ ] Distributed configuration storage

## Contributing

Issues and pull requests are welcome.

Before opening a PR, please run:

```bash
go test ./... -count=1
go test -race ./... -count=1
go vet ./...
golangci-lint run ./...
```

Integration tests require Docker.

## License

MIT. See [LICENSE](LICENSE).

---

<p align="center">
  Built by <a href="https://github.com/alan-shabrandi">Alan Shabrandi</a> ·
  <a href="https://linkedin.com/in/alan-shabrandi">LinkedIn</a>
</p>
