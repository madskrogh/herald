-- +goose Up
-- A replay starts a fresh retry schedule for a Delivery that succeeded or
-- failed. The Delivery's Attempts are grouped by the replay they belong to,
-- and numbered from 1 within it, so max-attempts counts per replay.

-- Which replay the Delivery is on: 0 for its original schedule. A replay adds
-- one.
ALTER TABLE delivery.deliveries ADD COLUMN replay integer NOT NULL DEFAULT 0;

-- The replay each Attempt belongs to. An Attempt recorded by a build that
-- predates replay is of replay 0.
ALTER TABLE delivery.attempts ADD COLUMN replay integer NOT NULL DEFAULT 0;
ALTER TABLE delivery.attempts DROP CONSTRAINT attempts_pkey;
ALTER TABLE delivery.attempts ADD PRIMARY KEY (delivery_id, replay, number);

-- +goose Down
ALTER TABLE delivery.attempts DROP CONSTRAINT attempts_pkey;
ALTER TABLE delivery.attempts ADD PRIMARY KEY (delivery_id, number);
ALTER TABLE delivery.attempts DROP COLUMN replay;
ALTER TABLE delivery.deliveries DROP COLUMN replay;
