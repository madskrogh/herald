# Tenant API

How Tenants call Herald, and what it accepts. The operations, their fields and their REST paths are the protobuf package `herald.tenant.v1` in [`api/herald/tenant/v1/`](../api/herald/tenant/v1/) ([ADR 0004](../docs/adr/0004-protobuf-first-api.md)). Each error is given as its gRPC code and, after a slash, its REST status.

## Calls

### R-21 · implemented

Every Tenant API call MUST carry an API key as `authorization: Bearer <key>`, as an HTTP header over REST or as metadata over gRPC. A call without exactly one such key, or with a key Herald didn't issue, MUST fail with `UNAUTHENTICATED` / `401`.

Why: each API key acts for one Tenant, and the bearer scheme is the convention clients and gateways already support. Authentication schemes are case-insensitive (RFC 9110).

| `authorization` | Result |
|---|---|
| `Bearer <a valid key>` | the call goes ahead, for that key's Tenant |
| `bearer <a valid key>` | the call goes ahead, for that key's Tenant |
| (none) | `UNAUTHENTICATED` / `401` |
| `Bearer` | `UNAUTHENTICATED` / `401` |
| `Basic <a valid key>` | `UNAUTHENTICATED` / `401` |
| `Bearer <a key Herald didn't issue>` | `UNAUTHENTICATED` / `401` |
| two values, each `Bearer <a valid key>` | `UNAUTHENTICATED` / `401` |

### R-22 · implemented

Herald MUST NOT store an API key, only its SHA-256.

Why: a copy of the database, or a look at it, doesn't give anyone a key that calls the API.

| Key issued | Stored |
|---|---|
| any key | its SHA-256, and never the key |

### R-23 · implemented

When a call names an Application, Endpoint, Message or Delivery of another Tenant, Herald MUST answer as if it doesn't exist: `NOT_FOUND` / `404`, never `PERMISSION_DENIED`.

Why: an answer that differs would tell a Tenant which IDs exist under other Tenants.

| Call by Tenant A | Result |
|---|---|
| get an Application of Tenant B | `NOT_FOUND` / `404` |
| get an Application that doesn't exist | `NOT_FOUND` / `404` |
| create an Endpoint under an Application of Tenant B | `NOT_FOUND` / `404` |
| create a Message for an Application of Tenant B | `NOT_FOUND` / `404` |
| list the Endpoints of an Application of Tenant B | `NOT_FOUND` / `404` |
| get a Message of Tenant B | `NOT_FOUND` / `404` |
| get a Message that doesn't exist | `NOT_FOUND` / `404` |
| list the Messages of an Application of Tenant B | `NOT_FOUND` / `404` |
| list the Deliveries of a Message of Tenant B | `NOT_FOUND` / `404` |
| list the Deliveries of a Message that doesn't exist | `NOT_FOUND` / `404` |
| list the Attempts of a Delivery of Tenant B | `NOT_FOUND` / `404` |
| list the Attempts of a Delivery that doesn't exist | `NOT_FOUND` / `404` |

### R-24 · implemented

A list call MUST return at most `page_size` results, in a stable order, with a `next_page_token` that returns the next page, or an empty one on the last page.

Why: lists are paginated from the start, since adding pagination later would silently truncate clients that don't page.

| Results | `page_size` | Pages returned |
|---|---|---|
| 3 | 2 | 2, then 1 with an empty `next_page_token` |
| 2 | 2 | 2, with an empty `next_page_token` |

| `page_token` | Result |
|---|---|
| empty | the first page |
| the last page's `next_page_token` | the next page |

### R-62 · implemented

When a list call's `page_size` is above `max-page-size`, Herald MUST treat it as `max-page-size`.

Why: the cap bounds the size of one response. A client that asks for more still gets every result, a page at a time, so it needs no error.

| Results | `page_size` | Pages returned |
|---|---|---|
| 150 | 500 | 100, then 50 |
| 150 | 100 | 100, then 50 |

### R-63 · implemented

A list call with a negative `page_size`, or a `page_token` that isn't in the form Herald issues them, MUST fail with `INVALID_ARGUMENT` / `400`.

Why: neither can be read as a page the client meant, and guessing would return results it didn't ask for. A token in the right form that Herald didn't issue only starts the page at another point among the Tenant's own results, so it needs no check.

| `page_size` | `page_token` | Result |
|---|---|---|
| -1 | empty | `INVALID_ARGUMENT` / `400` |
| 10 | `not-a-token` | `INVALID_ARGUMENT` / `400` |

### R-25 · implemented

When `page_size` is 0 or not set, Herald MAY choose the page size, up to `max-page-size`.

Why: any default serves a client that doesn't choose.

### R-26 · implemented

Every field MUST have one name across gRPC, REST bodies, REST query parameters, REST paths and the docs: the proto field name, in snake_case.

Why: a Tenant writes each field one way, whatever the protocol.

| Over REST | Name |
|---|---|
| body field for the Application's ID | `application_id` |
| response field for the Application's ID | `application_id` |
| query parameter for the page size | `page_size` |

### R-64 · implemented

Over REST, a call whose body holds a field the API doesn't know MUST fail with `INVALID_ARGUMENT` / `400`.

Why: a misspelled field then fails, rather than being dropped. A misspelled `filter` would leave an Endpoint's filter empty, accepting every Event type ([R-2](delivery.md)).

| Body of a create Endpoint call | Result |
|---|---|
| `{"url": "https://example.com/hook", "filter": ["invoice.*"]}` | created |
| `{"url": "https://example.com/hook", "filtr": ["invoice.*"]}` | `INVALID_ARGUMENT` / `400` |

### R-27 · implemented

A change to `herald.tenant.v1` MUST NOT break a client built against the version before it: not its wire encoding, its JSON field names, its gRPC method paths, its REST methods and paths, or the names in clients generated from the protos.

Why: Tenants depend on more than the wire encoding. A rename that keeps the encoding still breaks a JSON client or generated code.

| Change | Allowed |
|---|---|
| add a field | yes |
| add an operation | yes |
| rename a field | no |
| change a field's number or type | no |
| remove a field or an operation | no |
| change an operation's REST path or method | no |
| rename a package, service or file | no |

### R-28 · implemented

A request body over REST MUST be at most `max-request-body`, and a larger body MUST fail with `413`.

Why: a body larger than the largest valid call can never be valid, so Herald stops reading it.

| Body | Result |
|---|---|
| a create Message call with a 256 KiB payload, every byte escaped as `\u00XX` | the call goes ahead |
| 1600 KiB + 1 byte | `413` |

### R-65 · implemented

Over REST, Herald MUST check a request body against `max-request-body` before it authenticates the call.

Why: it bounds what a caller without a valid API key can make Herald read.

| Body | API key | Result |
|---|---|---|
| 1600 KiB + 1 byte | none | `413`, not `401` |
| 1600 KiB + 1 byte | not one Herald issued | `413`, not `401` |

## Applications

### R-29 · implemented

An Application's name MUST be at least one character other than whitespace, at most `application-name-bytes`, and without a NUL byte. Otherwise creating it MUST fail with `INVALID_ARGUMENT` / `400`.

Why: a blank name identifies nothing; the cap bounds what Herald stores for a name. Postgres text can't hold a NUL byte.

| Name | Result |
|---|---|
| `Globex` | created |
| 256 bytes | created |
| 257 bytes | `INVALID_ARGUMENT` / `400` |
| (empty) | `INVALID_ARGUMENT` / `400` |
| three spaces | `INVALID_ARGUMENT` / `400` |
| `a`, a NUL byte, `b` | `INVALID_ARGUMENT` / `400` |

## Endpoints

### R-30 · implemented

An Endpoint's URL MUST be an absolute `https` URL with a host, at most `endpoint-url-bytes`, with a port from 1 to 65535 if it has one, and without user information, a fragment, or unescaped whitespace. Otherwise creating the Endpoint MUST fail with `INVALID_ARGUMENT` / `400`.

Why: signing proves who sent a payload, but over plain `http` anyone on the path can read it, or answer `200` in the Endpoint's place. User information would be stored in plain, and a fragment is never sent, so the URL registered wouldn't be the URL requested.

| URL | Result |
|---|---|
| `https://example.com/hook` | created |
| `HTTPS://example.com/hook` | created |
| `https://example.com:8443/hook?x=1` | created |
| `https://10.0.0.1/hook` | created ([R-41](security.md)) |
| `http://example.com/hook` | `INVALID_ARGUMENT` / `400` |
| `ftp://example.com/hook` | `INVALID_ARGUMENT` / `400` |
| `/hook` | `INVALID_ARGUMENT` / `400` |
| `https:///hook` | `INVALID_ARGUMENT` / `400` |
| `https://example.com:0/` | `INVALID_ARGUMENT` / `400` |
| `https://example.com:65536/` | `INVALID_ARGUMENT` / `400` |
| `https://user:pass@example.com/` | `INVALID_ARGUMENT` / `400` |
| `https://example.com/#top` | `INVALID_ARGUMENT` / `400` |
| `https://example.com/#` | `INVALID_ARGUMENT` / `400` |
| `https://example.com/a b` | `INVALID_ARGUMENT` / `400` |
| `https://example.com/` and 2028 more bytes, 2048 in all | created |
| `https://example.com/` and 2029 more bytes, 2049 in all | `INVALID_ARGUMENT` / `400` |

### R-31 · implemented

An Endpoint's filter MUST hold at most `max-filter-patterns` patterns, each matching `pattern` ([delivery.md](delivery.md)) and at most `filter-pattern-bytes` long. Otherwise creating the Endpoint MUST fail with `INVALID_ARGUMENT` / `400`.

Why: a filter is matched against every Message to its Application while the Tenant waits for the API to answer, and the caps bound that work. A pattern may be as long as an Event type, so a filter can name every Event type.

| Filter | Result |
|---|---|
| (empty) | created |
| `invoice.*`, `user.>` | created |
| 32 patterns | created |
| 33 patterns | `INVALID_ARGUMENT` / `400` |
| a 128-byte pattern | created |
| a 129-byte pattern | `INVALID_ARGUMENT` / `400` |
| `invoice.>.paid` | `INVALID_ARGUMENT` / `400` |
| `Invoice.paid` | `INVALID_ARGUMENT` / `400` |
| `invoice..paid` | `INVALID_ARGUMENT` / `400` |
| (one empty pattern) | `INVALID_ARGUMENT` / `400` |

### R-32 · implemented

An Application MUST NOT have more than `max-endpoints-per-application` Endpoints. Creating one more MUST fail with `FAILED_PRECONDITION` / `422`, even when several are created at once.

Why: a Message's Deliveries travel to the dispatchers together, in one message that must stay under the NATS maximum message size, and each carries its Endpoint's URL and signing secrets. Past some number of Endpoints, a Message could never be handed off; `max-endpoints-per-application` keeps every Message well under it. Concurrent creates lock the Application, so they can't exceed the cap between them.

| Endpoints the Application has | Created | Result |
|---|---|---|
| 99 | 1 | created |
| 100 | 1 | `FAILED_PRECONDITION` / `422` |
| 98 | 5 at once | 2 created, 3 `FAILED_PRECONDITION` / `422` |

### R-33 · implemented

The response that creates an Endpoint MUST return its signing secret, new and its own: `whsec_` and the base64 of `signing-secret-bytes` random bytes. Every other response MUST leave it out.

Why: each Endpoint has its own secret, so a leaked one exposes one Endpoint ([ADR 0003](../docs/adr/0003-standard-webhooks-signing.md)). Returning it once means a Tenant's later calls never carry it.

| Call | Response holds a signing secret |
|---|---|
| create Endpoint | yes, `whsec_` and 32 base64 characters |
| get Endpoint | no |
| list Endpoints | no |

### R-34 · implemented

The Tenant API MUST NOT offer a way to change an Endpoint's URL or filter after the Endpoint is created.

Why: each Delivery carries a copy of its Endpoint's details, so a change wouldn't reach the dispatchers ([ADR 0002](../docs/adr/0002-two-services-outbox-nats-handoff.md)). Making it possible is #119.

| Operation on an Endpoint | In `herald.tenant.v1` |
|---|---|
| create | yes |
| get | yes |
| list | yes |
| change its URL or filter | no |

## Messages

### R-35 · implemented

A Message's Event type MUST match `event-type` ([delivery.md](delivery.md)) and be at most `event-type-bytes` long. Otherwise creating the Message MUST fail with `INVALID_ARGUMENT` / `400`.

Why: Endpoints filter on Event types, so they follow the grammar filters are written in. Every Delivery the dispatchers receive carries its Message's Event type, and the cap bounds what each adds.

| Event type | Result |
|---|---|
| `invoice.paid` | created |
| `a` | created |
| `user_2.created_v1` | created |
| 128 bytes | created |
| 129 bytes | `INVALID_ARGUMENT` / `400` |
| (empty) | `INVALID_ARGUMENT` / `400` |
| `Invoice.paid` | `INVALID_ARGUMENT` / `400` |
| `invoice-paid` | `INVALID_ARGUMENT` / `400` |
| `invoice..paid` | `INVALID_ARGUMENT` / `400` |
| `.invoice` | `INVALID_ARGUMENT` / `400` |
| `invoice.*` | `INVALID_ARGUMENT` / `400` |

### R-36 · implemented

A Message's payload MUST be one JSON value, carried as text in a string field. A payload over `max-payload` MUST fail with `RESOURCE_EXHAUSTED` / `413`, and one that isn't a JSON value with `INVALID_ARGUMENT` / `400`.

Why: Herald delivers the payload's bytes unchanged ([R-5](delivery.md)), which a parsed `google.protobuf.Value` couldn't do. The cap bounds what one Message costs Herald to store and send.

| Payload | Result |
|---|---|
| `{"invoice": 42}` | created |
| `42` | created |
| a 256 KiB JSON value | created |
| a 256 KiB + 1 byte JSON value | `RESOURCE_EXHAUSTED` / `413` |
| (empty) | `INVALID_ARGUMENT` / `400` |
| `{"invoice": 42` | `INVALID_ARGUMENT` / `400` |
| `{} {}` | `INVALID_ARGUMENT` / `400` |

### R-37 · implemented

A create Message call MAY carry one Idempotency-Key, as the `Idempotency-Key` header over REST or the `idempotency-key` metadata over gRPC. It MUST be 1 to `idempotency-key-bytes` bytes of printable ASCII (`%x20-7E`), and a call with an invalid key or more than one MUST fail with `INVALID_ARGUMENT` / `400`.

Why: printable ASCII is what HTTP allows in the header. A key with other bytes is refused rather than ignored, since the call would otherwise go ahead without a key, and a retry would create a second Message. A key must fit in the database's unique index, so it has a cap.

| Idempotency-Key | Result |
|---|---|
| (none) | created |
| `order-42` | created |
| 256 bytes | created |
| 257 bytes | `INVALID_ARGUMENT` / `400` |
| (empty) | `INVALID_ARGUMENT` / `400` |
| `café` | `INVALID_ARGUMENT` / `400` |
| a tab | `INVALID_ARGUMENT` / `400` |
| two keys, `a` and `b` | `INVALID_ARGUMENT` / `400` |

### R-66 · implemented

Over REST, a call of any operation with an `Idempotency-Key` header that R-37 doesn't allow MUST fail with `INVALID_ARGUMENT` / `400`, before the call is authenticated.

Why: otherwise a header value that isn't printable ASCII would be dropped on its way in, the call would go ahead as if it had no key, and a retry would create a second Message.

| Call over REST | `Idempotency-Key` | API key | Result |
|---|---|---|---|
| create Message | `café` | valid | `INVALID_ARGUMENT` / `400` |
| list Applications | `café` | valid | `INVALID_ARGUMENT` / `400` |
| create Message | `café` | none | `INVALID_ARGUMENT` / `400`, not `401` |

### R-38 · implemented

When a create Message call carries an Idempotency-Key that one of the Tenant's Messages was created with less than `idempotency-window` before, and repeats that Message's request (the same Application, the same Event type, and the same payload, byte for byte), Herald MUST return that Message and create nothing.

Why: a Tenant that doesn't know whether its call succeeded can retry it safely. Payloads are compared as bytes, since that is how they are stored and delivered.

| Earlier call with key `k` | Later call with key `k` | Result |
|---|---|---|
| App A, `invoice.paid`, `{"n": 1}`, 1 h before | App A, `invoice.paid`, `{"n": 1}` | the earlier Message; nothing created |
| App A, `invoice.paid`, `{"n": 1}`, 23 h 59 m before | App A, `invoice.paid`, `{"n": 1}` | the earlier Message; nothing created |
| by Tenant B, App C, `invoice.paid`, `{"n": 1}`, 1 h before | by Tenant A, App A, `invoice.paid`, `{"n": 1}` | a new Message |

### R-39 · implemented

When a create Message call carries an Idempotency-Key that one of the Tenant's Messages was created with less than `idempotency-window` before, but differs from that Message's request, Herald MUST fail it with `FAILED_PRECONDITION` / `422` and create nothing.

Why: returning the earlier Message would drop the new one without telling the Tenant. Comparing bytes errs loudly: a client that writes the same JSON differently gets a `422`, never a Message silently dropped.

| Earlier call with key `k`, 1 h before | Later call with key `k` | Result |
|---|---|---|
| App A, `invoice.paid`, `{"n": 1}` | App B, `invoice.paid`, `{"n": 1}` | `FAILED_PRECONDITION` / `422` |
| App A, `invoice.paid`, `{"n": 1}` | App A, `invoice.voided`, `{"n": 1}` | `FAILED_PRECONDITION` / `422` |
| App A, `invoice.paid`, `{"n": 1}` | App A, `invoice.paid`, `{"n": 2}` | `FAILED_PRECONDITION` / `422` |
| App A, `invoice.paid`, `{"n": 1}` | App A, `invoice.paid`, `{"n":1}` | `FAILED_PRECONDITION` / `422` |

### R-40 · implemented

When a create Message call carries an Idempotency-Key whose Message was created `idempotency-window` or more before, Herald MUST treat it as a new key and create the Message.

Why: a key holds a Message only for the window, so a Tenant can reuse keys without keeping them unique forever.

| Calls with key `k` | Result |
|---|---|
| one, 24 h after a Message was created with `k` | a new Message, which now holds `k` |
| one, 25 h after a Message was created with `k`, with a different request | a new Message, which now holds `k` |

### R-67 · implemented

When several create Message calls with the same Idempotency-Key, unused or past `idempotency-window`, arrive at once, Herald MUST create one Message, and answer every other call as R-38 and R-39 say.

Why: a key holds one Message, however the calls race. A Tenant that retries before its first call has answered must still get one Message.

| Calls with key `k` | Result |
|---|---|
| ten at once, with the same request, `k` unused | one Message, returned to all ten |
| ten at once, five with one request and five with another, `k` unused | one Message, returned to the five whose request it is; the other five `FAILED_PRECONDITION` / `422` |

### R-70 · implemented

Herald MUST judge whether `idempotency-window` has passed by the same clock that gave the key's Message its creation time.

Why: comparing a time from one clock with a time from another would shift the window by the skew between them, so a retry just inside the window could create a second Message. Herald also needs no background job to expire keys: a key's age is judged when it is next used.

| Message created with key `k`, by the clock that judges | Next call with `k`, by that clock | Result |
|---|---|---|
| 12:00 | 11:59 the next day | the earlier Message (R-38) |
| 12:00 | 12:00 the next day | a new Message (R-40) |

### R-120 · implemented

A get Message call MUST return the Tenant's Message with that ID: its ID, its Application's ID, its Event type, its payload byte for byte as it was created, its creation time, and its status (R-121).

Why: most lookups start from a Message ID the Tenant kept from the create call ("did my customer get `invoice.paid`?"). The payload comes back as it was sent, as it is delivered ([R-5](delivery.md)).

### R-121 · implemented

Every Message the Tenant API returns MUST carry a `status`: `parked` when it is Parked, `handed_off` once it is handed off, and `outbox` otherwise, while it waits in the Outbox. Over REST and gRPC alike, the field MUST hold exactly one of those three strings, in lowercase.

Why: a Tenant asking where its Message is wants to know whether Herald still holds it, has passed it on for delivery, or has set it aside. The values are the glossary's terms, and are the same over every protocol, so how the API is built never shows in what it returns. A Message no Endpoint's filter matches has nothing to hand off, so it is handed off as it is created.

| Message | `status` |
|---|---|
| created, with an Endpoint whose filter matches | `outbox` |
| created, with no Endpoint whose filter matches | `handed_off` |
| handed off | `handed_off` |
| Parked ([R-59](delivery.md)) | `parked` |
| Parked, then returned to the Outbox ([R-60](delivery.md)) | `outbox` |

| Over REST, a Message handed off | Response holds |
|---|---|
| any call that returns it | `"status": "handed_off"` |

### R-122 · implemented

A Message the Tenant API returns MUST NOT carry the error the dispatcher gave when the Message was Parked.

Why: the error describes Herald's internals, and is for operators ([R-60](delivery.md)). A Tenant learns that its Message is Parked from its status (R-121).

### R-123 · implemented

A list Messages call MUST return the Messages of one of the Tenant's Applications, newest first: in descending ID order, which is about the order they were created in. It pages as every list call does (R-24, R-62, R-63, R-25).

Why: a Tenant looking for a Message usually wants a recent one. Listing per Application, not per Tenant, follows how Tenants find Messages: by the customer they were sent for. Paging by ID keeps each page one index scan, and each page starts below the last ID of the page before, so a Message created while a client pages never moves one it has yet to read onto a page it has read.

| Messages created, in order | `page_size` | Pages returned |
|---|---|---|
| A, B, C | 2 | C, B; then A with an empty `next_page_token` |
| A, B, C under Application 1, D under Application 2 | 0 | listing Application 1: C, B, A |

### R-125 · implemented

Unlike R-120, each Message a list Messages call returns MUST have an empty payload. Its other fields are as a get Message call returns them.

Why: a page holds up to `max-page-size` Messages of up to `max-payload` each, so a page with payloads could pass gRPC's default 4 MiB response limit after about 17 large Messages, and every list call for that Application would fail. A Tenant finds the Message it wants in the list by its Event type, time and status, and gets its payload with one call. Returning payloads in the list later wouldn't break a client (decided in #168).

| A Message with payload `{"invoice": 42}` | `payload` returned |
|---|---|
| get Message | `{"invoice": 42}` |
| list Messages | (empty) |
| create Message | `{"invoice": 42}` |

## Deliveries

### R-126 · implemented

A list Deliveries call MUST return the Deliveries of one of the Tenant's Messages, in ascending ID order, each with its ID, its Message's ID, its Endpoint's ID and its `state`: exactly one of the strings `pending`, `succeeded` and `failed`, in lowercase, over REST and gRPC alike. It pages as every list call does (R-24, R-62, R-63, R-25).

Why: a Tenant looking for why a webhook didn't arrive starts from the Message ID the create call returned, and wants to see, for each Endpoint, whether it got the webhook ([R-13](delivery.md)). The states are the glossary's terms, the same over every protocol, so how the API is built never shows in what it returns. A Message has Deliveries once it is handed off ([R-121](#r-121--implemented)): until then, while it waits in the Outbox, the list is empty.

| Message | Deliveries listed |
|---|---|
| handed off, with two Endpoints whose filter matches, one answering `200` and one `500` eight times | two: one `succeeded`, one `failed` |
| handed off, with an Endpoint whose Attempts are yet to finish | one, `pending` |
| handed off, with no Endpoint whose filter matches | none |
| in the Outbox | none |

### R-127 · implemented

A list Attempts call MUST return the Attempts Herald recorded for one of the Tenant's Deliveries, oldest first: each with its `replay` (`0` for the original schedule), its `number` (counted from 1 within its replay), its start time, its `status_code` (`0` when there was no response), its `latency_ms`, its `response_body` and its `error`. It pages as every list call does (R-24, R-62, R-63, R-25).

Why: the Attempt history is how a Tenant finds out why a Delivery failed ([R-16](delivery.md)). Every Attempt carries its `replay` from the start, so replaying a Delivery later adds Attempts without changing what a client reads ([R-27](#r-27--implemented)). `error` is empty when the Endpoint responded.

| Endpoint's answer | `status_code` | `response_body` | `error` |
|---|---|---|---|
| `500` with a 10 KiB body | `500` | its first 4 KiB | (empty) |
| `200` with an empty body | `200` | (empty) | (empty) |
| connection refused | `0` | (empty) | says the connection was refused |

| Attempts recorded | Listed |
|---|---|
| Attempt 1 fails, Attempt 2 succeeds | `replay` 0 `number` 1, then `replay` 0 `number` 2 |

### R-128 · implemented

A response body an Attempt kept MUST be returned as text in which each run of bytes that aren't valid UTF-8 is replaced by one U+FFFD, and every valid character is unchanged.

Why: most Endpoints answer with text, and the field is for a Tenant to read why a Delivery failed, so it is a string, readable over REST and gRPC without decoding it. A body that isn't valid UTF-8, such as binary, or text cut in the middle of a character at `response-body-kept`, comes back altered: the exact bytes can't be recovered through the API (decided in #169).

| Body Herald kept | `response_body` |
|---|---|
| `{"error": "limit"}` | `{"error": "limit"}` |
| `é`, cut after its first byte | `�` |
| the bytes `0x61 0xFF 0x62` | `a�b` |
| the bytes `0x61 0xFF 0xFE 0x62` | `a�b` |

### R-129 · implemented

When no dispatcher answers a list Deliveries or list Attempts call within `read-timeout`, or one answers that it couldn't read, the call MUST fail with `UNAVAILABLE` / `503`, and return no Deliveries or Attempts.

Why: Deliveries and their Attempts are stored by the dispatchers, which are the only readers of them ([ADR 0002](../docs/adr/0002-two-services-outbox-nats-handoff.md)), so with none to answer there is no state to show. A list of Deliveries without their state would be a half answer that a client could misread. The Message calls (R-120, R-123) don't depend on the dispatchers, and still work. A Tenant can retry the call.

| Dispatchers | Call | Result |
|---|---|---|
| none running | list Deliveries of the Tenant's Message | `UNAVAILABLE` / `503` |
| none running | list Attempts of the Tenant's Delivery | `UNAVAILABLE` / `503` |
| none running | get Message | the Message |
| none running | list Deliveries of a Message of Tenant B | `NOT_FOUND` / `404` |
| none running | list Attempts of a Delivery of Tenant B, or one that doesn't exist | `NOT_FOUND` / `404` |

### R-132 · implemented

A replay call MUST return the Tenant's Delivery to `pending`, as R-14 says, and return the Delivery, now `pending`, with the number of its new replay: `1` for the first replay of a Delivery, `2` for the second. Over REST it is `POST /v1/deliveries/{delivery_id}/replay`, with no body.

Why: a Tenant replays a Delivery once its Endpoint is fixed, or when the Endpoint lost the Message ([R-14](delivery.md)), and needs to know which of the Attempts in its history are the new ones ([R-127](#r-127--implemented)). The call names a Delivery, as the list Attempts call does, so a Tenant replays what it found through the Delivery API. A Delivery doesn't exist for the Tenant until its Message is handed off ([R-126](#r-126--implemented)), so until then a replay finds none.

| Call | Result |
|---|---|
| replay a `failed` Delivery | the Delivery, `pending`, replay `1` |
| replay it again, once its Attempts have ended `failed` | the Delivery, `pending`, replay `2` |
| replay a Delivery of Tenant B, or one that doesn't exist | `NOT_FOUND` / `404` |
| replay a Delivery whose Message is still in the Outbox | `NOT_FOUND` / `404` |

### R-133 · implemented

A replay call MUST fail with `FAILED_PRECONDITION` / `422`, and change nothing, when the Delivery is `pending`. Of calls made at the same time for one Delivery, at most one MUST succeed.

Why: a `pending` Delivery is still on a retry schedule, and starting a second would give the Endpoint two at once. Refusing it also makes racing calls safe, with no other lock: the one that finds the Delivery final replays it, and the others find it `pending`.

| Delivery | Result |
|---|---|
| `failed` | replayed |
| `succeeded` | replayed |
| `pending` | `FAILED_PRECONDITION` / `422` |
| `failed`, replayed by two calls at once | one replayed, the other `FAILED_PRECONDITION` / `422` |

### R-136 · implemented

A replay call MUST fail with `FAILED_PRECONDITION` / `422`, and change nothing, when less than `replay-margin` of its Message's `retention` is left, counted from when the Message was accepted.

Why: a replay too close to the end of `retention` couldn't finish its schedule before its Message, with its Deliveries and Attempts, is deleted (R-18), so a Tenant is told at once and creates a new Message, which has a new `webhook-id` (decided in #170).

| Delivery | Message accepted | Result |
|---|---|---|
| `failed` | 1 day before | replayed |
| `failed` | `retention` less 26 h before | replayed |
| `failed` | `retention` less 25 h before | replayed |
| `failed` | `retention` less 24 h before | `FAILED_PRECONDITION` / `422` |

### R-137 · implemented

Unlike R-120, R-123, R-126, R-127 and R-136, once a Message is older than `retention`, counted from when it was accepted, the Tenant API MUST answer for it, its Deliveries and their Attempts as for ones that don't exist, whether or not Herald has deleted them yet.

Why: each service deletes from its own schema on its own rounds (R-18), so for up to `retention-lag` one may still hold a Message the other has deleted. Answering by the Message's age gives a Tenant one answer whichever side has got to it, and the same answer before and after deletion (decided in #171). A replay too close to the end of `retention` is refused by R-136; past it, there is nothing left to replay.

| Call, for a Message of the Tenant's accepted | `retention` less 1 s before | `retention` plus 1 s before, not yet deleted |
|---|---|---|
| get Message | the Message | `NOT_FOUND` / `404` |
| list Messages of its Application | lists it | leaves it out |
| list its Deliveries | its Deliveries | `NOT_FOUND` / `404` |
| list one Delivery's Attempts | its Attempts | `NOT_FOUND` / `404` |
| replay one of its Deliveries | `FAILED_PRECONDITION` / `422` (R-136) | `NOT_FOUND` / `404` |

### R-134 · implemented

When no dispatcher answers a replay call within `read-timeout`, or one answers that it couldn't replay, the call MUST fail with `UNAVAILABLE` / `503`, and the Delivery MUST NOT be replayed unless a dispatcher did replay it.

Why: a Delivery's state is the dispatchers' alone ([ADR 0002](../docs/adr/0002-two-services-outbox-nats-handoff.md)), as for R-129. A call whose answer is lost after the dispatcher replayed finds the Delivery `pending` when the Tenant retries it, and is refused by R-133, so a replay is never made twice by one retry.

| Dispatchers | Call | Result |
|---|---|---|
| none running | replay a Delivery of the Tenant's | `UNAVAILABLE` / `503`, the Delivery as it was |
| none running | replay a Delivery of Tenant B | `NOT_FOUND` / `404` |
