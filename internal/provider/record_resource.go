package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/dynamicplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	_ resource.Resource                = &RecordResource{}
	_ resource.ResourceWithConfigure   = &RecordResource{}
	_ resource.ResourceWithImportState = &RecordResource{}
)

type RecordResource struct {
	pool *pgxpool.Pool
}

type RecordResourceModel struct {
	ID     types.String  `tfsdk:"id"`
	Schema types.String  `tfsdk:"schema"`
	Table  types.String  `tfsdk:"table"`
	Key    types.Dynamic `tfsdk:"key"`
	Values types.Dynamic `tfsdk:"values"`
	Row    types.Dynamic `tfsdk:"row"`
}

type importIdentifier struct {
	Schema string                     `json:"schema"`
	Table  string                     `json:"table"`
	Key    map[string]json.RawMessage `json:"key"`
}

func NewRecordResource() resource.Resource {
	return &RecordResource{}
}

func (r *RecordResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_record"
}

func (r *RecordResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages one row in an existing PostgreSQL table. The key object identifies the row; values contains the columns managed by Terraform.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Stable JSON identity containing schema, table, and key. Used by terraform import.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"schema": schema.StringAttribute{
				Required:    true,
				Description: "PostgreSQL schema containing the table, for example public.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"table": schema.StringAttribute{
				Required:    true,
				Description: "Existing PostgreSQL table name.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"key": schema.DynamicAttribute{
				Required:    true,
				Description: "Non-empty object containing the primary/unique key columns and values. Composite keys are supported. Changing the key forces replacement.",
				PlanModifiers: []planmodifier.Dynamic{
					dynamicplanmodifier.RequiresReplace(),
				},
			},
			"values": schema.DynamicAttribute{
				Required:    true,
				Description: "Object containing the non-key columns managed by Terraform. Primitive values, lists, and objects are supported. A null value writes SQL NULL.",
			},
			"row": schema.DynamicAttribute{
				Computed:    true,
				Description: "Full row read from the database after every create, update, and refresh. Includes columns with server-side defaults that are not listed in values.",
				PlanModifiers: []planmodifier.Dynamic{
					dynamicplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *RecordResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	pool, err := getPool(req.ProviderData)
	if err != nil {
		resp.Diagnostics.AddError("Unable to configure postgresql_record", err.Error())
		return
	}
	r.pool = pool
}

func (r *RecordResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.pool == nil {
		resp.Diagnostics.AddError("Unconfigured PostgreSQL provider", "The provider has no database connection pool.")
		return
	}

	var data RecordResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	keyFields, err := dynamicObjectFields(data.Key, "key")
	if err != nil {
		resp.Diagnostics.AddError("Invalid key", err.Error())
		return
	}
	valueFields, err := dynamicObjectFields(data.Values, "values")
	if err != nil {
		resp.Diagnostics.AddError("Invalid values", err.Error())
		return
	}
	if err := validateRecordFields(data.Schema.ValueString(), data.Table.ValueString(), keyFields, valueFields); err != nil {
		resp.Diagnostics.AddError("Invalid postgresql_record configuration", err.Error())
		return
	}

	columnTypes, err := r.loadColumnTypes(ctx, data.Schema.ValueString(), data.Table.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to inspect PostgreSQL table", err.Error())
		return
	}
	columns := make([]string, 0, len(keyFields)+len(valueFields))
	params := make([]any, 0, len(keyFields)+len(valueFields))
	for _, name := range sortedKeys(keyFields) {
		columnType, ok := columnTypes[name]
		if !ok {
			resp.Diagnostics.AddError("Unknown key column", fmt.Sprintf("Column %q does not exist in %s.%s.", name, data.Schema.ValueString(), data.Table.ValueString()))
			return
		}
		columns = append(columns, name)
		value, err := terraformValueToSQLParam(keyFields[name], columnType)
		if err != nil {
			resp.Diagnostics.AddError("Invalid key value", fmt.Sprintf("Column %q (%s): %s", name, columnType, err))
			return
		}
		if value == nil {
			resp.Diagnostics.AddError("Invalid key value", fmt.Sprintf("Key column %q cannot be null.", name))
			return
		}
		params = append(params, value)
	}
	for _, name := range sortedKeys(valueFields) {
		columnType, ok := columnTypes[name]
		if !ok {
			resp.Diagnostics.AddError("Unknown value column", fmt.Sprintf("Column %q does not exist in %s.%s.", name, data.Schema.ValueString(), data.Table.ValueString()))
			return
		}
		columns = append(columns, name)
		value, err := terraformValueToSQLParam(valueFields[name], columnType)
		if err != nil {
			resp.Diagnostics.AddError("Invalid value", fmt.Sprintf("Column %q (%s): %s", name, columnType, err))
			return
		}
		params = append(params, value)
	}

	quotedColumns := make([]string, len(columns))
	placeholders := make([]string, len(columns))
	for i, column := range columns {
		quotedColumns[i], _ = quoteIdentifier(column) // validated above
		placeholders[i] = fmt.Sprintf("($%d::text)::%s", i+1, columnTypes[column])
	}
	qualifiedTable, _ := quoteQualified(data.Schema.ValueString(), data.Table.ValueString())
	query := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING to_jsonb(%s.*)", qualifiedTable, strings.Join(quotedColumns, ", "), strings.Join(placeholders, ", "), qualifiedTable)

	var raw []byte
	if err := r.pool.QueryRow(ctx, query, params...).Scan(&raw); err != nil {
		resp.Diagnostics.AddError("Unable to insert PostgreSQL row", err.Error())
		return
	}

	id, err := canonicalID(data.Schema.ValueString(), data.Table.ValueString(), keyFields)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create resource identity", err.Error())
		return
	}
	row, diags := decodeRowJSON(raw)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	data.ID = types.StringValue(id)
	data.Row = row
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *RecordResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.pool == nil {
		resp.Diagnostics.AddError("Unconfigured PostgreSQL provider", "The provider has no database connection pool.")
		return
	}

	var data RecordResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	keyFields, err := dynamicObjectFields(data.Key, "key")
	if err != nil {
		resp.Diagnostics.AddError("Invalid key in Terraform state", err.Error())
		return
	}
	if len(keyFields) == 0 {
		resp.Diagnostics.AddError("Invalid key in Terraform state", "The key object must not be empty.")
		return
	}

	row, found, err := r.fetchRow(ctx, data.Schema.ValueString(), data.Table.ValueString(), keyFields)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read PostgreSQL row", err.Error())
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	currentValueFields, err := dynamicObjectFieldsAllowEmpty(data.Values)
	if err != nil {
		resp.Diagnostics.AddError("Invalid values in Terraform state", err.Error())
		return
	}
	selected := make(map[string]any)
	if len(currentValueFields) == 0 {
		// An empty values object is used by ImportState. Populate all non-key columns
		// so Terraform can subsequently reconcile the imported row with configuration.
		for name, value := range row {
			if _, isKey := keyFields[name]; !isKey {
				selected[name] = value
			}
		}
	} else {
		for name := range currentValueFields {
			if value, ok := row[name]; ok {
				selected[name] = value
			} else {
				resp.Diagnostics.AddError("Column not found in PostgreSQL row", fmt.Sprintf("Column %q is not present in %s.%s.", name, data.Schema.ValueString(), data.Table.ValueString()))
				return
			}
		}
	}

	newValues, diags := jsonObjectToDynamic(selected)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	fullRow, diags := jsonObjectToDynamic(row)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	data.Values = newValues
	data.Row = fullRow
	if data.ID.IsNull() || data.ID.IsUnknown() || data.ID.ValueString() == "" {
		id, err := canonicalID(data.Schema.ValueString(), data.Table.ValueString(), keyFields)
		if err != nil {
			resp.Diagnostics.AddError("Unable to refresh resource identity", err.Error())
			return
		}
		data.ID = types.StringValue(id)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *RecordResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.pool == nil {
		resp.Diagnostics.AddError("Unconfigured PostgreSQL provider", "The provider has no database connection pool.")
		return
	}

	var data RecordResourceModel
	var prior RecordResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	keyFields, err := dynamicObjectFields(data.Key, "key")
	if err != nil {
		resp.Diagnostics.AddError("Invalid key", err.Error())
		return
	}
	valueFields, err := dynamicObjectFields(data.Values, "values")
	if err != nil {
		resp.Diagnostics.AddError("Invalid values", err.Error())
		return
	}
	if err := validateRecordFields(data.Schema.ValueString(), data.Table.ValueString(), keyFields, valueFields); err != nil {
		resp.Diagnostics.AddError("Invalid postgresql_record configuration", err.Error())
		return
	}

	if len(valueFields) > 0 {
		columnTypes, err := r.loadColumnTypes(ctx, data.Schema.ValueString(), data.Table.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Unable to inspect PostgreSQL table", err.Error())
			return
		}
		setParts := make([]string, 0, len(valueFields))
		params := make([]any, 0, len(valueFields)+len(keyFields))
		for _, name := range sortedKeys(valueFields) {
			quotedName, _ := quoteIdentifier(name)
			columnType, ok := columnTypes[name]
			if !ok {
				resp.Diagnostics.AddError("Unknown value column", fmt.Sprintf("Column %q does not exist in %s.%s.", name, data.Schema.ValueString(), data.Table.ValueString()))
				return
			}
			value, err := terraformValueToSQLParam(valueFields[name], columnType)
			if err != nil {
				resp.Diagnostics.AddError("Invalid value", fmt.Sprintf("Column %q (%s): %s", name, columnType, err))
				return
			}
			params = append(params, value)
			setParts = append(setParts, fmt.Sprintf("%s = ($%d::text)::%s", quotedName, len(params), columnType))
		}

		whereSQL, whereParams, err := buildWhereClause(keyFields, len(params), columnTypes)
		if err != nil {
			resp.Diagnostics.AddError("Invalid key", err.Error())
			return
		}
		params = append(params, whereParams...)
		qualifiedTable, _ := quoteQualified(data.Schema.ValueString(), data.Table.ValueString())
		query := fmt.Sprintf("UPDATE %s SET %s WHERE %s RETURNING to_jsonb(%s.*)", qualifiedTable, strings.Join(setParts, ", "), whereSQL, qualifiedTable)
		var raw []byte
		if err := r.pool.QueryRow(ctx, query, params...).Scan(&raw); err != nil {
			if err.Error() == "no rows in result set" {
				resp.Diagnostics.AddError("PostgreSQL row not found", "The row disappeared before Terraform could update it.")
			} else {
				resp.Diagnostics.AddError("Unable to update PostgreSQL row", err.Error())
			}
			return
		}
		row, diags := decodeRowJSON(raw)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		data.Row = row
	} else {
		data.Row = prior.Row
	}

	data.ID = prior.ID
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *RecordResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.pool == nil {
		resp.Diagnostics.AddError("Unconfigured PostgreSQL provider", "The provider has no database connection pool.")
		return
	}

	var data RecordResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	keyFields, err := dynamicObjectFields(data.Key, "key")
	if err != nil {
		resp.Diagnostics.AddError("Invalid key", err.Error())
		return
	}
	columnTypes, err := r.loadColumnTypes(ctx, data.Schema.ValueString(), data.Table.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to inspect PostgreSQL table", err.Error())
		return
	}
	whereSQL, params, err := buildWhereClause(keyFields, 0, columnTypes)
	if err != nil {
		resp.Diagnostics.AddError("Invalid key", err.Error())
		return
	}
	qualifiedTable, err := quoteQualified(data.Schema.ValueString(), data.Table.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid table reference", err.Error())
		return
	}
	if _, err := r.pool.Exec(ctx, fmt.Sprintf("DELETE FROM %s WHERE %s", qualifiedTable, whereSQL), params...); err != nil {
		resp.Diagnostics.AddError("Unable to delete PostgreSQL row", err.Error())
	}
}

func (r *RecordResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var identifier importIdentifier
	decoder := json.NewDecoder(strings.NewReader(req.ID))
	decoder.UseNumber()
	if err := decoder.Decode(&identifier); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", "Expected JSON in the form {\"schema\":\"public\",\"table\":\"applications\",\"key\":{\"id\":\"my-app\"}}. "+err.Error())
		return
	}
	if identifier.Schema == "" || identifier.Table == "" || len(identifier.Key) == 0 {
		resp.Diagnostics.AddError("Invalid import ID", "The import ID must contain non-empty schema, table, and key fields.")
		return
	}

	keyFields := make(map[string]attr.Value, len(identifier.Key))
	for name, raw := range identifier.Key {
		if name == "" {
			resp.Diagnostics.AddError("Invalid import ID", "Key column names must not be empty.")
			return
		}
		value, err := rawJSONToAttr(raw)
		if err != nil {
			resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Cannot parse key column %q: %s", name, err))
			return
		}
		if value.IsNull() {
			resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Key column %q cannot be null.", name))
			return
		}
		keyFields[name] = value
	}

	key, diags := fieldsToDynamicObject(keyFields)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Read() recognizes this empty object as an import marker and fills all
	// non-key columns from the database.
	emptyValues, emptyDiags := fieldsToDynamicObject(map[string]attr.Value{})
	resp.Diagnostics.Append(emptyDiags...)
	if resp.Diagnostics.HasError() {
		return
	}

	data := RecordResourceModel{
		ID:     types.StringValue(req.ID),
		Schema: types.StringValue(identifier.Schema),
		Table:  types.StringValue(identifier.Table),
		Key:    key,
		Values: emptyValues,
		Row:    types.DynamicNull(),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func decodeRowJSON(raw []byte) (types.Dynamic, diag.Diagnostics) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	row := make(map[string]any)
	if err := decoder.Decode(&row); err != nil {
		var diags diag.Diagnostics
		diags.AddError("Unable to decode PostgreSQL row", err.Error())
		return types.DynamicNull(), diags
	}
	return jsonObjectToDynamic(row)
}

func (r *RecordResource) fetchRow(ctx context.Context, schemaName, tableName string, keyFields map[string]attr.Value) (map[string]any, bool, error) {
	qualifiedTable, err := quoteQualified(schemaName, tableName)
	if err != nil {
		return nil, false, err
	}
	columnTypes, err := r.loadColumnTypes(ctx, schemaName, tableName)
	if err != nil {
		return nil, false, err
	}
	whereSQL, params, err := buildWhereClause(keyFields, 0, columnTypes)
	if err != nil {
		return nil, false, err
	}
	query := fmt.Sprintf("SELECT to_jsonb(t) FROM %s AS t WHERE %s LIMIT 2", qualifiedTable, whereSQL)
	rows, err := r.pool.Query(ctx, query, params...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, false, err
		}
		return nil, false, nil
	}
	var raw []byte
	if err := rows.Scan(&raw); err != nil {
		return nil, false, err
	}
	if rows.Next() {
		return nil, false, fmt.Errorf("key matched more than one row in %s.%s; use a primary key or unique key", schemaName, tableName)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	row := make(map[string]any)
	if err := decoder.Decode(&row); err != nil {
		return nil, false, fmt.Errorf("decode row JSON: %w", err)
	}
	return row, true, nil
}

func (r *RecordResource) loadColumnTypes(ctx context.Context, schemaName, tableName string) (map[string]string, error) {
	return loadColumnTypes(ctx, r.pool, schemaName, tableName)
}

func validateRecordFields(schemaName, tableName string, keyFields, valueFields map[string]attr.Value) error {
	if _, err := quoteQualified(schemaName, tableName); err != nil {
		return err
	}
	if len(keyFields) == 0 {
		return errors.New("key must contain at least one column")
	}
	for name, value := range keyFields {
		if _, err := quoteIdentifier(name); err != nil {
			return err
		}
		if value.IsNull() || value.IsUnknown() {
			return fmt.Errorf("key column %q must have a known, non-null value", name)
		}
	}
	for name, value := range valueFields {
		if _, err := quoteIdentifier(name); err != nil {
			return err
		}
		if _, exists := keyFields[name]; exists {
			return fmt.Errorf("column %q cannot appear in both key and values", name)
		}
		if value.IsUnknown() {
			return fmt.Errorf("value for column %q is unknown during apply", name)
		}
	}
	return nil
}

func dynamicObjectFields(value types.Dynamic, label string) (map[string]attr.Value, error) {
	if value.IsNull() || value.IsUnknown() {
		return nil, fmt.Errorf("%s must be a known object", label)
	}
	return objectFields(value.UnderlyingValue(), label)
}

func dynamicObjectFieldsAllowEmpty(value types.Dynamic) (map[string]attr.Value, error) {
	if value.IsNull() || value.IsUnknown() {
		return map[string]attr.Value{}, nil
	}
	return objectFields(value.UnderlyingValue(), "values")
}

func objectFields(value attr.Value, label string) (map[string]attr.Value, error) {
	switch object := value.(type) {
	case types.Object:
		return object.Attributes(), nil
	case types.Map:
		return object.Elements(), nil
	default:
		return nil, fmt.Errorf("%s must be an object or map, got %T", label, value)
	}
}

func fieldsToObject(fields map[string]attr.Value) (types.Object, diag.Diagnostics) {
	attributeTypes := make(map[string]attr.Type, len(fields))
	for name, value := range fields {
		attributeTypes[name] = value.Type(context.Background())
	}
	return types.ObjectValue(attributeTypes, fields)
}

func fieldsToDynamicObject(fields map[string]attr.Value) (types.Dynamic, diag.Diagnostics) {
	object, diags := fieldsToObject(fields)
	if diags.HasError() {
		return types.DynamicNull(), diags
	}
	return types.DynamicValue(object), diags
}

func jsonObjectToDynamic(values map[string]any) (types.Dynamic, diag.Diagnostics) {
	fields := make(map[string]attr.Value, len(values))
	for name, value := range values {
		converted, diags := jsonValueToAttr(value)
		if diags.HasError() {
			return types.DynamicNull(), diags
		}
		fields[name] = converted
	}
	return fieldsToDynamicObject(fields)
}

func jsonValueToAttr(value any) (attr.Value, diag.Diagnostics) {
	switch typed := value.(type) {
	case nil:
		return types.DynamicNull(), nil
	case string:
		return types.StringValue(typed), nil
	case bool:
		return types.BoolValue(typed), nil
	case json.Number:
		parsed, _, err := big.ParseFloat(typed.String(), 10, 256, big.ToNearestEven)
		if err != nil {
			var diagnostics diag.Diagnostics
			diagnostics.AddError("Invalid numeric value from PostgreSQL", err.Error())
			return types.DynamicNull(), diagnostics
		}
		return types.NumberValue(parsed), nil
	case float64:
		return types.NumberValue(big.NewFloat(typed)), nil
	case []any:
		values := make([]attr.Value, len(typed))
		typesList := make([]attr.Type, len(typed))
		for i, item := range typed {
			value, diags := jsonValueToAttr(item)
			if diags.HasError() {
				return types.DynamicNull(), diags
			}
			values[i] = value
			typesList[i] = value.Type(context.Background())
		}
		tuple, diags := types.TupleValue(typesList, values)
		if diags.HasError() {
			return types.DynamicNull(), diags
		}
		return tuple, diags
	case map[string]any:
		fields := make(map[string]attr.Value, len(typed))
		for name, item := range typed {
			value, diags := jsonValueToAttr(item)
			if diags.HasError() {
				return types.DynamicNull(), diags
			}
			fields[name] = value
		}
		object, diags := fieldsToObject(fields)
		if diags.HasError() {
			return types.DynamicNull(), diags
		}
		return object, diags
	default:
		var diagnostics diag.Diagnostics
		diagnostics.AddError("Unsupported PostgreSQL JSON value", fmt.Sprintf("Cannot convert JSON value of type %T to a Terraform value.", value))
		return types.DynamicNull(), diagnostics
	}
}

func rawJSONToAttr(raw json.RawMessage) (attr.Value, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		return nil, err
	}
	value, diags := jsonValueToAttr(decoded)
	if diags.HasError() {
		return nil, errors.New(diags[0].Detail())
	}
	return value, nil
}

func terraformValueToSQLParam(value attr.Value, postgresType string) (any, error) {
	if value == nil || value.IsNull() {
		return nil, nil
	}
	if value.IsUnknown() {
		return nil, errors.New("value is unknown")
	}

	baseType := strings.TrimSpace(strings.ToLower(postgresType))
	isArray := strings.HasSuffix(baseType, "[]")
	if isArray {
		baseType = strings.TrimSpace(strings.TrimSuffix(baseType, "[]"))
	}
	if baseType == "json" || baseType == "jsonb" {
		jsonValue, err := terraformValueToJSON(value)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(jsonValue)
		if err != nil {
			return nil, fmt.Errorf("encode JSON value: %w", err)
		}
		return string(encoded), nil
	}
	if isArray {
		return terraformValueToPostgresArray(value, baseType)
	}

	switch typed := value.(type) {
	case types.Dynamic:
		return terraformValueToSQLParam(typed.UnderlyingValue(), postgresType)
	case types.String:
		return typed.ValueString(), nil
	case types.Bool:
		if typed.ValueBool() {
			return "true", nil
		}
		return "false", nil
	case types.Number:
		bigFloat := typed.ValueBigFloat()
		if bigFloat == nil {
			return nil, errors.New("number has no value")
		}
		return bigFloat.Text('f', -1), nil
	case types.Object, types.Map, types.List, types.Tuple, types.Set:
		return nil, fmt.Errorf("structured Terraform values require a PostgreSQL json/jsonb or array column, got %q", postgresType)
	default:
		return nil, fmt.Errorf("unsupported Terraform value type %T", value)
	}
}

func terraformValueToJSON(value attr.Value) (any, error) {
	if value == nil || value.IsNull() {
		return nil, nil
	}
	if value.IsUnknown() {
		return nil, errors.New("value is unknown")
	}
	switch typed := value.(type) {
	case types.Dynamic:
		return terraformValueToJSON(typed.UnderlyingValue())
	case types.String:
		return typed.ValueString(), nil
	case types.Bool:
		return typed.ValueBool(), nil
	case types.Number:
		bigFloat := typed.ValueBigFloat()
		if bigFloat == nil {
			return nil, errors.New("number has no value")
		}
		return json.Number(bigFloat.Text('f', -1)), nil
	case types.Object:
		result := make(map[string]any, len(typed.Attributes()))
		for name, item := range typed.Attributes() {
			converted, err := terraformValueToJSON(item)
			if err != nil {
				return nil, fmt.Errorf("attribute %q: %w", name, err)
			}
			result[name] = converted
		}
		return result, nil
	case types.Map:
		result := make(map[string]any, len(typed.Elements()))
		for name, item := range typed.Elements() {
			converted, err := terraformValueToJSON(item)
			if err != nil {
				return nil, fmt.Errorf("map key %q: %w", name, err)
			}
			result[name] = converted
		}
		return result, nil
	case types.List:
		return terraformSliceToJSON(typed.Elements())
	case types.Tuple:
		return terraformSliceToJSON(typed.Elements())
	case types.Set:
		return terraformSliceToJSON(typed.Elements())
	default:
		return nil, fmt.Errorf("unsupported Terraform value type %T", value)
	}
}

func terraformSliceToJSON(values []attr.Value) ([]any, error) {
	result := make([]any, len(values))
	for i, item := range values {
		converted, err := terraformValueToJSON(item)
		if err != nil {
			return nil, fmt.Errorf("element %d: %w", i, err)
		}
		result[i] = converted
	}
	return result, nil
}

func terraformValueToPostgresArray(value attr.Value, baseType string) (string, error) {
	var elements []attr.Value
	switch typed := value.(type) {
	case types.List:
		elements = typed.Elements()
	case types.Tuple:
		elements = typed.Elements()
	case types.Set:
		elements = typed.Elements()
	default:
		return "", fmt.Errorf("PostgreSQL array column requires a Terraform list, tuple, or set; got %T", value)
	}
	parts := make([]string, len(elements))
	for i, item := range elements {
		if item == nil || item.IsNull() {
			parts[i] = "NULL"
			continue
		}
		var textValue string
		if baseType == "json" || baseType == "jsonb" {
			jsonValue, err := terraformValueToJSON(item)
			if err != nil {
				return "", fmt.Errorf("array element %d: %w", i, err)
			}
			encoded, err := json.Marshal(jsonValue)
			if err != nil {
				return "", fmt.Errorf("encode array element %d as JSON: %w", i, err)
			}
			textValue = string(encoded)
		} else {
			var err error
			textValue, err = scalarTerraformValueToText(item)
			if err != nil {
				return "", fmt.Errorf("array element %d: %w", i, err)
			}
		}
		textValue = strings.ReplaceAll(textValue, `\`, `\\`)
		textValue = strings.ReplaceAll(textValue, `"`, `\"`)
		parts[i] = `"` + textValue + `"`
	}
	return "{" + strings.Join(parts, ",") + "}", nil
}

func scalarTerraformValueToText(value attr.Value) (string, error) {
	switch typed := value.(type) {
	case types.Dynamic:
		return scalarTerraformValueToText(typed.UnderlyingValue())
	case types.String:
		return typed.ValueString(), nil
	case types.Bool:
		if typed.ValueBool() {
			return "true", nil
		}
		return "false", nil
	case types.Number:
		return typed.ValueBigFloat().Text('f', -1), nil
	default:
		return "", fmt.Errorf("PostgreSQL array element must be a scalar, got %T", value)
	}
}

func keyValueToJSON(value attr.Value) (any, error) {
	if value == nil || value.IsNull() || value.IsUnknown() {
		return nil, errors.New("key values must be known and non-null")
	}
	switch typed := value.(type) {
	case types.Dynamic:
		return keyValueToJSON(typed.UnderlyingValue())
	case types.String:
		return typed.ValueString(), nil
	case types.Bool:
		return typed.ValueBool(), nil
	case types.Number:
		bigFloat := typed.ValueBigFloat()
		if bigFloat == nil {
			return nil, errors.New("number has no value")
		}
		return json.Number(bigFloat.Text('f', -1)), nil
	case types.Object:
		result := make(map[string]any, len(typed.Attributes()))
		for name, item := range typed.Attributes() {
			value, err := keyValueToJSON(item)
			if err != nil {
				return nil, err
			}
			result[name] = value
		}
		return result, nil
	case types.Map:
		result := make(map[string]any, len(typed.Elements()))
		for name, item := range typed.Elements() {
			value, err := keyValueToJSON(item)
			if err != nil {
				return nil, err
			}
			result[name] = value
		}
		return result, nil
	default:
		return nil, fmt.Errorf("unsupported key value type %T", value)
	}
}

func canonicalID(schemaName, tableName string, keyFields map[string]attr.Value) (string, error) {
	key := make(map[string]any, len(keyFields))
	for name, value := range keyFields {
		converted, err := keyValueToJSON(value)
		if err != nil {
			return "", fmt.Errorf("key column %q: %w", name, err)
		}
		key[name] = converted
	}
	identity := importIdentifierJSON{Schema: schemaName, Table: tableName, Key: key}
	encoded, err := json.Marshal(identity)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

type importIdentifierJSON struct {
	Schema string         `json:"schema"`
	Table  string         `json:"table"`
	Key    map[string]any `json:"key"`
}

func buildWhereClause(keyFields map[string]attr.Value, start int, columnTypes map[string]string) (string, []any, error) {
	if len(keyFields) == 0 {
		return "", nil, errors.New("key must contain at least one column")
	}
	parts := make([]string, 0, len(keyFields))
	params := make([]any, 0, len(keyFields))
	for _, name := range sortedKeys(keyFields) {
		quotedName, err := quoteIdentifier(name)
		if err != nil {
			return "", nil, err
		}
		columnType, ok := columnTypes[name]
		if !ok {
			return "", nil, fmt.Errorf("key column %q does not exist in the table", name)
		}
		value, err := terraformValueToSQLParam(keyFields[name], columnType)
		if err != nil {
			return "", nil, fmt.Errorf("key column %q (%s): %w", name, columnType, err)
		}
		if value == nil {
			return "", nil, fmt.Errorf("key column %q cannot be null", name)
		}
		params = append(params, value)
		parts = append(parts, fmt.Sprintf("%s = ($%d::text)::%s", quotedName, start+len(params), columnType))
	}
	return strings.Join(parts, " AND "), params, nil
}

func quoteQualified(schemaName, tableName string) (string, error) {
	schemaSQL, err := quoteIdentifier(schemaName)
	if err != nil {
		return "", fmt.Errorf("schema: %w", err)
	}
	tableSQL, err := quoteIdentifier(tableName)
	if err != nil {
		return "", fmt.Errorf("table: %w", err)
	}
	return schemaSQL + "." + tableSQL, nil
}

func quoteIdentifier(identifier string) (string, error) {
	if strings.TrimSpace(identifier) == "" {
		return "", errors.New("SQL identifier must not be empty")
	}
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`, nil
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
