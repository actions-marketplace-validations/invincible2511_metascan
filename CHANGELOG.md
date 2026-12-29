# Changelog

## 0.2.0 (unreleased)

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
