-- +goose Up

-- What passengers asked for, and why each got their berth. The reasons are
-- codes from the engine; pages turn them into words.
ALTER TABLE passengers
    ADD COLUMN needs_lower BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN wish        TEXT    NOT NULL DEFAULT '' CHECK (wish IN ('', 'lower', 'upper', 'side')),
    ADD COLUMN reason      TEXT    NOT NULL DEFAULT '';
ALTER TABLE bookings
    ADD COLUMN seating TEXT NOT NULL DEFAULT '' CHECK (seating IN ('', 'together', 'split', 'picked'));

-- +goose Down
ALTER TABLE bookings DROP COLUMN seating;
ALTER TABLE passengers DROP COLUMN reason, DROP COLUMN wish, DROP COLUMN needs_lower;
