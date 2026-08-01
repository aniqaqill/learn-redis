package postgres

import (
	"context"
	_ "embed"
	"errors"
	"fmt"

	"github.com/aniqaqill/learn-redis/internal/booking"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

type Store struct {
	pool *pgxpool.Pool
}

func Open(ctx context.Context, databaseURL string) (*Store, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("configure postgres pool: %w", err)
	}
	store := &Store{pool: pool}
	if err := store.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return store, nil
}

func (s *Store) EnsureSchema(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, schema); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	return nil
}

func (s *Store) GetEvent(ctx context.Context, eventID string) (booking.Event, error) {
	const query = `
		SELECT e.id, e.name, e.capacity,
		       e.capacity - COALESCE(SUM(b.seats) FILTER (WHERE b.status = 'confirmed'), 0)
		FROM events e
		LEFT JOIN bookings b ON b.event_id = e.id
		WHERE e.id = $1
		GROUP BY e.id, e.name, e.capacity`

	var event booking.Event
	err := s.pool.QueryRow(ctx, query, eventID).Scan(
		&event.ID, &event.Name, &event.Capacity, &event.AvailableSeats,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return booking.Event{}, booking.ErrNotFound
	}
	if err != nil {
		return booking.Event{}, fmt.Errorf("query event: %w", err)
	}
	return event, nil
}

func (s *Store) GetBooking(ctx context.Context, bookingID string) (booking.Booking, error) {
	return s.getBooking(ctx, `
		SELECT id::text, event_id, customer_id, seats, status, idempotency_key, request_hash, created_at
		FROM bookings WHERE id = $1`, bookingID)
}

func (s *Store) GetBookingByIdempotencyKey(ctx context.Context, key string) (booking.Booking, error) {
	return s.getBooking(ctx, `
		SELECT id::text, event_id, customer_id, seats, status, idempotency_key, request_hash, created_at
		FROM bookings WHERE idempotency_key = $1`, key)
}

func (s *Store) getBooking(ctx context.Context, query, value string) (booking.Booking, error) {
	var result booking.Booking
	err := s.pool.QueryRow(ctx, query, value).Scan(
		&result.ID, &result.EventID, &result.CustomerID, &result.Seats,
		&result.Status, &result.IdempotencyKey, &result.RequestHash, &result.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return booking.Booking{}, booking.ErrNotFound
	}
	if err != nil {
		return booking.Booking{}, fmt.Errorf("query booking: %w", err)
	}
	return result, nil
}

func (s *Store) CreateBooking(ctx context.Context, value booking.Booking) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin booking transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var capacity int32
	err = tx.QueryRow(ctx, `SELECT capacity FROM events WHERE id = $1 FOR UPDATE`, value.EventID).Scan(&capacity)
	if errors.Is(err, pgx.ErrNoRows) {
		return booking.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock event inventory: %w", err)
	}
	var booked int32
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(seats), 0)
		FROM bookings
		WHERE event_id = $1 AND status = 'confirmed'`, value.EventID).Scan(&booked); err != nil {
		return fmt.Errorf("sum confirmed inventory: %w", err)
	}
	if booked+value.Seats > capacity {
		return booking.ErrSoldOut
	}

	const query = `
		INSERT INTO bookings (id, event_id, customer_id, seats, status, idempotency_key, request_hash, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`
	if _, err := tx.Exec(ctx, query, value.ID, value.EventID, value.CustomerID,
		value.Seats, value.Status, value.IdempotencyKey, value.RequestHash, value.CreatedAt); err != nil {
		return fmt.Errorf("insert booking: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit booking: %w", err)
	}
	return nil
}

func (s *Store) Ping(ctx context.Context) error {
	if err := s.pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping postgres: %w", err)
	}
	return nil
}

func (s *Store) Close() {
	s.pool.Close()
}
