-- +goose Up

-- A guest who signs in becomes an account. One that is closed was joined with
-- another account or deleted, and can do nothing more.
ALTER TABLE users
    ADD COLUMN email       TEXT,
    ADD COLUMN verified_at TIMESTAMPTZ,
    ADD COLUMN closed_at   TIMESTAMPTZ;

-- The ways into an account. For Google the subject is its ID for the person,
-- for email it is the address, and only one that was proved is ever saved.
CREATE TABLE identities (
    provider   TEXT        NOT NULL CHECK (provider IN ('google', 'email')),
    subject    TEXT        NOT NULL CHECK (subject <> ''),
    user_id    UUID        NOT NULL REFERENCES users (id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, subject)
);
CREATE INDEX identities_user ON identities (user_id);

CREATE TABLE sessions (
    id         UUID PRIMARY KEY,
    user_id    UUID        NOT NULL REFERENCES users (id),
    device     TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    seen_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    ended_at   TIMESTAMPTZ
);
CREATE INDEX sessions_user ON sessions (user_id, seen_at DESC);

CREATE TABLE email_codes (
    id         UUID PRIMARY KEY,
    email      TEXT        NOT NULL,
    code_hash  BYTEA       NOT NULL,
    attempts   INT         NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ
);
CREATE INDEX email_codes_recent ON email_codes (email, created_at);

-- Each code of an operator's authenticator works once, on every server.
CREATE TABLE operator_codes (step BIGINT PRIMARY KEY);

-- When a guest joins an account, both may have a booking on one train. Both are
-- kept; the account still cannot make another one there.
ALTER TABLE bookings ADD COLUMN moved BOOLEAN NOT NULL DEFAULT false;
DROP INDEX bookings_one_active_per_user;
CREATE UNIQUE INDEX bookings_one_active_per_user ON bookings (run_id, user_id)
    WHERE status IN ('held', 'wl_offered', 'waitlisted', 'booked') AND NOT moved;

-- +goose Down
DROP INDEX bookings_one_active_per_user;
CREATE UNIQUE INDEX bookings_one_active_per_user ON bookings (run_id, user_id)
    WHERE status IN ('held', 'wl_offered', 'waitlisted', 'booked');
ALTER TABLE bookings DROP COLUMN moved;
DROP TABLE operator_codes, email_codes, sessions, identities;
ALTER TABLE users DROP COLUMN closed_at, DROP COLUMN verified_at, DROP COLUMN email;
