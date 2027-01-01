package cel2sql_test

import (
	"errors"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/require"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"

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

// Checks for conformance suite v0.23.0.

func allDialects() []dialect.Dialect {
	return []dialect.Dialect{postgres.New(), mysql.New(), sqlite.New(), duckdb.New(), bigquery.New(), spark.New(), opensearch.New()}
}

// v023Env declares a dyn JSON variable and JSON lists of numbers beside the
// variables of fixesEnv.
func v023Env(t *testing.T) (*cel.Env, []cel2sql.ConvertOption) {
	t.Helper()
	env, err := fixesEnv(t).Extend(
		cel.Variable("labels", cel.DynType),
		cel.Variable("nums", cel.MapType(cel.StringType, cel.ListType(cel.IntType))),
		cel.Variable("page", cel.MapType(cel.StringType, cel.StringType)),
	)
	require.NoError(t, err)
	return env, []cel2sql.ConvertOption{cel2sql.WithJSONVariables("doc", "lists", "labels", "nums", "page")}
}

// The output length is checked on the SQL written: a long last term fails,
// inline and parameterized (SPEC.md, "Limits").
func TestOutputLengthCountsTheLastTerm(t *testing.T) {
	ast, issues := fixesEnv(t).Compile(`name == "` + strings.Repeat("a", 60000) + `"`)
	require.NoError(t, issues.Err())
	for _, d := range allDialects() {
		opts := append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, fixesOpts...)
		_, err := cel2sql.Convert(ast, opts...)
		require.ErrorIs(t, err, cel2sql.ErrMaxOutputLengthExceeded, d.Name())
		_, err = cel2sql.ConvertParameterized(ast, opts...)
		require.ErrorIs(t, err, cel2sql.ErrMaxOutputLengthExceeded, d.Name())
	}
}

// Nested past the default depth of 100, every dialect fails with a limit
// error and never exhausts the stack (SPEC.md, "Limits"). The conversion
// recurses about seven frames, some 2 KiB, per level of the expression, and
// stops at the depth limit, so 200-deep input reaches only level 100. Go
// grows a stack by doubling it, and the deepest of these conversions needs a
// 256 KiB stack in a plain build and 512 KiB under CI's flags (-race
// -covermode=atomic -coverprofile, which enlarge frames); measured with
// CEL2SQL_STACK_PROBE_KB, which sets the budget in KiB, by halving the
// budget until the run fails. The budget, 2 MiB, is 4x the larger: room for
// the toolchain to grow frames, and far below the default 1 GB. The CEL
// parser stops near 250 levels, so input deep enough that a recursion past
// the depth limit would overflow this budget is built by hand in
// TestDeepHandBuiltASTNeverExhaustsTheStack.
func TestDeepInputNeverExhaustsTheStack(t *testing.T) {
	env := fixesEnv(t)
	deep := map[string]string{
		"arithmetic":   "age" + strings.Repeat(" + 1", 200) + " > 0",
		"conditionals": "(" + strings.Repeat("age > 1 ? (", 200) + "1" + strings.Repeat(") : 0", 200) + ") == 1",
		"lists":        `"x" in ` + strings.Repeat("(age > 1 ? ", 200) + "tags" + strings.Repeat(" : tags)", 200),
	}
	asts := map[string]*cel.Ast{}
	for name, expr := range deep {
		ast, issues := env.Compile(expr)
		require.NoError(t, issues.Err(), name)
		asts[name] = ast
	}
	// Inside the limit, the same shapes convert on the same small stack.
	shallow, issues := env.Compile("age" + strings.Repeat(" + 1", 40) + " > 0")
	require.NoError(t, issues.Err())
	budget := 2 << 20
	if kb, err := strconv.Atoi(os.Getenv("CEL2SQL_STACK_PROBE_KB")); err == nil {
		budget = kb << 10
	}
	saved := debug.SetMaxStack(budget)
	defer debug.SetMaxStack(saved)
	for _, d := range allDialects() {
		done := make(chan error, 1)
		go func() {
			_, err := cel2sql.Convert(shallow, append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, fixesOpts...)...)
			done <- err
		}()
		require.NoError(t, <-done, d.Name())
	}
	for name, ast := range asts {
		for _, d := range allDialects() {
			done := make(chan error, 2)
			go func() {
				opts := append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, fixesOpts...)
				_, err := cel2sql.Convert(ast, opts...)
				done <- err
				_, err = cel2sql.ConvertParameterized(ast, opts...)
				done <- err
			}()
			for range 2 {
				err := <-done
				require.ErrorIs(t, err, cel2sql.ErrMaxDepthExceeded, "%s on %s", name, d.Name())
			}
		}
	}
}

// A Spark filter() of a filter() whose predicates can fail is written in one
// pass at each level, so its SQL grows linearly with the nesting (SPEC.md,
// "Comprehensions on Spark").
func TestSparkNestedFilterGrowsLinearly(t *testing.T) {
	env := fixesEnv(t)
	size := func(depth int) int {
		expr := "tags" + strings.Repeat(`.filter(x, x != doc.title + "!")`, depth)
		ast, issues := env.Compile("size(" + expr + ") == 0")
		require.NoError(t, issues.Err())
		got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(spark.New())}, fixesOpts...)...)
		require.NoError(t, err)
		require.Equal(t, depth, strings.Count(got, "aggregate("))
		return len(got)
	}
	one, two, three := size(1), size(2), size(3)
	require.Equal(t, two-one, three-two)
}

func TestV023Forms(t *testing.T) {
	env, opts := v023Env(t)
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		// A dyn JSON variable is a JSON list.
		`"z" in labels`: {
			postgres.New(): {sql: `CASE jsonb_typeof(labels) WHEN 'array' THEN 'z' = ANY(ARRAY(SELECT jsonb_array_elements_text(labels))) WHEN 'object' THEN labels->'z' IS NOT NULL END`},
			mysql.New():    {sql: `CASE JSON_TYPE(labels) WHEN 'ARRAY' THEN JSON_OVERLAPS(JSON_ARRAY('z'), labels) WHEN 'OBJECT' THEN 'z' MEMBER OF(JSON_KEYS(labels)) END`},
			bigquery.New(): {sql: `CASE JSON_TYPE(labels) WHEN 'array' THEN 'z' IN UNNEST(JSON_VALUE_ARRAY(labels)) WHEN 'object' THEN labels['z'] IS NOT NULL END`},
		},
		`labels[0] == "x"`: {
			postgres.New(): {sql: `CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->>0 END = 'x'`},
			duckdb.New():   {sql: `labels->>0 = 'x'`},
			mysql.New():    {sql: `CASE WHEN JSON_TYPE(labels) = 'ARRAY' THEN labels->>'$[0]' END = 'x'`},
		},
		`labels[0] > 2`: {
			postgres.New(): {sql: `(CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->>0 END)::numeric > 2`},
			duckdb.New():   {sql: `(labels->>0)::DOUBLE > 2`},
		},
		`labels.exists(x, x == "z")`: {
			postgres.New(): {sql: `EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS x WHERE x = 'z')`},
			spark.New():    {sql: `exists(from_json(labels, 'ARRAY<STRING>'), x -> x = 'z')`},
		},
		// A JSON list of ints is a typed native array.
		`1 in nums.list`: {
			postgres.New(): {sql: `1 = ANY(CAST(ARRAY(SELECT jsonb_array_elements_text(nums->'list')) AS BIGINT[]))`},
			duckdb.New():   {sql: `1 = ANY(CAST(nums->'list' AS BIGINT[]))`},
			bigquery.New(): {sql: `1 IN UNNEST(ARRAY(SELECT CAST(e AS INT64) FROM UNNEST(JSON_VALUE_ARRAY(JSON_QUERY(nums, '$.list'))) AS e))`},
		},
		`nums.list[0] / 2 == 1`: {
			postgres.New(): {sql: `CAST(CASE WHEN jsonb_typeof(nums->'list') = 'array' THEN nums->'list'->>0 END AS BIGINT) / 2 = 1`},
			duckdb.New():   {sql: `CAST((nums->'list'->>0) AS BIGINT) // 2 = 1`},
		},
		// MySQL reads an element of a list of strings as text.
		`tags[0] + name == "aA"`: {
			mysql.New(): {sql: `CONCAT(tags->>'$[0]', name) = 'aA'`},
		},
		`tags[age] + name == "aA"`: {
			mysql.New(): {sql: `CONCAT(JSON_UNQUOTE(JSON_EXTRACT(tags, CONCAT('$[', age, ']'))), name) = 'aA'`},
		},
		// An index into a literal list of lists on PostgreSQL.
		`[["a"]][0][0] + name == "aA"`: {
			postgres.New(): {sql: `(ARRAY[ARRAY['a']])[1][1] || name = 'aA'`},
		},
		// An empty branch takes the type of the other.
		`size((active ? tags : []) + ["x"]) == 1`: {
			postgres.New(): {sql: `CARDINALITY(CASE WHEN CASE active WHEN TRUE THEN tags IS NOT NULL WHEN FALSE THEN TRUE END THEN (CASE active WHEN TRUE THEN tags WHEN FALSE THEN '{}' END) || ARRAY['x'] END) = 1`},
		},
		// An iteration variable hides a JSON variable of its name, and the
		// range is read in the scope around it.
		`["x"].exists(page, doc.labels.exists(doc, doc == page))`: {
			postgres.New(): {sql: `EXISTS (SELECT 1 FROM UNNEST(ARRAY['x']) AS page WHERE EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS doc(doc) WHERE doc IS NOT DISTINCT FROM page))`},
			sqlite.New():   {sql: `EXISTS (SELECT 1 FROM json_each(json_array('x')) AS page WHERE EXISTS (SELECT 1 FROM json_each(json_extract(doc, '$.labels')) AS doc WHERE doc.value IS page.value))`},
		},
		// DuckDB duration totals are exact.
		`duration("1001ms").getMilliseconds() == 1001`: {
			duckdb.New(): {sql: `epoch_us(INTERVAL 1001 MILLISECOND) // 1000 = 1001`},
		},
	})
}

// A concatenation with a JSON list whose element type is not declared is
// refused where lists are native, and joined as JSON on MySQL; OpenSearch
// refuses membership in a conditional of lists (SPEC.md, "JSON lists" and
// "Limits").
func TestV023Refusals(t *testing.T) {
	env, opts := v023Env(t)
	refused := map[string][]dialect.Dialect{
		`size(labels + [1]) == 1`:                 {postgres.New(), sqlite.New(), duckdb.New(), bigquery.New(), spark.New()},
		`"x" in (active ? tags : ["y"])`:          {opensearch.New()},
		`["x"].exists(p, tags.exists(t, t == p))`: {opensearch.New()},
	}
	for expr, dialects := range refused {
		ast, issues := env.Compile(expr)
		require.NoError(t, issues.Err(), expr)
		for _, d := range dialects {
			_, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, opts...)...)
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, "%s on %s", expr, d.Name())
		}
	}
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		`size(labels + [1]) == 1`: {mysql.New(): {sql: `JSON_LENGTH(JSON_MERGE_PRESERVE(labels, JSON_ARRAY(1))) = 1`}},
	})
}

// deepCheckedAST builds age + 1 + ... + 1 with n additions as a checked AST,
// by hand: the CEL parser stops near 250 levels, and an AST from elsewhere
// need not.
func deepCheckedAST(n int) *cel.Ast {
	intT := &exprpb.Type{TypeKind: &exprpb.Type_Primitive{Primitive: exprpb.Type_INT64}}
	types := map[int64]*exprpb.Type{1: intT}
	refs := map[int64]*exprpb.Reference{1: {Name: "age"}}
	e := &exprpb.Expr{Id: 1, ExprKind: &exprpb.Expr_IdentExpr{IdentExpr: &exprpb.Expr_Ident{Name: "age"}}}
	id := int64(1)
	for range n {
		one := &exprpb.Expr{Id: id + 1, ExprKind: &exprpb.Expr_ConstExpr{ConstExpr: &exprpb.Constant{ConstantKind: &exprpb.Constant_Int64Value{Int64Value: 1}}}}
		e = &exprpb.Expr{Id: id + 2, ExprKind: &exprpb.Expr_CallExpr{CallExpr: &exprpb.Expr_Call{Function: "_+_", Args: []*exprpb.Expr{e, one}}}}
		types[id+1], types[id+2] = intT, intT
		refs[id+2] = &exprpb.Reference{OverloadId: []string{"add_int64"}}
		id += 2
	}
	return cel.CheckedExprToAst(&exprpb.CheckedExpr{Expr: e, TypeMap: types, ReferenceMap: refs, SourceInfo: &exprpb.SourceInfo{}})
}

// A hand-built AST 20,000 levels deep fails with the depth limit before
// cel-go's recursive conversion to protobuf form, or any pass of the
// converter, can exhaust a 2 MiB stack (see TestDeepInputNeverExhaustsTheStack);
// one inside the limit still converts.
func TestDeepHandBuiltASTNeverExhaustsTheStack(t *testing.T) {
	deep, shallow := deepCheckedAST(20000), deepCheckedAST(40)
	saved := debug.SetMaxStack(2 << 20)
	defer debug.SetMaxStack(saved)
	for _, d := range allDialects() {
		done := make(chan error, 4)
		go func() {
			_, err := cel2sql.Convert(deep, cel2sql.WithDialect(d))
			done <- err
			_, err = cel2sql.ConvertParameterized(deep, cel2sql.WithDialect(d))
			done <- err
			_, _, err = cel2sql.AnalyzeQuery(deep, cel2sql.WithDialect(d))
			done <- err
			_, err = cel2sql.Convert(shallow, cel2sql.WithDialect(d))
			done <- err
		}()
		for range 3 {
			require.ErrorIs(t, <-done, cel2sql.ErrMaxDepthExceeded, d.Name())
		}
		require.NoError(t, <-done, d.Name())
	}
}

// unsafeName is a name the CEL parser rejects, which a checked AST from
// elsewhere may still hold.
const unsafeName = "x; DROP TABLE people; --"

// renamed compiles expr and renames, in its checked AST, every identifier,
// selected field and iteration variable named from to unsafeName.
func renamed(t *testing.T, env *cel.Env, expr, from string) *cel.Ast {
	const to = unsafeName
	t.Helper()
	ast, issues := env.Compile(expr)
	require.NoError(t, issues.Err(), expr)
	checked, err := cel.AstToCheckedExpr(ast)
	require.NoError(t, err)
	var walk func(e *exprpb.Expr)
	walk = func(e *exprpb.Expr) {
		if e == nil {
			return
		}
		switch k := e.GetExprKind().(type) {
		case *exprpb.Expr_IdentExpr:
			if k.IdentExpr.GetName() == from {
				k.IdentExpr.Name = to
			}
		case *exprpb.Expr_SelectExpr:
			if k.SelectExpr.GetField() == from {
				k.SelectExpr.Field = to
			}
			walk(k.SelectExpr.GetOperand())
		case *exprpb.Expr_CallExpr:
			walk(k.CallExpr.GetTarget())
			for _, a := range k.CallExpr.GetArgs() {
				walk(a)
			}
		case *exprpb.Expr_ListExpr:
			for _, el := range k.ListExpr.GetElements() {
				walk(el)
			}
		case *exprpb.Expr_ComprehensionExpr:
			c := k.ComprehensionExpr
			if c.GetIterVar() == from {
				c.IterVar = to
			}
			for _, x := range []*exprpb.Expr{c.GetIterRange(), c.GetAccuInit(), c.GetLoopCondition(), c.GetLoopStep(), c.GetResult()} {
				walk(x)
			}
		}
	}
	walk(checked.GetExpr())
	for id, ref := range checked.GetReferenceMap() {
		if ref.GetName() == from {
			checked.ReferenceMap[id].Name = to
		}
	}
	return cel.CheckedExprToAst(checked)
}

// A table, a field or an iteration variable whose name is not a safe SQL
// identifier fails with ErrInvalidFieldName on every dialect, on the paths
// that write the name themselves rather than through visitIdent and
// visitSelect: the base of an index into a repeated JSON column, the source
// of a comprehension over one, and the alias or lambda parameter of an
// iteration variable (review of PR #280).
func TestUnsafeNamesAreRefusedOnRawPaths(t *testing.T) {
	const bad = unsafeName
	fields := []pg.FieldSchema{
		{Name: "notes", Type: "jsonb", IsJSON: true, IsJSONB: true, Repeated: true, ElementType: "text"},
		{Name: "meta", Type: "jsonb", IsJSON: true, IsJSONB: true},
		{Name: bad, Type: "jsonb", IsJSON: true, IsJSONB: true, Repeated: true, ElementType: "text"},
	}
	schemas := map[string]pg.Schema{"product": pg.NewSchema(fields)}
	env, err := cel.NewEnv(cel.CustomTypeProvider(pg.NewTypeProvider(schemas)), cel.Variable("product", cel.ObjectType("product")))
	require.NoError(t, err)
	opts := []cel2sql.ConvertOption{cel2sql.WithSchemas(map[string]schema.Schema{"product": schemas["product"], bad: schemas["product"]})}
	asts := map[string]*cel.Ast{
		"table, index":            renamed(t, env, `product.notes[0] == "x"`, "product"),
		"field, index":            renamed(t, env, `product.notes[0] == "x"`, "notes"),
		"table, comprehension":    renamed(t, env, `product.notes.exists(n, n == "x")`, "product"),
		"field, comprehension":    renamed(t, env, `product.notes.exists(n, n == "x")`, "notes"),
		"iteration variable":      renamed(t, env, `product.notes.exists(n, n == "x")`, "n"),
		"iteration variable 2":    renamed(t, env, `["a"].exists(n, n == "x")`, "n"),
		"table, nested JSON":      renamed(t, env, `product.meta.a.b == "x"`, "product"),
		"field, nested JSON":      renamed(t, env, `product.meta.a.b == "x"`, "meta"),
		"table, has nested":       renamed(t, env, `has(product.meta.a.b)`, "product"),
		"field, has nested":       renamed(t, env, `has(product.meta.a.b)`, "meta"),
		"table, map over JSON":    renamed(t, env, `size(product.notes.map(n, n)) == 1`, "product"),
		"iteration variable, map": renamed(t, env, `size(product.notes.map(n, n)) == 1`, "n"),
	}
	for name, ast := range asts {
		for _, d := range allDialects() {
			all := append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, opts...)
			sql, err := cel2sql.Convert(ast, all...)
			require.NotContains(t, sql, "DROP", "%s on %s", name, d.Name())
			if err != nil && !errors.Is(err, cel2sql.ErrInvalidFieldName) {
				// A dialect that refuses the construct anyway may say so
				// first; it must never write the name.
				require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, "%s on %s", name, d.Name())
				continue
			}
			require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, "%s on %s", name, d.Name())
			res, err := cel2sql.ConvertParameterized(ast, all...)
			require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, "%s on %s", name, d.Name())
			require.Nil(t, res)
		}
	}
}

// A comprehension's range is read in the scope around it on every source
// path, the list-building subquery MySQL uses included: the inner map()
// reads the JSON variable labels, not the outer iteration variable of the
// same name (review of PR #280).
func TestShadowedRangeOfABuiltList(t *testing.T) {
	env, opts := v023Env(t)
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		`labels.map(x, x).exists(labels, labels == "x")`: {
			postgres.New(): {sql: `EXISTS (SELECT 1 FROM UNNEST(ARRAY(SELECT x FROM jsonb_array_elements_text(labels) AS x)) AS labels WHERE labels = 'x')`},
			mysql.New():    {sql: `(SELECT COUNT(*) FROM (SELECT x.value AS value FROM JSON_TABLE(labels, '$[*]' COLUMNS(value TEXT PATH '$')) AS x) AS labels WHERE labels.value = 'x') > 0`},
			sqlite.New():   {sql: `EXISTS (SELECT 1 FROM json_each((SELECT json_group_array(x.value) FROM json_each(labels) AS x)) AS labels WHERE labels.value = 'x')`},
			duckdb.New():   {sql: `EXISTS (SELECT 1 FROM UNNEST(ARRAY(SELECT x FROM UNNEST(CAST(labels AS VARCHAR[])) AS _t(x))) AS _t(labels) WHERE labels = 'x')`},
			bigquery.New(): {sql: `EXISTS (SELECT 1 FROM UNNEST(ARRAY(SELECT x FROM UNNEST(JSON_VALUE_ARRAY(labels)) AS x)) AS labels WHERE labels = 'x')`},
			spark.New():    {sql: `exists(transform(from_json(labels, 'ARRAY<STRING>'), x -> x), labels -> labels = 'x')`},
		},
		`size(labels.map(x, x).filter(labels, labels == "x")) == 1`: {
			postgres.New(): {sql: `CASE WHEN labels IS NOT NULL THEN COALESCE(ARRAY_LENGTH(ARRAY(SELECT labels FROM UNNEST(ARRAY(SELECT x FROM jsonb_array_elements_text(labels) AS x)) AS labels WHERE labels = 'x'), 1), 0) END = 1`},
			mysql.New():    {sql: `CASE WHEN labels IS NOT NULL THEN COALESCE(JSON_LENGTH((SELECT JSON_ARRAYAGG(labels.value) FROM (SELECT x.value AS value FROM JSON_TABLE(labels, '$[*]' COLUMNS(value TEXT PATH '$')) AS x) AS labels WHERE labels.value = 'x')), 0) END = 1`},
			sqlite.New():   {sql: `CASE WHEN labels IS NOT NULL THEN COALESCE(json_array_length((SELECT json_group_array(labels.value) FROM json_each((SELECT json_group_array(x.value) FROM json_each(labels) AS x)) AS labels WHERE labels.value = 'x')), 0) END = 1`},
			spark.New():    {sql: `array_size(filter(transform(from_json(labels, 'ARRAY<STRING>'), x -> x), labels -> labels = 'x')) = 1`},
		},
	})
	ast, issues := env.Compile(`labels.map(x, x).exists(labels, labels == "x")`)
	require.NoError(t, issues.Err())
	_, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(opensearch.New())}, opts...)...)
	require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
}

// On PostgreSQL a JSON array source whose alias is the SQL name of a column
// alias names its column too: status is written tag, so AS tag alone would
// let tag = 'x' find the outer column (review of PR #280).
func TestSourceAliasCollidesWithColumnAlias(t *testing.T) {
	env, opts := v023Env(t)
	env, err := env.Extend(cel.Variable("status", cel.StringType))
	require.NoError(t, err)
	opts = append(opts, cel2sql.WithColumnAliases(map[string]string{"status": "tag"}))
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		`doc.labels.exists(tag, tag == "x") && status == "other"`: {
			postgres.New(): {sql: `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS tag(tag) WHERE tag = 'x') AND tag = 'other'`},
		},
	})
}
