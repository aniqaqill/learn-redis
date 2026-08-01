package booking

import "time"

type Event struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Capacity       int32  `json:"capacity"`
	AvailableSeats int32  `json:"available_seats"`
}

type Booking struct {
	ID             string    `json:"id"`
	EventID        string    `json:"event_id"`
	CustomerID     string    `json:"customer_id"`
	Seats          int32     `json:"seats"`
	Status         string    `json:"status"`
	IdempotencyKey string    `json:"-"`
	RequestHash    string    `json:"-"`
	CreatedAt      time.Time `json:"created_at"`
}

type CreateRequest struct {
	EventID        string `json:"event_id"`
	CustomerID     string `json:"customer_id"`
	Seats          int32  `json:"seats"`
	IdempotencyKey string `json:"-"`
}

type CreateResult struct {
	Booking     Booking `json:"booking"`
	Replayed    bool    `json:"replayed"`
	RequestHash string  `json:"-"`
}

type EventResult struct {
	Event Event  `json:"event"`
	Cache string `json:"cache"`
}
