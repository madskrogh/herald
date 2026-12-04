# Delivery

Which Endpoints a Message reaches, how each Attempt is made, when Herald retries, and how one Endpoint is kept from affecting the others. Terms are defined in [GLOSSARY.md](../GLOSSARY.md), and values such as `attempt-timeout` in [limits.md](limits.md).

## Event types and filters

An Event type is dot-separated tokens. An Endpoint's filter is a list of patterns: Event types in which any token may be `*`, and whose last token may be `>`.

```abnf
event-type    = token *("." token)
token         = 1*(%x61-7A / DIGIT / "_")   ; a-z, 0-9 and _
pattern       = *(pattern-token ".") last-token
pattern-token = token / "*"
last-token    = pattern-token / ">"
```

The Tenant API refuses an Event type or a filter that doesn't follow these rules ([tenant-api.md](tenant-api.md)).

### R-1 · implemented

When Herald accepts a Message, it MUST create exactly one Delivery for each Endpoint of the Message's Application whose filter matches the Message's Event type, and no Delivery for any other Endpoint.

Why: a Delivery is one Message on its way to one Endpoint, and the filter is how an Endpoint chooses which Event types it receives.

| Endpoints and their filters | Event type | Deliveries to |
|---|---|---|
| A: none; B: `invoice.*`; C: `user.>` | `invoice.paid` | A, B |
| A: `user.>` | `invoice.paid` | none |
| A: `invoice.paid`; B: `invoice.paid` | `invoice.paid` | A, B |
| (no Endpoints) | `invoice.paid` | none |

### R-2 · implemented

A filter with no patterns MUST match every Event type.

Why: an Endpoint that names no Event types wants all of them, so registering one needs no knowledge of the Event types its Tenant sends.

| Filter | Event type | Matches |
|---|---|---|
| (empty) | `invoice.paid` | yes |
| (empty) | `a` | yes |
| (empty) | `a.b.c.d` | yes |

### R-3 · implemented

A filter with patterns MUST match an Event type when at least one of its patterns matches it, and only then.

Why: an Endpoint can take several unrelated Event types without a pattern that also takes ones it doesn't want.

| Filter | Event type | Matches |
|---|---|---|
| `invoice.paid`, `user.created` | `user.created` | yes |
| `invoice.paid`, `user.created` | `user.deleted` | no |
| `invoice.*`, `invoice.paid` | `invoice.paid` | yes |

### R-4 · implemented

A pattern MUST match an Event type token by token: a token matches the same token, `*` matches any one token, and a final `>` matches one or more tokens. Without a `>`, a pattern MUST NOT match an Event type with a different number of tokens.

Why: wildcards let an Endpoint take a family of Event types, such as every one that starts with `invoice`, without listing each one, including ones the Tenant adds later. The syntax is NATS's, an existing convention for dot-separated names.

| Pattern | Event type | Matches |
|---|---|---|
| `invoice.paid` | `invoice.paid` | yes |
| `invoice.paid` | `invoice.paid.late` | no |
| `invoice.paid` | `invoice` | no |
| `invoice.*` | `invoice.paid` | yes |
| `invoice.*` | `invoice` | no |
| `invoice.*` | `invoice.paid.late` | no |
| `*.paid` | `invoice.paid` | yes |
| `*` | `invoice.paid` | no |
| `invoice.>` | `invoice.paid` | yes |
| `invoice.>` | `invoice.paid.late` | yes |
| `invoice.>` | `invoice` | no |
| `>` | `invoice` | yes |
| `*.>` | `invoice.paid.late` | yes |

## Attempts

### R-5 · implemented

An Attempt MUST be an HTTP `POST` to the Endpoint's URL, with the Message's payload as its body, byte for byte as the Tenant submitted it, `Content-Type: application/json` and `User-Agent: Herald`.

Why: the Endpoint sees exactly what the Tenant sent. Parsing the payload and writing it again would change it: numbers would become 64-bit floats, so integers above 2^53 would silently change. The `User-Agent` names the sender in the Endpoint's own logs.

| Payload submitted | Body received |
|---|---|
| `{"n": 9007199254740993}` | `{"n": 9007199254740993}` |
| `{ "a":1 , "b" : [ ] }` | `{ "a":1 , "b" : [ ] }` |
| `"text"` | `"text"` |
| `[1.0, 1e2]` | `[1.0, 1e2]` |

### R-6 · implemented

Every Attempt for a Message MUST carry the Message's ID as its `webhook-id` header: the same on every Attempt of a Delivery, and on every Delivery of the Message.

Why: delivery is at-least-once, so an Endpoint may receive a Message more than once, and a stable ID is what it drops the repeats by ([ADR 0001](../docs/adr/0001-at-least-once-delivery.md)).

| Attempt | `webhook-id` |
|---|---|
| Attempt 1 of the Delivery to Endpoint A | the Message's ID |
| Attempt 2 of the Delivery to Endpoint A, after Attempt 1 failed | the Message's ID |
| Attempt 1 of the Delivery to Endpoint B | the Message's ID |

### R-7 · implemented

An Attempt MUST succeed when the Endpoint answers with a `2xx` status within `attempt-timeout` of the Attempt's start, and fail otherwise: on any other status, on a timeout, and on a connection or TLS error.

Why: a `2xx` is the Endpoint's acknowledgement that it has the Message ([ADR 0001](../docs/adr/0001-at-least-once-delivery.md)). Anything else may mean it doesn't, so Herald retries. An Endpoint that doesn't answer in time is treated as one that failed, so Herald never waits on it indefinitely.

| Response | Within `attempt-timeout` | Attempt |
|---|---|---|
| `200` | yes | succeeded |
| `204` | yes | succeeded |
| `299` | yes | succeeded |
| `302` | yes | failed |
| `404` | yes | failed |
| `500` | yes | failed |
| `200` | no | failed |
| connection refused | n/a | failed |
| connection reset | n/a | failed |
| TLS handshake error | n/a | failed |

### R-8 · implemented

Herald MUST NOT follow a redirect: it makes no request to the `Location` a `3xx` response names.

Why: following one would let an Endpoint send Attempts on to another URL, including a plain `http` one that anyone on the path could read ([R-30](tenant-api.md)).

| Response to the Attempt | Requests made | Attempt |
|---|---|---|
| `301` to `https://elsewhere.example/` | 1 | failed |
| `307` to `http://example.com/hook` | 1 | failed |

### R-9 · implemented

When an Attempt succeeds, Herald MUST set its Delivery's state to `succeeded`, and MUST NOT make another Attempt for that Delivery.

Why: a `2xx` is the Endpoint's acknowledgement ([ADR 0001](../docs/adr/0001-at-least-once-delivery.md)).

| Responses | Attempts made | State |
|---|---|---|
| `200` | 1 | `succeeded` |
| `500`, `503`, `200` | 3 | `succeeded` |

### R-10 · implemented

A Delivery's first Attempt MUST be due as soon as the Delivery is stored.

Why: most Endpoints are up, and a Tenant expects its Message to reach them promptly.

| Event | Attempt 1 due |
|---|---|
| The Delivery is stored | at once |

### R-11 · implemented

When Attempt n of a Delivery's retry schedule fails and n is less than `max-attempts`, Herald MUST make Attempt n+1 of that schedule once a delay has passed since Attempt n ended. That delay MUST be the n-th of `retry-delays`, varied by at most `retry-jitter` either way.

Why: a failed Attempt may succeed once the Endpoint recovers, so Herald retries on a schedule rather than at once or never ([ADR 0001](../docs/adr/0001-at-least-once-delivery.md)). `retry-delays` and `retry-jitter` give the reasons for their values. A Delivery's original schedule and each replay's ([R-14](#r-14--implemented)) count their Attempts from 1.

| Failed Attempt | Next Attempt | Delay | Shortest | Longest |
|---|---|---|---|---|
| 1 | 2 | 5 s | 4.5 s | 5.5 s |
| 2 | 3 | 1 m | 54 s | 66 s |
| 3 | 4 | 10 m | 9 m | 11 m |
| 4 | 5 | 1 h | 54 m | 66 m |
| 5 | 6 | 3 h | 2 h 42 m | 3 h 18 m |
| 6 | 7 | 6 h | 5 h 24 m | 6 h 36 m |
| 7 | 8 | 12 h | 10 h 48 m | 13 h 12 m |

### R-12 · implemented

When Attempt `max-attempts` of a Delivery's retry schedule fails, Herald MUST set the Delivery's state to `failed`, and MUST NOT make another Attempt for it until it is replayed.

Why: once the retry schedule has run out, the Endpoint is unlikely to recover on its own, and the Tenant needs a final answer. `max-attempts` counts within one schedule, the original or a replay's, so a replay gets as many Attempts as the first delivery did ([R-14](#r-14--implemented)).

| Responses | Attempts made | State |
|---|---|---|
| `500` eight times | 8 | `failed` |
| `500` seven times, then `200` | 8 | `succeeded` |
| connection refused eight times | 8 | `failed` |
| `500` eight times, a replay, then `500` eight times | 16 | `failed` |

### R-13 · implemented

A Delivery's state MUST be `pending` from when it is stored until it becomes `succeeded` or `failed`, and MUST NOT change after that, except by a replay ([R-14](#r-14--implemented)): the one way a final state changes.

Why: a Tenant (through the Delivery API, [R-126](tenant-api.md#r-126--implemented)) and an operator read one of three states, and a final state is final unless the Tenant asks for the Message to be sent again.

| After | State |
|---|---|
| the Delivery is stored | `pending` |
| Attempt 1 fails | `pending` |
| an Attempt succeeds | `succeeded` |
| Attempt 8 fails | `failed` |
| a replay of a `failed` or `succeeded` Delivery | `pending` |

### R-14 · implemented

Unlike R-13, when a Tenant replays a Delivery, whether it succeeded or failed, Herald MUST return the same Delivery to `pending`, keep its earlier Attempts, and start a fresh retry schedule for it, with the same `webhook-id`, whose first Attempt is due at once and goes to the URL the Delivery was stored with. The Attempts of the schedule are numbered as R-16 says.

Why: a Tenant can send a Message to an Endpoint again once the Endpoint is fixed, or when it lost one, so the replay starts when the Tenant asks. The same `webhook-id` lets the Endpoint drop it if it already has it ([ADR 0001](../docs/adr/0001-at-least-once-delivery.md)). The URL stays the one the Delivery was stored with, since Endpoints can't be changed yet; whoever makes them editable decides what a replay does then (#119). The Attempts are grouped by replay, not numbered on from the last one (decided in #170): it keeps R-11 and R-12 as they are, `max-attempts` counting within a schedule, and shows a Tenant which replay each Attempt belongs to.

| History of the Delivery | Attempts recorded, as `replay` and `number` | State |
|---|---|---|
| `500` eight times | 0/1 to 0/8 | `failed` |
| the same, replayed, then `200` | 0/1 to 0/8, then 1/1 | `succeeded` |
| the same, replayed twice, each `500` eight times | 0/1 to 0/8, 1/1 to 1/8, 2/1 to 2/8 | `failed` |
| `200`, replayed, then `200` | 0/1, then 1/1 | `succeeded` |

### R-15 · implemented

When a Delivery is replayed, Herald MUST sign its Attempts with the Endpoint's current signing secrets, not those the Delivery was first signed with.

Why: a replay may come after a rotation has expired the secrets the Delivery was stored with ([ADR 0003](../docs/adr/0003-standard-webhooks-signing.md)). Until rotation exists (#152), every secret an Endpoint has is current.

| Secrets the Delivery was stored with | Endpoint's current secrets | An Attempt of the replay verifies with |
|---|---|---|
| `A` | `A` | `A` |
| `A`, expired by a rotation | `B` | `B` only |

### R-16 · implemented

Herald MUST keep every Attempt it records for a Delivery, with its replay (`0` for the original schedule, `1` for the first replay) and its number (counted from 1 within its replay), its status code (`0` when there was no response), its latency, the start of the response body, up to `response-body-kept`, and, when there was no response, the error that prevented one.

Why: the Attempt history is how a Tenant (through the Delivery API, [R-127](tenant-api.md#r-127--implemented)) and a developer find out why a Delivery failed. With a response, its status and body say why; without one, only the error does.

| Endpoint's answer | Status code kept | Body kept | Error kept |
|---|---|---|---|
| `500` with a 10 KiB body | `500` | its first 4 KiB | none |
| `200` with an empty body | `200` | empty | none |
| connection refused | `0` | none | says the connection was refused |

### R-17 · implemented

Unlike R-11, when Herald can't tell whether an Attempt was made and recorded, because a dispatcher stopped or lost its database during it, it MAY make that Attempt again, before the retry schedule allows.

Why: delivery is at-least-once ([ADR 0001](../docs/adr/0001-at-least-once-delivery.md)). Repeating an Attempt that may have happened is how Herald avoids losing one that didn't.

### R-18 · implemented

Herald MUST delete each Message, with its Deliveries and their Attempts, once the Message is older than `retention`, counted from when it was accepted, and within `retention-lag` of that. It MUST do so whether the Message was handed off, is still in the Outbox, or is Parked. A replay MUST NOT extend it. Herald MUST NOT hand off a Message older than `retention`. A dispatcher MAY count a Message from when it stored it, when the Message was handed off by a relay that didn't say when it was accepted. An Attempt in flight when its Delivery is deleted MAY go unrecorded.

Why: storage grows with every Message, and the payload is stored with it in both services' schemas, so history has to end; `retention` says when. Nothing justifies keeping the Message longer than its Deliveries: once they are gone it can't be replayed, the Idempotency-Key that refers to it lapses after `idempotency-window`, and the Tenant keeps its own record of what it sent. One clock, from acceptance, holds for both services, so neither keeps what the other has deleted for longer than `retention-lag`. A replay doesn't extend it, which is why one too close to the end is refused (R-136). A Message still in the Outbox at the end of `retention` is left for a round to delete, since it couldn't be read once delivered (R-137). A Message deleted before it was handed off leaves a span and a log line (R-139), so it isn't deleted silently (decided in #171). A Message handed off before Batches carried when it was accepted can't be counted from then, and the time it was stored is the nearest a dispatcher has; it is later, so such a Message is kept longer, never shorter. An Attempt still in flight is for a Message older than `retention`, which no Tenant can read any more (R-137), so recording it serves no one.

| Message | Age | herald-api keeps | The dispatchers keep |
|---|---|---|---|
| handed off | `retention` less 1 s | the Message and its Deliveries | the Message, its Deliveries and their Attempts |
| handed off | `retention` plus `retention-lag` | nothing | nothing |
| in the Outbox | `retention` less 1 s | the Message and its Deliveries | nothing, as before |
| in the Outbox | `retention` plus `retention-lag` | nothing | nothing |
| Parked | `retention` less 1 s | the Message and its Deliveries | nothing, as before |
| Parked | `retention` plus `retention-lag` | nothing | nothing |
| handed off, a Delivery replayed when the Message was 2 days old | `retention` plus `retention-lag` | nothing | nothing |

## Isolation

### R-19 · implemented

Herald MUST NOT have more than `max-in-flight-per-endpoint` Attempts in flight to one Endpoint at any moment, across all of its dispatchers.

Why: without a cap, a slow Endpoint with many Deliveries due would draw Attempts until it held every worker, and Herald would pile load on an Endpoint that is already struggling.

| Endpoint | Deliveries due at once | Most Attempts in flight |
|---|---|---|
| answers after 10 s | 20 | 4 |
| answers at once | 20 | at most 4 |
| answers after 10 s, with two dispatchers | 20 | 4 |

### R-20 · implemented

While an Endpoint is slow to answer, Attempts to other Endpoints MUST NOT wait for its Attempts.

Why: one misbehaving Endpoint must not affect deliveries to anyone else.

| Endpoint A | Endpoint B | Attempt to B |
|---|---|---|
| 10 Deliveries due, each answered after `attempt-timeout` | 1 Delivery due, answered at once | made while A's Attempts are in flight |

### R-61 · implemented

Herald MAY make Attempts to an Endpoint in any order, whatever order their Messages were accepted in.

Why: delivering in order would let one failing Message hold back every Message behind it to the same Endpoint. Ordered delivery is #123.

## Parked Messages

### R-59 · implemented

Unlike R-1, Herald MUST park a Message, and make no Delivery for it, when a dispatcher rejects the Message handed off alone, or when the Message is too large to hand off at all. A dispatcher rejects a Message for what it holds: one it can't decode, or one Postgres refuses as invalid data or as breaking a constraint (SQLSTATE class `22` or `23`). A dispatcher that fails for any other reason, such as its database being unreachable or slow, rejects nothing, and Herald MUST NOT park a Message for that failure. A parked Message leaves the Outbox, so the Messages behind it are handed off, and it keeps the time it was parked and the dispatcher's error.

Why: a Message no dispatcher will ever store would otherwise block every Message behind it in the Outbox, even when every Message handed off with it is bad too, or it is alone in the Outbox. A rejection says the Message is at fault; any other failure may be the dispatcher failing as a whole, and then every Message waits for it to recover rather than being parked. When in doubt, a failure counts as the dispatcher's: a Message parked by mistake needs an operator to return it (R-60), while one that waits is handed off on its own once the dispatcher recovers. The time and error let an operator find a parked Message and why it was parked.

| Messages handed off together | Dispatcher | Result |
|---|---|---|
| M1, M2, M3 | rejects M2, alone or with others; stores the rest | M1 and M3 handed off; M2 parked, with the dispatcher's error |
| M1, M2 | rejects each, alone or together | both parked, each with the dispatcher's error |
| M1, alone in the Outbox | rejects it | M1 parked, with the dispatcher's error |
| M1, M2 | fails, without rejecting, for every Batch | both stay in the Outbox, and are handed off once the dispatcher stores them |
| M1, M2 | rejects both together; stores M1 alone; then fails, without rejecting, for every Batch | none parked; both stay in the Outbox, and are handed off once the dispatcher stores them |
| M1, M2 | fails without saying whether it rejects (a dispatcher that predates rejecting) | both stay in the Outbox |
| M1, larger than any handoff may be | not asked | M1 parked, with an error saying it is too large |

### R-60 · implemented

When an operator clears a parked Message's parking time and error, the Message MUST return to the Outbox, and be handed off like any other.

Why: once the cause is fixed, the Message can still be delivered; parking holds it aside, it doesn't drop it.
