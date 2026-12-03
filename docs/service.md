# The service

Herald is a webhook delivery service, built to production standards. A Tenant submits a Message once, and Herald works out which Endpoints want it, signs every Attempt with [Standard Webhooks](https://www.standardwebhooks.com/), and retries failures for about a day. How it is built is in the [README](../README.md).

## Delivery guarantees

Delivery is at-least-once, with duplicate protection on every hop ([ADR 0001](adr/0001-at-least-once-delivery.md)). herald-api writes a Message and its Deliveries in one transaction: the outbox. The handoff to herald-dispatcher is safe to repeat: a batch is marked handed off only once the dispatcher has committed it, and a resent batch inserts nothing new ([ADR 0002](adr/0002-two-services-outbox-nats-handoff.md)). A request repeated with the same `Idempotency-Key` returns the original Message, and every Attempt of a Delivery carries the same `webhook-id`, so Endpoints can drop repeats. A slow Endpoint doesn't hold up Deliveries to other Endpoints ([isolation](../spec/delivery.md#isolation)). And outside local development, Herald refuses to connect to private addresses, judging the address it actually dials, so an Endpoint can't make it a proxy into its own network ([Endpoint addresses](../spec/security.md#endpoint-addresses)).

## Try it

You need Go and Docker.

```sh
make up    # build and start the local stack
make e2e   # run the end-to-end tests against it
```

The end-to-end tests take about a minute and a half. They show that Herald:

- delivers a Message to its Endpoint, signed;
- retries a failed Attempt, and a timed-out one, with the same `webhook-id`;
- marks a Delivery failed when its retry schedule runs out;
- makes one Delivery when a request is repeated with the same `Idempotency-Key`;
- doesn't let a slow Endpoint delay another;
- records a Message as one trace, from the Tenant API call to every Attempt.

To send a Message by hand, watch it retry and find its trace, follow [Try it](try-it.md). `make down` stops the stack and deletes its data.

## How it works

```
       Tenant                                                                    Endpoint
          │ POST /v1/messages                                            signed POST ▲
          │ Idempotency-Key                                               webhook-id │
┌─────────┼── herald-api ──────────────┐                ┌── herald-dispatcher ───────┼─────────┐
│         ▼                            │                │                            │         │
│  ┌──────────────┐   ┌────────────┐   │                │  ┌──────────────┐   ┌──────┴──────┐  │
│  │  Tenant API  │   │   relay    │   │    ┌──────┐    │  │    intake    │   │   workers   │  │
│  │ gRPC + REST  │   │polls outbox├───┼───►│ NATS │────┼─►│ stores batch │   │ ≤4/Endpoint │  │
│  │ API-key auth │   │ one per api│◄--┼----│      │◄---┼--│ commit, reply│   │ sign · retry│  │
│  └──────┬───────┘   └─────┬──────┘   │    └──────┘    │  └──────┬───────┘   └──────┬──────┘  │
└─────────┼─────────────────┼──────────┘                └─────────┼──────────────────┼─────────┘
          │ one transaction ▲ SKIP LOCKED claim                   │ ON CONFLICT      ▲ claim due
          ▼                 ▼ mark handed off                     ▼ DO NOTHING       ▼ Attempts
┌──────────────────────────────────────┐                ┌──────────────────────────────────────┐
│       Postgres · ingest schema       │                │      Postgres · delivery schema      │
│    Messages (outbox) · Deliveries    │                │        Deliveries · Attempts         │
└─────────┴────────────────────────────┘                └──────────────────────────────────────┘
          ▲ Tenants, API keys
          │
   ┌──────┴───────┐
   │ herald-admin │                                         ──► batch   ◄-- reply after commit
   └──────────────┘
```

Two services, each with its own schema. herald-api accepts a Message and writes it with its Deliveries in one transaction. A relay hands them to herald-dispatcher in batches over NATS. The dispatcher's workers make the Attempts, with a cap on how many are in flight to one Endpoint, and retry failures. Every Message is one trace, from the Tenant API call to its last Attempt, stored in ClickHouse.

Herald runs locally with `docker compose`, and later on a local Kubernetes cluster, and depends on no particular cloud provider. It is built to be run and read, not hosted. It has no Tenant self-service (Tenants are created with the `herald-admin` CLI), no portal for Applications (Tenants show signing secrets and delivery history in their own products), no ordered delivery, content-based routing or payload transforms, and no releases, hosting or marketing site.

## Status and roadmap

M1, the core delivery path, and M2, observability and behaviour comparison, are done. M3, the Delivery API and replay, is in progress. The Delivery API and replay have landed, and the end-to-end tests and the scenario now read Herald through the Delivery API, as a Tenant would, not through its database. Retention, and a few fixes and checks, are still to come ([M3](https://github.com/madskrogh/herald/milestone/2)). Later milestones are [GitHub milestones](https://github.com/madskrogh/herald/milestones), and the [`later`](https://github.com/madskrogh/herald/issues?q=is%3Aopen+label%3Alater) label marks planned work that isn't scheduled.

## Built with

Go, with the standard library first: `net/http` with Go 1.22+ routing patterns, `log/slog`, and `net/http/pprof`. Postgres through `pgx` and sqlc, with goose migrations embedded in the binaries. NATS through `nats.go`. gRPC, grpc-gateway and `buf` for the Tenant API. OpenTelemetry traces, through the Collector into ClickHouse. Tests use the standard `testing` package, `go-cmp` and testcontainers-go.
