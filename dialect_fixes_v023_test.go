package cel2sql_test

import (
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
		expr := "tags" + strings.Repeat(`.filter(x, x != doc.title)`, depth)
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
			postgres.New(): {sql: `'z' = ANY(ARRAY(SELECT jsonb_array_elements_text(labels)))`},
			mysql.New():    {sql: `JSON_OVERLAPS(JSON_ARRAY('z'), labels)`},
			bigquery.New(): {sql: `'z' IN UNNEST(JSON_VALUE_ARRAY(labels))`},
		},
		`labels[0] == "x"`: {
			postgres.New(): {sql: `labels->>0 = 'x'`},
			duckdb.New():   {sql: `labels->>0 = 'x'`},
			mysql.New():    {sql: `labels->>'$[0]' = 'x'`},
		},
		`labels[0] > 2`: {
			postgres.New(): {sql: `(labels->>0)::numeric > 2`},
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
			postgres.New(): {sql: `CAST(nums->'list'->>0 AS BIGINT) / 2 = 1`},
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
			postgres.New(): {sql: `EXISTS (SELECT 1 FROM UNNEST(ARRAY['x']) AS page WHERE EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS doc(doc) WHERE doc = page))`},
			sqlite.New():   {sql: `EXISTS (SELECT 1 FROM json_each(json_array('x')) AS page WHERE EXISTS (SELECT 1 FROM json_each(json_extract(doc, '$.labels')) AS doc WHERE doc.value = page.value))`},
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
