package provider

import (
	"encoding/json"
	"math/big"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestQuoteIdentifierEscapesQuotes(t *testing.T) {
	got, err := quoteIdentifier(`odd"name`)
	if err != nil {
		t.Fatalf("quoteIdentifier returned error: %v", err)
	}
	if got != `"odd""name"` {
		t.Fatalf("unexpected quoted identifier: %s", got)
	}
}

func TestQuoteQualifiedRejectsEmptyNames(t *testing.T) {
	if _, err := quoteQualified("public", " "); err == nil {
		t.Fatal("expected an error for an empty table name")
	}
}

func TestTerraformValueToSQLParamJSONB(t *testing.T) {
	object, diags := types.ObjectValue(
		map[string]attr.Type{
			"name":    types.StringType,
			"enabled": types.BoolType,
			"count":   types.NumberType,
		},
		map[string]attr.Value{
			"name":    types.StringValue("demo"),
			"enabled": types.BoolValue(true),
			"count":   types.NumberValue(big.NewFloat(12)),
		},
	)
	if diags.HasError() {
		t.Fatalf("unable to create test object: %v", diags)
	}

	param, err := terraformValueToSQLParam(types.DynamicValue(object), "jsonb")
	if err != nil {
		t.Fatalf("terraformValueToSQLParam returned error: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal([]byte(param.(string)), &decoded); err != nil {
		t.Fatalf("invalid JSON parameter %q: %v", param, err)
	}
	if decoded["name"] != "demo" || decoded["enabled"] != true || decoded["count"] != float64(12) {
		t.Fatalf("unexpected JSON parameter: %#v", decoded)
	}
}

func TestTerraformValueToSQLParamPreservesNumberText(t *testing.T) {
	param, err := terraformValueToSQLParam(types.NumberValue(big.NewFloat(1234.5)), "numeric(10,2)")
	if err != nil {
		t.Fatalf("terraformValueToSQLParam returned error: %v", err)
	}
	if param != "1234.5" {
		t.Fatalf("expected exact decimal text, got %#v", param)
	}
}

func TestTerraformValueToPostgresArrayEscapesStrings(t *testing.T) {
	tuple, diags := types.TupleValue(
		[]attr.Type{types.StringType, types.StringType, types.StringType},
		[]attr.Value{
			types.StringValue("plain"),
			types.StringValue(`has"quote`),
			types.StringValue(`has\\slash`),
		},
	)
	if diags.HasError() {
		t.Fatalf("unable to create tuple: %v", diags)
	}
	got, err := terraformValueToPostgresArray(tuple, "text")
	if err != nil {
		t.Fatalf("terraformValueToPostgresArray returned error: %v", err)
	}
	if !strings.Contains(got, `"has\"quote"`) {
		t.Fatalf("quote was not escaped in array literal: %s", got)
	}
	if !strings.Contains(got, `has\\\\slash`) {
		t.Fatalf("backslash was not escaped in array literal: %s", got)
	}
}

func TestBuildWhereClauseUsesTypedParameters(t *testing.T) {
	key := map[string]attr.Value{
		"id": types.NumberValue(big.NewFloat(7)),
	}
	where, params, err := buildWhereClause(key, 2, map[string]string{"id": "bigint"})
	if err != nil {
		t.Fatalf("buildWhereClause returned error: %v", err)
	}
	if where != `"id" = ($3::text)::bigint` {
		t.Fatalf("unexpected where clause: %s", where)
	}
	if len(params) != 1 || params[0] != "7" {
		t.Fatalf("unexpected parameters: %#v", params)
	}
}

func TestCanonicalIDStable(t *testing.T) {
	first := map[string]attr.Value{
		"b": types.StringValue("two"),
		"a": types.StringValue("one"),
	}
	second := map[string]attr.Value{
		"a": types.StringValue("one"),
		"b": types.StringValue("two"),
	}
	id1, err := canonicalID("public", "items", first)
	if err != nil {
		t.Fatalf("canonicalID returned error: %v", err)
	}
	id2, err := canonicalID("public", "items", second)
	if err != nil {
		t.Fatalf("canonicalID returned error: %v", err)
	}
	if id1 != id2 {
		t.Fatalf("identity should be stable regardless of map iteration order: %s != %s", id1, id2)
	}
}
