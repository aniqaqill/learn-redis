package booking

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestGetEventFallsBackWhenRedisIsUnavailable(t *testing.T) {
	store := newFakeStore()
	cache := newFakeCache()
	cache.eventErr = errors.New("redis unavailable")
	service := newTestService(store, cache)

	result, err := service.GetEvent(context.Background(), "event-001", false)
	if err != nil {
		t.Fatalf("GetEvent() error = %v", err)
	}
	if result.Cache != "error" {
		t.Fatalf("cache status = %q, want error", result.Cache)
	}
	if result.Event.ID != "event-001" {
		t.Fatalf("event id = %q", result.Event.ID)
	}
}

func TestCreateBookingIsDurablyIdempotent(t *testing.T) {
	store := newFakeStore()
	cache := newFakeCache()
	service := newTestService(store, cache)
	request := CreateRequest{EventID: "event-001", CustomerID: "customer-1", Seats: 2, IdempotencyKey: "same-key"}

	created, err := service.CreateBooking(context.Background(), request, "test")
	if err != nil {
		t.Fatalf("first CreateBooking() error = %v", err)
	}
	replayed, err := service.CreateBooking(context.Background(), request, "test")
	if err != nil {
		t.Fatalf("second CreateBooking() error = %v", err)
	}
	if !replayed.Replayed || replayed.Booking.ID != created.Booking.ID {
		t.Fatalf("replay = %#v, want booking %s", replayed, created.Booking.ID)
	}
	if got := store.bookingCount(); got != 1 {
		t.Fatalf("booking count = %d, want 1", got)
	}
	cache.deleteResult("same-key")
	recovered, err := service.CreateBooking(context.Background(), request, "test")
	if err != nil || !recovered.Replayed || recovered.Booking.ID != created.Booking.ID {
		t.Fatalf("durable replay = %#v, %v; want booking %s", recovered, err, created.Booking.ID)
	}

	request.Seats = 3
	_, err = service.CreateBooking(context.Background(), request, "test")
	if !errors.Is(err, ErrIdempotencyReuse) {
		t.Fatalf("different request error = %v, want ErrIdempotencyReuse", err)
	}
}

func TestConcurrentDuplicateCreatesOneBooking(t *testing.T) {
	store := newFakeStore()
	cache := newFakeCache()
	service := newTestService(store, cache)
	request := CreateRequest{EventID: "event-001", CustomerID: "customer-1", Seats: 1, IdempotencyKey: "concurrent-key"}

	const callers = 20
	results := make(chan CreateResult, callers)
	errorsChannel := make(chan error, callers)
	var group sync.WaitGroup
	group.Add(callers)
	for index := 0; index < callers; index++ {
		go func() {
			defer group.Done()
			result, err := service.CreateBooking(context.Background(), request, "test")
			if err != nil {
				errorsChannel <- err
				return
			}
			results <- result
		}()
	}
	group.Wait()
	close(results)
	close(errorsChannel)
	for err := range errorsChannel {
		t.Errorf("CreateBooking() error = %v", err)
	}

	var bookingID string
	for result := range results {
		if bookingID == "" {
			bookingID = result.Booking.ID
		}
		if result.Booking.ID != bookingID {
			t.Errorf("booking id = %s, want %s", result.Booking.ID, bookingID)
		}
	}
	if got := store.bookingCount(); got != 1 {
		t.Fatalf("booking count = %d, want 1", got)
	}
}

func TestAtomicInventoryGuardPreventsOverselling(t *testing.T) {
	store := newFakeStore()
	store.event.AvailableSeats = 2
	cache := newFakeCache()
	service := newTestService(store, cache)

	const callers = 12
	var successes int
	var mutex sync.Mutex
	var group sync.WaitGroup
	group.Add(callers)
	for index := 0; index < callers; index++ {
		index := index
		go func() {
			defer group.Done()
			_, err := service.CreateBooking(context.Background(), CreateRequest{
				EventID: "event-001", CustomerID: fmt.Sprintf("customer-%d", index),
				Seats: 1, IdempotencyKey: fmt.Sprintf("key-%d", index),
			}, "test")
			if err == nil {
				mutex.Lock()
				successes++
				mutex.Unlock()
				return
			}
			if !errors.Is(err, ErrSoldOut) {
				t.Errorf("CreateBooking() error = %v, want ErrSoldOut", err)
			}
		}()
	}
	group.Wait()

	if successes != 2 {
		t.Fatalf("successes = %d, want 2", successes)
	}
	if got := store.bookingCount(); got != 2 {
		t.Fatalf("booking count = %d, want 2", got)
	}
}

func TestDatabaseFailureRestoresInventory(t *testing.T) {
	store := newFakeStore()
	store.failCreate = true
	cache := newFakeCache()
	service := newTestService(store, cache)

	_, err := service.CreateBooking(context.Background(), CreateRequest{
		EventID: "event-001", CustomerID: "customer-1", Seats: 3, IdempotencyKey: "failure-key",
	}, "test")
	if err == nil {
		t.Fatal("CreateBooking() error = nil, want persistence error")
	}
	if got := cache.remaining("event-001"); got != 100 {
		t.Fatalf("remaining inventory = %d, want 100", got)
	}
}

func newTestService(store Store, cache Cache) *Service {
	return NewService(store, cache, noopMetrics{}, time.Minute, time.Hour, time.Second)
}

type noopMetrics struct{}

func (noopMetrics) ObserveCache(string)                                  {}
func (noopMetrics) ObserveBackend(string, string, string, time.Duration) {}
func (noopMetrics) ObserveBooking(string, string)                        {}
func (noopMetrics) SetInventory(int32)                                   {}

type fakeStore struct {
	mutex      sync.Mutex
	event      Event
	bookings   map[string]Booking
	byKey      map[string]string
	failCreate bool
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		event:    Event{ID: "event-001", Name: "Redis Learning Live", Capacity: 100, AvailableSeats: 100},
		bookings: make(map[string]Booking), byKey: make(map[string]string),
	}
}

func (s *fakeStore) GetEvent(_ context.Context, id string) (Event, error) {
	if id != s.event.ID {
		return Event{}, ErrNotFound
	}
	return s.event, nil
}

func (s *fakeStore) GetBooking(_ context.Context, id string) (Booking, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	value, found := s.bookings[id]
	if !found {
		return Booking{}, ErrNotFound
	}
	return value, nil
}

func (s *fakeStore) GetBookingByIdempotencyKey(ctx context.Context, key string) (Booking, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	id, found := s.byKey[key]
	if !found {
		return Booking{}, ErrNotFound
	}
	return s.bookings[id], nil
}

func (s *fakeStore) CreateBooking(_ context.Context, value Booking) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.failCreate {
		return errors.New("database unavailable")
	}
	if _, found := s.byKey[value.IdempotencyKey]; found {
		return errors.New("duplicate idempotency key")
	}
	s.bookings[value.ID] = value
	s.byKey[value.IdempotencyKey] = value.ID
	return nil
}

func (s *fakeStore) Ping(context.Context) error { return nil }
func (s *fakeStore) Close()                     {}

func (s *fakeStore) bookingCount() int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return len(s.bookings)
}

type fakeCache struct {
	mutex     sync.Mutex
	event     Event
	hasEvent  bool
	eventErr  error
	results   map[string]CreateResult
	locks     map[string]string
	inventory map[string]int32
}

func newFakeCache() *fakeCache {
	return &fakeCache{
		results: make(map[string]CreateResult), locks: make(map[string]string), inventory: make(map[string]int32),
	}
}

func (c *fakeCache) GetEvent(context.Context, string) (Event, bool, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.event, c.hasEvent, c.eventErr
}

func (c *fakeCache) SetEvent(_ context.Context, event Event, _ time.Duration) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.event, c.hasEvent = event, true
	return nil
}

func (c *fakeCache) DeleteEvent(context.Context, string) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.hasEvent = false
	return nil
}

func (c *fakeCache) GetCreateResult(_ context.Context, key string) (CreateResult, bool, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	value, found := c.results[key]
	return value, found, nil
}

func (c *fakeCache) SetCreateResult(_ context.Context, key string, value CreateResult, _ time.Duration) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.results[key] = value
	return nil
}

func (c *fakeCache) Acquire(_ context.Context, key, owner string, _ time.Duration) (bool, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if _, found := c.locks[key]; found {
		return false, nil
	}
	c.locks[key] = owner
	return true, nil
}

func (c *fakeCache) Release(_ context.Context, key, owner string) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.locks[key] == owner {
		delete(c.locks, key)
	}
	return nil
}

func (c *fakeCache) EnsureInventory(_ context.Context, eventID string, available int32) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if _, found := c.inventory[eventID]; !found {
		c.inventory[eventID] = available
	}
	return nil
}

func (c *fakeCache) Reserve(_ context.Context, eventID string, seats int32) (int32, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.inventory[eventID] < seats {
		return 0, ErrSoldOut
	}
	c.inventory[eventID] -= seats
	return c.inventory[eventID], nil
}

func (c *fakeCache) Restore(_ context.Context, eventID string, seats int32) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.inventory[eventID] += seats
	return nil
}

func (c *fakeCache) Ping(context.Context) error { return nil }
func (c *fakeCache) Close() error               { return nil }

func (c *fakeCache) remaining(eventID string) int32 {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.inventory[eventID]
}

func (c *fakeCache) deleteResult(key string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	delete(c.results, key)
}
