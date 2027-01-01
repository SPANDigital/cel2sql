package cel2sql_test

import (
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/duckdb"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/pg"
	"github.com/spandigital/cel2sql/v4/schema"
)

// jsonColumnsEnv declares the docs table: j, jtags and jitems are PostgreSQL
// json columns, b, btags and bitems the same as jsonb. jtags and btags hold a
// JSON array of strings, jitems and bitems a JSON array of objects.
func jsonColumnsEnv(t *testing.T) (*cel.Env, []cel2sql.ConvertOption) {
	t.Helper()
	schemas := map[string]schema.Schema{"docs": schema.NewSchema([]schema.FieldSchema{
		{Name: "id", Type: "bigint"},
		{Name: "j", Type: "json", IsJSON: true},
		{Name: "b", Type: "jsonb", IsJSON: true, IsJSONB: true},
		{Name: "jtags", Type: "json", IsJSON: true, Repeated: true, ElementType: "text"},
		{Name: "btags", Type: "jsonb", IsJSON: true, IsJSONB: true, Repeated: true, ElementType: "text"},
		{Name: "jitems", Type: "json", IsJSON: true, Repeated: true},
		{Name: "bitems", Type: "jsonb", IsJSON: true, IsJSONB: true, Repeated: true},
	})}
	env, err := cel.NewEnv(
		cel.CustomTypeProvider(pg.NewTypeProvider(schemas)),
		cel.Variable("docs", cel.ObjectType("docs")),
	)
	require.NoError(t, err)
	return env, []cel2sql.ConvertOption{cel2sql.WithSchemas(schemas)}
}

// On a PostgreSQL json column, as opposed to jsonb, the jsonb functions and
// the ? operator do not exist ("function jsonb_extract_path(json, unknown,
// unknown) does not exist"). has() on a nested path, size() of a JSON array
// and has() on the elements of a JSON array were written with them whatever
// the column's type. jsonb columns are unchanged.
func TestPostgreSQLJSONColumnUsesJSONFunctions(t *testing.T) {
	env, opts := jsonColumnsEnv(t)
	pgd := postgres.New()
	cases := []struct {
		cel  string
		want string
	}{
		// has() on a nested path.
		{`has(docs.j.a.b)`, `docs.j->'a'->'b' IS NOT NULL`},
		{`has(docs.b.a.b)`, `jsonb_extract_path(docs.b, 'a', 'b') IS NOT NULL`},
		{`!has(docs.j.a.b)`, `NOT (CASE WHEN json_typeof(docs.j->'a') = 'object' THEN docs.j->'a'->'b' IS NOT NULL END)`},
		{`has(docs.j.a.b.c)`, `docs.j->'a'->'b'->'c' IS NOT NULL`},
		{`has(docs.j.a.b) && docs.id > 1`, `docs.j->'a'->'b' IS NOT NULL AND docs.id > 1`},
		{`has(docs.j.a)`, `docs.j->'a' IS NOT NULL`},
		{`has(docs.b.a)`, `docs.b->'a' IS NOT NULL`},
		// size() of a JSON array column.
		{`size(docs.jtags) == 0`, `json_array_length(docs.jtags) = 0`},
		{`size(docs.btags) == 0`, `jsonb_array_length(docs.btags) = 0`},
		// has() on an element of a JSON array column.
		{
			`docs.jitems.exists(i, has(i.k))`,
			`EXISTS (SELECT 1 FROM json_array_elements(docs.jitems) AS i WHERE i->'k' IS NOT NULL)`,
		},
		{
			`docs.bitems.exists(i, has(i.k))`,
			`EXISTS (SELECT 1 FROM jsonb_array_elements(docs.bitems) AS i WHERE i->'k' IS NOT NULL)`,
		},
		// Membership already chose by the column's type.
		{`"x" in docs.jtags`, `'x' = ANY(ARRAY(SELECT json_array_elements_text(docs.jtags)))`},
		{`"x" in docs.btags`, `'x' = ANY(ARRAY(SELECT jsonb_array_elements_text(docs.btags)))`},
	}
	for _, tc := range cases {
		t.Run(tc.cel, func(t *testing.T) {
			ast, iss := env.Compile(tc.cel)
			require.NoError(t, iss.Err())
			got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(pgd)}, opts...)...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// An iteration variable's json type is scoped: an inner comprehension over a
// jsonb column may reuse the name of one over a json column.
func TestPostgreSQLJSONIterationVariableTypeIsScoped(t *testing.T) {
	env, opts := jsonColumnsEnv(t)
	ast, iss := env.Compile(`docs.jitems.exists(i, has(i.k)) && docs.bitems.exists(i, has(i.k)) && docs.jitems.exists(i, has(i.k))`)
	require.NoError(t, iss.Err())
	got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(postgres.New())}, opts...)...)
	require.NoError(t, err)
	assert.Equal(t, "EXISTS (SELECT 1 FROM json_array_elements(docs.jitems) AS i WHERE i->'k' IS NOT NULL)"+
		" AND EXISTS (SELECT 1 FROM jsonb_array_elements(docs.bitems) AS i WHERE i->'k' IS NOT NULL)"+
		" AND EXISTS (SELECT 1 FROM json_array_elements(docs.jitems) AS i WHERE i->'k' IS NOT NULL)", got)
}

// The jsonb forms remain the default, both through the methods of
// dialect.Dialect and for a JSON value whose type the schema does not give.
func TestPostgreSQLJSONTypeWriter(t *testing.T) {
	d := postgres.New()
	var _ dialect.JSONTypeWriter = d
	cases := []struct {
		name  string
		write func(w *strings.Builder, root, elem func() error) error
		want  string
	}{
		{"extract path", func(w *strings.Builder, root, _ func() error) error {
			return d.WriteJSONExtractPath(w, []string{"a", "b"}, root)
		}, "jsonb_extract_path(c, 'a', 'b') IS NOT NULL"},
		{"extract path jsonb", func(w *strings.Builder, root, _ func() error) error {
			return d.WriteJSONExtractPathTyped(w, true, []string{"a", "b"}, root)
		}, "jsonb_extract_path(c, 'a', 'b') IS NOT NULL"},
		{"extract path json", func(w *strings.Builder, root, _ func() error) error {
			return d.WriteJSONExtractPathTyped(w, false, []string{"a", "it's"}, root)
		}, "c->'a'->'it''s' IS NOT NULL"},
		{"array length", func(w *strings.Builder, root, _ func() error) error {
			return d.WriteJSONArrayLength(w, root)
		}, "jsonb_array_length(c)"},
		{"array length json", func(w *strings.Builder, root, _ func() error) error {
			return d.WriteJSONArrayLengthTyped(w, false, root)
		}, "json_array_length(c)"},
		{"nested membership", func(w *strings.Builder, root, elem func() error) error {
			return d.WriteNestedJSONArrayMembership(w, elem, root)
		}, "'x' = ANY(ARRAY(SELECT jsonb_array_elements_text(c)))"},
		{"nested membership json", func(w *strings.Builder, root, elem func() error) error {
			return d.WriteNestedJSONArrayMembershipTyped(w, false, elem, root)
		}, "'x' = ANY(ARRAY(SELECT json_array_elements_text(c)))"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var w strings.Builder
			root := func() error { w.WriteString("c"); return nil }
			elem := func() error { w.WriteString("'x'"); return nil }
			require.NoError(t, tc.write(&w, root, elem))
			assert.Equal(t, tc.want, w.String())
		})
	}

	// A schema field that says jsonb only by its type name keeps the jsonb forms.
	schemas := map[string]schema.Schema{"docs": schema.NewSchema([]schema.FieldSchema{
		{Name: "j", Type: "jsonb", IsJSON: true},
		{Name: "tags", Type: "jsonb", IsJSON: true, Repeated: true, ElementType: "text"},
	})}
	env, err := cel.NewEnv(
		cel.CustomTypeProvider(pg.NewTypeProvider(schemas)),
		cel.Variable("docs", cel.ObjectType("docs")),
	)
	require.NoError(t, err)
	for expr, want := range map[string]string{
		`has(docs.j.a.b)`:     `jsonb_extract_path(docs.j, 'a', 'b') IS NOT NULL`,
		`size(docs.tags) > 0`: `jsonb_array_length(docs.tags) > 0`,
	} {
		ast, iss := env.Compile(expr)
		require.NoError(t, iss.Err())
		got, err := cel2sql.Convert(ast, cel2sql.WithSchemas(schemas))
		require.NoError(t, err)
		assert.Equal(t, want, got, expr)
	}
}

// A dialect with one JSON type does not implement dialect.JSONTypeWriter: a
// json and a jsonb column give the same SQL.
func TestSingleJSONTypeDialectIgnoresJSONColumnType(t *testing.T) {
	env, opts := jsonColumnsEnv(t)
	d := duckdb.New()
	_, ok := any(d).(dialect.JSONTypeWriter)
	assert.False(t, ok)
	all := append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, opts...)
	for _, pair := range [][2]string{
		{`has(docs.j.a.b)`, `has(docs.b.a.b)`},
		{`size(docs.jtags) == 0`, `size(docs.btags) == 0`},
	} {
		var got [2]string
		for i, expr := range pair {
			ast, iss := env.Compile(expr)
			require.NoError(t, iss.Err())
			sql, err := cel2sql.Convert(ast, all...)
			require.NoError(t, err)
			got[i] = sql
		}
		assert.Equal(t, strings.NewReplacer("docs.j", "docs.b").Replace(got[0]), got[1], pair[0])
	}
}
