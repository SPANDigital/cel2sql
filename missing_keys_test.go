package cel2sql_test

import (
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/bigquery"
	"github.com/spandigital/cel2sql/v4/dialect/duckdb"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/opensearch"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
	"github.com/spandigital/cel2sql/v4/pg"
	"github.com/spandigital/cel2sql/v4/schema"
)

// The rules of conformance SPEC.md, "Missing keys and JSON null", in the forms
// that the suite's cases do not reach. dialect_fixes_integration_test.go runs
// the same expressions on the engines.

// A dyn JSON value two keys into the document is tested for JSON null with
// the whole path read as JSON: on SQLite the outermost json_extract becomes
// json_type, on DuckDB the chain is parenthesized, on BigQuery each key is a
// JSON_QUERY.
func TestJSONNullTestOfANestedPath(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`doc.specs.color != "red"`: {
			postgres.New(): {
				sql:    "CASE WHEN jsonb_typeof(doc->'specs'->'color') = 'null' THEN TRUE ELSE doc->'specs'->>'color' != 'red' END",
				params: "CASE WHEN jsonb_typeof(doc->'specs'->'color') = 'null' THEN TRUE ELSE doc->'specs'->>'color' != $1 END",
			},
			mysql.New():  {sql: "CASE WHEN JSON_TYPE(doc->'$.specs.color') = 'NULL' THEN TRUE ELSE doc->>'$.specs.color' != 'red' END"},
			sqlite.New(): {sql: "CASE WHEN json_type(json_extract(doc, '$.specs'), '$.color') = 'null' THEN TRUE ELSE json_extract(json_extract(doc, '$.specs'), '$.color') != 'red' END"},
			duckdb.New(): {sql: "CASE WHEN json_type((doc->'specs'->'color')) = 'NULL' THEN TRUE ELSE (doc->'specs'->>'color') != 'red' END"},
			bigquery.New(): {
				sql: "CASE WHEN JSON_TYPE(JSON_QUERY(JSON_QUERY(doc, '$.specs'), '$.color')) = 'null' THEN TRUE ELSE JSON_VALUE(JSON_QUERY(doc, '$.specs'), '$.color') != 'red' END",
			},
			spark.New(): {
				sql: "CASE WHEN is_variant_null(variant_get(parse_json(doc), '$.specs.color')) THEN TRUE ELSE get_json_object(get_json_object(doc, '$.specs'), '$.color') != 'red' END",
			},
		},
		// An index of a JSON variable is a dyn value as a selection is.
		`doc["brand"] != "Acme"`: {
			postgres.New(): {sql: "CASE WHEN jsonb_typeof(doc->'brand') = 'null' THEN TRUE ELSE doc->>'brand' != 'Acme' END"},
		},
		// An element of a list of strings is a string, not a dyn value.
		`lists.labels.exists(l, l != "x")`: {
			postgres.New(): {sql: "EXISTS (SELECT 1 FROM jsonb_array_elements_text(lists->'labels') AS l WHERE l IS DISTINCT FROM 'x')"},
		},
	})
}

// Only AND and OR keep a condition at the top. Under NOT, through OR, == of a
// dyn JSON value is tested for JSON null; at the top of the WHERE, and of a
// comprehension's subquery, it keeps its plain form.
func TestTopOfConditionIsTracked(t *testing.T) {
	pg := postgres.New()
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name == "x" || doc.brand == "Acme"`: {pg: {sql: "name = 'x' OR doc->>'brand' = 'Acme'"}},
		`!(name == "x" || doc.brand == "Acme")`: {pg: {
			sql: "NOT (name IS NOT DISTINCT FROM 'x' OR CASE WHEN jsonb_typeof(doc->'brand') = 'null' THEN FALSE ELSE doc->>'brand' = 'Acme' END)",
		}},
		`doc.variants.exists(v, v.color == "red" || name == "x")`: {pg: {
			sql: "EXISTS (SELECT 1 FROM jsonb_array_elements(doc->'variants') AS v WHERE v->>'color' = 'red' OR name = 'x')",
		}},
		// The condition of a CASE is not at the top.
		`(lists.labels.exists(l, l == "x") ? 1 : 0) == 1`: {pg: {
			sql: "(CASE CASE WHEN lists->'labels' IS NOT NULL THEN EXISTS (SELECT 1 FROM jsonb_array_elements_text(lists->'labels') AS l WHERE l = 'x') END WHEN TRUE THEN 1 WHEN FALSE THEN 0 END) = 1",
		}},
	})
}

// all() over a list of objects read from a JSON key is guarded and written as
// FALSE NOT IN wherever it is, and NOT takes it in parentheses; a dyn value in
// an empty list below the top is tested for JSON null before it is guarded.
func TestGuardedFormsUnderNot(t *testing.T) {
	pg, duck := postgres.New(), duckdb.New()
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`!doc.variants.all(v, v.color != "red")`: {pg: {
			sql: "NOT (CASE WHEN doc->'variants' IS NOT NULL THEN FALSE NOT IN (SELECT CASE WHEN jsonb_typeof(v->'color') = 'null' THEN TRUE ELSE v->>'color' != 'red' END FROM jsonb_array_elements(doc->'variants') AS v) END)",
		}},
		`!(doc.brand in [])`: {
			pg:   {sql: "NOT (CASE WHEN jsonb_typeof(doc->'brand') = 'null' THEN FALSE ELSE CASE WHEN doc->>'brand' IS NOT NULL THEN FALSE END END)"},
			duck: {sql: "NOT (CASE WHEN json_type(doc->'brand') = 'NULL' THEN FALSE ELSE CASE WHEN (doc->>'brand') IS NOT NULL THEN FALSE END END)"},
		},
		// At the top, the membership is the literal.
		`doc.brand in [] || name == "x"`: {pg: {sql: "FALSE OR name = 'x'"}},
	})
}

// On a search-query dialect a JSON null is not indexed and cannot be told
// from a missing key, so these fail rather than select other rows.
func TestSearchQueryRejectsJSONNullComparisons(t *testing.T) {
	env := fixesEnv(t)
	for _, expr := range []string{
		`doc.brand != "Acme"`,
		`!(doc.brand == "Acme")`,
		`!(doc.brand != "Acme")`,
		`!(doc.brand in ["Acme"])`,
		`!(doc.brand in [])`,
		`!(name == "x" || doc.brand == "Acme")`,
		`!lists.labels.exists(l, l == "x")`,
	} {
		t.Run(expr, func(t *testing.T) {
			ast, issues := env.Compile(expr)
			require.NoError(t, issues.Err())
			_, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(opensearch.New())}, fixesOpts...)...)
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
		})
	}
	// At the top, == and in keep their form.
	runFixes(t, env, fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`doc.brand == "Acme" || doc.brand in ["Globex"]`: {
			opensearch.New(): {sql: "doc.brand = 'Acme' OR doc.brand IN ('Globex')"},
		},
	})
}

// MySQL 8.0 and 8.4 turn an any-of over a correlated JSON_TABLE into a
// semijoin that selects nothing in some positions:
// NOT (FALSE NOT IN (SELECT ... FROM JSON_TABLE(items, ...) AS i)) selected no
// row where CEL selects one. There the form is compared with TRUE; the two
// shapes the conformance suite asserts, FALSE NOT IN at the top and TRUE IN
// directly under NOT, run as written and keep their text. Other dialects never
// compare.
func TestMySQLAnyOfIsComparedOutsideTheAssertedShapes(t *testing.T) {
	schemas := map[string]schema.Schema{"product": schema.NewSchema([]schema.FieldSchema{
		{Name: "name", Type: "text"},
		{Name: "items", Type: "jsonb", IsJSON: true, IsJSONB: true, Repeated: true},
	})}
	env, err := cel.NewEnv(
		cel.CustomTypeProvider(pg.NewTypeProvider(schemas)),
		cel.Variable("product", cel.ObjectType("product")),
	)
	require.NoError(t, err)
	opts := []cel2sql.ConvertOption{cel2sql.WithSchemas(schemas)}
	my, pgd := mysql.New(), postgres.New()
	src := "FROM JSON_TABLE(product.items, '$[*]' COLUMNS(value JSON PATH '$')) AS i"
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		`product.items.all(i, i.qty < 10)`:    {my: {sql: "FALSE NOT IN (SELECT (i.value->>'$.qty') + 0 < 10 " + src + ")"}},
		`!product.items.exists(i, i.qty > 5)`: {my: {sql: "NOT (TRUE IN (SELECT (i.value->>'$.qty') + 0 > 5 " + src + "))"}},
		`!product.items.all(i, i.qty < 10)`: {
			my:  {sql: "NOT ((FALSE NOT IN (SELECT (i.value->>'$.qty') + 0 < 10 " + src + ")) = TRUE)"},
			pgd: {sql: "NOT (FALSE NOT IN (SELECT (i->>'qty')::numeric < 10 FROM jsonb_array_elements(product.items) AS i))"},
		},
		`!(product.name == "x" || product.items.exists(i, i.qty > 5))`: {my: {
			sql: "NOT (product.name <=> 'x' OR (TRUE IN (SELECT (i.value->>'$.qty') + 0 > 5 " + src + ")) = TRUE)",
		}},
		// Only a NOT at the top leaves TRUE IN bare. Under the inner NOT of a
		// double negation, NOT NOT (TRUE IN (...)) selected nothing on MySQL
		// 8.0 and 8.4, where CEL selects rows 1 and 5 of the suite's product
		// fixtures.
		`!(!product.items.exists(i, i.qty > 5))`: {
			my:  {sql: "NOT NOT ((TRUE IN (SELECT (i.value->>'$.qty') + 0 > 5 " + src + ")) = TRUE)"},
			pgd: {sql: "NOT NOT (TRUE IN (SELECT (i->>'qty')::numeric > 5 FROM jsonb_array_elements(product.items) AS i))"},
		},
		`product.name == "a" && !product.items.exists(i, i.qty > 5)`: {my: {
			sql: "product.name = 'a' AND NOT (TRUE IN (SELECT (i.value->>'$.qty') + 0 > 5 " + src + "))",
		}},
	})
}
