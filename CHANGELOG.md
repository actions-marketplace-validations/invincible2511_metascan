# Changelog

## 0.3.0 (2026-12-30)

### Added

- `metascan check` compares live sources with their committed snapshots in one step, and `metascan check --update` writes the snapshots. `metascan.json` lists the sources; one file can hold several databases and Kafka clusters.
- `--base origin/main` compares with the snapshot on the target branch, so regenerating or moving the snapshot in a pull request does not hide a breaking change. It also fails when the snapshot in the branch is out of date. A weaker `metascan.json`, for example with a lower `fail_on` or without a source, gives a warning only. The GitHub Action uses it by itself in pull requests and merge queues.
- Advice in the text and Markdown reports on how to make each breaking or risky change safely, and `metascan explain` for the details of a rule.
- `--allow-template` for `check` and `diff` prints ready allow entries for the changes that fail.
- Connection errors say what to do next, and a connection string that cannot be parsed is never printed.

### Changed

- A `jdbc:` URL for PostgreSQL is refused. Before, it was ignored and metascan connected to localhost.
- The GitHub Action runs `metascan check` when `old` and `new` are left out.
- `extract` fails when a schema or database named with `--schema` does not exist. Before, it wrote a snapshot without it, which looked as if all its tables had been removed.

## 0.2.0 (2026-12-29)

### Added

- A third level, **risky**, for changes that keep clients working but can lose data, ordering or a guarantee, and `--fail-on risky`.
- A stable rule ID and a severity on every change, in text and JSON output.
- `--allow` for a file of approved exceptions with a reason and an optional expiry date.
- `--format markdown`, a GitHub Action, and binaries for Linux, macOS and Windows.

### Changed

- Longer `varchar`, `varbinary` and `bit varying`, more `numeric` digits with the same scale, and PostgreSQL `varchar` to `text` are no longer breaking.
- A renamed foreign key or index is reported once, as a rename, and is safe.
- A foreign key on nullable fields added in the same change is safe.
- Risky instead of not breaking: a changed partition count, fewer replicas, shorter topic retention, a changed cleanup policy, and a removed unique index.
- Text output names the rule, for example `[breaking: field-removed]`.

## 0.1.0 (2026-12-06)

- Extract PostgreSQL, MySQL and Kafka metadata to JSON, and compare snapshots.
