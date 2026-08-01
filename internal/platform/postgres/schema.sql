CREATE TABLE IF NOT EXISTS events (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    capacity    INTEGER NOT NULL CHECK (capacity >= 0),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS bookings (
    id               UUID PRIMARY KEY,
    event_id         TEXT NOT NULL REFERENCES events(id),
    customer_id      TEXT NOT NULL,
    seats            INTEGER NOT NULL CHECK (seats > 0),
    status           TEXT NOT NULL CHECK (status IN ('confirmed')),
    idempotency_key  TEXT NOT NULL UNIQUE,
	request_hash      TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS bookings_event_id_idx ON bookings(event_id);

ALTER TABLE bookings ADD COLUMN IF NOT EXISTS request_hash TEXT NOT NULL DEFAULT '';

INSERT INTO events (id, name, capacity)
VALUES ('event-001', 'Redis Learning Live', 100)
ON CONFLICT (id) DO NOTHING;
