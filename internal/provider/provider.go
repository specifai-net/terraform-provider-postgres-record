package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jackc/pgx/v5/pgxpool"
)

var _ provider.Provider = &PostgreSQLProvider{}

type PostgreSQLProvider struct {
	version string
}

type PostgreSQLProviderModel struct {
	ConnectionString types.String `tfsdk:"connection_string"`
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &PostgreSQLProvider{version: version}
	}
}

func (p *PostgreSQLProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "postgresql"
	resp.Version = p.version
}

func (p *PostgreSQLProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"connection_string": schema.StringAttribute{
				Required:    true,
				Sensitive:   true,
				Description: "PostgreSQL connection URI or keyword/value connection string. Prefer supplying it through a sensitive Terraform variable.",
			},
		},
		Description: "Provider for managing individual rows in existing PostgreSQL tables.",
	}
}

func (p *PostgreSQLProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config PostgreSQLProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if config.ConnectionString.IsNull() || config.ConnectionString.IsUnknown() || config.ConnectionString.ValueString() == "" {
		resp.Diagnostics.AddError(
			"Missing PostgreSQL connection string",
			"Set provider.connection_string to a PostgreSQL connection URI, for example postgresql://user:password@localhost:5432/app?sslmode=disable.",
		)
		return
	}

	pool, err := pgxpool.New(ctx, config.ConnectionString.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to create PostgreSQL connection pool", err.Error())
		return
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		resp.Diagnostics.AddError("Unable to connect to PostgreSQL", err.Error())
		return
	}

	resp.ResourceData = pool
	resp.DataSourceData = pool
}

func (p *PostgreSQLProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewRecordResource,
	}
}

func (p *PostgreSQLProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewRecordDataSource,
		NewRecordsDataSource,
	}
}

func getPool(data any) (*pgxpool.Pool, error) {
	pool, ok := data.(*pgxpool.Pool)
	if !ok || pool == nil {
		return nil, fmt.Errorf("provider was not configured with a PostgreSQL connection pool")
	}
	return pool, nil
}
