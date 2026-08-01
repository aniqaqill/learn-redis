# Local latency evidence

This folder contains measured output from the booking service, not a Redis product benchmark. The benchmark uses the same HTTP handler, JSON serialization, event, request count, and concurrency for both strategies:

- `postgres`: intentionally bypass Redis and execute the aggregate PostgreSQL query;
- `cache`: use the cache-aside path after a warm-up.

## 2026-08-01 run

The committed raw report is [`2026-08-01-local.json`](2026-08-01-local.json). It retains all 10,000 measured request samples across five paired runs.

| Strategy | Median p50 | Median p95 | Median p99 | Median req/s | Errors |
|---|---:|---:|---:|---:|---:|
| PostgreSQL bypass | 2.387 ms | 4.127 ms | 4.949 ms | 7,453 | 0 |
| Redis cache hit | 1.805 ms | 3.169 ms | 4.443 ms | 9,920 | 0 |

On this machine and workload, the median cache run had 23.2% lower p95 latency and 33.1% higher throughput. These are local observations, not universal claims. The first pair had visible tail noise, and it remains in the raw report rather than being discarded.

### Environment

- Date: 2026-08-01
- Host: WSL2 Linux 6.18, AMD Ryzen 7 4800H, 16 logical CPUs
- Go client: Go 1.26.4, linux/amd64
- Docker client/server: 29.1.3 / 29.5.3
- Workload: 1,000 requests per strategy, concurrency 20, five paired repeats, 25 warm-up reads before each run
- Redis: `redis:8.8.0-alpine` (`sha256:9d317178…`), AOF `everysec`, `noeviction`
- PostgreSQL: `postgres:18.4-alpine` (`sha256:9a8afca5…`)
- Prometheus: `prom/prometheus:v3.13.0` (`sha256:c6b27ea4…`), scraping every two seconds
- Grafana: `grafana/grafana:13.1.0` (`sha256:121a7a9e…`)

## Reproduce

```sh
make up
go run ./cmd/bench -requests 1000 -concurrency 20 -repeats 5 -out evidence/latest.json
make down
```

Compare all paired runs and include error counts. Do not compare these endpoint numbers to `redis-benchmark`; that tool answers a different infrastructure question.

The separate `make integration` sensor temporarily stops Redis and requires a cache-path read to fall back to PostgreSQL within three seconds. This prevents client retry defaults from silently turning an optional cache into a long outage path.
