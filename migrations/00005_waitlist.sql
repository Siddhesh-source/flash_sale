-- +goose Up

-- How many parties may wait at once, counting unpaid offers.
ALTER TABLE runs ADD COLUMN waitlist_limit INTEGER NOT NULL DEFAULT 10 CHECK (waitlist_limit >= 0);
ALTER TABLE runs ALTER COLUMN waitlist_limit DROP DEFAULT;

ALTER TABLE bookings
    -- Given when the place is paid for, and kept for good, so it is never reused.
    ADD COLUMN wl_number INTEGER CHECK (wl_number > 0),
    ADD CONSTRAINT waitlisted_has_a_number CHECK (status NOT IN ('waitlisted', 'chart_cancelled') OR wl_number IS NOT NULL),
    ADD CONSTRAINT bookings_wl_number UNIQUE (run_id, wl_number);

CREATE INDEX bookings_waiting ON bookings (run_id) WHERE status IN ('wl_offered', 'waitlisted');
CREATE INDEX runs_to_chart ON runs (chart_at) WHERE charted_at IS NULL;

DROP INDEX bookings_unpaid_by_client;
CREATE INDEX bookings_unpaid_by_client ON bookings (run_id, client_hash) WHERE status IN ('held', 'wl_offered', 'expired');

-- News for a passenger who may have closed the page. Written in the
-- transaction that causes it, once per booking and kind.
CREATE TABLE notifications (
    id         BIGSERIAL PRIMARY KEY,
    user_id    UUID        NOT NULL REFERENCES users (id),
    booking_id UUID        NOT NULL REFERENCES bookings (id),
    kind       TEXT        NOT NULL CHECK (kind IN ('promoted', 'not_confirmed', 'payment_refunded', 'refund_problem')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (booking_id, kind)
);

CREATE INDEX notifications_user ON notifications (user_id, id DESC);

-- +goose Down
DROP TABLE notifications;
DROP INDEX bookings_unpaid_by_client;
CREATE INDEX bookings_unpaid_by_client ON bookings (run_id, client_hash) WHERE status IN ('held', 'expired');
DROP INDEX runs_to_chart;
DROP INDEX bookings_waiting;
ALTER TABLE bookings DROP CONSTRAINT bookings_wl_number, DROP CONSTRAINT waitlisted_has_a_number, DROP COLUMN wl_number;
ALTER TABLE runs DROP COLUMN waitlist_limit;
