-- +goose NO TRANSACTION
-- CONCURRENTLY builds the index without blocking writes to messages, which
-- would stop the Tenant API from accepting Messages for as long as the build
-- takes. It can't run in a transaction, so goose runs each statement on its
-- own.

-- +goose Up
-- Lists an Application's Messages, newest first, a page at a time: each page
-- is one scan of this index, backwards from the last ID of the page before.
--
-- A concurrent build that fails leaves an invalid index behind, which the
-- next run drops before building it again.
DROP INDEX CONCURRENTLY IF EXISTS ingest.messages_application;
CREATE INDEX CONCURRENTLY messages_application ON ingest.messages (application_id, id);

-- +goose Down
DROP INDEX CONCURRENTLY ingest.messages_application;
