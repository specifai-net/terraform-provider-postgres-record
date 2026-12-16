---
page_title: "postgresql_record Resource - postgres-record"
---

# postgresql_record

Manages one row in an existing PostgreSQL table. The `key` object identifies the row; `values` contains the columns managed by Terraform. After every create, update, and refresh the full row is read back from the database and exposed in the computed `row` attribute, giving access to columns with server-side defaults, generated columns, and trigger-set values that are not listed in `values`.

## Example Usage

```hcl
resource "postgresql_record" "application" {
  schema = "public"
  table  = "applications"

  key = {
    id = "my-application"
  }

  values = {
    name     = "My Application"
    enabled  = true
    revision = 3
    settings = {
      owner = "platform"
      tags  = ["terraform", "postgresql"]
    }
  }
}

# Access a column managed by Terraform
output "app_name" {
  value = postgresql_record.application.values.name
}

# Access a column set by a server-side default (not listed in values)
output "created_at" {
  value = postgresql_record.application.row.created_at
}

# Access the database-generated surrogate key
output "surrogate_id" {
  value = postgresql_record.application.row.surrogate_id
}
```

## Argument Reference

- `schema` - (Required) PostgreSQL schema containing the table, for example `public`. Changing this forces replacement.
- `table` - (Required) Existing PostgreSQL table name. Changing this forces replacement.
- `key` - (Required) Non-empty object whose attributes are column names and whose values identify exactly one row. Composite keys are supported. Changing this forces replacement.
- `values` - (Required) Object containing the non-key columns managed by Terraform. Primitive values, lists, and nested objects are supported. A `null` value writes SQL `NULL`. Columns omitted from `values` are not touched by Terraform.

## Attributes Reference

- `id` - Stable JSON string of the form `{"schema":"…","table":"…","key":{…}}` used as the Terraform resource identity and as the import ID.
- `row` - Full row read from the database after every create, update, and refresh. Contains every column returned by `to_jsonb`, including:
  - columns with server-side `DEFAULT` expressions (e.g. `gen_random_uuid()`, `now()`)
  - generated columns (`GENERATED ALWAYS AS`)
  - columns set by triggers
  - columns listed in `key` and `values`

  Attribute access uses dot notation: `postgresql_record.example.row.column_name`.

## The `row` attribute

`row` is populated using `INSERT … RETURNING to_jsonb(…)` on create and `UPDATE … RETURNING to_jsonb(…)` on update, so no extra round-trip to the database is needed. On refresh it is populated from the same `SELECT to_jsonb(t)` query used to reconcile `values`.

Because `row` reflects the actual database state rather than the Terraform configuration, it is the correct place to read columns whose values are determined by PostgreSQL rather than by Terraform. Referencing `row.some_column` in an output or another resource will show `(known after apply)` in the plan and be populated once apply completes.

`row` is marked `UseStateForUnknown`, so Terraform will not show a diff for it on plans where `values` has not changed.

## Import

```shell
terraform import postgresql_record.example \
  '{"schema":"public","table":"applications","key":{"id":"my-application"}}'
```

After import, run `terraform plan` and add a matching `postgresql_record` configuration block. The `row` attribute is populated on the first refresh following import.

## Lifecycle notes

- `terraform destroy` deletes the database row.
- Changing `schema`, `table`, or `key` forces replacement (delete + insert).
- Only columns listed in `values` are managed. Removing a column from `values` stops managing it; it does not clear the database column.
- Columns omitted from both `key` and `values` are never written by Terraform. PostgreSQL defaults and generated columns can be left to the database and read back via `row`.
- A generated or trigger-assigned primary key cannot be used as `key` because the key must be known before the insert.
