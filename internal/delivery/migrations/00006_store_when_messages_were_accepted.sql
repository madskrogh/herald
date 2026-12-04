-- +goose Up
-- When herald-api accepted each Message, which retention counts from (R-18).
-- NULL for a Message handed off before Batches carried it; retention counts
-- such a Message from created_at, when it was stored, which is later.
ALTER TABLE delivery.messages ADD COLUMN accepted_at timestamptz;

-- +goose Down
ALTER TABLE delivery.messages DROP COLUMN accepted_at;
