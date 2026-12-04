-- +goose NO TRANSACTION
-- CONCURRENTLY builds the index without blocking writes to messages, which
-- would stop the Tenant API from accepting Messages for as long as the build
-- takes. It can't run in a transaction, so goose runs each statement on its
-- own.

-- +goose Up
-- Finds the Messages older than retention, oldest first, so that a round
-- reads only what it deletes (R-18).
--
-- A concurrent build that fails leaves an invalid index behind, which the
-- next run drops before building it again.
DROP INDEX CONCURRENTLY IF EXISTS ingest.messages_created;
CREATE INDEX CONCURRENTLY messages_created ON ingest.messages (created_at);

-- +goose Down
DROP INDEX CONCURRENTLY ingest.messages_created;
