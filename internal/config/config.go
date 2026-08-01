package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	HTTPAddr       string
	GRPCAddr       string
	DatabaseURL    string
	RedisAddr      string
	RedisDB        int
	RedisKeyPrefix string
	EventCacheTTL  time.Duration
	IdempotencyTTL time.Duration
	LockTTL        time.Duration
}

func Load() (Config, error) {
	redisDB, err := strconv.Atoi(get("REDIS_DB", "0"))
	if err != nil {
		return Config{}, fmt.Errorf("REDIS_DB must be an integer: %w", err)
	}

	parseDuration := func(name, fallback string) (time.Duration, error) {
		value, err := time.ParseDuration(get(name, fallback))
		if err != nil {
			return 0, fmt.Errorf("%s must be a Go duration: %w", name, err)
		}
		return value, nil
	}
	eventTTL, err := parseDuration("EVENT_CACHE_TTL", "30s")
	if err != nil {
		return Config{}, err
	}
	idempotencyTTL, err := parseDuration("IDEMPOTENCY_TTL", "24h")
	if err != nil {
		return Config{}, err
	}
	lockTTL, err := parseDuration("IDEMPOTENCY_LOCK_TTL", "15s")
	if err != nil {
		return Config{}, err
	}

	return Config{
		HTTPAddr: get("HTTP_ADDR", ":8080"), GRPCAddr: get("GRPC_ADDR", ":9090"),
		DatabaseURL: get("DATABASE_URL", "postgres://booking@localhost:5432/booking?sslmode=disable"),
		RedisAddr:   get("REDIS_ADDR", "localhost:6379"),
		RedisDB:     redisDB, RedisKeyPrefix: get("REDIS_KEY_PREFIX", "learnredis"),
		EventCacheTTL: eventTTL, IdempotencyTTL: idempotencyTTL, LockTTL: lockTTL,
	}, nil
}

func get(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
