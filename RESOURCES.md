# Redis Booking Lab Resources

## Knowledge

- [Redis cache-aside](https://redis.io/docs/latest/develop/use-cases/cache-aside/)
  The primary pattern for the read path. Use it to review hits, misses, TTL-bounded staleness, and invalidation.
- [Redis `SET`](https://redis.io/docs/latest/commands/set/)
  The command contract behind conditional idempotency claims and expirations. Use it before changing claim behavior.
- [Redis Lua scripting](https://redis.io/docs/latest/develop/programmability/eval-intro/)
  Explains why the inventory read-check-decrement can be one atomic server-side decision.
- [Redis persistence](https://redis.io/docs/latest/operate/oss_and_stack/management/persistence/)
  Use it to understand why AOF helps recovery but does not turn Redis into the durable booking authority.
- [Official go-redis client](https://github.com/redis/go-redis)
  Current Go API, examples, and source for `SetNX`, scripts, pooling, and errors.
- [gRPC Go basics](https://grpc.io/docs/languages/go/basics/)
  Primary guide for generated services, server registration, and client calls.
- [Prometheus: instrumenting Go](https://prometheus.io/docs/guides/go-application/)
  Primary guide for exposing application metrics with the Go client.
- [Prometheus histograms](https://prometheus.io/docs/practices/histograms/)
  Use it when interpreting or changing p50/p95/p99 latency queries.
- [Grafana provisioning](https://grafana.com/docs/grafana/latest/administration/provisioning/)
  Explains how the repository creates its data source and dashboard without click-ops.
- [Project research note](docs/research/redis-booking.md)
  The longer design investigation with 25 first-party citations and explicit failure-mode caveats.

## Wisdom (Communities)

- [Redis GitHub Discussions](https://github.com/redis/redis/discussions)
  A public place to compare operational trade-offs with Redis maintainers and experienced users.
- [grpc-go GitHub Discussions](https://github.com/grpc/grpc-go/discussions)
  Use for Go-specific gRPC design questions after reproducing an issue in the small client/server example.
