-- +goose Up

-- People book on visitor runs. Bots book on rush runs, which only ever use the
-- pretend provider.
ALTER TABLE runs
    ADD COLUMN kind TEXT NOT NULL DEFAULT 'visitor' CHECK (kind IN ('visitor', 'rush')),
    ADD CONSTRAINT rush_uses_fakepay CHECK (kind = 'visitor' OR provider = 'fakepay'),
    ADD CONSTRAINT runs_id_kind UNIQUE (id, kind);
ALTER TABLE runs ALTER COLUMN kind DROP DEFAULT;

-- Faults live here and not on runs, and only a rush run can have a row. So the
-- schema itself keeps faults away from visitors.
CREATE TABLE rushes (
    run_id          UUID PRIMARY KEY,
    kind            TEXT        NOT NULL DEFAULT 'rush' CHECK (kind = 'rush'),
    next_at         TIMESTAMPTZ NOT NULL, -- when the rush after this one may be announced
    attempts        INTEGER     NOT NULL DEFAULT 0,
    no_berth        INTEGER     NOT NULL DEFAULT 0,
    lose_webhooks   BOOLEAN     NOT NULL DEFAULT false,
    repeat_webhooks BOOLEAN     NOT NULL DEFAULT false,
    delay_webhooks  BOOLEAN     NOT NULL DEFAULT false,
    fail_payments   BOOLEAN     NOT NULL DEFAULT false,
    pause_expiry    BOOLEAN     NOT NULL DEFAULT false,
    FOREIGN KEY (run_id, kind) REFERENCES runs (id, kind)
);

-- What the bots know they paid, written without looking at our own payment
-- records, so the two can be compared.
CREATE TABLE rush_payments (
    provider_payment_id TEXT PRIMARY KEY,
    run_id              UUID        NOT NULL REFERENCES rushes (run_id),
    paid_at             TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX rush_payments_run ON rush_payments (run_id);

-- +goose Down
DROP TABLE rush_payments;
DROP TABLE rushes;
ALTER TABLE runs DROP CONSTRAINT runs_id_kind, DROP CONSTRAINT rush_uses_fakepay, DROP COLUMN kind;
