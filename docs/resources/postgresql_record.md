---
page_title: "postgresql_record Resource - postgres-record"
---

# postgresql_record

Manages one row in an existing PostgreSQL table.

## Example Usage

(paste your example HCL here)

## Argument Reference

- `schema` - (Required) PostgreSQL schema name.
- `table` - (Required) Table name.
- `key` - (Required) Object identifying the row. Forces replacement if changed.
- `values` - (Required) Object of non-key columns to manage.

## Import

```shell
terraform import postgresql_record.example \
  '{"schema":"public","table":"applications","key":{"id":"my-app"}}'
