-- +goose Up

-- The people an account books for often, as its owner typed them. They are one
-- list that is always read and written whole.
ALTER TABLE users ADD COLUMN passengers JSONB NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE users DROP COLUMN passengers;
