---
page_title: "postgresql_record Data Source - postgres-record"
description: |-
  Reads one row from an existing PostgreSQL table by key.
---

# postgresql_record (Data Source)

Reads one row from an existing PostgreSQL table. The `key` object identifies exactly one row using a primary key or unique constraint. All non-key columns are returned in `values`.

Use this data source when you need to read a row that is not managed by Terraform, or to reference values from a row managed by a separate Terraform configuration.

## Example Usage

```hcl
data "postgresql_record" "app" {
  schema = "public"
  table  = "applications"

  key = {
    id = "my-application"
  }
}

output "app_name" {
  value = data.postgresql_record.app.values.name
}
```

### Composite key

```hcl
data "postgresql_record" "membership" {
  schema = "public"
  table  = "memberships"

  key = {
    org_id  = "acme"
    user_id = "42"
  }
}
```

## Argument Reference

- `schema` - (Required) PostgreSQL schema containing the table, for example `public`.
- `table` - (Required) Existing PostgreSQL table name.
- `key` - (Required) Non-empty object whose attributes are column names and whose values identify exactly one row. Supports single and composite keys.

## Attributes Reference

- `id` - Stable JSON string of the form `{"schema":"…","table":"…","key":{…}}` that uniquely identifies the row.
- `values` - Object containing all non-key columns of the matched row. Attribute types are inferred from the JSON representation returned by `to_jsonb`.

## Key Design Decisions

### Key-based lookup via `to_jsonb`

The data source issues `SELECT to_jsonb(t) FROM <table> AS t WHERE <key conditions> LIMIT 2`. Reading the whole row as a single JSONB value avoids constructing a dynamic column list and works with any column set without schema changes to the provider.

### Exactly-one-row enforcement

The query fetches up to two rows. If zero rows match, the data source returns an error rather than silently producing null values — a missing row is almost always a configuration mistake. If two or more rows match, the data source also errors, because a non-unique key would make the result non-deterministic.

### Key columns excluded from `values`

Key columns are not repeated in `values`. This mirrors the `postgresql_record` resource convention and prevents accidental duplication when the caller uses both `key` and `values` attributes.

### Parameterized key conditions

Key values are sent as `($N::text)::<column_type>` parameters. The column type is resolved by querying `pg_catalog.pg_attribute` before executing the SELECT. This provides the same type-safe casting used by the resource, supporting integers, booleans, UUIDs, enums, and other scalar types without special-casing each one.

### No caching of column types

Column types are fetched on every read. This keeps the implementation stateless and ensures the data source automatically adapts if a column type is altered between Terraform runs.
