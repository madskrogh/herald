-- name: CreateTenant :one
INSERT INTO ingest.tenants (name)
VALUES (@name)
RETURNING *;

-- name: CreateAPIKey :exec
INSERT INTO ingest.api_keys (tenant_id, key_hash)
VALUES (@tenant_id, @key_hash);

-- name: GetTenantByAPIKeyHash :one
SELECT t.id, t.name, t.created_at
FROM ingest.api_keys k
JOIN ingest.tenants t ON t.id = k.tenant_id
WHERE k.key_hash = @key_hash;

-- name: CreateApplication :one
INSERT INTO ingest.applications (tenant_id, name)
VALUES (@tenant_id, @name)
RETURNING *;

-- name: GetApplication :one
SELECT *
FROM ingest.applications
WHERE tenant_id = @tenant_id AND id = @id;

-- name: ListApplications :many
-- A page of the Tenant's Applications: those after the ID @after, in ID order.
SELECT *
FROM ingest.applications
WHERE tenant_id = @tenant_id AND id > @after
ORDER BY id
LIMIT @max_results;

-- name: LockApplicationForEndpoints :one
-- Locks the Tenant's Application while an Endpoint is added to it, so that
-- concurrent additions count its Endpoints one at a time. FOR NO KEY UPDATE
-- rather than FOR UPDATE: a Message insert takes FOR KEY SHARE on the
-- Application through its foreign key, which FOR UPDATE would block.
SELECT id
FROM ingest.applications
WHERE tenant_id = @tenant_id AND id = @id
FOR NO KEY UPDATE;

-- name: CountEndpoints :one
SELECT count(*)
FROM ingest.endpoints
WHERE application_id = @application_id;

-- name: CreateEndpoint :one
-- The caller has checked that the Application belongs to the Tenant, with
-- LockApplicationForEndpoints in the same transaction.
INSERT INTO ingest.endpoints (id, application_id, url, filter)
VALUES (@id, @application_id, @url, @filter::text[])
RETURNING *;

-- name: CreateSigningSecret :exec
INSERT INTO ingest.signing_secrets (endpoint_id, ciphertext)
VALUES (@endpoint_id, @ciphertext);

-- name: GetEndpoint :one
SELECT e.*
FROM ingest.endpoints e
JOIN ingest.applications a ON a.id = e.application_id
WHERE a.tenant_id = @tenant_id AND e.application_id = @application_id AND e.id = @id;

-- name: ListEndpoints :many
-- A page of the Endpoints under the Tenant's Application: those after the ID
-- @after, in ID order.
SELECT e.*
FROM ingest.endpoints e
JOIN ingest.applications a ON a.id = e.application_id
WHERE a.tenant_id = @tenant_id AND e.application_id = @application_id AND e.id > @after
ORDER BY e.id
LIMIT @max_results;

-- name: ListEndpointFilters :many
-- The filters of every Endpoint under the Tenant's Application, for working
-- out a Message's Deliveries.
SELECT e.id, e.filter
FROM ingest.endpoints e
JOIN ingest.applications a ON a.id = e.application_id
WHERE a.tenant_id = @tenant_id AND e.application_id = @application_id
ORDER BY e.id;

-- name: CreateMessage :one
-- Creates the Message only if its Application belongs to the Tenant and no
-- Message of the Tenant's holds its Idempotency-Key (an empty key is none).
-- Otherwise no row comes back. A Message without Deliveries has nothing to
-- hand off, so it is written as handed off already and never enters the
-- outbox.
INSERT INTO ingest.messages (tenant_id, application_id, event_type, payload, idempotency_key, created_at, handed_off_at, traceparent)
SELECT
    a.tenant_id, a.id, @event_type, @payload, NULLIF(@idempotency_key::text, ''), @now::timestamptz,
    CASE WHEN @has_deliveries::boolean THEN NULL ELSE @now::timestamptz END,
    NULLIF(@traceparent::text, '')
FROM ingest.applications a
WHERE a.tenant_id = @tenant_id AND a.id = @application_id
ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
RETURNING *;

-- name: ReleaseIdempotencyKey :exec
-- Takes the Idempotency-Key from the Tenant's Message that holds it, if that
-- Message was created at or before @expired_by, so the key can be reused.
UPDATE ingest.messages
SET idempotency_key = NULL
WHERE tenant_id = @tenant_id AND idempotency_key = @idempotency_key::text AND created_at <= @expired_by;

-- name: GetMessageByIdempotencyKey :one
SELECT *
FROM ingest.messages
WHERE tenant_id = @tenant_id AND idempotency_key = @idempotency_key::text;

-- name: GetMessage :one
-- The Message as the Tenant API shows it: never its park_error (R-122). A
-- Message accepted before @kept_since is older than retention, and gone
-- whether or not it has been deleted yet (R-137).
SELECT id, tenant_id, application_id, event_type, payload, created_at, handed_off_at, parked_at
FROM ingest.messages
WHERE tenant_id = @tenant_id AND id = @id AND created_at >= @kept_since;

-- name: ListMessages :many
-- A page of the Messages of the Tenant's Application, newest first: those
-- before the ID @before, in descending ID order. The columns of GetMessage
-- but the payload, which a list leaves out (R-125). Messages accepted before
-- @kept_since are left out, as GetMessage leaves them out.
SELECT id, tenant_id, application_id, event_type, created_at, handed_off_at, parked_at
FROM ingest.messages
WHERE tenant_id = @tenant_id AND application_id = @application_id AND id < @before
  AND created_at >= @kept_since
ORDER BY id DESC
LIMIT @max_results;

-- name: ListDeliveries :many
-- The Message's Deliveries, in Endpoint ID order.
SELECT id, endpoint_id
FROM ingest.deliveries
WHERE message_id = @message_id
ORDER BY endpoint_id;

-- name: CreateDeliveries :many
-- A Delivery of the Message to each of the Endpoints, in Endpoint ID order.
WITH created AS (
    INSERT INTO ingest.deliveries (message_id, endpoint_id)
    SELECT @message_id, unnest(@endpoint_ids::uuid[])
    RETURNING id, endpoint_id
)
SELECT id, endpoint_id
FROM created
ORDER BY endpoint_id;

-- name: ClaimOutbox :many
-- Claims up to @max_messages of the Messages waiting in the outbox, oldest
-- first, for the relay's transaction. Rows another relay has claimed are
-- skipped rather than waited for, so concurrent relays claim different
-- Messages. Parked Messages are not in the outbox. A Message accepted before
-- @kept_since is older than retention: it is left for a retention round to
-- delete, not handed off (R-18).
SELECT id, tenant_id, application_id, event_type, payload, coalesce(traceparent, '')::text AS traceparent, created_at
FROM ingest.messages
WHERE handed_off_at IS NULL AND parked_at IS NULL AND created_at >= @kept_since
ORDER BY id
LIMIT @max_messages
FOR UPDATE SKIP LOCKED;

-- name: ListOutboxDeliveries :many
-- The Deliveries of the Messages, each with its Endpoint's URL and signing
-- secrets (oldest first), in Message and then Endpoint ID order.
SELECT d.id, d.message_id, e.id AS endpoint_id, e.url,
       (SELECT array_agg(s.ciphertext ORDER BY s.id)
        FROM ingest.signing_secrets s
        WHERE s.endpoint_id = e.id)::bytea[] AS signing_secrets
FROM ingest.deliveries d
JOIN ingest.endpoints e ON e.id = d.endpoint_id
WHERE d.message_id = ANY(@message_ids::uuid[])
ORDER BY d.message_id, e.id;

-- name: MarkHandedOff :exec
-- Takes the Messages out of the outbox.
UPDATE ingest.messages
SET handed_off_at = @now::timestamptz
WHERE id = ANY(@ids::uuid[]);

-- name: ParkMessage :exec
-- Takes the Message out of the outbox without handing it off, with the error
-- a dispatcher gave when it rejected the Message alone.
UPDATE ingest.messages
SET parked_at = @now::timestamptz, park_error = @park_error
WHERE id = @id;

-- name: UnparkMessage :exec
-- Returns a parked Message to the outbox, as an operator does by clearing its
-- parking time and error. Only tests run it.
UPDATE ingest.messages
SET parked_at = NULL, park_error = NULL
WHERE id = @id;

-- name: ListTenantMessages :many
-- Every Message of the Tenant, in ID order, with where it is: handed off,
-- parked, or in the outbox.
SELECT id, coalesce(idempotency_key, '')::text AS idempotency_key,
       (handed_off_at IS NOT NULL)::boolean AS handed_off, (parked_at IS NOT NULL)::boolean AS parked
FROM ingest.messages
WHERE tenant_id = @tenant_id
ORDER BY id;

-- name: GetDeliveryForReplay :one
-- The Tenant's Delivery with what a replay needs: when its Message was
-- accepted, the trace context it was accepted under, and its Endpoint's
-- signing secrets, oldest first. Every Delivery has at least one. A Delivery
-- whose Message was accepted before @kept_since is gone, as GetMessage says.
SELECT d.id, d.message_id, d.endpoint_id, m.created_at AS message_created_at,
       coalesce(m.traceparent, '')::text AS message_traceparent,
       (SELECT array_agg(s.ciphertext ORDER BY s.id)
        FROM ingest.signing_secrets s
        WHERE s.endpoint_id = d.endpoint_id)::bytea[] AS signing_secrets
FROM ingest.deliveries d
JOIN ingest.messages m ON m.id = d.message_id
WHERE d.id = @id AND m.tenant_id = @tenant_id AND m.created_at >= @kept_since;

-- name: DeliveryOfTenant :one
-- Whether the Delivery exists and its Message is the Tenant's, accepted at
-- or after @kept_since, as GetMessage says.
SELECT EXISTS (
    SELECT 1
    FROM ingest.deliveries d
    JOIN ingest.messages m ON m.id = d.message_id
    WHERE d.id = @id AND m.tenant_id = @tenant_id AND m.created_at >= @kept_since
)::boolean AS found;

-- name: DeleteMessagesAcceptedBefore :many
-- Deletes up to @max_messages of the Messages accepted before @before, oldest
-- first, with their Deliveries (R-18), and returns each with how many
-- Deliveries it had and where it was. Rows another transaction holds, such
-- as a relay's claim, are skipped rather than waited for: a later round
-- deletes them. The Deliveries go in the same statement, whose foreign-key
-- checks run at its end.
WITH expired AS (
    SELECT id FROM ingest.messages
    WHERE created_at < @before::timestamptz
    ORDER BY created_at
    LIMIT @max_messages
    FOR UPDATE SKIP LOCKED
),
deleted_deliveries AS (
    DELETE FROM ingest.deliveries d
    USING expired e
    WHERE d.message_id = e.id
    RETURNING d.message_id
)
DELETE FROM ingest.messages m
USING expired e
WHERE m.id = e.id
RETURNING m.id, m.tenant_id, m.application_id,
          (m.handed_off_at IS NOT NULL)::boolean AS handed_off,
          (m.parked_at IS NOT NULL)::boolean AS parked,
          coalesce(m.park_error, '')::text AS park_error,
          (SELECT count(*) FROM deleted_deliveries dd WHERE dd.message_id = m.id)::integer AS delivery_count;
