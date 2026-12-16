package provider

import (
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestRecordDataSourceMetadata(t *testing.T) {
	ds := NewRecordDataSource()
	if ds == nil {
		t.Fatal("NewRecordDataSource returned nil")
	}
}

func TestJsonObjectToDynamicScalars(t *testing.T) {
	input := map[string]any{
		"name":    "alice",
		"enabled": true,
		"score":   json.Number("42"),
	}
	dyn, diags := jsonObjectToDynamic(input)
	if diags.HasError() {
		t.Fatalf("jsonObjectToDynamic returned diagnostics: %v", diags)
	}
	obj, ok := dyn.UnderlyingValue().(types.Object)
	if !ok {
		t.Fatalf("expected types.Object, got %T", dyn.UnderlyingValue())
	}
	attrs := obj.Attributes()
	if s, ok := attrs["name"].(types.String); !ok || s.ValueString() != "alice" {
		t.Fatalf("unexpected name: %#v", attrs["name"])
	}
	if b, ok := attrs["enabled"].(types.Bool); !ok || !b.ValueBool() {
		t.Fatalf("unexpected enabled: %#v", attrs["enabled"])
	}
	if n, ok := attrs["score"].(types.Number); !ok || n.ValueBigFloat().Text('f', -1) != "42" {
		t.Fatalf("unexpected score: %#v", attrs["score"])
	}
}

func TestJsonObjectToDynamicNullValue(t *testing.T) {
	input := map[string]any{"col": nil}
	dyn, diags := jsonObjectToDynamic(input)
	if diags.HasError() {
		t.Fatalf("jsonObjectToDynamic returned diagnostics: %v", diags)
	}
	obj, ok := dyn.UnderlyingValue().(types.Object)
	if !ok {
		t.Fatalf("expected types.Object, got %T", dyn.UnderlyingValue())
	}
	val := obj.Attributes()["col"]
	if !val.IsNull() {
		t.Fatalf("expected null attr for nil JSON value, got %#v", val)
	}
}

func TestJsonObjectToDynamicNestedObject(t *testing.T) {
	input := map[string]any{
		"settings": map[string]any{"owner": "platform"},
	}
	dyn, diags := jsonObjectToDynamic(input)
	if diags.HasError() {
		t.Fatalf("jsonObjectToDynamic returned diagnostics: %v", diags)
	}
	outer, ok := dyn.UnderlyingValue().(types.Object)
	if !ok {
		t.Fatalf("expected types.Object, got %T", dyn.UnderlyingValue())
	}
	inner, ok := outer.Attributes()["settings"].(types.Object)
	if !ok {
		t.Fatalf("expected nested types.Object, got %T", outer.Attributes()["settings"])
	}
	if s, ok := inner.Attributes()["owner"].(types.String); !ok || s.ValueString() != "platform" {
		t.Fatalf("unexpected nested value: %#v", inner.Attributes()["owner"])
	}
}

func TestJsonObjectToDynamicArray(t *testing.T) {
	input := map[string]any{
		"tags": []any{"terraform", "postgresql"},
	}
	dyn, diags := jsonObjectToDynamic(input)
	if diags.HasError() {
		t.Fatalf("jsonObjectToDynamic returned diagnostics: %v", diags)
	}
	obj, ok := dyn.UnderlyingValue().(types.Object)
	if !ok {
		t.Fatalf("expected types.Object, got %T", dyn.UnderlyingValue())
	}
	tuple, ok := obj.Attributes()["tags"].(types.Tuple)
	if !ok {
		t.Fatalf("expected types.Tuple for JSON array, got %T", obj.Attributes()["tags"])
	}
	elems := tuple.Elements()
	if len(elems) != 2 {
		t.Fatalf("expected 2 elements, got %d", len(elems))
	}
	if s, ok := elems[0].(types.String); !ok || s.ValueString() != "terraform" {
		t.Fatalf("unexpected first element: %#v", elems[0])
	}
}

func TestDynamicObjectFieldsRejectsNonObject(t *testing.T) {
	_, err := dynamicObjectFields(types.DynamicValue(types.StringValue("bad")), "key")
	if err == nil {
		t.Fatal("expected error for non-object dynamic value")
	}
}

func TestDynamicObjectFieldsRejectsNull(t *testing.T) {
	_, err := dynamicObjectFields(types.DynamicNull(), "key")
	if err == nil {
		t.Fatal("expected error for null dynamic value")
	}
}

func TestDynamicObjectFieldsAllowEmptyOnNull(t *testing.T) {
	fields, err := dynamicObjectFieldsAllowEmpty(types.DynamicNull())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(fields) != 0 {
		t.Fatalf("expected empty map, got %v", fields)
	}
}

func TestBuildWhereClauseRejectsEmptyKey(t *testing.T) {
	_, _, err := buildWhereClause(map[string]attr.Value{}, 0, map[string]string{})
	if err == nil {
		t.Fatal("expected error for empty key")
	}
}

func TestBuildWhereClauseRejectsMissingColumn(t *testing.T) {
	key := map[string]attr.Value{"id": types.StringValue("x")}
	_, _, err := buildWhereClause(key, 0, map[string]string{})
	if err == nil {
		t.Fatal("expected error when key column is absent from columnTypes")
	}
}

func TestBuildWhereClauseCompositeKey(t *testing.T) {
	key := map[string]attr.Value{
		"org_id": types.StringValue("acme"),
		"app_id": types.StringValue("web"),
	}
	columnTypes := map[string]string{"org_id": "text", "app_id": "text"}
	where, params, err := buildWhereClause(key, 0, columnTypes)
	if err != nil {
		t.Fatalf("buildWhereClause returned error: %v", err)
	}
	// Keys are sorted, so app_id comes before org_id.
	expected := `"app_id" = ($1::text)::text AND "org_id" = ($2::text)::text`
	if where != expected {
		t.Fatalf("unexpected where clause:\ngot:  %s\nwant: %s", where, expected)
	}
	if len(params) != 2 {
		t.Fatalf("expected 2 params, got %d", len(params))
	}
}
