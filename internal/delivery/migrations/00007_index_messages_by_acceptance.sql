-- +goose NO TRANSACTION
-- CONCURRENTLY builds the index without blocking writes to messages, which
-- would stop intake for as long as the build takes. It can't run in a
-- transaction, so goose runs each statement on its own.

-- +goose Up
-- Finds the Messages older than retention, oldest first, so that a round
-- reads only what it deletes (R-18). It indexes what the round compares:
-- when a Message was accepted, or stored if it doesn't say.
--
-- A concurrent build that fails leaves an invalid index behind, which the
-- next run drops before building it again.
DROP INDEX CONCURRENTLY IF EXISTS delivery.messages_accepted;
CREATE INDEX CONCURRENTLY messages_accepted ON delivery.messages ((coalesce(accepted_at, created_at)));

-- +goose Down
DROP INDEX CONCURRENTLY delivery.messages_accepted;
