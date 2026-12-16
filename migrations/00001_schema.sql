-- +goose Up

-- A sale's stock is three numbers that must always add up:
-- available = total_stock - held - sold. The CHECK makes overselling
-- impossible for any writer, whatever Redis or the application believes.
CREATE TABLE sales (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name        TEXT        NOT NULL,
    price_cents BIGINT      NOT NULL CHECK (price_cents >= 0),
    total_stock INTEGER     NOT NULL CHECK (total_stock >= 0),
    held        INTEGER     NOT NULL DEFAULT 0,
    sold        INTEGER     NOT NULL DEFAULT 0,
    starts_at   TIMESTAMPTZ NOT NULL,
    ends_at     TIMESTAMPTZ NOT NULL,
    status      TEXT        NOT NULL DEFAULT 'pending'
                CHECK (status IN ('pending', 'active', 'paused', 'ended')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT stock_never_oversold CHECK (held >= 0 AND sold >= 0 AND held + sold <= total_stock),
    CONSTRAINT ends_after_start CHECK (ends_at > starts_at)
);

-- One row per hold. Status follows the state machine:
-- reserved -> confirmed | released | expired; confirmed -> paid | failed.
CREATE TABLE reservations (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    sale_id         UUID        NOT NULL REFERENCES sales (id),
    user_id         TEXT        NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'reserved'
                    CHECK (status IN ('reserved', 'confirmed', 'released', 'expired', 'paid', 'failed')),
    expires_at      TIMESTAMPTZ NOT NULL,
    idempotency_key TEXT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One active reservation per user per sale.
CREATE UNIQUE INDEX reservations_one_active_per_user
    ON reservations (sale_id, user_id) WHERE status IN ('reserved', 'confirmed');

-- A retried request with the same key finds the original reservation.
CREATE UNIQUE INDEX reservations_idempotency_key
    ON reservations (sale_id, user_id, idempotency_key) WHERE idempotency_key IS NOT NULL;

-- The expiry sweeper scans only live holds, earliest deadline first.
CREATE INDEX reservations_expiring ON reservations (expires_at) WHERE status = 'reserved';

-- An order exists only for a confirmed reservation, at most once.
CREATE TABLE orders (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    reservation_id UUID        NOT NULL UNIQUE REFERENCES reservations (id),
    amount_cents   BIGINT      NOT NULL CHECK (amount_cents >= 0),
    status         TEXT        NOT NULL DEFAULT 'pending'
                   CHECK (status IN ('pending', 'paid', 'failed')),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Events written in the same transaction as the change they describe,
-- then published by a relay.
CREATE TABLE outbox (
    id           BIGSERIAL PRIMARY KEY,
    sale_id      UUID        NOT NULL,
    event_type   TEXT        NOT NULL,
    payload      JSONB       NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at TIMESTAMPTZ
);

CREATE INDEX outbox_unpublished ON outbox (id) WHERE published_at IS NULL;

-- Append-only history.
CREATE TABLE audit_log (
    id          BIGSERIAL PRIMARY KEY,
    entity_type TEXT        NOT NULL,
    entity_id   UUID        NOT NULL,
    event_type  TEXT        NOT NULL,
    payload     JSONB,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX audit_log_entity ON audit_log (entity_type, entity_id);

CREATE RULE audit_log_no_update AS ON UPDATE TO audit_log DO INSTEAD NOTHING;
CREATE RULE audit_log_no_delete AS ON DELETE TO audit_log DO INSTEAD NOTHING;

-- +goose Down
DROP TABLE audit_log;
DROP TABLE outbox;
DROP TABLE orders;
DROP TABLE reservations;
DROP TABLE sales;
