package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	_ datasource.DataSource              = &RecordDataSource{}
	_ datasource.DataSourceWithConfigure = &RecordDataSource{}
)

type RecordDataSource struct {
	pool *pgxpool.Pool
}

type RecordDataSourceModel struct {
	ID     types.String  `tfsdk:"id"`
	Schema types.String  `tfsdk:"schema"`
	Table  types.String  `tfsdk:"table"`
	Key    types.Dynamic `tfsdk:"key"`
	Values types.Dynamic `tfsdk:"values"`
}

func NewRecordDataSource() datasource.DataSource {
	return &RecordDataSource{}
}

func (d *RecordDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_record"
}

func (d *RecordDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads one row from an existing PostgreSQL table.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Stable JSON identity containing schema, table, and key.",
			},
			"schema": schema.StringAttribute{
				Required:    true,
				Description: "PostgreSQL schema containing the table, for example public.",
			},
			"table": schema.StringAttribute{
				Required:    true,
				Description: "Existing PostgreSQL table name.",
			},
			"key": schema.DynamicAttribute{
				Required:    true,
				Description: "Non-empty object containing the key columns and values that identify exactly one row.",
			},
			"values": schema.DynamicAttribute{
				Computed:    true,
				Description: "All non-key columns of the matched row.",
			},
		},
	}
}

func (d *RecordDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	pool, err := getPool(req.ProviderData)
	if err != nil {
		resp.Diagnostics.AddError("Unable to configure postgresql_record data source", err.Error())
		return
	}
	d.pool = pool
}

func (d *RecordDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.pool == nil {
		return
	}

	var data RecordDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	keyFields, err := dynamicObjectFields(data.Key, "key")
	if err != nil {
		resp.Diagnostics.AddError("Invalid key", err.Error())
		return
	}
	if len(keyFields) == 0 {
		resp.Diagnostics.AddError("Invalid key", "The key object must not be empty.")
		return
	}

	qualifiedTable, err := quoteQualified(data.Schema.ValueString(), data.Table.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid table reference", err.Error())
		return
	}
	columnTypes, err := loadColumnTypes(ctx, d.pool, data.Schema.ValueString(), data.Table.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to inspect PostgreSQL table", err.Error())
		return
	}
	whereSQL, params, err := buildWhereClause(keyFields, 0, columnTypes)
	if err != nil {
		resp.Diagnostics.AddError("Invalid key", err.Error())
		return
	}

	query := fmt.Sprintf("SELECT to_jsonb(t) FROM %s AS t WHERE %s LIMIT 2", qualifiedTable, whereSQL)
	rows, err := d.pool.Query(ctx, query, params...)
	if err != nil {
		resp.Diagnostics.AddError("Unable to query PostgreSQL row", err.Error())
		return
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			resp.Diagnostics.AddError("Unable to query PostgreSQL row", err.Error())
			return
		}
		resp.Diagnostics.AddError("Row not found", fmt.Sprintf("No row matched the key in %s.%s.", data.Schema.ValueString(), data.Table.ValueString()))
		return
	}
	var raw []byte
	if err := rows.Scan(&raw); err != nil {
		resp.Diagnostics.AddError("Unable to scan PostgreSQL row", err.Error())
		return
	}
	if rows.Next() {
		resp.Diagnostics.AddError("Non-unique key", fmt.Sprintf("The key matched more than one row in %s.%s; use a primary key or unique key.", data.Schema.ValueString(), data.Table.ValueString()))
		return
	}
	if err := rows.Err(); err != nil {
		resp.Diagnostics.AddError("Unable to query PostgreSQL row", err.Error())
		return
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	row := make(map[string]any)
	if err := decoder.Decode(&row); err != nil {
		resp.Diagnostics.AddError("Unable to decode PostgreSQL row", err.Error())
		return
	}

	selected := make(map[string]any, len(row)-len(keyFields))
	for name, value := range row {
		if _, isKey := keyFields[name]; !isKey {
			selected[name] = value
		}
	}

	values, diags := jsonObjectToDynamic(selected)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	id, err := canonicalID(data.Schema.ValueString(), data.Table.ValueString(), keyFields)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create resource identity", err.Error())
		return
	}

	data.ID = types.StringValue(id)
	data.Values = values
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func loadColumnTypes(ctx context.Context, pool *pgxpool.Pool, schemaName, tableName string) (map[string]string, error) {
	const query = `
SELECT a.attname, pg_catalog.format_type(a.atttypid, a.atttypmod)
FROM pg_catalog.pg_attribute AS a
JOIN pg_catalog.pg_class AS c ON c.oid = a.attrelid
JOIN pg_catalog.pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relname = $2
  AND c.relkind IN ('r', 'p', 'f')
  AND a.attnum > 0
  AND NOT a.attisdropped
ORDER BY a.attnum`
	rows, err := pool.Query(ctx, query, schemaName, tableName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columnTypes := make(map[string]string)
	for rows.Next() {
		var name, dataType string
		if err := rows.Scan(&name, &dataType); err != nil {
			return nil, err
		}
		columnTypes[name] = dataType
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(columnTypes) == 0 {
		return nil, fmt.Errorf("table %s.%s was not found or has no visible columns", schemaName, tableName)
	}
	return columnTypes, nil
}
