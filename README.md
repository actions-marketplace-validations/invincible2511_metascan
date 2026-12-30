# metascan: extract PostgreSQL, MySQL and Kafka schema metadata to JSON and detect schema drift in CI

metascan is a small Go library and CLI that exports the schema of PostgreSQL, MySQL and Kafka into one portable JSON format, and compares two snapshots to report schema drift. Use it to feed a data catalog, document a database, give an LLM accurate schema context, or fail a CI build when a migration introduces a breaking change.

- One model for every source: datasets (tables, views, topics) with fields, types, nullability, defaults, comments, primary keys, foreign keys and indexes.
- Stable, sorted JSON with a `schema_version`, so snapshots can be committed and reviewed like code.
- `metascan check` compares a live database or cluster with a committed snapshot, classifies every change as breaking, risky or safe, and exits non-zero on breaking changes.
- Advice with every breaking or risky change: how to make it without breaking anyone.
- A [file of approved exceptions](#approve-an-intended-change) for changes you make on purpose.
- Read-only: it only queries system catalogs and the Kafka admin API.

## Install

```sh
go install github.com/invincible2511/metascan/cmd/metascan@latest
```

Requires Go 1.25 or later. The library has no cgo dependencies. From 0.2.0, each [release](https://github.com/invincible2511/metascan/releases) also has binaries for Linux, macOS and Windows with a `checksums.txt`.

## Quick start: check a database for breaking changes

1. Describe what to check in `metascan.json`, at the root of your repository:

   ```json
   {
     "version": "1",
     "sources": [
       {
         "type": "postgres",
         "dsn_env": "DATABASE_URL",
         "schemas": ["public"],
         "snapshot": "schema/snapshot.json"
       }
     ]
   }
   ```

2. Write the first snapshot, and commit both files:

   ```sh
   export DATABASE_URL='postgres://reader:secret@localhost:5432/app'
   metascan check --update
   ```

3. After a schema change, compare:

   ```sh
   metascan check
   ```

   ```text
   == postgres (schema/snapshot.json)
   1 change, 1 breaking, 0 risky

   public.customers
     - field name: character varying(100)  [breaking: field-removed]

   How to make these changes safely:
     field-removed: Release clients that no longer use the field, then remove it in a later release. For a rename, add the new field, write to both, copy the old values and move readers before you remove the old one.
   ```

When the change is intended, run `metascan check --update` again and commit the snapshot with the migration. Next, [run it on every pull request](#detect-schema-drift-in-ci).

### Configuration

Paths are relative to `metascan.json`. An unknown key is an error, so a typing mistake cannot switch off a check.

| Key | Meaning |
|-----|---------|
| `version` | `"1"` |
| `fail_on` | `breaking` (default), `risky`, `any` or `none`, as in [`--fail-on`](#compare-two-schema-snapshots) |
| `sources[].name` | Name in the report; the type if left out |
| `sources[].type` | `postgres`, `mysql` or `kafka` |
| `sources[].snapshot` | Path of the committed snapshot |
| `sources[].allow` | Path of a file with [approved changes](#approve-an-intended-change) |
| `sources[].allow_stale_snapshot` | `true` if others change this source, such as a shared cluster: with `--base`, an outdated snapshot is then only a warning |
| `sources[].dsn_env` | PostgreSQL and MySQL: environment variable that holds the connection string; `METASCAN_DSN` if left out |
| `sources[].schemas` | PostgreSQL schemas or MySQL databases to include; all if left out |
| `sources[].brokers` or `brokers_env` | Kafka: list of `host:port`, or an environment variable with a comma-separated list |
| `sources[].tls`, `include_internal`, `all_configs` | Kafka: `true` or `false`, the same as the `extract` flags |

Connection strings never go into this file, because it is committed. One file can hold several sources:

```json
{
  "version": "1",
  "sources": [
    { "name": "app", "type": "postgres", "dsn_env": "DATABASE_URL", "snapshot": "schema/app.json" },
    { "name": "events", "type": "kafka", "brokers_env": "KAFKA_BROKERS", "snapshot": "schema/events.json" }
  ]
}
```

`metascan check` checks all of them, and `metascan check events` only one. If one source cannot be reached, the others are still reported and the exit status is 2.

Useful flags: `--base` ([below](#detect-schema-drift-in-ci)), `--fail-on`, `--format text|json|markdown`, `--summary-file` to append a Markdown report to a file, and `--timeout` (default 5m).

## Export PostgreSQL schema to JSON

```sh
export METASCAN_DSN='postgres://reader:secret@db.internal:5432/app?sslmode=require'
metascan extract --source postgres --schema public,billing -o snapshot.json
```

The DSN can also be passed with `--dsn`; the environment variable keeps credentials out of shell history and CI logs. `--schema` is optional and may be repeated. PostgreSQL 12 or later is supported.

## Export MySQL schema to JSON

```sh
metascan extract --source mysql --dsn 'reader:secret@tcp(db.internal:3306)/' --schema app -o snapshot.json
```

For MySQL, `--schema` selects databases. MySQL 8.0.13 or later is supported.

## List Kafka topics and configs as JSON

```sh
metascan extract --source kafka --brokers kafka-1:9092,kafka-2:9092 -o topics.json
```

Each topic records its partition count, replication factor and topic-level config overrides. Add `--all-configs` to include inherited defaults, `--include-internal` for topics such as `__consumer_offsets`, and `--tls` for TLS listeners.

Other `extract` flags: `--no-timestamp` omits `extracted_at` so a snapshot only changes when the schema does, and `--timeout` (default 5m) bounds the run.

## Compare two schema snapshots

```sh
metascan diff old.json new.json
```

```text
5 changes, 2 breaking, 1 risky

shop.customers
  - field name: character varying(100)  [breaking: field-removed]
  - index customers_email_key: unique btree (email)  [risky: unique-index-removed]

shop.orders
  ~ field status: type character varying(20) -> integer  [breaking: field-type-changed]
  + field coupon: text

shop.refunds
  + dataset: table
```

The report ends with advice for each breaking and risky rule. `metascan explain field-removed` prints the full explanation of a rule, and `metascan explain` lists all of them.

Use `--format json` for machine-readable output (`--json` is a shortcut) or `--format markdown` for a pull request. Flags may come before or after the file names.

| `--fail-on` | Exits 1 when there is |
|-------------|-----------------------|
| `breaking` (default) | a breaking change |
| `risky` | a breaking or risky change |
| `any` | any change |
| `none` | never |

It exits 0 otherwise, and 2 on a usage error, an unreadable file or a failed extraction.

### Rules

- **Breaking:** an existing reader or writer can fail.
- **Risky:** clients keep working, but data, ordering or a guarantee can be lost.
- **Safe:** existing readers and writers are not affected.

| Rule | Reported when | Level |
|------|---------------|-------|
| `dataset-removed` | Table, view or topic removed | breaking |
| `dataset-kind-changed` | Table became a view, or similar | breaking |
| `field-removed` | Field removed | breaking |
| `field-type-changed` | Type changed in any way not listed as widened | breaking |
| `field-made-required` | Nullable field became NOT NULL | breaking |
| `required-field-added` | NOT NULL field without a default added to a table | breaking |
| `required-default-dropped` | Default dropped from a NOT NULL field | breaking |
| `primary-key-changed` | Primary key added, removed or changed | breaking |
| `foreign-key-added` | Foreign key added to existing data | breaking |
| `foreign-key-changed` | Foreign key points somewhere else | breaking |
| `unique-index-added` | Unique index added, or its definition changed | breaking |
| `unique-index-removed` | Unique index removed or no longer unique; upserts may need it | risky |
| `topic-partitions-changed` | Partition count changed; keys can move to another partition and lose their order | risky |
| `topic-retention-changed` | `retention.ms` or `retention.bytes` is shorter, or may be because one side uses the broker default | risky |
| `topic-cleanup-policy-changed` | `cleanup.policy` changed, for example `compact` to `delete` | risky |
| `topic-replication-reduced` | Fewer replicas | risky |
| `dataset-added` | Table, view or topic added | safe |
| `field-added` | Nullable field, or field with a default, added | safe |
| `field-type-widened` | Longer `varchar`, `varbinary` or `bit varying`; more `numeric` digits with the same scale; PostgreSQL `varchar` to `text` | safe |
| `field-made-nullable` | NOT NULL field became nullable | safe |
| `field-default-changed` | Default added or changed, or dropped from a nullable field | safe |
| `foreign-key-on-new-field` | Foreign key on nullable fields added in the same change | safe |
| `foreign-key-renamed` | Same foreign key, new name | safe |
| `foreign-key-removed` | Foreign key removed | safe |
| `index-renamed` | Same index, new name | safe |
| `index-changed` | Other index added, removed or changed | safe |
| `topic-replication-changed` | More replicas | safe |
| `topic-config-changed` | Any other topic config change | safe |
| `property-changed` | MySQL engine or collation changed | safe |
| `description-changed` | Comment changed | safe |

Field order is ignored. `integer` to `bigint` counts as breaking, because a client that reads 32-bit integers can overflow. A wider `varchar` can still be too long for a copy of the table in another system, so check your consumers.

### Approve an intended change

List reviewed changes in a file, and they no longer fail the build. They still appear in the report, with your reason.

```json
{
  "version": "1",
  "allow": [
    {
      "rule": "field-removed",
      "dataset": "shop.customers",
      "name": "name",
      "reason": "Split into first_name and last_name; no readers left",
      "expires": "2027-03-31"
    }
  ]
}
```

Name the file as `allow` of the source in `metascan.json`, or pass it to `metascan diff --allow`. You do not have to write the entries by hand: `metascan check --allow-template` and `metascan diff --allow-template` print one for each change that fails. Only the reason is left to fill in, and an entry without a reason is refused.

`rule`, `dataset` and `name` must match the report exactly. Leave `name` out for a change to the dataset itself. A renamed index or key is listed under its old name. `expires` is optional and is the last day the entry applies, in UTC. metascan warns about entries that have expired or match nothing. Remove those: an entry does not record the old and new values, so it would also cover a later change with the same rule and name.

## Detect schema drift in CI

Set up `metascan.json` and a first snapshot as in the [quick start](#quick-start-check-a-database-for-breaking-changes). This GitHub Actions job then applies the migrations to a fresh database and fails a pull request that makes a breaking change:

```yaml
name: schema
on: pull_request

jobs:
  check:
    runs-on: ubuntu-latest
    services:
      postgres:
        image: postgres:17
        env:
          POSTGRES_PASSWORD: postgres
        ports: ["5432:5432"]
        options: >-
          --health-cmd pg_isready --health-interval 5s --health-timeout 5s --health-retries 10
    env:
      DATABASE_URL: postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable
    steps:
      - uses: actions/checkout@v4
      - name: Apply migrations
        run: ./scripts/migrate.sh   # replace with your migration tool
      - uses: invincible2511/metascan@v0.3.0
```

The action prints the report, adds it to the job summary, and fails the job on breaking changes. Use the same database version here as for `metascan check --update`, because versions can spell a type or default differently. Optional inputs: `config`, `base`, `fail-on` and `version`. With `old` and `new` it compares two snapshot files instead, and then also takes `allow`.

**The check compares with the target branch.** If it used the snapshot in the pull request, regenerating that file would hide the breaking change. In a pull request or merge queue the action does this by itself. Elsewhere, use `--base`:

```sh
git fetch origin main
metascan check --base origin/main
```

With `--base`:

- For a branch, the snapshot comes from the commit where yours left it, so newer work on `main` is not reported as removed here. A tag or commit, and `FETCH_HEAD`, is used exactly: `--base v1.4.0` shows what changed since that release.
- The snapshot path comes from `metascan.json` in that commit, so moving the snapshot does not hide a change. If `metascan.json` itself moves, there is nothing to compare with. The report then says so, but the check can pass.
- The check also fails when the snapshot in your branch does not match the live source. Otherwise an unrecorded column could be merged, and nobody would notice when it is removed later. Run `metascan check --update` with every schema change.
- The report warns when `metascan.json` checks less than before: a lower `fail_on`, a source that is gone, or a new `allow_stale_snapshot`. These do not fail the check, and neither does a new entry in the allow file, so review changes to both files.

For a breaking change that is intended, update the snapshot and [approve the change](#approve-an-intended-change) in the same pull request. Both are then visible to reviewers.

## Library usage

```go
package main

import (
	"context"
	"log"
	"os"

	"github.com/invincible2511/metascan"
	"github.com/invincible2511/metascan/diff"
	"github.com/invincible2511/metascan/postgres"
)

func main() {
	ctx := context.Background()

	var src metascan.Connector = &postgres.Connector{DSN: os.Getenv("DATABASE_URL"), Schemas: []string{"public"}}
	current, err := src.Extract(ctx)
	if err != nil {
		log.Fatal(err)
	}

	baseline, err := metascan.ReadFile("schema/snapshot.json")
	if err != nil {
		log.Fatal(err)
	}

	report := diff.Compare(baseline, current)
	if err := report.WriteText(os.Stdout); err != nil {
		log.Fatal(err)
	}
	if report.HasBreaking() {
		os.Exit(1)
	}
}
```

Every connector implements `metascan.Connector`:

```go
type Connector interface {
	Name() string
	Extract(ctx context.Context) (Catalog, error)
}
```

`mysql.Connector{DSN, Databases}` and `kafka.Connector{Brokers, IncludeInternal, AllConfigs, Options}` work the same way. `kafka.Connector.Options` accepts franz-go client options, which is how to configure SASL. A new source only needs to implement the interface.

## JSON model reference

```json
{
  "schema_version": "1",
  "source": { "type": "postgres", "name": "app", "version": "17.2" },
  "extracted_at": "2026-12-06T10:00:00Z",
  "datasets": [
    {
      "namespace": "public",
      "name": "orders",
      "kind": "table",
      "description": "One row per checkout",
      "fields": [
        { "name": "id", "type": "bigint", "nullable": false, "default": "nextval('orders_id_seq'::regclass)", "position": 1 },
        { "name": "total", "type": "numeric(12,2)", "nullable": true, "description": "Gross amount", "position": 2 }
      ],
      "primary_key": ["id"],
      "foreign_keys": [
        { "name": "orders_customer_fk", "columns": ["customer_id"], "referenced_dataset": "public.customers", "referenced_columns": ["id"] }
      ],
      "indexes": [
        { "name": "orders_pkey", "columns": ["id"], "unique": true, "method": "btree" }
      ]
    },
    {
      "name": "payments",
      "kind": "topic",
      "topic": { "partitions": 6, "replication_factor": 3, "configs": { "retention.ms": "604800000" } }
    }
  ]
}
```

| Field | Notes |
|-------|-------|
| `schema_version` | `"1"`. Changes only when existing readers would break; new optional fields are added without a bump. Unknown fields are ignored on read. |
| `source` | `type` is the connector name. `name` is the database (PostgreSQL, MySQL) or cluster ID (Kafka). |
| `extracted_at` | UTC, omitted with `--no-timestamp`. |
| `datasets[].namespace` | PostgreSQL schema or MySQL database; empty for Kafka. A dataset is identified by namespace and name. |
| `datasets[].kind` | `table`, `view`, `materialized_view`, `foreign_table` or `topic`. |
| `fields[].type` | The type as the database spells it, including modifiers (`character varying(100)`, `bigint unsigned`). |
| `fields[].default` | Absent means no default; `""` is an empty-string default. Identity, auto-increment and generated columns describe their generator here, for example `generated always as identity`. |
| `indexes[].columns` | Column names, or expressions for expression indexes. MySQL prefix indexes appear as `name(10)`. |
| `indexes[].predicate` | WHERE clause of a PostgreSQL partial index. |
| `properties` | Source-specific extras, currently MySQL `engine` and `collation`. |

Datasets are sorted by namespace and name, fields by position, keys and indexes by name.

## Limitations

- Sources: PostgreSQL, MySQL and Kafka only. MariaDB is untested and reports defaults differently.
- PostgreSQL partitions are folded into their parent table; check constraints, triggers, sequences, functions, enums and other user-defined types are not extracted (columns of those types show the type name).
- MySQL check constraints, triggers and routines are not extracted.
- Kafka has no record schemas, so topics have no fields. Schema Registry is not supported. The CLI supports plaintext and TLS; SASL is available only through the library (`kafka.Connector.Options`).
- Renamed tables and fields are reported as a removal plus an addition. Renamed indexes and foreign keys are recognised.
- Extraction reads system catalogs, so the role only needs to connect; objects it cannot use are still listed in PostgreSQL.

## FAQ

**How do I detect breaking schema changes before they reach production?**
Commit a snapshot, apply the new migrations to a test database, and run `metascan check`. It exits 1 on breaking changes. See [Detect schema drift in CI](#detect-schema-drift-in-ci).

**Does metascan read or copy table data?**
No. It queries only `pg_catalog`, `information_schema` and the Kafka admin API.

**Why does it use pg_catalog instead of information_schema for PostgreSQL?**
Only pg_catalog exposes full type modifiers, comments, index definitions and partition parents, and information_schema hides objects the role has no privileges on.

**Can I use the JSON as LLM context?**
Yes. The output is compact, sorted and includes column comments, which are usually the most useful context. Filter with `--schema` to keep it small.

**How is this different from pg_dump --schema-only?**
pg_dump produces DDL for one database to recreate it. metascan produces a structured, source-neutral model that is easier to diff, query and feed to other tools, and it covers MySQL and Kafka with the same format.

## Development

```sh
go vet ./...
go test ./...
```

Integration tests start PostgreSQL, MySQL and Kafka with [testcontainers-go](https://golang.testcontainers.org/) when Docker is available and skip otherwise. To run them against existing servers instead, set `METASCAN_TEST_POSTGRES_DSN`, `METASCAN_TEST_MYSQL_DSN` (the user needs CREATE and DROP DATABASE) or `METASCAN_TEST_KAFKA_BROKERS`. They create and drop a `metascan_it` schema or database, so do not point them at a database you care about. The Kafka connector also has a test against franz-go's in-process fake cluster that runs without Docker.

If containers fail with `reaper: ... "Started" matched 0 times` (seen with Docker Desktop on Windows), set `TESTCONTAINERS_RYUK_DISABLED=true`; the tests still remove their containers when they finish.

## License

MIT. See [LICENSE](LICENSE).
