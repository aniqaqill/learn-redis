#!/bin/sh
set -eu

event_id="integration-$(date +%s)-$$"

cleanup() {
  docker exec learn-redis-postgres psql -U booking -d booking -v ON_ERROR_STOP=1 \
    -c "DELETE FROM bookings WHERE event_id = '${event_id}'; DELETE FROM events WHERE id = '${event_id}';" >/dev/null 2>&1 || true
  docker exec learn-redis-redis redis-cli DEL \
    "learnredis:cache:event:${event_id}" "learnredis:inventory:${event_id}" >/dev/null 2>&1 || true
  docker exec learn-redis-redis redis-cli DEL \
    "learnredis:idem:lock:duplicate-${event_id}" "learnredis:idem:result:duplicate-${event_id}" >/dev/null 2>&1 || true
  docker exec learn-redis-redis redis-cli DEL \
    "learnredis:idem:lock:durable-${event_id}" "learnredis:idem:result:durable-${event_id}" >/dev/null 2>&1 || true
  index=0
  while [ "$index" -lt 12 ]; do
    racer_key=$(printf 'racer-%s-%02d' "$event_id" "$index")
    docker exec learn-redis-redis redis-cli DEL \
      "learnredis:idem:lock:${racer_key}" "learnredis:idem:result:${racer_key}" >/dev/null 2>&1 || true
    index=$((index + 1))
  done
}
trap cleanup EXIT INT TERM

curl -fsS http://localhost:8080/healthz >/dev/null
docker exec learn-redis-postgres psql -U booking -d booking -v ON_ERROR_STOP=1 \
  -c "INSERT INTO events (id, name, capacity) VALUES ('${event_id}', 'Integration race', 3);" >/dev/null

go run ./cmd/concurrency-check -event "$event_id"

# Corrupt the disposable Redis inventory upward after PostgreSQL is full. The
# durable transaction must still reject the booking, and compensation restores
# the Redis value consumed by the failed attempt.
docker exec learn-redis-redis redis-cli SET "learnredis:inventory:${event_id}" 1 >/dev/null
status=$(curl -sS -o /tmp/learn-redis-durable-guard.json -w '%{http_code}' \
  -H 'Content-Type: application/json' -H "Idempotency-Key: durable-${event_id}" \
  -d "{\"event_id\":\"${event_id}\",\"customer_id\":\"durable-guard\",\"seats\":1}" \
  http://localhost:8080/v1/bookings)
[ "$status" = "409" ] || { cat /tmp/learn-redis-durable-guard.json >&2; echo "durable guard returned HTTP $status" >&2; exit 1; }
rows=$(docker exec learn-redis-postgres psql -U booking -d booking -Atc \
  "SELECT COUNT(*) FROM bookings WHERE event_id = '${event_id}';")
[ "$rows" = "3" ] || { echo "durable rows=$rows, want 3" >&2; exit 1; }
remaining=$(docker exec learn-redis-redis redis-cli GET "learnredis:inventory:${event_id}")
[ "$remaining" = "1" ] || { echo "compensated Redis inventory=$remaining, want 1" >&2; exit 1; }
echo "PASS deliberately corrupted Redis could not exceed PostgreSQL capacity; compensation restored Redis"

# The cache is optional only if failure degrades quickly. Clean test-owned data
# first, then prove a Redis-down read falls back inside a three-second budget.
cleanup
trap - EXIT INT TERM
restart_redis() {
  docker start learn-redis-redis >/dev/null 2>&1 || true
}
trap restart_redis EXIT INT TERM
docker stop learn-redis-redis >/dev/null
fallback_status=0
if curl -fsS --max-time 3 -D /tmp/learn-redis-fallback-headers \
  -o /tmp/learn-redis-fallback-body \
  'http://localhost:8080/v1/events/event-001?source=cache'; then
  :
else
  fallback_status=$?
fi
restart_redis
trap - EXIT INT TERM
[ "$fallback_status" -eq 0 ] || { echo "Redis-down fallback exceeded three seconds" >&2; exit 1; }
grep -qi '^X-Cache: ERROR' /tmp/learn-redis-fallback-headers || {
  cat /tmp/learn-redis-fallback-headers >&2
  echo "fallback response did not report X-Cache: ERROR" >&2
  exit 1
}
echo "PASS Redis-down cache read returned PostgreSQL data within three seconds"
