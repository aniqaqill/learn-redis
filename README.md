# Learn Redis with a Go booking service

A small, runnable learning repository that grows one booking scenario from basic Redis usage to an honest advanced boundary:

| Level | Redis role | What it teaches |
|---|---|---|
| Basic | Cache-aside event reads | `GET`, `SET` with TTL, hits, misses, invalidation, fallback |
| Intermediate | Idempotent booking retries | `SET NX` lease, cached result, owner-safe release, durable SQL recovery |
| Advanced | Atomic inventory guard | One Lua read/check/decrement decision under concurrent callers |

The service exposes the same application behavior over HTTP and gRPC. PostgreSQL owns confirmed bookings; Redis improves speed and coordination without pretending to be a distributed transaction.

```text
HTTP :8080 ─┐
            ├─> one Go booking service ──> PostgreSQL (durable truth)
gRPC :9090 ─┘             │
                           └──────────────> Redis (fast path + atomic guard)

/metrics ──> Prometheus :9091 ──> Grafana :3000
```

## Quick start

Requirements: Docker and Go 1.24 or newer. Docker Compose is optional.

```sh
make up
curl -i 'http://localhost:8080/v1/events/event-001?source=postgres'
curl -i 'http://localhost:8080/v1/events/event-001?source=cache'
curl -i 'http://localhost:8080/v1/events/event-001?source=cache'
```

`make up` uses plain Docker so it works without the Compose plugin. It creates only `learn-redis-*` containers, network, image, and named volumes. `make down` removes the containers while preserving data.

If Compose is installed, the equivalent is:

```sh
docker compose up --build
```

Open:

- API health: <http://localhost:8080/healthz>
- Prometheus: <http://localhost:9091>
- Grafana dashboard: <http://localhost:3000/d/redis-booking-lab>

The Grafana instance is anonymous and local-only for this learning stack; do not copy that configuration into an internet-facing environment.

## Try the booking flow

Create a booking over HTTP:

```sh
curl -sS \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: my-first-booking' \
  -d '{"event_id":"event-001","customer_id":"learner","seats":2}' \
  http://localhost:8080/v1/bookings
```

Run it again unchanged. The response keeps the same booking ID and changes to `"replayed": true`. Reuse the key with a different seat count and the service returns `409 idempotency_key_reused`.

Use the generated gRPC API:

```sh
go run ./cmd/grpc-client -operation get
go run ./cmd/grpc-client -operation create -idempotency-key my-grpc-booking
```

The contract lives in [`api/booking/v1/booking.proto`](api/booking/v1/booking.proto); generated Go bindings are committed, so running the lab does not require `protoc`. `make generate` uses a pinned Buf container when you intentionally change the contract.

## Measured latency, not borrowed numbers

The committed local experiment ran five paired workloads with 1,000 requests per strategy at concurrency 20:

| Strategy | Median p50 | Median p95 | Median p99 | Median req/s | Errors |
|---|---:|---:|---:|---:|---:|
| PostgreSQL bypass | 2.387 ms | 4.127 ms | 4.949 ms | 7,453 | 0 |
| Redis cache hit | 1.805 ms | 3.169 ms | 4.443 ms | 9,920 | 0 |

On this one WSL2 machine and hot-key workload, the median Redis run had 23.2% lower p95 and 33.1% higher throughput. This is evidence for this setup, not a universal Redis claim. Every sample, environment detail, error count, and the noisy first run are retained in [`evidence/2026-08-01-local.json`](evidence/2026-08-01-local.json); see [`evidence/README.md`](evidence/README.md) for the protocol.

Reproduce it on your machine:

```sh
make bench
```

## Observe the system

The app exports bounded-label Prometheus metrics:

- `booking_cache_requests_total{result}`
- `booking_backend_duration_seconds{operation,backend,result}`
- `booking_transport_duration_seconds{transport,operation,result}`
- `booking_attempts_total{transport,result}`
- `booking_inventory_remaining`

The provisioned dashboard shows cache hit ratio, backend p95, request rate, booking outcomes, and remaining inventory. Generate traffic and watch the five-second dashboard refresh connect code paths to real measurements.

## Correctness boundary

The Lua script makes the Redis inventory check and decrement atomic. PostgreSQL then locks the event row, recalculates confirmed seats, and rejects any write beyond durable capacity. If the SQL transaction returns an error, the service compensates by restoring Redis inventory.

A process crash between the Redis decrement and PostgreSQL transaction can still make Redis temporarily under-report availability. It cannot create a durable oversell because PostgreSQL checks the invariant independently. A production design would add reconciliation or a durable workflow to repair that availability drift rather than claim that two independent writes are one transaction.

Other deliberate boundaries:

- PostgreSQL has the durable capacity check and unique idempotency record; a Redis flush does not erase booking history or permit a durable oversell.
- Cache reads use a bounded retry/timeout budget and fall back to PostgreSQL when Redis is unavailable.
- Booking creates fail clearly when Redis is unavailable because the atomic inventory guard cannot run.
- Redis uses AOF `everysec` and `noeviction` for the lab, but persistence still has documented durability trade-offs.
- Cluster, Sentinel, Redlock, Streams, payments, and seat maps wait for a concrete next lesson.

Read [`docs/research/redis-booking.md`](docs/research/redis-booking.md) for the primary-source investigation and more production caveats.

## Test and learn

```sh
make test       # race-enabled unit and concurrency tests
make integration # real concurrency, durable invariant, and Redis-down fallback
make build      # all Go commands
make status     # scoped container status
make down       # stop the stack; preserve named volumes
```

The tests prove cache fallback, safe replay, conflicting-key rejection, concurrent duplicate collapse, no oversell through the atomic guard, and compensation after a database failure.

Start the teaching path with [`lessons/0001-see-cache-aside-and-idempotency.html`](lessons/0001-see-cache-aside-and-idempotency.html), then keep [`reference/redis-booking-cheatsheet.html`](reference/redis-booking-cheatsheet.html) nearby. [`MISSION.md`](MISSION.md) keeps future lessons tied to the real goal, and [`RESOURCES.md`](RESOURCES.md) curates the official sources.

## Primary sources

- [Redis cache-aside](https://redis.io/docs/latest/develop/use-cases/cache-aside/)
- [Redis `SET`](https://redis.io/docs/latest/commands/set/)
- [Redis Lua scripting](https://redis.io/docs/latest/develop/programmability/eval-intro/)
- [Official go-redis client](https://github.com/redis/go-redis)
- [gRPC Go basics](https://grpc.io/docs/languages/go/basics/)
- [Prometheus Go instrumentation](https://prometheus.io/docs/guides/go-application/)
- [Grafana provisioning](https://grafana.com/docs/grafana/latest/administration/provisioning/)

Licensed under the [MIT License](LICENSE).
