-- The harness's queries. They read and write only the columns in the Postgres
-- column list (spec/postgres-columns.md), through schema.sql.

-- name: CreateTenant :one
INSERT INTO ingest.tenants (name)
VALUES (@name)
RETURNING id;

-- name: CreateAPIKey :exec
INSERT INTO ingest.api_keys (tenant_id, key_hash)
VALUES (@tenant_id, @key_hash);

-- name: ListMessageDeliveries :many
SELECT id, message_id, endpoint_id, state
FROM delivery.deliveries
WHERE message_id = @message_id
ORDER BY id;

-- name: CountAttempts :one
SELECT count(*)::integer AS attempts
FROM delivery.attempts
WHERE delivery_id = @delivery_id;
