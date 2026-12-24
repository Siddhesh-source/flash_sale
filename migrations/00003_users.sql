-- +goose Up

CREATE TABLE users (
    id            UUID PRIMARY KEY,
    display_name  TEXT        NOT NULL CHECK (display_name <> ''),
    account_type  TEXT        NOT NULL DEFAULT 'person' CHECK (account_type IN ('person', 'agent')),
    recovery_hash BYTEA       NOT NULL UNIQUE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Bookings made before accounts existed get an owner nobody can sign in as.
INSERT INTO users (id, display_name, recovery_hash)
SELECT DISTINCT user_id, 'Simulated', sha256(gen_random_uuid()::text::bytea) FROM bookings;

ALTER TABLE bookings
    ADD CONSTRAINT bookings_user_id_fkey FOREIGN KEY (user_id) REFERENCES users (id),
    -- A keyed hash of the caller's IP address, to limit unpaid holds.
    ADD COLUMN client_hash BYTEA,
    ADD COLUMN pnr TEXT UNIQUE;

CREATE INDEX bookings_user ON bookings (user_id, created_at DESC);
CREATE INDEX bookings_unpaid_by_client ON bookings (run_id, client_hash) WHERE status IN ('held', 'expired');

-- +goose Down
DROP INDEX bookings_unpaid_by_client;
DROP INDEX bookings_user;
ALTER TABLE bookings DROP COLUMN pnr, DROP COLUMN client_hash, DROP CONSTRAINT bookings_user_id_fkey;
DROP TABLE users;
