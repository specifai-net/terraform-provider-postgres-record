---
page_title: "postgresql_records Data Source - postgres-record"
description: |-
  Reads multiple rows from an existing PostgreSQL table with an optional filter condition.
---

# postgresql_records (Data Source)

Reads zero or more rows from an existing PostgreSQL table. An optional `condition` attribute accepts a SQL `WHERE` expression with `$1`, `$2`, … placeholders; values for those placeholders are supplied separately in `condition_args`. When `condition` is omitted, all rows are returned.

Each matched row is exposed as a dynamic object in the `rows` list, with one attribute per table column.

## Example Usage

### All rows

```hcl
data "postgresql_records" "all_apps" {
  schema = "public"
  table  = "applications"
}

output "all_app_ids" {
  value = [for row in data.postgresql_records.all_apps.rows : row.id]
}
```

### Filtered rows

```hcl
data "postgresql_records" "enabled_apps" {
  schema         = "public"
  table          = "applications"
  condition      = "enabled = ($1::text)::boolean"
  condition_args = ["true"]
}

output "enabled_app_names" {
  value = [for row in data.postgresql_records.enabled_apps.rows : row.name]
}
```

### Multiple condition arguments

```hcl
data "postgresql_records" "recent_revisions" {
  schema         = "public"
  table          = "applications"
  condition      = "revision >= ($1::text)::integer AND enabled = ($2::text)::boolean"
  condition_args = ["3", "true"]
}
```

## Argument Reference

- `schema` - (Required) PostgreSQL schema containing the table, for example `public`.
- `table` - (Required) Existing PostgreSQL table name.
- `condition` - (Optional) SQL `WHERE` expression. Use `$1`, `$2`, … placeholders for values that should be bound from `condition_args`. Omit to return all rows.
- `condition_args` - (Optional) Ordered list of string values bound to the `$1`, `$2`, … placeholders in `condition`. Must be omitted or empty when `condition` is not set.

## Attributes Reference

- `id` - SHA-256 fingerprint of `schema`, `table`, `condition`, and `condition_args`. Changes whenever the query inputs change, causing Terraform to re-read the data source.
- `rows` - List of matched rows. Each element is a dynamic object whose attributes correspond to table columns. Column values are typed according to their JSON representation from `to_jsonb`.

## Key Design Decisions

### Parameterized conditions, not interpolated SQL

`condition` is a SQL fragment supplied verbatim to the server; values are never interpolated into it. Instead, `condition_args` are bound as positional parameters (`$1`, `$2`, …). This eliminates SQL injection regardless of what values the caller provides.

The caller is responsible for casting placeholders to the correct PostgreSQL type within the expression (e.g. `($1::text)::integer`). This is intentional: the provider does not know which columns are referenced in an arbitrary WHERE expression, so it cannot resolve types automatically the way it does for key-based lookups.

### No row-count enforcement

Unlike `postgresql_record`, this data source does not error on zero or many rows. Returning an empty list is valid — the caller can use `length(rows) == 0` to detect absence. This makes the data source suitable for listing, filtering, and aggregation use cases.

### `rows` is `list(dynamic)`

Each row is a `dynamic` value rather than a statically typed object. PostgreSQL tables have varying column sets that are not known at schema definition time. Using `dynamic` allows the provider to return whatever columns `to_jsonb` produces without requiring the caller to declare a schema.

The trade-off is that attribute access on `dynamic` values (e.g. `row.name`) requires Terraform 1.3 or later and may produce less helpful plan output than a statically typed list.

### SHA-256 identity

The `id` is a deterministic hash of the query inputs rather than a database-generated value. This means the `id` changes whenever `schema`, `table`, `condition`, or `condition_args` change, which correctly signals to Terraform that the data source must be re-read. It also avoids a round-trip to the database just to compute an identity.

### `to_jsonb` row serialization

All columns are read in a single `SELECT to_jsonb(t)` rather than listing columns individually. This avoids the need to construct a dynamic column list and handles tables with any number of columns, including those added after the provider was deployed. The JSON representation is then decoded into Terraform `attr.Value` types using the same conversion path as `postgresql_record`.
