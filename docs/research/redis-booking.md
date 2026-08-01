# Redis booking lab: evidence and smallest useful design

_Researched 2026-08-01 from current first-party documentation and project source repositories._

## Recommendation

**Implementation decision:** the finished lab deliberately stops one step before named-seat TTL holds. It sells a bounded quantity and confirms immediately, using one Lua read/check/decrement script as the fast atomic inventory guard and a PostgreSQL event-row transaction as the durable capacity guard. That keeps the runnable path small while still demonstrating concurrency and source-of-truth recovery. The named-seat hold design below is preserved as the next advanced exercise, not as a claim about current behavior. The implemented metrics are served on the HTTP port and use no separate Redis exporter.

Build one Go booking service, not a microservice fleet. Run its HTTP and gRPC servers in the same process and route both into one application layer. Use PostgreSQL as the source of truth for events, confirmed bookings, and the uniqueness rule that prevents a seat from being sold twice. Use Redis for three progressively harder lessons:

1. cache-aside reads for event/seat availability;
2. an idempotency fast path for retried booking requests;
3. short-lived, atomic seat holds, including an all-or-nothing multi-seat Lua script.

This boundary matters: Redis Cluster uses asynchronous replication and explicitly describes only best-effort write safety, so an acknowledged ephemeral hold can be lost during some failovers. A database unique constraint must remain the final guard for confirmed seats ([Redis Cluster specification](https://redis.io/docs/latest/operate/oss_and_stack/reference/cluster-spec/)). Redis persistence improves recovery but has explicit durability/performance trade-offs; with the common `appendfsync everysec` policy, up to roughly one second of data can be lost in a disaster ([Redis persistence](https://redis.io/docs/latest/operate/oss_and_stack/management/persistence/)).

```text
HTTP :8080 ─┐
            ├─> Booking application service ─> PostgreSQL (authority)
gRPC :9090 ─┘                 │
                              └─> Redis (cache, idempotency fast path, holds)

/metrics :2112 -> Prometheus :9091 -> Grafana :3000
Redis -> redis_exporter :9121 ------^
```

The official `go-redis/v9` repository supplies the client, pooling, transactions, and scripting APIs ([go-redis](https://github.com/redis/go-redis)). The official gRPC Go examples demonstrate generated service registration around `grpc.NewServer`, while Go's HTTP transport can remain the standard `net/http` server; both should call the same application methods rather than one transport calling the other ([gRPC Go basics](https://grpc.io/docs/languages/go/basics/), [grpc-go hello-world source](https://github.com/grpc/grpc-go/tree/master/examples/helloworld)).

## Learning path and behavior

### 1. Baseline: durable reads and bookings

Start with `GET /events/{id}` and `CreateBooking`/`GetEvent` equivalents in gRPC, all backed directly by PostgreSQL. Keep the schema small:

- `events(id, name, starts_at, updated_at)`;
- `seats(event_id, seat_id)`;
- `bookings(id, customer_id, idempotency_key, request_hash, status, created_at)`;
- `booking_seats(booking_id, event_id, seat_id)` with `UNIQUE(event_id, seat_id)`.

The unique constraint—not a Redis lock—is the correctness proof for no double sale. Store a unique `(customer_id, idempotency_key)` and the normalized request hash so the database can recover idempotently even if Redis or the service crashes at an awkward point.

### 2. Cache-aside: make repeated event reads cheaper

For `GetEvent`:

1. `GET cache:event:{id}`;
2. on a hit, decode and return it;
3. on a miss, read PostgreSQL, then `SET cache:event:{id} <json> EX <ttl>`;
4. after a successful event update, `DEL cache:event:{id}`.

This is the documented cache-aside shape: Redis holds only requested data, and per-key TTL bounds staleness ([Redis cache-aside](https://redis.io/docs/latest/develop/use-cases/cache-aside/)). `SET` can apply the value and expiry in one command; its `NX`, `XX`, `EX`, and `PX` options are part of the current command API ([Redis `SET`](https://redis.io/docs/latest/commands/set/)).

Keep the demonstration honest:

- A Redis miss or outage falls back to PostgreSQL for reads. Cache population failure is logged and counted, not returned as a failed user request.
- A short TTL plus invalidate-on-write is understandable, but a concurrent miss can still repopulate an older value after invalidation. The lab should name this race and accept bounded staleness; do not cache correctness-sensitive confirmation decisions.
- Add small TTL jitter so many popular keys do not expire simultaneously. Stampede prevention can be a later exercise, not part of the first implementation.

### 3. Idempotent create: Redis as an accelerator, SQL as recovery

Require an `Idempotency-Key` HTTP header and the equivalent gRPC metadata entry. Scope it to the caller and operation; also hash the normalized request body. A small state machine is enough:

- Claim: `SET idem:claim:{customer}:{key} <token> NX EX 60`.
- If claimed, perform the PostgreSQL transaction.
- After commit, cache the serialized response under `idem:result:{customer}:{key}` for a longer TTL and release only the matching claim token.
- On a duplicate, return a cached completed result; if it is still `PENDING`, return a retryable conflict; if Redis has forgotten it, query PostgreSQL by the unique idempotency key.
- Reject reuse of the same key with a different request hash.

`SET ... NX EX` is a single atomic check-and-set and is the documented primitive for an idempotency claim ([Redis idempotency pattern](https://redis.io/blog/what-is-idempotency-in-redis/), [Redis `SET`](https://redis.io/docs/latest/commands/set/)). A token must be compared before releasing a claim, otherwise a delayed request could delete another request's newer lease; Redis documents the same compare-before-delete rule for locks ([distributed locks](https://redis.io/docs/latest/develop/clients/patterns/distributed-locks/)).

Do not make the TTL the only record of completion. A crash after the SQL commit but before writing the Redis result is exactly why the PostgreSQL idempotency row exists.

### 4. Atomic seat holds

For one seat, `SET hold:{eventID}:<seatID> <owner-token> NX PX 120000` is sufficient: the conditional write and TTL are already atomic. For a user selecting several seats, a short Lua script makes the whole selection all-or-nothing:

```lua
-- KEYS: hold keys for one event; ARGV[1]: owner token; ARGV[2]: TTL ms
for _, key in ipairs(KEYS) do
  if redis.call("EXISTS", key) == 1 then
    return {0, key}
  end
end
for _, key in ipairs(KEYS) do
  redis.call("SET", key, ARGV[1], "PX", ARGV[2])
end
return {1}
```

Redis guarantees atomic script execution, but scripts block other server activity while running, so keep the seat count bounded and the script short ([Redis Lua scripting](https://redis.io/docs/latest/develop/programmability/eval-intro/)). Use `redis.NewScript(...).Run(...)`/the current go-redis scripting surface so normal execution can use the cached script digest with source fallback ([go-redis source and examples](https://github.com/redis/go-redis)).

All keys accessed by `EVAL` must be supplied explicitly. In Cluster, every key used by one script must be in one hash slot; the `{eventID}` hash tag in `hold:{eventID}:<seatID>` deliberately co-locates them ([Redis `EVAL`](https://redis.io/docs/latest/commands/eval/), [Redis Cluster hash tags](https://redis.io/docs/latest/operate/oss_and_stack/reference/cluster-spec/)).

Confirmation should:

1. verify every hold still contains the caller's owner token;
2. insert the booking and seats in one SQL transaction, letting the unique seat constraint decide the winner;
3. commit;
4. delete only holds whose token still matches, using a tiny Lua compare-and-delete script (cleanup is best-effort because TTL is the backstop).

If the hold expires just before confirmation, return a clear `hold_expired` result. If SQL reports a seat conflict despite a hold, return `seat_taken`; this is possible after Redis loss/failover and demonstrates why the durable constraint is required.

## TTL and expiry caveats to teach explicitly

- Since Redis 2.6, expiry accuracy is documented within 0–1 ms, but removal happens through passive access checks and periodic active sampling. Treat a key whose TTL elapsed as unavailable, not as a timer callback ([Redis `EXPIRE`](https://redis.io/docs/latest/commands/expire/)).
- Expiry uses absolute wall-clock timestamps, so stable/synchronized clocks matter across restarts and migrations ([Redis `EXPIRE`](https://redis.io/docs/latest/commands/expire/)).
- `TTL`/`PTTL` return `-1` for a key with no expiry and `-2` for a missing key; code and dashboards should not confuse these states ([Redis `PTTL`](https://redis.io/docs/latest/commands/pttl/)).
- Expiration and eviction are different. A configured max-memory eviction policy may remove a hold before its TTL; `noeviction` instead rejects writes under memory pressure ([Redis key eviction](https://redis.io/docs/latest/develop/reference/eviction/)). For a learning stack, use `noeviction`, check every Redis write error, and explain that production systems often isolate correctness-adjacent leases from disposable caches.
- Keyspace expiry notifications are not a scheduler: the event can be delayed, and Pub/Sub is fire-and-forget, so disconnected consumers lose it ([keyspace notifications](https://redis.io/docs/latest/develop/pubsub/keyspace-notifications/), [Redis Pub/Sub delivery](https://redis.io/docs/latest/develop/pubsub/)). Use them only for a live teaching display, never to decide whether a seat is bookable.

## Docker Compose and observability

Use a single `compose.yaml` with pinned image versions for `app`, `postgres`, `redis`, `prometheus`, `grafana`, and optionally `redis_exporter`. Add a Redis health check (`redis-cli ping`) and make the app depend on healthy Redis/Postgres; Docker's own Compose Redis example uses this pattern to avoid startup races ([Docker Compose quickstart](https://docs.docker.com/compose/gettingstarted/)). Mount provisioning files so the Prometheus data source and one small Grafana dashboard appear automatically; Grafana supports version-controlled data-source/dashboard provisioning ([Grafana provisioning](https://grafana.com/docs/grafana/latest/administration/provisioning/)) and documents running the server with Compose ([Grafana Docker](https://grafana.com/docs/grafana/latest/setup-grafana/installation/docker/)).

Expose `/metrics` on a separate port using `promhttp.Handler`; that is the official Prometheus Go pattern ([instrumenting a Go application](https://prometheus.io/docs/guides/go-application/)). Start with bounded-label metrics only—never use event IDs, seat IDs, customer IDs, or idempotency keys as labels:

- `booking_transport_duration_seconds{transport,operation,status}` histogram;
- `booking_cache_requests_total{result="hit|miss|error"}` counter;
- `booking_dependency_duration_seconds{dependency="redis|postgres",operation}` histogram;
- `booking_holds_total{outcome="acquired|conflict|error"}` counter;
- `booking_confirmations_total{outcome="confirmed|replay|seat_taken|hold_expired|error"}` counter.

Use histograms for latency because their bucket counts can be aggregated and queried with `histogram_quantile`; summaries' client-calculated quantiles cannot be meaningfully aggregated across instances ([Prometheus histograms](https://prometheus.io/docs/practices/histograms/)). The go-redis repository also provides a Prometheus collector for connection-pool hits, misses, timeouts, current connections, and stale connections ([go-redis `redisprometheus`](https://github.com/redis/go-redis/blob/master/extra/redisprometheus/README.md)). For Redis server metrics, the commonly used `redis_exporter` is a third-party component, not an official Redis project; its own repository documents Docker images and the `/metrics` integration ([redis_exporter](https://github.com/oliver006/redis_exporter)).

One dashboard is enough:

- p50/p95/p99 transport latency and request rate;
- cache hit ratio and cached-vs-PostgreSQL dependency latency;
- hold conflicts and confirmation outcomes;
- Redis memory, evictions, expirations, connected clients, and go-redis pool timeouts.

## Honest latency evidence

Do not put borrowed performance numbers in the README. Produce machine-local evidence from the finished stack:

1. Seed a fixed event catalogue and payload size.
2. Build two read paths with identical serialization: `baseline` deliberately bypasses Redis; `cached` uses cache-aside. Never add artificial sleeps and call the result a database speedup.
3. Warm the service, then run the same HTTP and gRPC workload, concurrency, duration, and key distribution against each path. Include both a hot-key workload and a wider randomized working set.
4. Run at least five repetitions; report each run and summarize median p50/p95/p99, requests/second, error count, cache hit ratio, and PostgreSQL query count. Keep raw machine-readable output in the repository.
5. Record date, commit, CPU/RAM/OS, Docker and image versions, client/server placement, concurrency, payload size, persistence settings, and whether Prometheus scraping was enabled.
6. Treat errors as results, not discarded samples. Test one Redis-down run to prove cached reads fall back and hold creation fails clearly.

Redis's benchmark guide warns that a synchronous loop largely measures network/IPC and client-library latency, that pipelining changes the workload, and that persistence, key-space size, payload, concurrency, and monitoring affect results ([Redis benchmark guidance](https://redis.io/docs/latest/operate/oss_and_stack/management/optimization/benchmarks/)). Therefore, `redis-benchmark` is useful as an infrastructure sanity check, but it is not evidence that the booking endpoint improved. The application's end-to-end benchmark and Prometheus histograms are the evidence that matters. Redis also provides latency-monitoring commands for investigating server-side spikes, which can be a final advanced exercise ([Redis latency monitor](https://redis.io/docs/latest/operate/oss_and_stack/management/optimization/latency-monitor/)).

## Acceptance checks

The current aggregate-inventory lab must prove:

- concurrent calls with one idempotency key create exactly one SQL booking and return the same booking ID;
- reuse of that key with a different request fingerprint is rejected;
- callers racing beyond event capacity cannot push Redis below zero or commit more than the PostgreSQL event capacity, even if Redis is deliberately reset incorrectly;
- a returned SQL error triggers Redis compensation, while the crash window between the two writes remains documented;
- cached and baseline responses are semantically identical, and a Redis read failure falls back to PostgreSQL;
- the benchmark retains reproducible p50/p95/p99 samples and errors rather than one hand-picked run;
- Prometheus targets are healthy and the provisioned dashboard changes during traffic.

If the later named-seat TTL hold exercise is implemented, add these stronger checks:

- Repeating the same idempotency key concurrently creates exactly one SQL booking and returns the same booking ID; reusing it with a different body is rejected.
- Two callers racing for the same seat produce at most one confirmed row, with the SQL uniqueness constraint tested directly.
- A multi-seat hold either creates all requested holds or none, including under concurrency.
- Expired holds cannot confirm; compare-and-delete cannot release a newer caller's hold.
- Cached and baseline responses are semantically identical; Redis loss preserves reads via PostgreSQL but makes new holds explicitly unavailable.
- The benchmark artifact contains reproducible p50/p95/p99 results rather than a hand-picked single run.
- Prometheus targets are healthy and the provisioned dashboard visibly changes during cache hits, misses, hold conflicts, and confirmations.

This is the smallest architecture that makes Redis's strengths visible while keeping the booking invariant honest. Streams, Redlock, Redis Cluster, Sentinel, tracing backends, API gateways, and separate transport services can wait until a concrete learning question requires them.
