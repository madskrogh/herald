# Postgres column list

The Postgres columns the scenario writes, to set up a run, and reads back ([R-84](storage.md#r-84--implemented) and [R-85](storage.md#r-85--implemented)). Herald's migrated database is checked against this file, and the scenario's harness reads only these columns. They are here only until something else shows the scenario what it needs ([What Herald stores](storage.md)).

`Type` is the column's type as Postgres names it. `Null` says whether the column may be NULL: `allowed` or `never`. `Set by` says who writes the column: `scenario`, which writes it to set up a run; `database`, which Postgres generates when the scenario writes a row without it, and the scenario reads back; or `Herald`, whose services write it and the scenario only reads. `Holds` is what each value must mean, and `Why` is what the scenario uses it for. `Leaves when` names what replaces the column: once it exists, the scenario writes or reads through it instead, and the column leaves the list.

## Columns

| Table | Column | Type | Null | Set by | Holds | Why | Leaves when |
|---|---|---|---|---|---|---|---|
| `ingest.tenants` | `id` | uuid | never | database | The Tenant's ID: the one its spans carry as `herald.tenant_id`. | The scenario creates its Tenant without an ID, then gives it an API key and finds the run's spans by the one Postgres generates. | herald-admin's commands are requirements, and the scenario creates its Tenant through them. |
| `ingest.tenants` | `name` | text | never | scenario | Writing a row with a name creates a Tenant. | The scenario creates a Tenant of its own for each run, as herald-admin does ([ADR 0009](../docs/adr/0009-herald-admin-writes-ingest-directly.md)), so the run's Messages are the only ones the Tenant API lists for it. | herald-admin's commands are requirements, and the scenario creates its Tenant through them. |
| `ingest.api_keys` | `tenant_id` | uuid | never | scenario | The `id` of the Tenant the key acts for. | The scenario gives its Tenant an API key, as herald-admin does. | herald-admin's commands are requirements, and the scenario creates its API key through them. |
| `ingest.api_keys` | `key_hash` | bytea | never | scenario | The SHA-256 of a key Herald issued ([R-22](tenant-api.md#r-22--implemented)). A row here issues that key, whatever its form, so the Tenant API accepts it for the row's Tenant ([R-21](tenant-api.md#r-21--implemented)). | The scenario calls the Tenant API as its Tenant, with a key it makes itself. | herald-admin's commands are requirements, and the scenario creates its API key through them. |
