-- +goose Up

-- Lets the exclusion constraint below compare a plain column (berth) and a
-- range (legs) in one index.
CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE TABLE trains (
    id   UUID PRIMARY KEY,
    name TEXT NOT NULL
);

-- A route with stations 0..n has n legs; leg i runs from station i to i+1.
CREATE TABLE stations (
    train_id    UUID     NOT NULL REFERENCES trains (id),
    position    SMALLINT NOT NULL CHECK (position >= 0),
    code        TEXT     NOT NULL,
    name        TEXT     NOT NULL,
    distance_km INTEGER  NOT NULL CHECK (distance_km >= 0),
    PRIMARY KEY (train_id, position),
    UNIQUE (train_id, code)
);

-- One train, on one origin date, in one class. Every change to a run locks
-- its row first and raises revision by one.
CREATE TABLE runs (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    train_id    UUID        NOT NULL REFERENCES trains (id),
    origin_date DATE        NOT NULL,
    class       TEXT        NOT NULL CHECK (class IN ('3A', 'SL')),
    leg_count   SMALLINT    NOT NULL CHECK (leg_count BETWEEN 1 AND 62),
    opens_at    TIMESTAMPTZ NOT NULL,
    closes_at   TIMESTAMPTZ NOT NULL,
    chart_at    TIMESTAMPTZ NOT NULL,
    charted_at  TIMESTAMPTZ,
    revision    BIGINT      NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT run_times_in_order CHECK (opens_at < closes_at AND closes_at <= chart_at),
    UNIQUE (id, leg_count)
);

CREATE TABLE berths (
    id     UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id UUID     NOT NULL REFERENCES runs (id),
    coach  TEXT     NOT NULL,
    number SMALLINT NOT NULL,
    bay    SMALLINT NOT NULL,
    kind   TEXT     NOT NULL CHECK (kind IN ('LB', 'MB', 'UB', 'SL', 'SU')),
    UNIQUE (run_id, coach, number),
    UNIQUE (id, run_id)
);

CREATE TABLE bookings (
    id              UUID PRIMARY KEY,
    run_id          UUID        NOT NULL,
    leg_count       SMALLINT    NOT NULL,
    user_id         UUID        NOT NULL,
    legs            INT4RANGE   NOT NULL,
    party_size      SMALLINT    NOT NULL CHECK (party_size BETWEEN 1 AND 4),
    status          TEXT        NOT NULL CHECK (status IN
                    ('held', 'wl_offered', 'waitlisted', 'booked',
                     'released', 'expired', 'cancelled', 'chart_cancelled')),
    fare_paise      BIGINT      NOT NULL CHECK (fare_paise > 0),
    pay_by          TIMESTAMPTZ NOT NULL,
    hold_expires_at TIMESTAMPTZ NOT NULL CHECK (hold_expires_at >= pay_by),
    idempotency_key TEXT        NOT NULL CHECK (idempotency_key <> ''),
    request_hash    BYTEA       NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (run_id, leg_count) REFERENCES runs (id, leg_count),
    CONSTRAINT legs_within_route CHECK (
        NOT isempty(legs) AND NOT lower_inf(legs) AND NOT upper_inf(legs)
        AND lower(legs) >= 0 AND upper(legs) <= leg_count),
    CONSTRAINT bookings_idempotency_key UNIQUE (run_id, user_id, idempotency_key),
    UNIQUE (id, run_id, legs)
);

CREATE UNIQUE INDEX bookings_one_active_per_user ON bookings (run_id, user_id)
    WHERE status IN ('held', 'wl_offered', 'waitlisted', 'booked');

CREATE INDEX bookings_expiring ON bookings (hold_expires_at)
    WHERE status IN ('held', 'wl_offered');

CREATE TABLE passengers (
    id         UUID PRIMARY KEY,
    booking_id UUID     NOT NULL REFERENCES bookings (id),
    name       TEXT     NOT NULL,
    age        SMALLINT NOT NULL CHECK (age BETWEEN 0 AND 125),
    gender     TEXT     NOT NULL CHECK (gender IN ('F', 'M', 'X')),
    UNIQUE (id, booking_id)
);

CREATE INDEX passengers_booking ON passengers (booking_id);

-- One passenger on one berth for one journey. The foreign keys make the
-- berth's run, the passenger's booking and the booking's legs all agree.
CREATE TABLE allocations (
    id           BIGSERIAL PRIMARY KEY,
    run_id       UUID      NOT NULL,
    booking_id   UUID      NOT NULL,
    passenger_id UUID      NOT NULL,
    berth_id     UUID      NOT NULL,
    legs         INT4RANGE NOT NULL,
    active       BOOLEAN   NOT NULL DEFAULT true,
    FOREIGN KEY (booking_id, run_id, legs) REFERENCES bookings (id, run_id, legs),
    FOREIGN KEY (passenger_id, booking_id) REFERENCES passengers (id, booking_id),
    FOREIGN KEY (berth_id, run_id) REFERENCES berths (id, run_id),
    CONSTRAINT berth_never_double_sold
        EXCLUDE USING gist (berth_id WITH =, legs WITH &&) WHERE (active)
);

CREATE UNIQUE INDEX allocations_one_berth_per_passenger ON allocations (passenger_id) WHERE active;
CREATE INDEX allocations_booking ON allocations (booking_id);
CREATE INDEX allocations_active_by_run ON allocations (run_id) WHERE active;

-- +goose StatementBegin
-- The overlap constraint cannot see a ticket that lost its berth: once the
-- allocation is inactive, the berth looks free. This check closes that gap.
-- It runs at commit, so a transaction may pass through incomplete states.
CREATE FUNCTION check_booking_berths() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    ids UUID[];
    b RECORD;
BEGIN
    IF TG_TABLE_NAME = 'bookings' THEN
        ids := ARRAY[NEW.id];
    ELSIF TG_OP = 'INSERT' THEN
        ids := ARRAY[NEW.booking_id];
    ELSIF TG_OP = 'DELETE' THEN
        ids := ARRAY[OLD.booking_id];
    ELSE
        ids := ARRAY[OLD.booking_id, NEW.booking_id];
    END IF;

    FOR b IN
        SELECT k.id, k.status, k.party_size,
               (SELECT count(*) FROM passengers p WHERE p.booking_id = k.id) AS people,
               (SELECT count(*) FROM allocations a WHERE a.booking_id = k.id AND a.active) AS berths
        FROM bookings k WHERE k.id = ANY (ids)
    LOOP
        IF b.people <> b.party_size THEN
            RAISE EXCEPTION 'booking % has % passengers, expected %', b.id, b.people, b.party_size
                USING ERRCODE = 'check_violation', CONSTRAINT = 'booking_has_its_passengers';
        END IF;
        IF b.berths <> (CASE WHEN b.status IN ('held', 'booked') THEN b.party_size ELSE 0 END) THEN
            RAISE EXCEPTION '% booking % has % active berths for % passengers',
                b.status, b.id, b.berths, b.party_size
                USING ERRCODE = 'check_violation', CONSTRAINT = 'booking_has_its_berths';
        END IF;
    END LOOP;
    RETURN NULL;
END $$;
-- +goose StatementEnd

CREATE CONSTRAINT TRIGGER booking_berths AFTER INSERT OR UPDATE ON bookings
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_booking_berths();
CREATE CONSTRAINT TRIGGER passenger_berths AFTER INSERT OR UPDATE OR DELETE ON passengers
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_booking_berths();
CREATE CONSTRAINT TRIGGER allocation_berths AFTER INSERT OR UPDATE OR DELETE ON allocations
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_booking_berths();

-- Public history of a run. Revisions are assigned under the run lock, so
-- their order is commit order and there are no gaps.
CREATE TABLE run_events (
    run_id      UUID        NOT NULL REFERENCES runs (id),
    revision    BIGINT      NOT NULL,
    changes     JSONB       NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (run_id, revision)
);

-- +goose Down
DROP TABLE run_events;
DROP TABLE allocations;
DROP TABLE passengers;
DROP TABLE bookings;
DROP FUNCTION check_booking_berths();
DROP TABLE berths;
DROP TABLE runs;
DROP TABLE stations;
DROP TABLE trains;
