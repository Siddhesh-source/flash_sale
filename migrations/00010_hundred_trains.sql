-- +goose Up

CREATE TABLE cities (
    code TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE
);
INSERT INTO cities (code, name) SELECT code, min(name) FROM stations GROUP BY code;
UPDATE cities SET name = 'Mumbai' WHERE code = 'BCT';
UPDATE cities SET name = 'Delhi' WHERE code = 'NDLS';
INSERT INTO cities (code, name) VALUES
    ('BCT', 'Mumbai'), ('ST', 'Surat'), ('BRC', 'Vadodara'), ('RTM', 'Ratlam'), ('KOTA', 'Kota'), ('MTJ', 'Mathura'), ('NDLS', 'Delhi')
ON CONFLICT DO NOTHING;
ALTER TABLE stations DROP COLUMN name, ADD FOREIGN KEY (code) REFERENCES cities (code);

-- Rushes, operators and tests use this train. It is not in the timetable.
INSERT INTO trains (id, number, name) VALUES ('7a7ca100-0000-4000-8000-000000000001', 'F101', 'Demo Express') ON CONFLICT DO NOTHING;
INSERT INTO stations (train_id, position, code, distance_km, arrives_min, departs_min)
SELECT '7a7ca100-0000-4000-8000-000000000001', * FROM (VALUES
    (0, 'BCT', 0, 1000, 1000), (1, 'ST', 260, 1210, 1215), (2, 'BRC', 390, 1320, 1328), (3, 'RTM', 650, 1540, 1550),
    (4, 'KOTA', 920, 1770, 1780), (5, 'MTJ', 1240, 2030, 2033), (6, 'NDLS', 1380, 2150, 2150)) s
ON CONFLICT DO NOTHING;

ALTER TABLE runs
    -- Made from the timetable, one for each train, date and class.
    ADD COLUMN timetabled BOOLEAN NOT NULL DEFAULT false,
    -- Berths are added shortly before a run opens. Nothing can be booked before.
    ADD COLUMN has_berths BOOLEAN NOT NULL DEFAULT true;
CREATE UNIQUE INDEX runs_one_per_date ON runs (train_id, origin_date, class, provider) WHERE timetabled;
CREATE INDEX runs_without_berths ON runs (opens_at) WHERE NOT has_berths;

-- An address is limited on one train and on all trains together.
DROP INDEX bookings_by_client;
CREATE INDEX bookings_live_by_client ON bookings (client_hash) WHERE status IN ('held', 'wl_offered', 'waitlisted', 'booked');
CREATE INDEX bookings_expired_by_client ON bookings (client_hash, hold_expires_at) WHERE status = 'expired';

-- +goose Down
DROP INDEX bookings_expired_by_client;
DROP INDEX bookings_live_by_client;
CREATE INDEX bookings_by_client ON bookings (run_id, client_hash)
    WHERE status IN ('held', 'wl_offered', 'waitlisted', 'booked', 'expired');
DROP INDEX runs_without_berths;
DROP INDEX runs_one_per_date;
ALTER TABLE runs DROP COLUMN has_berths, DROP COLUMN timetabled;
ALTER TABLE stations DROP CONSTRAINT stations_code_fkey, ADD COLUMN name TEXT;
UPDATE stations SET name = cities.name FROM cities WHERE cities.code = stations.code;
ALTER TABLE stations ALTER COLUMN name SET NOT NULL;
DROP TABLE cities;
