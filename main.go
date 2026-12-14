package main

import (
	"context"
	"log"

	"github.com/example/terraform-provider-postgresql/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
)

var version = "dev"

func main() {
	err := providerserver.Serve(context.Background(), provider.New(version), providerserver.ServeOpts{
		Address: "registry.terraform.io/specifai-net/postgres-record",
	})
	if err != nil {
		log.Fatal(err)
	}
}
