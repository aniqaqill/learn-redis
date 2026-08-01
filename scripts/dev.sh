#!/bin/sh
set -eu

network=learn-redis-network
app_image=learn-redis:local
postgres_container=learn-redis-postgres
redis_container=learn-redis-redis
app_container=learn-redis-app
prometheus_container=learn-redis-prometheus
grafana_container=learn-redis-grafana

remove_containers() {
  docker rm -f "$grafana_container" "$prometheus_container" "$app_container" "$redis_container" "$postgres_container" >/dev/null 2>&1 || true
}

wait_for_postgres() {
  attempts=0
  until docker exec "$postgres_container" pg_isready -U booking -d booking >/dev/null 2>&1; do
    attempts=$((attempts + 1))
    [ "$attempts" -lt 30 ] || { echo "PostgreSQL did not become ready" >&2; exit 1; }
    sleep 1
  done
}

wait_for_redis() {
  attempts=0
  until docker exec "$redis_container" redis-cli ping >/dev/null 2>&1; do
    attempts=$((attempts + 1))
    [ "$attempts" -lt 30 ] || { echo "Redis did not become ready" >&2; exit 1; }
    sleep 1
  done
}

case "${1:-}" in
  up)
    remove_containers
    docker network inspect "$network" >/dev/null 2>&1 || docker network create "$network" >/dev/null
    docker volume create learn-redis-postgres-data >/dev/null
    docker volume create learn-redis-redis-data >/dev/null
    docker volume create learn-redis-prometheus-data >/dev/null
    docker volume create learn-redis-grafana-data >/dev/null

    docker run -d --name "$postgres_container" --network "$network" \
      -e POSTGRES_USER=booking -e POSTGRES_DB=booking -e POSTGRES_HOST_AUTH_METHOD=trust \
      -v learn-redis-postgres-data:/var/lib/postgresql postgres:18.4-alpine >/dev/null
    docker run -d --name "$redis_container" --network "$network" \
      -v learn-redis-redis-data:/data redis:8.8.0-alpine \
      redis-server --appendonly yes --appendfsync everysec --maxmemory-policy noeviction >/dev/null
    wait_for_postgres
    wait_for_redis

    docker build -t "$app_image" .
    docker run -d --name "$app_container" --network "$network" --network-alias app -p 8080:8080 -p 9090:9090 \
      -e DATABASE_URL='postgres://booking@learn-redis-postgres:5432/booking?sslmode=disable' \
      -e REDIS_ADDR=learn-redis-redis:6379 "$app_image" >/dev/null
    docker run -d --name "$prometheus_container" --network "$network" --network-alias prometheus -p 9091:9090 \
      -v "$(pwd)/deploy/prometheus/prometheus.yml:/etc/prometheus/prometheus.yml:ro" \
      -v learn-redis-prometheus-data:/prometheus prom/prometheus:v3.13.0 \
      --config.file=/etc/prometheus/prometheus.yml --storage.tsdb.retention.time=2d >/dev/null
    docker run -d --name "$grafana_container" --network "$network" -p 3000:3000 \
      -e GF_AUTH_ANONYMOUS_ENABLED=true -e GF_AUTH_ANONYMOUS_ORG_ROLE=Viewer -e GF_AUTH_DISABLE_LOGIN_FORM=true \
      -v "$(pwd)/deploy/grafana/provisioning:/etc/grafana/provisioning:ro" \
      -v "$(pwd)/deploy/grafana/dashboards:/var/lib/grafana/dashboards:ro" \
      -v learn-redis-grafana-data:/var/lib/grafana grafana/grafana:13.1.0 >/dev/null

    echo "API:        http://localhost:8080"
    echo "Prometheus: http://localhost:9091"
    echo "Grafana:    http://localhost:3000/d/redis-booking-lab"
    ;;
  down)
    remove_containers
    ;;
  status)
    docker ps -a --filter name=learn-redis- --format 'table {{.Names}}\t{{.Status}}\t{{.Ports}}'
    ;;
  *)
    echo "usage: $0 {up|down|status}" >&2
    exit 2
    ;;
esac
