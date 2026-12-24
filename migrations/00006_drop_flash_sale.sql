-- +goose Up

-- The flash-sale engine is gone and nothing reads its tables. This cannot be
-- undone: going back needs a backup.
DROP TABLE audit_log;
DROP TABLE outbox;
DROP TABLE orders;
DROP TABLE reservations;
DROP TABLE sales;
