<h1 align="center">JanusGate</h1>

<p align="center">
  <strong>High-Performance Cloud-Native API Gateway &amp; Reverse Proxy</strong>
</p>

<p align="center">
  A lightweight, stateless API gateway built with Go.<br/>
  Designed for scalable microservices, secure traffic management, and resilient distributed systems.
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.22%2B-00ADD8?style=flat-square&logo=go" alt="Go 1.22+"/>
  <img src="https://img.shields.io/badge/Docker-Ready-2496ED?style=flat-square&logo=docker" alt="Docker"/>
  <img src="https://img.shields.io/badge/Redis-Backed-DC382D?style=flat-square&logo=redis" alt="Redis"/>
  <img src="https://img.shields.io/github/stars/alan-shabrandi/JanusGate?style=flat-square&label=Stars" alt="GitHub Stars"/>
  <img src="https://img.shields.io/github/forks/alan-shabrandi/JanusGate?style=flat-square&label=Forks" alt="GitHub Forks"/>
</p>

<p align="center">
  <a href="#features">Features</a> •
  <a href="#architecture">Architecture</a> •
  <a href="#quick-start">Quick Start</a> •
  <a href="#performance-benchmarks">Benchmarks</a> •
  <a href="#kubernetes-deployment">Kubernetes</a>
</p>

<p align="center">
  <img
    src="assets/janusgate-banner.png"
    alt="JanusGate - High-Performance Cloud-Native API Gateway and Reverse Proxy Architecture"
    width="100%"
  />
</p>

---

## Table of Contents

- [Features](#features)
- [Architecture](#architecture)
  - [Architecture Highlights](#architecture-highlights)
  - [Request Lifecycle](#request-lifecycle)
- [Quick Start](#quick-start)
- [Local Endpoints](#local-endpoints)
- [Configuration](#configuration)
  - [Example](#example)
  - [Load-Balancing Strategies](#load-balancing-strategies)
  - [Configuration Hot Reload](#configuration-hot-reload)
- [Performance Benchmarks](#performance-benchmarks)
- [Project Structure](#project-structure)
- [Development](#development)
- [Testing](#testing)
- [Observability](#observability)
- [Resilience](#resilience)
- [Security](#security)
- [Docker](#docker)
- [Kubernetes Deployment](#kubernetes-deployment)
- [CI/CD Pipeline](#cicd-pipeline)
- [Contributing](#contributing)
- [Roadmap](#roadmap)
- [Documentation](#documentation)
- [Author](#author)
- [License](#license)

---

## Features

| Area                   | Capabilities                                                                                    |
| ---------------------- | ----------------------------------------------------------------------------------------------- |
| **Routing & Proxying** | Exact-match and prefix routing, path stripping, dynamic configuration, zero-downtime hot reload |
| **Load Balancing**     | Round-Robin, Weighted Round-Robin, Least Connections, IP Hash                                   |
| **Rate Limiting**      | Redis-backed Token Bucket for distributed traffic control and abuse prevention                  |
| **Security**           | Centralized JWT validation and API Key management                                               |
| **Resilience**         | Circuit Breaker, exponential-backoff retries, active/passive health checks                      |
| **Observability**      | Prometheus metrics and OpenTelemetry distributed tracing                                        |
| **Cloud Native**       | Stateless gateway architecture, container-friendly deployment, horizontal scalability           |

---

## Architecture

JanusGate follows a modular gateway architecture that centralizes authentication, traffic control, routing, resilience, and observability.

```mermaid
flowchart LR
    Client["External Client"] -->|"HTTP / HTTPS"| Entry["JanusGate :8080"]

    subgraph Gateway["JanusGate Gateway"]
        direction TB

        Entry --> Recovery["Recovery Middleware"]
        Recovery --> Logging["Structured Logging"]
        Logging --> Tracing["OpenTelemetry Tracing"]
        Tracing --> RateLimit{"Redis Token Bucket"}

        RateLimit -->|"429"| Reject["HTTP 429"]
        RateLimit -->|"Allowed"| JWT{"JWT Validation"}

        JWT -->|"401"| Unauthorized["HTTP 401"]
        JWT -->|"Authorized"| Router["Dynamic Router / Reverse Proxy"]

        Router --> LB["Load Balancer"]
        LB --> Resilience["Circuit Breaker / Retries"]
    end

    Resilience --> AuthService["Auth Service"]
    Resilience --> UserService["User Service"]
    Resilience --> OrderService["Order Service"]

    RateLimit <-->|"Counters / TTL"| Redis[("Redis")]

    Entry -.->|"/metrics"| Prometheus["Prometheus"]
    Prometheus --> Grafana["Grafana"]

    Tracing -.->|"OTLP Traces"| Jaeger["Jaeger"]
```

### Architecture Highlights

- **Security:** Centralized JWT authentication and Redis-backed rate limiting.
- **Routing:** Dynamic routing with multiple load-balancing strategies.
- **Resilience:** Circuit breakers, retries, and upstream health checks.
- **Observability:** Prometheus metrics, Grafana dashboards, and OpenTelemetry tracing.
- **Scalability:** Stateless gateway architecture designed for horizontal scaling.

### Request Lifecycle

The following sequence illustrates how an incoming request travels through the gateway, from middleware processing to upstream response handling.

```mermaid
sequenceDiagram
    autonumber
    actor Client
    participant Gateway as JanusGate
    participant Recovery as Recovery Middleware
    participant Logger as Structured Logger
    participant Tracing as OpenTelemetry
    participant Limiter as Rate Limiter
    participant Redis
    participant Auth as JWT Middleware
    participant Router as Dynamic Router
    participant LB as Load Balancer
    participant CB as Circuit Breaker
    participant Upstream as Upstream Service

    Client->>Gateway: HTTP request
    Gateway->>Recovery: Enter middleware chain
    Recovery->>Logger: Continue request
    Logger->>Tracing: Create / propagate span
    Tracing->>Limiter: Check request quota
    Limiter->>Redis: Check / update token bucket
    Redis-->>Limiter: Quota decision

    alt Rate limit exceeded
        Limiter-->>Client: 429 Too Many Requests
    else Request allowed
        Limiter->>Auth: Validate JWT

        alt Invalid or expired token
            Auth-->>Client: 401 Unauthorized
        else Authenticated
            Auth->>Router: Resolve route
            Router->>LB: Select upstream
            LB->>CB: Execute upstream request

            alt Circuit breaker is open
                CB-->>Gateway: Reject upstream call
                Gateway-->>Client: Gateway error response
            else Circuit breaker permits request
                CB->>Upstream: Forward HTTP request
                Upstream-->>CB: HTTP response

                opt Retry policy applies after eligible failure
                    CB->>Upstream: Retry with exponential backoff
                    Upstream-->>CB: Retry response
                end

                CB-->>Gateway: Final upstream response
                Gateway-->>Client: Return HTTP response
            end
        end
    end

    Note over Gateway,Redis: Redis-backed distributed rate limiting
    Note over Gateway,Upstream: OpenTelemetry traces and Prometheus metrics
```

---

## Quick Start

### Prerequisites

- [Docker](https://docs.docker.com/get-docker/)
- Docker Compose
- Git

### 1. Clone the repository

```bash
git clone https://github.com/alan-shabrandi/JanusGate
cd JanusGate
```

### 2. Start the full local environment

```bash
docker compose up -d
```

This starts:

- JanusGate
- Redis
- Prometheus
- Grafana
- Three mock upstream services

### 3. Check the environment

```bash
docker compose ps
```

### 4. Stop the environment

```bash
docker compose down
```

---

## Local Endpoints

| Service      | URL                             | Purpose                         |
| ------------ | ------------------------------- | ------------------------------- |
| API Gateway  | `http://localhost:8080`         | Main gateway endpoint           |
| Health Check | `http://localhost:8080/healthz` | Active readiness/liveness probe |
| Prometheus   | `http://localhost:9090`         | Metrics and monitoring          |
| Grafana      | `http://localhost:3000`         | Dashboards and visualization    |

> [!NOTE]
> Update these ports if your `docker-compose.yaml` exposes different values.

---

## Configuration

Gateway behavior is defined through `config.yaml`.

Configuration changes are detected automatically and applied without requiring a process restart, enabling **hot reload** while preserving active connections.

### Example

```yaml
server:
  port: 8080
  read_timeout: 5s
  write_timeout: 10s

routes:
  - path_prefix: "/api/v1/users"
    strip_prefix: true

    rate_limit:
      enabled: true
      requests_per_second: 100

    circuit_breaker:
      enabled: true
      max_requests: 5

    upstreams:
      - url: "http://upstream-user-svc-1:8081"
        weight: 2

      - url: "http://upstream-user-svc-2:8081"
        weight: 1

    load_balancer: "least_connections"
```

### Load-Balancing Strategies

| Strategy             | Description                                        |
| -------------------- | -------------------------------------------------- |
| Round-Robin          | Distributes requests evenly across upstreams       |
| Weighted Round-Robin | Distributes requests proportionally to weights     |
| Least Connections    | Routes to the upstream with the fewest connections |
| IP Hash              | Routes the same client IP to the same upstream     |

### Configuration Hot Reload

JanusGate watches `config.yaml` and applies changes at runtime.

```text
config.yaml
    │
    ▼
┌────────────────┐
│ Config Watcher │
└───────┬────────┘
        │
        ▼
┌────────────────┐
│ Runtime Config │
└───────┬────────┘
        │
        ▼
  Active Routes
```

Changes to routing and gateway behavior are applied atomically and lock-free in memory using `atomic.Pointer`. This guarantees zero downtime and zero blocking overhead for active requests during a hot reload.

---

## Performance Benchmarks

JanusGate is designed for high-throughput, low-latency API traffic.

| Metric     |                Result |
| ---------- | --------------------: |
| Throughput | ~15,000 requests/sec  |
| Latency    |                < 2 ms |

> [!IMPORTANT]
> These results represent observed project benchmark figures. Actual performance depends on hardware, concurrency, request payloads, network conditions, and upstream behavior. These figures should not be interpreted as a production SLA.

---

## Project Structure

```text
.
├── cmd/
│   └── gateway/              # Application entry point
│
├── internal/
│   ├── config/               # Configuration management
│   ├── proxy/                # Reverse proxy engine
│   ├── router/               # Dynamic routing tree
│   ├── loadbalance/          # Load-balancing algorithms
│   ├── ratelimit/            # Redis-backed rate limiter
│   └── metrics/              # Prometheus integration
│
├── docs/                     # Architecture & project documentation
│
├── Dockerfile                # Multi-stage Docker build
├── docker-compose.yaml       # Local development environment
├── config.yaml               # Gateway configuration
├── Makefile                  # Development commands
└── README.md                 # Project documentation
```

---

## Development

### Requirements

- **Go 1.22+**
- Docker
- Docker Compose
- `golangci-lint` for linting

### Common commands

```bash
make test                # Run the test suite
make lint                # Run the linter
go run ./cmd/gateway     # Run the gateway locally
```

---

## Testing

Run the complete test suite:

```bash
make test
```

The project currently targets **>85% test coverage**.

Quick coverage summary:

```bash
go test ./... -cover
```

Detailed HTML coverage report:

```bash
go test ./... -coverprofile=coverage.out
go tool cover -html=coverage.out
```

---

## Observability

JanusGate provides native observability integrations.

### Prometheus

Metrics are exposed through the gateway's metrics endpoint and can be scraped by Prometheus. Typical metrics include:

- Request count
- Request duration
- HTTP status codes
- Upstream errors
- Rate-limit events
- Circuit-breaker state

### OpenTelemetry

Distributed tracing can be integrated with OpenTelemetry-compatible collectors and backends.

```text
Client
   │
   ▼
Gateway ───────────────► OTel Collector
   │                           │
   ▼                           ▼
Upstream Services        Trace Backend
```

---

## Resilience

The gateway includes multiple mechanisms for handling unhealthy or overloaded upstream services.

| Mechanism       | Description                                                                                                          |
| --------------- | -------------------------------------------------------------------------------------------------------------------- |
| Circuit Breaker | Prevents repeated requests from reaching an unhealthy upstream after configured failure thresholds are exceeded.     |
| Retries         | Failed requests can be retried using exponential backoff.                                                            |
| Health Checks   | Active and passive health checks identify unavailable upstream instances and keep traffic away from unhealthy targets. |

> [!WARNING]
> Retry policies should be configured carefully for non-idempotent operations such as payments or other state-changing requests.

---

## Security

JanusGate centralizes common API security concerns at the gateway layer.

**Authentication**

- JWT validation
- API Key management

**Traffic Protection**

- Distributed rate limiting
- Configurable request controls
- Circuit breaking
- Upstream health management

> [!NOTE]
> Authentication, authorization, TLS termination, secret management, and network policies should be configured according to your deployment's security requirements.

---

## Docker

The project uses a multi-stage Docker build to produce a small production image.

Run the pre-built image directly from Docker Hub:

```bash
docker run --rm -p 8080:8080 alanshabrandi/janusgate:latest
```

Or build the image locally and run it:

```bash
docker build -t janusgate:latest .
docker run --rm -p 8080:8080 janusgate:latest
```

For local development with dependencies and observability services:

```bash
docker compose up -d
```

---

## Kubernetes Deployment

JanusGate includes out-of-the-box Kubernetes manifests for quick cluster deployment.

**1. Apply the configuration, deployment, and service**

```bash
kubectl apply -f deployments/k8s/
```

**2. Wait for the pods to become ready**

```bash
kubectl get pods -w
```

**3. Forward the port to access the gateway locally**

```bash
kubectl port-forward service/janusgate-service 8080:8080
```

---

## CI/CD Pipeline

JanusGate uses **GitHub Actions** for continuous integration and delivery.

Every push and pull request triggers an automated workflow that:

1. Runs code linters (`golangci-lint`).
2. Executes the unit test suite and checks code coverage.
3. Builds the multi-stage Docker image.
4. Pushes the latest tagged image to Docker Hub (`alanshabrandi/janusgate`).

This ensures that the `main` branch is always stable and ready for Kubernetes deployment.

---

## Contributing

Contributions are welcome!

1. Fork the repository.
2. Create a feature branch.
3. Implement your changes.
4. Add or update tests.
5. Run the test suite and the linter:

   ```bash
   make test
   make lint
   ```

6. Open a Pull Request with a clear description of the changes.

Please keep pull requests focused, tested, and easy to review.

---

## Roadmap

- [x] Kubernetes-native deployment manifests
- [ ] Admin API for runtime configuration
- [ ] More load-balancing strategies
- [ ] mTLS support
- [ ] WebSocket and gRPC optimizations
- [ ] Distributed configuration storage
- [ ] Advanced authentication providers
- [ ] Gateway-level caching
- [ ] More detailed dashboards and alerts

---

## Documentation

Additional documentation lives under `docs/`:

```text
docs/
├── architecture/
├── configuration/
├── deployment/
├── observability/
└── development/
```

Architecture diagrams and operational guides should be kept close to the implementation and updated alongside major changes.

---

## Author

**Alan Shabrandi**

- LinkedIn: [alan-shabrandi](https://linkedin.com/in/alan-shabrandi)
- GitHub: [@alan-shabrandi](https://github.com/alan-shabrandi)

If you have any questions or want to discuss backend engineering, system design, or Go, feel free to reach out!

---

## License

This project is licensed under the **MIT License**. See the [`LICENSE`](LICENSE) file for the complete license text.

---

## Support the Project

If you find JanusGate useful:

- ⭐ Star the repository
- 🐛 Report bugs
- 💡 Open feature requests
- 🤝 Contribute improvements
- 📖 Improve the documentation

---

<div align="center">

**Built with Go**

[Documentation](docs/) · [Issues](https://github.com/alan-shabrandi/JanusGate/issues) · [Pull Requests](https://github.com/alan-shabrandi/JanusGate/pulls)

</div>
