-- +goose Up

-- Who takes the money for a run. Simulated clients only ever use fakepay.
ALTER TABLE runs ADD COLUMN provider TEXT NOT NULL DEFAULT 'fakepay'
    CHECK (provider IN ('razorpay', 'fakepay'));
ALTER TABLE runs ALTER COLUMN provider DROP DEFAULT;

ALTER TABLE bookings
    ADD COLUMN terms_version TEXT,
    ADD COLUMN terms_accepted_at TIMESTAMPTZ,
    ADD CONSTRAINT terms_have_a_time CHECK ((terms_version IS NULL) = (terms_accepted_at IS NULL));

-- Every order we ever made is kept and watched, also one that lost a race,
-- because someone may still pay it.
CREATE TABLE payment_orders (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    booking_id        UUID        NOT NULL REFERENCES bookings (id),
    provider          TEXT        NOT NULL,
    provider_order_id TEXT        NOT NULL,
    amount_paise      BIGINT      NOT NULL CHECK (amount_paise > 0),
    current           BOOLEAN     NOT NULL,
    submitted_at      TIMESTAMPTZ, -- Checkout told the browser it was paid
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    next_check_at     TIMESTAMPTZ NOT NULL,
    watch_until       TIMESTAMPTZ NOT NULL,
    UNIQUE (provider, provider_order_id)
);

CREATE UNIQUE INDEX payment_orders_one_current ON payment_orders (booking_id) WHERE current;
CREATE INDEX payment_orders_due ON payment_orders (next_check_at);

-- One row per attempt at the provider. Captured money always has a
-- disposition: it paid for the ticket, goes back, or waits for a person.
CREATE TABLE payments (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    order_id            UUID REFERENCES payment_orders (id), -- null when we do not know the order
    booking_id          UUID REFERENCES bookings (id),
    provider            TEXT        NOT NULL,
    provider_payment_id TEXT        NOT NULL,
    amount_paise        BIGINT      NOT NULL CHECK (amount_paise > 0),
    currency            TEXT        NOT NULL,
    status              TEXT        NOT NULL CHECK (status IN ('failed', 'captured')),
    disposition         TEXT CHECK (disposition IN ('ticket', 'refund', 'review')),
    reason              TEXT        NOT NULL DEFAULT '',
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider, provider_payment_id),
    UNIQUE (id, amount_paise),
    CONSTRAINT captured_money_has_a_place CHECK ((status = 'captured') = (disposition IS NOT NULL)),
    CONSTRAINT same_booking_as_order CHECK ((order_id IS NULL) = (booking_id IS NULL))
);

CREATE UNIQUE INDEX payments_one_per_ticket ON payments (booking_id) WHERE disposition = 'ticket';
CREATE INDEX payments_booking ON payments (booking_id);
CREATE INDEX payments_in_review ON payments (updated_at) WHERE disposition = 'review';

-- One refund per payment, never larger than the payment.
CREATE TABLE refunds (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    payment_id         UUID        NOT NULL UNIQUE,
    payment_paise      BIGINT      NOT NULL,
    amount_paise       BIGINT      NOT NULL CHECK (amount_paise > 0),
    status             TEXT        NOT NULL DEFAULT 'requested'
                       CHECK (status IN ('requested', 'pending', 'processed', 'failed')),
    attempt            INTEGER     NOT NULL DEFAULT 1 CHECK (attempt > 0), -- part of the idempotency key
    tries              INTEGER     NOT NULL DEFAULT 0,
    provider_refund_id TEXT,
    last_error         TEXT        NOT NULL DEFAULT '',
    requested_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    next_try_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (payment_id, payment_paise) REFERENCES payments (id, amount_paise),
    CONSTRAINT refund_within_payment CHECK (amount_paise <= payment_paise),
    CONSTRAINT refund_at_provider CHECK (status NOT IN ('pending', 'processed') OR provider_refund_id IS NOT NULL)
);

CREATE INDEX refunds_open ON refunds (next_try_at) WHERE status <> 'processed';

-- Verified webhooks, saved before we answer the provider.
CREATE TABLE payment_events (
    provider     TEXT        NOT NULL,
    event_id     TEXT        NOT NULL,
    body         BYTEA       NOT NULL,
    received_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    next_try_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    tries        INTEGER     NOT NULL DEFAULT 0,
    processed_at TIMESTAMPTZ,
    last_error   TEXT        NOT NULL DEFAULT '',
    PRIMARY KEY (provider, event_id)
);

CREATE INDEX payment_events_waiting ON payment_events (next_try_at) WHERE processed_at IS NULL;

-- Who did what by hand. Never holds personal data.
CREATE TABLE operator_actions (
    id          BIGSERIAL PRIMARY KEY,
    actor       TEXT        NOT NULL,
    action      TEXT        NOT NULL,
    subject     TEXT        NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose StatementBegin
CREATE FUNCTION refuse_action_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'operator actions are append-only';
END $$;
-- +goose StatementEnd

CREATE TRIGGER operator_actions_append_only BEFORE UPDATE OR DELETE ON operator_actions
    FOR EACH ROW EXECUTE FUNCTION refuse_action_change();

-- +goose Down
DROP TABLE operator_actions;
DROP FUNCTION refuse_action_change();
DROP TABLE payment_events;
DROP TABLE refunds;
DROP TABLE payments;
DROP TABLE payment_orders;
ALTER TABLE bookings DROP CONSTRAINT terms_have_a_time, DROP COLUMN terms_accepted_at, DROP COLUMN terms_version;
ALTER TABLE runs DROP COLUMN provider;
