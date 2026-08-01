package redisstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aniqaqill/learn-redis/internal/booking"
	"github.com/redis/go-redis/v9"
)

var reserveScript = redis.NewScript(`
local current = redis.call('GET', KEYS[1])
if not current then
  return -2
end
if tonumber(current) < tonumber(ARGV[1]) then
  return -1
end
return redis.call('DECRBY', KEYS[1], ARGV[1])
`)

var releaseScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

type Store struct {
	client redis.UniversalClient
	prefix string
}

func Open(options *redis.Options, prefix string) *Store {
	return &Store{client: redis.NewClient(options), prefix: prefix}
}

func (s *Store) GetEvent(ctx context.Context, eventID string) (booking.Event, bool, error) {
	value, err := s.client.Get(ctx, s.eventKey(eventID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return booking.Event{}, false, nil
	}
	if err != nil {
		return booking.Event{}, false, fmt.Errorf("redis GET event: %w", err)
	}
	var event booking.Event
	if err := json.Unmarshal(value, &event); err != nil {
		return booking.Event{}, false, fmt.Errorf("decode cached event: %w", err)
	}
	return event, true, nil
}

func (s *Store) SetEvent(ctx context.Context, event booking.Event, ttl time.Duration) error {
	value, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode event: %w", err)
	}
	if err := s.client.Set(ctx, s.eventKey(event.ID), value, ttl).Err(); err != nil {
		return fmt.Errorf("redis SET event: %w", err)
	}
	return nil
}

func (s *Store) DeleteEvent(ctx context.Context, eventID string) error {
	if err := s.client.Del(ctx, s.eventKey(eventID)).Err(); err != nil {
		return fmt.Errorf("redis DEL event: %w", err)
	}
	return nil
}

func (s *Store) GetCreateResult(ctx context.Context, key string) (booking.CreateResult, bool, error) {
	value, err := s.client.Get(ctx, s.resultKey(key)).Bytes()
	if errors.Is(err, redis.Nil) {
		return booking.CreateResult{}, false, nil
	}
	if err != nil {
		return booking.CreateResult{}, false, fmt.Errorf("redis GET idempotency result: %w", err)
	}
	var cached cachedCreateResult
	if err := json.Unmarshal(value, &cached); err != nil {
		return booking.CreateResult{}, false, fmt.Errorf("decode idempotency result: %w", err)
	}
	cached.Result.RequestHash = cached.RequestHash
	return cached.Result, true, nil
}

func (s *Store) SetCreateResult(ctx context.Context, key string, result booking.CreateResult, ttl time.Duration) error {
	value, err := json.Marshal(cachedCreateResult{Result: result, RequestHash: result.RequestHash})
	if err != nil {
		return fmt.Errorf("encode idempotency result: %w", err)
	}
	if err := s.client.Set(ctx, s.resultKey(key), value, ttl).Err(); err != nil {
		return fmt.Errorf("redis SET idempotency result: %w", err)
	}
	return nil
}

type cachedCreateResult struct {
	Result      booking.CreateResult `json:"result"`
	RequestHash string               `json:"request_hash"`
}

func (s *Store) Acquire(ctx context.Context, key, owner string, ttl time.Duration) (bool, error) {
	acquired, err := s.client.SetNX(ctx, s.lockKey(key), owner, ttl).Result()
	if err != nil {
		return false, fmt.Errorf("redis SET NX lock: %w", err)
	}
	return acquired, nil
}

func (s *Store) Release(ctx context.Context, key, owner string) error {
	if _, err := releaseScript.Run(ctx, s.client, []string{s.lockKey(key)}, owner).Result(); err != nil {
		return fmt.Errorf("release idempotency lock: %w", err)
	}
	return nil
}

func (s *Store) EnsureInventory(ctx context.Context, eventID string, available int32) error {
	if err := s.client.SetNX(ctx, s.inventoryKey(eventID), available, 0).Err(); err != nil {
		return fmt.Errorf("redis SET NX inventory: %w", err)
	}
	return nil
}

func (s *Store) Reserve(ctx context.Context, eventID string, seats int32) (int32, error) {
	remaining, err := reserveScript.Run(ctx, s.client, []string{s.inventoryKey(eventID)}, seats).Int64()
	if err != nil {
		return 0, fmt.Errorf("reserve inventory with Lua: %w", err)
	}
	switch {
	case remaining == -1:
		return 0, booking.ErrSoldOut
	case remaining == -2:
		return 0, fmt.Errorf("inventory key missing for event %s", eventID)
	default:
		return int32(remaining), nil
	}
}

func (s *Store) Restore(ctx context.Context, eventID string, seats int32) error {
	if err := s.client.IncrBy(ctx, s.inventoryKey(eventID), int64(seats)).Err(); err != nil {
		return fmt.Errorf("restore inventory: %w", err)
	}
	return nil
}

func (s *Store) Ping(ctx context.Context) error {
	if err := s.client.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("ping redis: %w", err)
	}
	return nil
}

func (s *Store) Close() error {
	return s.client.Close()
}

func (s *Store) eventKey(id string) string     { return s.prefix + ":cache:event:" + id }
func (s *Store) resultKey(key string) string   { return s.prefix + ":idem:result:" + key }
func (s *Store) lockKey(key string) string     { return s.prefix + ":idem:lock:" + key }
func (s *Store) inventoryKey(id string) string { return s.prefix + ":inventory:" + id }
