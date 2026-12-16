package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	_ datasource.DataSource              = &RecordsDataSource{}
	_ datasource.DataSourceWithConfigure = &RecordsDataSource{}
)

type RecordsDataSource struct {
	pool *pgxpool.Pool
}

type RecordsDataSourceModel struct {
	ID            types.String  `tfsdk:"id"`
	Schema        types.String  `tfsdk:"schema"`
	Table         types.String  `tfsdk:"table"`
	Condition     types.String  `tfsdk:"condition"`
	ConditionArgs types.List    `tfsdk:"condition_args"`
	Rows          types.Dynamic `tfsdk:"rows"`
}

func NewRecordsDataSource() datasource.DataSource {
	return &RecordsDataSource{}
}

func (d *RecordsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_records"
}

func (d *RecordsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads multiple rows from an existing PostgreSQL table.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "SHA-256 fingerprint of the query inputs.",
			},
			"schema": schema.StringAttribute{
				Required:    true,
				Description: "PostgreSQL schema containing the table, for example public.",
			},
			"table": schema.StringAttribute{
				Required:    true,
				Description: "Existing PostgreSQL table name.",
			},
			"condition": schema.StringAttribute{
				Optional:    true,
				Description: "Optional SQL WHERE expression. Use $1, $2, … placeholders for values supplied in condition_args.",
			},
			"condition_args": schema.ListAttribute{
				Optional:    true,
				ElementType: types.StringType,
				Description: "Ordered list of string arguments bound to the $1, $2, … placeholders in condition.",
			},
			"rows": schema.DynamicAttribute{
				Computed:    true,
				Description: "List of matched rows. Each element is an object whose attributes correspond to table columns.",
			},
		},
	}
}

func (d *RecordsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	pool, err := getPool(req.ProviderData)
	if err != nil {
		resp.Diagnostics.AddError("Unable to configure postgresql_records data source", err.Error())
		return
	}
	d.pool = pool
}

func (d *RecordsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	if d.pool == nil {
		return
	}

	var data RecordsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	qualifiedTable, err := quoteQualified(data.Schema.ValueString(), data.Table.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid table reference", err.Error())
		return
	}

	query := fmt.Sprintf("SELECT to_jsonb(t) FROM %s AS t", qualifiedTable)
	var params []any

	condition := strings.TrimSpace(data.Condition.ValueString())
	if condition != "" {
		if !data.ConditionArgs.IsNull() && !data.ConditionArgs.IsUnknown() {
			elems := data.ConditionArgs.Elements()
			params = make([]any, len(elems))
			for i, el := range elems {
				s, ok := el.(types.String)
				if !ok {
					resp.Diagnostics.AddError("Invalid condition_args", fmt.Sprintf("Element %d is not a string.", i))
					return
				}
				params[i] = s.ValueString()
			}
		}
		query += " WHERE " + condition
	}

	pgRows, err := d.pool.Query(ctx, query, params...)
	if err != nil {
		resp.Diagnostics.AddError("Unable to query PostgreSQL rows", err.Error())
		return
	}
	defer pgRows.Close()

	var rowValues []types.Dynamic
	for pgRows.Next() {
		var raw []byte
		if err := pgRows.Scan(&raw); err != nil {
			resp.Diagnostics.AddError("Unable to scan PostgreSQL row", err.Error())
			return
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		row := make(map[string]any)
		if err := decoder.Decode(&row); err != nil {
			resp.Diagnostics.AddError("Unable to decode PostgreSQL row", err.Error())
			return
		}
		dyn, diags := jsonObjectToDynamic(row)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		rowValues = append(rowValues, dyn)
	}
	if err := pgRows.Err(); err != nil {
		resp.Diagnostics.AddError("Unable to query PostgreSQL rows", err.Error())
		return
	}

	attrValues := make([]attr.Value, len(rowValues))
	attrTypes := make([]attr.Type, len(rowValues))
	for i, dyn := range rowValues {
		attrValues[i] = dyn
		attrTypes[i] = dyn.Type(ctx)
	}
	tuple, diags := types.TupleValue(attrTypes, attrValues)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	data.Rows = types.DynamicValue(tuple)
	data.ID = types.StringValue(recordsID(data.Schema.ValueString(), data.Table.ValueString(), condition, params))
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func recordsID(schemaName, tableName, condition string, args []any) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s", schemaName, tableName, condition)
	for _, a := range args {
		fmt.Fprintf(h, "\x00%v", a)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
