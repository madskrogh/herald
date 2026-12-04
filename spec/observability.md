# Observability

The debugging data Herald leaves: traces, logs and profiles. The spans are stored in ClickHouse through the OpenTelemetry Collector, where checks and people query them with SQL ([ADR 0006](../docs/adr/0006-clickhouse-telemetry-store.md)). Rates and distributions are queries over the spans, so there are no separately instrumented metrics.

## Traces

### R-51 · implemented

Each Message accepted MUST have one trace, rooted at the Tenant API call that created it, that reaches its handoff, the storing of its Deliveries and every Attempt of their original schedules, however much later and on whichever replica each runs. A replay's Attempts are not in it (R-135).

Why: one Message's whole journey is then one trace tree, so a developer follows it from one ID without joining logs from several services by hand.

| Span | Service | Parent |
|---|---|---|
| `tenant_api.call` | herald-api | none |
| `handoff` | herald-api | `tenant_api.call` |
| `store_deliveries` | herald-dispatcher | `handoff` |
| `attempt`, for Attempt 1 | herald-dispatcher | `store_deliveries` |
| `attempt`, for Attempt 7, six hours later on another dispatcher | herald-dispatcher | `store_deliveries` |

### R-52 · implemented

Each Batch MUST have a `handoff.batch` span that starts a trace of its own and links to the `handoff` span of each Message in the Batch.

Why: a Batch holds Messages from many traces, so it can't have one parent; the links let a developer get from a Batch to its Messages and back.

| Batch | `handoff.batch` parent | `handoff.batch` links |
|---|---|---|
| Messages M1 and M2, from two traces | none | M1's `handoff`, M2's `handoff` |

### R-53 · implemented

Every span Herald emits MUST be one the [span schema](span-schema.md) names, with exactly the attributes the schema gives it. An attribute that doesn't apply MUST be set to its zero value, never left out.

Why: each span carries everything known at that point, so a question nobody planned for is a new query, not new instrumentation. A fixed set of keys makes renaming or dropping one a visible change, not a check that silently reads nothing, and a check can tell a missing attribute from an empty one.

| Span | Attributes | Follows the schema | Names |
|---|---|---|---|
| `handoff.batch` | `herald.batch_size=2`, `herald.outcome=handed_off`, `herald.error=` | yes | |
| `handoff.batch` | `herald.error=`, `herald.outcome=handed_off`, `herald.batch_size=2` | yes | |
| `handoff.batch` | `herald.batch_size=2`, `herald.outcome=handed_off` | no | `herald.error` |
| `handoff.batch` | `herald.batch_size=2`, `herald.outcome=handed_off`, `herald.error=`, `herald.tenant_id=0198a1b2-0000-7000-8000-0000000000aa` | no | `herald.tenant_id` |
| `batch` | `herald.batch_size=2`, `herald.outcome=handed_off`, `herald.error=` | no | `batch` |

### R-79 · implemented

Each attribute of a span MUST have the type the [span schema](span-schema.md) gives its key, and MUST NOT be empty unless the schema allows it. An `int` attribute MUST be emitted as an integer, and any other as a string.

Why: a query compares and sums attribute values, so an ID that isn't a UUID or a count that isn't a number reads as nothing, silently. Empty is allowed only where the value can be unknown, so a missing ID is a visible change. Emitting a number as an integer keeps its type in OTLP for any store that keeps it.

| Span | Attributes | Follows the schema | Names |
|---|---|---|---|
| `handoff.batch` | `herald.batch_size=two`, `herald.outcome=handed_off`, `herald.error=` | no | `herald.batch_size` |
| `handoff.batch` | `herald.batch_size=`, `herald.outcome=handed_off`, `herald.error=` | no | `herald.batch_size` |
| `handoff.batch` | `herald.batch_size=3`, `herald.outcome=failed`, `herald.error=nats: timeout` | yes | |
| `tenant_api.call` | `rpc.method=/herald.tenant.v1.MessageService/CreateMessage`, `herald.tenant_id=`, `herald.outcome=Unauthenticated`, `herald.error=no API key` | yes | |
| `tenant_api.call` | `rpc.method=/herald.tenant.v1.MessageService/CreateMessage`, `herald.tenant_id=0198A1B2-0000-7000-8000-0000000000AA`, `herald.outcome=OK`, `herald.error=` | no | `herald.tenant_id` |
| `tenant_api.call` | `rpc.method=/herald.tenant.v1.MessageService/CreateMessage`, `herald.tenant_id=tenant-1`, `herald.outcome=OK`, `herald.error=` | no | `herald.tenant_id` |
| `tenant_api.call` | `rpc.method=`, `herald.tenant_id=0198a1b2-0000-7000-8000-0000000000aa`, `herald.outcome=OK`, `herald.error=` | no | `rpc.method` |
| `handoff` | `herald.tenant_id=0198a1b2-0000-7000-8000-0000000000aa`, `herald.application_id=`, `herald.message_id=0198a1b2-0000-7000-8000-0000000000aa`, `herald.batch_size=1`, `herald.delivery_count=0`, `herald.outcome=handed_off`, `herald.error=` | yes | |
| `handoff` | `herald.tenant_id=0198a1b2-0000-7000-8000-0000000000aa`, `herald.application_id=0198a1b2-0000-7000-8000-0000000000aa`, `herald.message_id=`, `herald.batch_size=1`, `herald.delivery_count=0`, `herald.outcome=handed_off`, `herald.error=` | no | `herald.message_id` |

### R-80 · implemented

The `herald.outcome` attribute of a span MUST be one of the values the [span schema](span-schema.md) lists for that span.

Why: Attempts, handoffs and calls are counted by outcome, so a value outside the list is a count nobody queries.

| Span | Attributes | Follows the schema | Names |
|---|---|---|---|
| `handoff.batch` | `herald.batch_size=2`, `herald.outcome=failed`, `herald.error=nats: timeout` | yes | |
| `handoff.batch` | `herald.batch_size=2`, `herald.outcome=parked`, `herald.error=` | no | `herald.outcome` |
| `tenant_api.call` | `rpc.method=/herald.tenant.v1.MessageService/GetMessage`, `herald.tenant_id=0198a1b2-0000-7000-8000-0000000000aa`, `herald.outcome=NotFound`, `herald.error=message not found` | yes | |
| `tenant_api.call` | `rpc.method=/herald.tenant.v1.MessageService/GetMessage`, `herald.tenant_id=0198a1b2-0000-7000-8000-0000000000aa`, `herald.outcome=NOT_FOUND`, `herald.error=message not found` | no | `herald.outcome` |

### R-81 · implemented

A span's parent, and each span it links to, MUST be one the [span schema](span-schema.md) allows for it. A span MUST have a parent unless the schema allows it to be a root, and MUST come from the service the schema names.

Why: the trace shape is what a developer follows from one Message to every step of its journey ([R-51](#r-51--implemented), [R-52](#r-52--implemented)); a span under the wrong parent, or from the wrong service, breaks the path without breaking the trace.

| Span | Service | Parent | Links to | Follows the schema | Names |
|---|---|---|---|---|---|
| `handoff` | herald-api | `tenant_api.call` | | yes | |
| `handoff` | herald-api | none | | yes | |
| `handoff` | herald-dispatcher | `tenant_api.call` | | no | herald-dispatcher |
| `store_deliveries` | herald-dispatcher | `tenant_api.call` | | no | `tenant_api.call` |
| `attempt` | herald-dispatcher | `store_deliveries` | | yes | |
| `attempt` | herald-dispatcher | `attempt` | | no | `attempt` |
| `tenant_api.call` | herald-api | `tenant_api.call` | | no | `tenant_api.call` |
| `handoff.batch` | herald-api | none | `handoff`, `handoff` | yes | |
| `handoff.batch` | herald-api | none | `attempt` | no | `attempt` |
| `handoff.batch` | herald-api | `tenant_api.call` | `handoff` | no | `tenant_api.call` |
| `handoff` | herald-api | `tenant_api.call` | `handoff` | no | `handoff` |

### R-82 · implemented

An `attempt` span's `herald.error` MUST NOT hold the Endpoint's URL, or any part of its path or query, even when the Attempt's own error, which the Tenant sees, does.

Why: spans leave Herald for the Collector and the telemetry store, which the Tenant's secrets don't otherwise reach, and an Endpoint URL may carry a token in its query (decided in #77).

| Endpoint URL | Attempt | Attempt's error names | `herald.error` |
|---|---|---|---|
| `http://127.0.0.1:1/webhooks?token=tok_9f2c41d7` | connection refused | the URL, with `tok_9f2c41d7` | why the connection failed, without `tok_9f2c41d7` |

### R-83 · implemented

A Tenant API call's span MUST start a new trace, whatever trace context the Tenant sends with the call.

Why: a Tenant then can't choose Herald's trace IDs, join its own traces to Herald's, or turn Herald's sampling off.

| Trace context sent, over gRPC or REST | Call's span parent | Call's span trace ID | Call's span exported |
|---|---|---|---|
| `traceparent: 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01` (sampled) | none | not `4bf92f3577b34da6a3ce929d0e0e4736` | yes |
| `traceparent: 00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00` (not sampled) | none | not `4bf92f3577b34da6a3ce929d0e0e4736` | yes |
| none | none | a new one | yes |

### R-130 · implemented

Each list Deliveries and list Attempts call MUST have a `read_deliveries` or `read_attempts` span from the dispatcher that answered it, a child of the call's `tenant_api.call` span.

Why: a call that reads from the dispatchers is slow or fails on one side or the other, and the trace shows which. The call's span is a root ([R-83](#r-83--implemented)), so the dispatcher continues the trace of the call, not the Tenant's. A call that fails before a dispatcher gets its request, such as one for a Message that isn't the Tenant's or one no dispatcher answers, has no read span.

| Span | Service | Parent |
|---|---|---|
| `tenant_api.call` | herald-api | none |
| `read_deliveries` | herald-dispatcher | `tenant_api.call` |
| `read_attempts` | herald-dispatcher | `tenant_api.call` |

### R-135 · implemented

A replay call that reaches a dispatcher MUST have a `replay_delivery` span from it, a child of the call's `tenant_api.call` span and linked to the `tenant_api.call` span of the call that created the Delivery's Message. Every Attempt of the replay MUST be a child of the `replay_delivery` span, with `herald.replay` set to the replay's number. An Attempt of the original schedule has `herald.replay` `0`.

Why: a replay can come weeks after its Message, and joining the Message's trace would keep it taking spans for as long as `retention`, not just for the retry schedule (decided in #170). The call's span is a root ([R-83](#r-83--implemented)), so the replay's trace is one of its own; the link leads from it to the Message's journey and back. `herald.replay` tells replays apart from first schedules, so their count and success rate can be read apart. A call that fails before a dispatcher gets its request, such as one for a Delivery that isn't the Tenant's or one no dispatcher answers, has no `replay_delivery` span.

| Span | Service | Parent | Links to | `herald.replay` |
|---|---|---|---|---|
| `tenant_api.call` | herald-api | none | | |
| `replay_delivery` | herald-dispatcher | `tenant_api.call` | the Message's `tenant_api.call` | 1 |
| `attempt`, first of the replay | herald-dispatcher | `replay_delivery` | | 1 |
| `attempt`, of the original schedule | herald-dispatcher | `store_deliveries` | | 0 |

### R-138 · implemented

Each service MUST run a retention round when it starts, and one `retention-interval` after the start of each. Each retention round MUST have a span that starts a trace of its own: `retention.ingest` from herald-api and `retention.delivery` from a dispatcher, with how many Messages, Deliveries and, from a dispatcher, Attempts the round deleted. A round that fails MUST still have its span, with outcome `failed`, the counts it deleted before it failed, and its error, and MUST log a warning line with `msg` `retention round failed` and its `error`.

Why: rounds bound storage (R-18), and nothing else shows them working. Each replica runs its own rounds, and a Message one has locked is skipped by the others, so replicas never wait on each other. A round's counts and duration show retention keeping up, and a stalled job shows as rounds that delete nothing for days while Messages age past `retention`. A round holds Messages of many Tenants and traces, so it carries none of their IDs and is a trace of its own (decided in #171).

| Round | Span | Parent | Counts |
|---|---|---|---|
| herald-api deletes 2 Messages with 3 Deliveries | `retention.ingest` | none | `herald.deleted_messages=2`, `herald.deleted_deliveries=3` |
| a dispatcher deletes 2 Messages with 3 Deliveries and 7 Attempts | `retention.delivery` | none | `herald.deleted_messages=2`, `herald.deleted_deliveries=3`, `herald.deleted_attempts=7` |
| herald-api finds nothing older than `retention` | `retention.ingest` | none | `herald.deleted_messages=0`, `herald.deleted_deliveries=0` |

### R-139 · implemented

When herald-api deletes a Message that was never handed off (R-18), it MUST leave a `retention.unsent_message` span, a child of its round's `retention.ingest` span, with the Message's ID and Tenant's ID and the outcome `deleted_in_outbox` or `deleted_parked`, and for a Parked Message the error it was Parked with. It MUST log a warning line with `msg` `message deleted before handoff` and the same fields.

Why: a Message deleted before handoff was never delivered, and its Tenant may not know. The span and the log line make that visible to an operator, who can tell an Outbox that stopped moving from a Message a dispatcher rejected by the outcome, and read why from the error (decided in #171).

| Message, older than `retention` | `herald.outcome` | `herald.error` | Log line fields |
|---|---|---|---|
| in the Outbox | `deleted_in_outbox` | (empty) | `message_id`, `tenant_id`, `outcome` |
| Parked with `payload is not valid` | `deleted_parked` | `payload is not valid` | `message_id`, `tenant_id`, `outcome`, `error` |
| handed off | no span | | no line |

### R-140 · planned

When Herald deletes a Message (R-18), it MUST NOT delete the Message's spans, and the span store MUST NOT expire spans by their age.

Why: spans stay useful after Postgres has deleted a Message: they still say whether it was handed off, and each Attempt's status code, timing and error. They hold no payload or Endpoint URL ([R-82](#r-82--implemented)), so keeping them keeps nothing a Tenant sent (decided in #171). Planned, because nothing checks the span store's configuration yet.

### R-54 · implemented

When `HERALD_OTLP_URL` is set, each service MUST export its spans over OTLP/HTTP to it. When it isn't, each service MUST export nothing, and still store each Message's and Delivery's trace context.

Why: the Collector is the one place spans go ([ADR 0006](../docs/adr/0006-clickhouse-telemetry-store.md)). Storing the context either way means a service started with the setting later continues the traces of work already accepted.

| `HERALD_OTLP_URL` | Spans sent to |
|---|---|
| `http://otelcol:4318` | `http://otelcol:4318/v1/traces` |
| not set | nowhere |
| `otelcol:4318` | the service doesn't start |

### R-55 · implemented

Every span MUST carry the resource attributes `service.name` (`herald-api` or `herald-dispatcher`), `service.version` (`HERALD_BUILD_VERSION`, or `dev` if it isn't set) and `herald.run_id` (`HERALD_RUN_ID`, or empty).

Why: runs of different builds share one store, so a query compares them by version and run.

| Service | `HERALD_BUILD_VERSION` | `HERALD_RUN_ID` | `service.name` | `service.version` | `herald.run_id` |
|---|---|---|---|---|---|
| herald-api | `abc123` | `run-7` | `herald-api` | `abc123` | `run-7` |
| herald-dispatcher | not set | not set | `herald-dispatcher` | `dev` | (empty) |

### R-75 · implemented

A span MUST record an error, as a non-empty `herald.error` and an error status together, when and only when its work failed for one of the causes below.

Why: an error on a span is what a developer looking for a problem searches for. One that only says a Tenant's Endpoint misbehaved, or that the stack Herald runs on failed, is expected; any other is a bug in Herald, and the scenario invariants report it as one. Which words an error uses is left to the build, so the causes are told apart by outcome and status code, not by text.

| Span | `herald.outcome` | Cause |
|---|---|---|
| `attempt` | `pending` or `failed` | the Endpoint answered with a status that isn't `2xx`, which is `herald.status_code` (R-7) |
| `attempt` | `pending` or `failed` | the Endpoint gave no response: it didn't answer within `attempt-timeout`, reset the connection, answered with something that isn't HTTP, or failed the TLS handshake. `herald.status_code` is `0` |
| `attempt` | `cut_off` | the dispatcher stopped during the Attempt |
| `attempt` | `not_recorded` | Postgres didn't confirm the Attempt was recorded (R-17) |
| `handoff`, `handoff.batch` | `failed` | NATS, Postgres or a dispatcher failed, such as in a fault [latency.md](latency.md) names |
| `store_deliveries` | `failed` | as for `handoff`, or the dispatcher rejected the Batch for what it holds (R-59) |
| `handoff` | `parked` | a dispatcher rejected the Message alone, or it is too large to hand off (R-59) |
| `retention.ingest`, `retention.delivery` | `failed` | Postgres failed |
| `retention.unsent_message` | `deleted_parked` | the Message had been Parked (R-59), and the error is the one it was Parked with (R-139) |
| `tenant_api.call` | the gRPC status code a requirement of [tenant-api.md](tenant-api.md) fails the call with | the call failed as that requirement says, such as `FailedPrecondition` for an Idempotency-Key used with another request (R-39) |
| any | any | none: no error, and a status other than an error |

## Logs

### R-56 · implemented

Each service MUST log JSON lines to standard output, and every line logged while a span is current MUST carry that span's `trace_id` and `span_id`.

Why: a log line then finds its span, and the span its log lines, so a developer moves between the two by ID.

| Logged | Fields |
|---|---|
| an Attempt | `time`, `level`, `msg`, `service`, `delivery_id`, `message_id`, `endpoint_id`, `attempt`, `status_code`, `latency_ms`, `state`, `trace_id`, `span_id`, and `attempt_error` when the Attempt got no response |
| a line with no current span | no `trace_id` or `span_id` |

### R-111 · planned

An Attempt's log line MUST NOT hold the Endpoint's URL, or any part of its path or query, even when the Attempt's error, which the Tenant sees, does.

Why: as for spans (R-82), logs leave Herald for whatever store collects them, which the Tenant's secrets don't otherwise reach, and an Endpoint URL may carry a token in its query. The line's `endpoint_id` finds the URL for whoever may see it (decided in #114).

| Endpoint URL | Attempt | Attempt's error names | `attempt_error` in the log line |
|---|---|---|---|
| `http://127.0.0.1:1/webhooks?token=tok_9f2c41d7` | connection refused | the URL, with `tok_9f2c41d7` | why the connection failed, without `tok_9f2c41d7` |

### R-112 · planned

Each service MUST log a line with `msg` `started` once it is serving, naming each address it listens on, and a line with `msg` `stopped` as it exits after being told to stop.

Why: an operator sees when a replica is up, and on which addresses, even when it was given port 0 and chose its own; and a `stopped` line shows a shutdown finished rather than being killed (R-104).

| Service | Fields of `started` |
|---|---|
| herald-api | `grpc_addr`, `http_addr`, and `pprof_addr` when `HERALD_PPROF_ADDR` is set |
| herald-dispatcher | `pprof_addr` when `HERALD_PPROF_ADDR` is set |

### R-113 · planned

When a Tenant API call fails with an internal error, or panics, herald-api MUST log an error line naming the call's method and the error, and for a panic its stack.

Why: the Tenant is told only that something went wrong inside Herald, so the log line, which carries the call's `trace_id` (R-56), is where a developer finds the cause.

### R-116 · planned

When a Tenant API call panics, herald-api MUST fail that call with `INTERNAL` / `500`, and go on serving the other calls.

Why: a bug that one call reaches mustn't stop the service, or fail the calls of other Tenants in progress.

## Exporting spans

### R-114 · planned

When a service can't export spans, it MUST drop them, log a warning, and go on with its work.

Why: spans are for debugging, and an unreachable Collector must not stop Messages being accepted or Attempts being made ([ADR 0006](../docs/adr/0006-clickhouse-telemetry-store.md)).

### R-115 · planned

When `HERALD_OTLP_URL` isn't set, each service MUST log a warning, as it starts, that spans are not exported.

Why: a deployment that forgot the setting would otherwise lose every trace silently, and find out only when someone needs one.

## Profiles

### R-57 · implemented

When `HERALD_PPROF_ADDR` is set, each service MUST serve Go's `net/http/pprof` profiles under `/debug/pprof/` on that address, and on no other. When it isn't set, the service MUST NOT serve them.

Why: a developer needs profiles from a running service, but they reveal its internals, so they are served only on an internal address, never on a Tenant-facing one.

| `HERALD_PPROF_ADDR` | `/debug/pprof/` on that address | `/debug/pprof/` on the Tenant API's port |
|---|---|---|
| `:6060` | served | not found |
| not set | n/a | not found |
