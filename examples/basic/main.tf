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
