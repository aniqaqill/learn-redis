package booking

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound          = errors.New("not found")
	ErrInvalid           = errors.New("invalid request")
	ErrSoldOut           = errors.New("not enough seats")
	ErrRequestInProgress = errors.New("request with this idempotency key is in progress")
	ErrIdempotencyReuse  = errors.New("idempotency key was already used for a different request")
)

type Store interface {
	GetEvent(context.Context, string) (Event, error)
	GetBooking(context.Context, string) (Booking, error)
	GetBookingByIdempotencyKey(context.Context, string) (Booking, error)
	CreateBooking(context.Context, Booking) error
	Ping(context.Context) error
	Close()
}

type Cache interface {
	GetEvent(context.Context, string) (Event, bool, error)
	SetEvent(context.Context, Event, time.Duration) error
	DeleteEvent(context.Context, string) error
	GetCreateResult(context.Context, string) (CreateResult, bool, error)
	SetCreateResult(context.Context, string, CreateResult, time.Duration) error
	Acquire(context.Context, string, string, time.Duration) (bool, error)
	Release(context.Context, string, string) error
	EnsureInventory(context.Context, string, int32) error
	Reserve(context.Context, string, int32) (int32, error)
	Restore(context.Context, string, int32) error
	Ping(context.Context) error
	Close() error
}
