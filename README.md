# terraform-provider-postgres-record

A small Terraform provider for managing **one row in an existing PostgreSQL table** as a Terraform resource.

> This is a provider project template, not a provider already published in the Terraform Registry. The address `example/postgresql` is a placeholder namespace; change it before publishing.

## Resource

The provider exposes `postgresql_record` with the following lifecycle:

| Terraform operation | PostgreSQL operation |
|---|---|
| `Create` | `INSERT` |
| Refresh / `Read` | `SELECT to_jsonb(row)` and refresh tracked columns |
| `Update` | `UPDATE` |
| `Delete` | `DELETE` |
| Import | Load an existing row using a JSON identity |

`key` identifies exactly one row. It may contain one key column or a composite key. It should correspond to a primary key or a unique constraint/index. `values` contains the columns managed by Terraform; key columns must not be repeated there.

The provider introspects column types using PostgreSQL system catalogs. It sends parameterized SQL values as text and casts each parameter to the actual column type reported by PostgreSQL. This supports common PostgreSQL scalar types (including integers, numeric, booleans, text, UUID, date/time, and enums), JSON/JSONB columns, and basic one-dimensional arrays. Nested Terraform objects/lists should be used with `json`/`jsonb` columns. For PostgreSQL arrays, use a Terraform list/tuple/set of scalar values.

## Requirements

- Terraform CLI 1.5 or later (for the example workflow; ordinary resources need less).
- Go 1.25 or later.
- PostgreSQL with an existing table.
- A PostgreSQL role with `SELECT`, `INSERT`, `UPDATE`, and `DELETE` privileges on the target table, plus enough catalog access to inspect table columns.

## Build

```shell
go mod tidy
go test ./...
go build -o build/terraform-provider-postgres-record .
```

The module currently pins Terraform Plugin Framework `v1.19.0` and pgx `v5.13.0`.

## Local development override

Build the executable, then create a Terraform CLI config file (commonly `~/.terraformrc`) and point it to the absolute `build` directory:

```hcl
provider_installation {
  dev_overrides {
    "specifai-net/postgres-record" = "/absolute/path/to/terraform-provider-postgresql/build"
  }
  direct {}
}
```

Use the example under `examples/basic`:

```shell
export TF_VAR_postgres_connection_string='postgresql://tf_user:secret@localhost:5432/app?sslmode=disable'
terraform init
terraform plan
terraform apply
```

With a `dev_overrides` block, Terraform may print a warning that the provider development override skips normal provider installation/version selection. That is expected for local development.

## Example table

```sql
CREATE TABLE public.applications (
  id       text PRIMARY KEY,
  name     text NOT NULL,
  enabled  boolean NOT NULL,
  revision integer NOT NULL,
  settings jsonb NOT NULL DEFAULT '{}'::jsonb
);
```

## Example Terraform configuration

```hcl
terraform {
  required_providers {
    postgresql = {
      source = "specifai-net/postgres-record"
    }
  }
}

variable "postgres_connection_string" {
  type      = string
  sensitive = true
}

provider "postgresql" {
  connection_string = var.postgres_connection_string
}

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
```

The `settings` column in this example is `jsonb`; the resource encodes nested Terraform objects and lists as JSON. If the table has a native PostgreSQL array column, provide a Terraform list/tuple/set of scalar elements instead.

## Import an existing row

The import ID is a JSON object with `schema`, `table`, and `key` fields. Values in `key` must use JSON types that match the corresponding PostgreSQL column values.

```shell
terraform import postgresql_record.application \
  '{"schema":"public","table":"applications","key":{"id":"my-application"}}'
```

After import, run `terraform plan` and add a matching `postgresql_record` configuration. During the first refresh the provider reads every non-key column into state; the configuration then establishes which columns Terraform manages.

## Important lifecycle and ownership notes

- `terraform destroy` **deletes the database row**. Do not use this resource for records that must outlive Terraform state unless that behavior is acceptable.
- Changing `schema`, `table`, or `key` forces replacement. Replacement means deleting the old row and creating a new one.
- Only columns listed under `values` are managed. Removing a field from `values` stops managing that column; it does not clear the database column.
- Columns omitted from both `key` and `values` are not modified. PostgreSQL defaults and generated columns can therefore be left to the database, but a generated key cannot be used as `key` by this initial implementation because the key must be known before insert.
- The key must identify exactly one row. A non-unique key can cause ambiguous reads or deletes.
- The resource does not create or alter tables, indexes, constraints, or column definitions.
- `connection_string` is marked sensitive, but database values stored in Terraform state are not automatically secret. Do not put secrets in `values` unless the Terraform state backend is protected accordingly.
- `to_jsonb(row)` is used when refreshing row state. If your table contains custom PostgreSQL types that cannot be represented as JSON, this implementation may need a type-specific reader.

## Security

The SQL identifiers are double-quoted and escaped, and values are sent as parameters. Do not grant the provider role table ownership or broad database privileges unless operationally required. Use a dedicated role scoped to the target table.

## Project layout

```text
.
├── main.go
├── internal/provider/provider.go
├── internal/provider/record_resource.go
├── internal/provider/record_resource_test.go
└── examples/basic/
```

## Publishing

Before publishing, replace `example/postgresql` and the Go module path with your organization/repository namespace, add a release process and signed provider packages, and test against the PostgreSQL versions and types you use. This starter is deliberately focused on row CRUD rather than database schema migrations.
