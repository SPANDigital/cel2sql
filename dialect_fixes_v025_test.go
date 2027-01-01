package cel2sql_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/duckdb"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/opensearch"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
	"github.com/spandigital/cel2sql/v4/pg"
	"github.com/spandigital/cel2sql/v4/schema"
)

// Checks for conformance suite v0.25.0.

func TestV025Forms(t *testing.T) {
	env, opts := v024Env(t)
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		// Two values that can be null, a dyn JSON value and a column, take
		// CASE WHEN Na OR Nb THEN Na AND Nb ELSE a = b END wherever they are,
		// the top included (SPEC.md, "Missing keys and JSON null").
		`doc.brand == name`: {
			postgres.New(): {sql: `CASE WHEN jsonb_typeof(doc->'brand') = 'null' OR name IS NULL THEN jsonb_typeof(doc->'brand') = 'null' AND name IS NULL ELSE doc->>'brand' = name END`},
			spark.New():    {sql: `CASE WHEN schema_of_variant(variant_get(parse_json(doc), '$.brand')) = 'VOID' OR name IS NULL THEN schema_of_variant(variant_get(parse_json(doc), '$.brand')) = 'VOID' AND name IS NULL ELSE get_json_object(doc, '$.brand') = name END`},
		},
		// Two dyn values, the column on the right: the null tests follow the
		// operands.
		`name != doc.brand`: {
			mysql.New(): {sql: `CASE WHEN name IS NULL OR JSON_TYPE(doc->'$.brand') = 'NULL' THEN NOT (name IS NULL AND JSON_TYPE(doc->'$.brand') = 'NULL') ELSE name != doc->>'$.brand' END`},
		},
		// The ELSE compares with the plain operators: an element of a list
		// of scalars beside a dyn value is not <=> on Spark.
		`!tags.exists(x, x == doc.brand)`: {
			spark.New(): {sql: `NOT exists(tags, x -> CASE WHEN x IS NULL OR schema_of_variant(variant_get(parse_json(doc), '$.brand')) = 'VOID' THEN x IS NULL AND schema_of_variant(variant_get(parse_json(doc), '$.brand')) = 'VOID' ELSE x = get_json_object(doc, '$.brand') END)`},
		},
		// A dyn JSON list index beside a nullable column: on Spark the null
		// test is schema_of_variant on $[0].
		`labels[0] == name`: {
			spark.New():    {sql: `CASE WHEN schema_of_variant(variant_get(parse_json(labels), '$[0]')) = 'VOID' OR name IS NULL THEN schema_of_variant(variant_get(parse_json(labels), '$[0]')) = 'VOID' AND name IS NULL ELSE get_json_object(labels, '$[0]') = name END`},
			postgres.New(): {sql: `CASE WHEN jsonb_typeof(CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->0 END) = 'null' OR name IS NULL THEN jsonb_typeof(CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->0 END) = 'null' AND name IS NULL ELSE CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->>0 END = name END`},
		},
		// Beside an operand that may fail, the JSON-null branch requires it
		// present; == at the top keeps its form.
		`doc.brand != page.title`: {
			postgres.New(): {sql: `CASE WHEN jsonb_typeof(doc->'brand') = 'null' AND page->>'title' IS NOT NULL THEN TRUE ELSE doc->>'brand' != page->>'title' END`},
			duckdb.New():   {sql: `CASE WHEN json_type(doc->'brand') = 'NULL' AND (page->>'title') IS NOT NULL THEN TRUE ELSE (doc->>'brand') != (page->>'title') END`},
			spark.New():    {sql: `CASE WHEN is_variant_null(variant_get(parse_json(doc), '$.brand')) AND get_json_object(page, '$.title') IS NOT NULL THEN TRUE ELSE get_json_object(doc, '$.brand') != get_json_object(page, '$.title') END`},
		},
		`doc.brand == page.title`: {
			postgres.New(): {sql: `doc->>'brand' = page->>'title'`},
		},
		`!(doc.brand == name + "!")`: {
			postgres.New(): {sql: `NOT (CASE WHEN jsonb_typeof(doc->'brand') = 'null' AND name || '!' IS NOT NULL THEN FALSE ELSE doc->>'brand' = name || '!' END)`},
		},
		// Beside a constant the form is unchanged.
		`doc.brand != "x"`: {
			postgres.New(): {sql: `CASE WHEN jsonb_typeof(doc->'brand') = 'null' THEN TRUE ELSE doc->>'brand' != 'x' END`},
		},
		// PostgreSQL compares the names an alias collides with without
		// regard to ASCII case, and keeps the CEL spelling (SPEC.md, "JSON
		// lists").
		`["outer"].exists(X, labels.exists(x, x == "z"))`: {
			postgres.New(): {sql: `EXISTS (SELECT 1 FROM UNNEST(ARRAY['outer']) AS X WHERE EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS x(x) WHERE x = 'z'))`},
		},
		`labels.exists(AGE, AGE == "x")`: {
			postgres.New(): {sql: `EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS AGE(AGE) WHERE AGE = 'x')`},
		},
		// Spark compares accumulator names without regard to case.
		`size(tags.filter(__RESULT__, __RESULT__ != page.title)) == 1`: {
			spark.New(): {sql: `array_size(aggregate(tags, CAST(array() AS ARRAY<STRING>), (__result_1__, __RESULT__) -> CASE CASE WHEN get_json_object(page, '$.title') IS NOT NULL THEN NOT (__RESULT__ <=> get_json_object(page, '$.title')) END WHEN TRUE THEN concat(__result_1__, array(__RESULT__)) WHEN FALSE THEN __result_1__ END)) = 1`},
		},
	})
}

// A search-query dialect cannot test a JSON null, and refuses == of two
// values that can be null at the top too.
func TestV025TwoNullableValuesOnOpenSearch(t *testing.T) {
	env, opts := v024Env(t)
	ast, issues := env.Compile(`doc.brand == name`)
	require.NoError(t, issues.Err())
	_, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(opensearch.New())}, opts...)...)
	require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
}

// Without WithVariables, only the names the expression uses, and its
// iteration variables, are taken by a PostgreSQL alias, compared without
// regard to ASCII case; never the schemas the converter was given, nor their
// fields, nor a WithJSONVariables name the expression does not use (SPEC.md, "Environments", Variable names).
func TestV025VariablesFallback(t *testing.T) {
	env, opts := v023Env(t)
	schemas := map[string]schema.Schema{
		"items": pg.NewSchema([]pg.FieldSchema{{Name: "age", Type: "bigint"}, {Name: "kind", Type: "text"}}),
	}
	withSchemas := append(append([]cel2sql.ConvertOption{}, opts...), cel2sql.WithSchemas(schemas))
	aliased := append(append([]cel2sql.ConvertOption{}, opts...), cel2sql.WithColumnAliases(map[string]string{"name": "full_name", "age": "years"}))
	for _, tc := range []struct {
		expr string
		opts []cel2sql.ConvertOption
		want string
	}{
		// A schema field, and a schema's name, are not taken.
		{`doc.labels.exists(age, age == "x")`, withSchemas, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS age WHERE age = 'x')`},
		{`doc.labels.exists(items, items == "x")`, withSchemas, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS items WHERE items = 'x')`},
		{`doc.labels.exists(kind, kind == "x")`, withSchemas, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS kind WHERE kind = 'x')`},
		// A JSON variable the expression does not use is not taken
		// (doc, lists, labels, nums and page are WithJSONVariables).
		{`doc.labels.exists(page, page == "x")`, opts, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS page WHERE page = 'x')`},
		{`doc.labels.exists(Lists, Lists == "x")`, opts, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS Lists WHERE Lists = 'x')`},
		// One it uses is, in any case.
		{`doc.labels.exists(DOC, DOC == "x")`, opts, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS DOC(DOC) WHERE DOC = 'x')`},
		// A variable the expression uses is, in any case.
		{`doc.labels.exists(AGE, AGE == "x") && age > 1`, opts, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS AGE(AGE) WHERE AGE = 'x') AND age > 1`},
		// So is the SQL name of a variable the expression uses, and not
		// that of one it does not use.
		{`doc.labels.exists(FULL_NAME, FULL_NAME == "x") && name == "a"`, aliased, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS FULL_NAME(FULL_NAME) WHERE FULL_NAME = 'x') AND full_name = 'a'`},
		{`doc.labels.exists(years, years == "x")`, aliased, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS years WHERE years = 'x')`},
		// With WithVariables, the SQL name of a declared variable is taken
		// whether or not the expression uses it.
		{`doc.labels.exists(full_name, full_name == "x")`, append(append([]cel2sql.ConvertOption{}, aliased...), cel2sql.WithVariables("name")), `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS full_name(full_name) WHERE full_name = 'x')`},
		// An enclosing iteration variable it reads takes the inner one a
		// generated name, which collides with nothing (v0.26.0).
		{`["a"].exists(Y, doc.labels.exists(y, y == Y))`, opts, `EXISTS (SELECT 1 FROM UNNEST(ARRAY['a']) AS Y WHERE EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS y_1 WHERE y_1 IS NOT DISTINCT FROM Y))`},
		// Once its comprehension ends, it is not.
		{`["a"].exists(Y, Y == "a") && doc.labels.exists(y, y == "x")`, opts, `EXISTS (SELECT 1 FROM UNNEST(ARRAY['a']) AS Y WHERE Y = 'a') AND EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS y WHERE y = 'x')`},
	} {
		ast, issues := env.Compile(tc.expr)
		require.NoError(t, issues.Err(), tc.expr)
		got, err := cel2sql.Convert(ast, tc.opts...)
		require.NoError(t, err, tc.expr)
		require.Equal(t, tc.want, got, tc.expr)
	}
}

// legacyNullTest is PostgreSQL seen as a third-party dialect: it has a
// JSON-null test, but neither dialect.JSONNullTestNullForMissing nor
// dialect.JSONValueNullTestWriter, so its test may be FALSE for a missing key.
type legacyNullTest struct{ *postgres.Dialect }

func (legacyNullTest) JSONNullTestIsNullForMissing() {}

// A dialect whose JSON-null test is not known to be NULL for a missing key
// keeps the form from before for two values that can be null.
func TestV025LegacyJSONNullTestWriter(t *testing.T) {
	env, opts := v024Env(t)
	var _ dialect.JSONNullTestWriter = legacyNullTest{postgres.New()}
	_, missingAware := any(legacyNullTest{postgres.New()}).(dialect.JSONNullTestNullForMissing)
	require.False(t, missingAware)
	for expr, want := range map[string]string{
		`doc.brand != name`:       `CASE WHEN jsonb_typeof(doc->'brand') = 'null' THEN TRUE ELSE doc->>'brand' != name END`,
		`doc.brand == name`:       `doc->>'brand' = name`,
		`!(doc.brand == name)`:    `NOT (CASE WHEN jsonb_typeof(doc->'brand') = 'null' THEN FALSE ELSE doc->>'brand' = name END)`,
		`doc.brand != page.title`: `CASE WHEN jsonb_typeof(doc->'brand') = 'null' AND page->>'title' IS NOT NULL THEN TRUE ELSE doc->>'brand' != page->>'title' END`,
	} {
		ast, issues := env.Compile(expr)
		require.NoError(t, issues.Err(), expr)
		got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(legacyNullTest{postgres.New()})}, opts...)...)
		require.NoError(t, err, expr)
		require.Equal(t, want, got, expr)
	}
}
