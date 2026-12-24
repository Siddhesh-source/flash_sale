-- +goose Up

-- The limit per address counts paid bookings too, or bots that pay at once
-- would not be limited.
DROP INDEX bookings_unpaid_by_client;
CREATE INDEX bookings_by_client ON bookings (run_id, client_hash)
    WHERE status IN ('held', 'wl_offered', 'waitlisted', 'booked', 'expired');

-- +goose Down
DROP INDEX bookings_by_client;
CREATE INDEX bookings_unpaid_by_client ON bookings (run_id, client_hash) WHERE status IN ('held', 'wl_offered', 'expired');
