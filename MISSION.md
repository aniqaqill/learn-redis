# Mission: Learn Redis by shipping a booking lab

## Why

Build practical judgment about where Redis improves a real Go service, then prove the effect with behavior, latency, and live metrics instead of treating Redis as a bag of commands.

## Success looks like

- Explain why Redis rejects quickly while PostgreSQL still owns the durable capacity decision.
- Run the HTTP and gRPC booking flows and safely retry a create request.
- Compare cache-aside and direct-database latency from repeatable local evidence.
- Use Grafana and Prometheus to connect a request to cache, backend, and booking metrics.
- Extend one Redis pattern without weakening booking correctness.

## Constraints

- Keep one service and one real scenario; avoid infrastructure that does not teach a current lesson.
- Prefer current official documentation and executable evidence.
- Use Docker so the lab is reproducible and disposable.
- Introduce advanced behavior only after the basic path is visible.

## Out of scope

- Redis Cluster, Sentinel, Redlock, Streams, and multi-region deployment.
- A production-grade payment, seat-map, or distributed transaction workflow.
- Performance claims that were not measured on the learner's machine.
