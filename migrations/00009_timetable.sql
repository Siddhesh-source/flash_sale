-- +goose Up

ALTER TABLE trains ADD COLUMN number TEXT UNIQUE;
UPDATE trains SET number = 'F101' WHERE id = '7a7ca100-0000-4000-8000-000000000001';
ALTER TABLE trains ALTER COLUMN number SET NOT NULL;

-- Minutes after midnight, Indian time, on the day the train leaves its origin.
-- Past 1440 is the next day.
ALTER TABLE stations ADD COLUMN arrives_min SMALLINT, ADD COLUMN departs_min SMALLINT;
UPDATE stations s SET arrives_min = t.arrives, departs_min = t.departs
FROM (VALUES (0, 1000, 1000), (1, 1210, 1215), (2, 1320, 1328), (3, 1540, 1550),
             (4, 1770, 1780), (5, 2030, 2033), (6, 2150, 2150)) t (position, arrives, departs)
WHERE s.train_id = '7a7ca100-0000-4000-8000-000000000001' AND s.position = t.position;
ALTER TABLE stations
    ALTER COLUMN arrives_min SET NOT NULL,
    ALTER COLUMN departs_min SET NOT NULL,
    ADD CONSTRAINT leaves_after_it_arrives CHECK (0 <= arrives_min AND arrives_min <= departs_min);

CREATE INDEX stations_by_code ON stations (code);
CREATE INDEX runs_on_sale ON runs (closes_at) WHERE charted_at IS NULL AND kind = 'visitor';

-- +goose Down
DROP INDEX runs_on_sale;
DROP INDEX stations_by_code;
ALTER TABLE stations DROP COLUMN arrives_min, DROP COLUMN departs_min;
ALTER TABLE trains DROP COLUMN number;
