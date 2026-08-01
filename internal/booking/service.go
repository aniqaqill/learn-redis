package booking

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Metrics interface {
	ObserveCache(result string)
	ObserveBackend(operation, backend, result string, elapsed time.Duration)
	ObserveBooking(transport, result string)
	SetInventory(remaining int32)
}

type Service struct {
	store          Store
	cache          Cache
	metrics        Metrics
	eventTTL       time.Duration
	idempotencyTTL time.Duration
	lockTTL        time.Duration
}

func NewService(store Store, cache Cache, metrics Metrics, eventTTL, idempotencyTTL, lockTTL time.Duration) *Service {
	return &Service{
		store: store, cache: cache, metrics: metrics,
		eventTTL: eventTTL, idempotencyTTL: idempotencyTTL, lockTTL: lockTTL,
	}
}

func (s *Service) GetEvent(ctx context.Context, eventID string, bypassCache bool) (EventResult, error) {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return EventResult{}, fmt.Errorf("%w: event_id is required", ErrInvalid)
	}

	cacheAvailable := !bypassCache
	cacheStatus := "bypass"
	if cacheAvailable {
		started := time.Now()
		event, found, err := s.cache.GetEvent(ctx, eventID)
		result := "ok"
		if err != nil {
			result = "error"
		}
		s.metrics.ObserveBackend("get_event", "redis", result, time.Since(started))
		if err != nil {
			s.metrics.ObserveCache("error")
			cacheAvailable = false
			cacheStatus = "error"
		} else if found {
			s.metrics.ObserveCache("hit")
			s.metrics.SetInventory(event.AvailableSeats)
			return EventResult{Event: event, Cache: "hit"}, nil
		} else {
			s.metrics.ObserveCache("miss")
			cacheStatus = "miss"
		}
	}

	started := time.Now()
	event, err := s.store.GetEvent(ctx, eventID)
	result := "ok"
	if err != nil {
		result = "error"
	}
	s.metrics.ObserveBackend("get_event", "postgres", result, time.Since(started))
	if err != nil {
		return EventResult{}, err
	}

	if cacheAvailable {
		started = time.Now()
		err := s.cache.SetEvent(ctx, event, s.eventTTL)
		result := "ok"
		if err != nil {
			result = "error"
			cacheStatus = "populate_error"
		}
		s.metrics.ObserveBackend("set_event", "redis", result, time.Since(started))
	}
	s.metrics.SetInventory(event.AvailableSeats)
	return EventResult{Event: event, Cache: cacheStatus}, nil
}

func (s *Service) CreateBooking(ctx context.Context, req CreateRequest, transport string) (CreateResult, error) {
	if err := validateCreate(req); err != nil {
		s.metrics.ObserveBooking(transport, "invalid")
		return CreateResult{}, err
	}

	requestHash := fingerprint(req)
	if cached, found, err := s.cache.GetCreateResult(ctx, req.IdempotencyKey); err != nil {
		return CreateResult{}, fmt.Errorf("read idempotency result: %w", err)
	} else if found {
		if cached.RequestHash != requestHash {
			s.metrics.ObserveBooking(transport, "idempotency_reuse")
			return CreateResult{}, ErrIdempotencyReuse
		}
		cached.Replayed = true
		s.metrics.ObserveBooking(transport, "replayed")
		return cached, nil
	}

	owner := uuid.NewString()
	acquired, err := s.cache.Acquire(ctx, req.IdempotencyKey, owner, s.lockTTL)
	if err != nil {
		return CreateResult{}, fmt.Errorf("acquire idempotency lock: %w", err)
	}
	if !acquired {
		for attempt := 0; attempt < 20; attempt++ {
			select {
			case <-ctx.Done():
				return CreateResult{}, ctx.Err()
			case <-time.After(25 * time.Millisecond):
			}
			cached, found, readErr := s.cache.GetCreateResult(ctx, req.IdempotencyKey)
			if readErr != nil {
				return CreateResult{}, fmt.Errorf("wait for idempotency result: %w", readErr)
			}
			if found {
				if cached.RequestHash != requestHash {
					s.metrics.ObserveBooking(transport, "idempotency_reuse")
					return CreateResult{}, ErrIdempotencyReuse
				}
				cached.Replayed = true
				s.metrics.ObserveBooking(transport, "replayed")
				return cached, nil
			}
		}
		s.metrics.ObserveBooking(transport, "in_progress")
		return CreateResult{}, ErrRequestInProgress
	}
	defer func() { _ = s.cache.Release(context.WithoutCancel(ctx), req.IdempotencyKey, owner) }()

	// The database's unique idempotency key is the durable fallback if Redis is flushed.
	if existing, err := s.store.GetBookingByIdempotencyKey(ctx, req.IdempotencyKey); err == nil {
		if existing.RequestHash != requestHash {
			s.metrics.ObserveBooking(transport, "idempotency_reuse")
			return CreateResult{}, ErrIdempotencyReuse
		}
		result := CreateResult{Booking: existing, Replayed: true, RequestHash: requestHash}
		_ = s.cache.SetCreateResult(ctx, req.IdempotencyKey, result, s.idempotencyTTL)
		s.metrics.ObserveBooking(transport, "replayed")
		return result, nil
	} else if !errors.Is(err, ErrNotFound) {
		return CreateResult{}, fmt.Errorf("check idempotency record: %w", err)
	}

	event, err := s.store.GetEvent(ctx, req.EventID)
	if err != nil {
		s.metrics.ObserveBooking(transport, "event_not_found")
		return CreateResult{}, err
	}
	if err := s.cache.EnsureInventory(ctx, event.ID, event.AvailableSeats); err != nil {
		return CreateResult{}, fmt.Errorf("initialize inventory: %w", err)
	}

	remaining, err := s.cache.Reserve(ctx, event.ID, req.Seats)
	if err != nil {
		if errors.Is(err, ErrSoldOut) {
			s.metrics.ObserveBooking(transport, "sold_out")
		}
		return CreateResult{}, err
	}
	s.metrics.SetInventory(remaining)

	created := Booking{
		ID: uuid.NewString(), EventID: req.EventID, CustomerID: req.CustomerID,
		Seats: req.Seats, Status: "confirmed", IdempotencyKey: req.IdempotencyKey,
		RequestHash: requestHash,
		CreatedAt:   time.Now().UTC(),
	}
	if err := s.store.CreateBooking(ctx, created); err != nil {
		_ = s.cache.Restore(context.WithoutCancel(ctx), event.ID, req.Seats)
		if existing, lookupErr := s.store.GetBookingByIdempotencyKey(ctx, req.IdempotencyKey); lookupErr == nil {
			if existing.RequestHash != requestHash {
				return CreateResult{}, ErrIdempotencyReuse
			}
			result := CreateResult{Booking: existing, Replayed: true, RequestHash: requestHash}
			_ = s.cache.SetCreateResult(ctx, req.IdempotencyKey, result, s.idempotencyTTL)
			s.metrics.ObserveBooking(transport, "replayed")
			return result, nil
		}
		if errors.Is(err, ErrSoldOut) {
			s.metrics.ObserveBooking(transport, "sold_out_durable_guard")
		}
		return CreateResult{}, fmt.Errorf("persist booking (inventory restored): %w", err)
	}

	result := CreateResult{Booking: created, RequestHash: requestHash}
	if err := s.cache.SetCreateResult(ctx, req.IdempotencyKey, result, s.idempotencyTTL); err != nil {
		// The booking is already durable. Returning it is safer than encouraging a blind retry.
		s.metrics.ObserveBooking(transport, "created_cache_warning")
		_ = s.cache.DeleteEvent(ctx, req.EventID)
		return result, nil
	}
	_ = s.cache.DeleteEvent(ctx, req.EventID)
	s.metrics.ObserveBooking(transport, "created")
	return result, nil
}

func fingerprint(req CreateRequest) string {
	value := fmt.Sprintf("%s\x00%s\x00%d", strings.TrimSpace(req.EventID), strings.TrimSpace(req.CustomerID), req.Seats)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}

func (s *Service) GetBooking(ctx context.Context, bookingID string) (Booking, error) {
	if strings.TrimSpace(bookingID) == "" {
		return Booking{}, fmt.Errorf("%w: booking id is required", ErrInvalid)
	}
	return s.store.GetBooking(ctx, bookingID)
}

func (s *Service) Health(ctx context.Context) error {
	if err := s.store.Ping(ctx); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	if err := s.cache.Ping(ctx); err != nil {
		return fmt.Errorf("redis: %w", err)
	}
	return nil
}

func validateCreate(req CreateRequest) error {
	switch {
	case strings.TrimSpace(req.EventID) == "":
		return fmt.Errorf("%w: event_id is required", ErrInvalid)
	case strings.TrimSpace(req.CustomerID) == "":
		return fmt.Errorf("%w: customer_id is required", ErrInvalid)
	case req.Seats < 1 || req.Seats > 10:
		return fmt.Errorf("%w: seats must be between 1 and 10", ErrInvalid)
	case strings.TrimSpace(req.IdempotencyKey) == "":
		return fmt.Errorf("%w: idempotency key is required", ErrInvalid)
	case len(req.IdempotencyKey) > 128:
		return fmt.Errorf("%w: idempotency key is too long", ErrInvalid)
	default:
		return nil
	}
}
