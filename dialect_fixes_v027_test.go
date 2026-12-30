package cel2sql_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/bigquery"
	"github.com/spandigital/cel2sql/v4/dialect/duckdb"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
)

// Checks for conformance suite v0.27.0.

// == of two columns, a column and an element, or two elements is null-safe
// at the top of the condition too: CEL's null == null is true. A column
// compared with a literal keeps = there (SPEC.md, "NULL columns").
func TestV027NullSafeEqualityAtTop(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name == pattern`: {
			postgres.New(): {sql: "name IS NOT DISTINCT FROM pattern"},
			mysql.New():    {sql: "name <=> pattern"},
			sqlite.New():   {sql: "name IS pattern"},
			duckdb.New():   {sql: "name IS NOT DISTINCT FROM pattern"},
			bigquery.New(): {sql: "name IS NOT DISTINCT FROM pattern"},
			spark.New():    {sql: "name <=> pattern"},
		},
		`name == "a"`: {
			postgres.New(): {sql: "name = 'a'"},
			spark.New():    {sql: "name = 'a'"},
		},
		// An element against a column, at the top of exists().
		`tags.exists(t, t == name)`: {
			postgres.New(): {sql: "EXISTS (SELECT 1 FROM UNNEST(tags) AS t WHERE t IS NOT DISTINCT FROM name)"},
			spark.New():    {sql: "exists(tags, t -> t <=> name)"},
		},
		// An element of a literal list against a column.
		`[17, 45].exists(a, a == age)`: {
			postgres.New(): {sql: "EXISTS (SELECT 1 FROM UNNEST(ARRAY[17, 45]) AS a WHERE a IS NOT DISTINCT FROM age)"},
			mysql.New():    {sql: "(SELECT COUNT(*) FROM JSON_TABLE(JSON_ARRAY(17, 45), '$[*]' COLUMNS(value TEXT PATH '$')) AS a WHERE a.value <=> age) > 0"},
		},
		// The element against a literal keeps =.
		`tags.exists(t, t == "a")`: {
			postgres.New(): {sql: "EXISTS (SELECT 1 FROM UNNEST(tags) AS t WHERE t = 'a')"},
		},
	})
}

// A Spark filter() is the strict aggregate() whenever its predicate can be
// NULL where CEL fails, and exists_one() takes the forall() guard by the same
// rule (SPEC.md, "Comprehensions on Spark", A predicate that can be NULL
// where CEL fails).
func TestV027SparkStrictFilter(t *testing.T) {
	strict := func(pred string) string {
		return "array_size(aggregate(tags, CAST(array() AS ARRAY<STRING>), (__result__, t) -> CASE " + pred +
			" WHEN TRUE THEN concat(__result__, array(t)) WHEN FALSE THEN __result__ END)) = 0"
	}
	plain := func(pred string) string { return "array_size(filter(tags, t -> " + pred + ")) = 0" }
	for _, tc := range []struct{ expr, want string }{
		// Built of literals, columns and elements by ==, !=, !, && and ||.
		{`size(tags.filter(t, t == "a")) == 0`, plain("t = 'a'")},
		{`size(tags.filter(t, t != name)) == 0`, plain("NOT (t <=> name)")},
		{`size(tags.filter(t, t == name || !(t == "b"))) == 0`, plain("t <=> name OR NOT (t <=> 'b')")},
		{`size(tags.filter(t, true)) == 0`, plain("TRUE")},
		{`size(tags.filter(t, active == true)) == 0`, plain("active IS TRUE")},
		// A bare boolean column, an ordering comparison, an operand that may
		// fail.
		{`size(tags.filter(t, active)) == 0`, strict("active")},
		{`size(tags.filter(t, t > "s")) == 0`, strict("t > 's'")},
		{`size(tags.filter(t, t == "a" && age > 1)) == 0`, strict("t = 'a' AND age > 1")},
		{`size(tags.filter(t, t + "x" == name)) == 0`, strict("concat(t, 'x') = name")},
		// exists_one()
		{`tags.exists_one(t, t == name)`, "array_size(filter(tags, t -> t <=> name)) = 1"},
		{`tags.exists_one(t, t > name)`, "CASE WHEN forall(tags, t -> (t > name) IS NOT NULL) THEN array_size(filter(tags, t -> t > name)) = 1 END"},
	} {
		ast, issues := fixesEnv(t).Compile(tc.expr)
		require.NoError(t, issues.Err(), tc.expr)
		got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(spark.New())}, fixesOpts...)...)
		require.NoError(t, err, tc.expr)
		require.Equal(t, tc.want, got, tc.expr)
	}
}

// A renamed loop variable's base is truncated so that the suffix fits the
// dialect's limit on a generated name: PostgreSQL 63 bytes, MySQL 256,
// BigQuery 300, and none on SQLite, DuckDB and Spark (SPEC.md, "JSON lists").
// MaxIdentifierLength, which bounds field names, keeps 64 on MySQL; an
// iteration variable's own name meets the alias limit (TestV028LoopVariableLength).
func TestV027LoopNameLimits(t *testing.T) {
	env, opts := v023Env(t)
	require.Equal(t, 64, mysql.New().MaxIdentifierLength())
	require.Equal(t, 0, spark.New().MaxIdentifierLength())
	for _, tc := range []struct {
		d     dialect.Dialect
		n     int // the iteration variable's length
		limit int // 0: none
	}{
		{postgres.New(), 63, 63}, {mysql.New(), 64, 256}, {bigquery.New(), 300, 300},
		{sqlite.New(), 400, 0}, {duckdb.New(), 400, 0}, {spark.New(), 400, 0},
	} {
		inner := strings.Repeat("a", tc.n)
		expr := `["x"].exists(` + strings.ToUpper(inner) + `, labels.exists(` + inner + `, ` + inner + ` == ` + strings.ToUpper(inner) + `))`
		ast, issues := env.Compile(expr)
		require.NoError(t, issues.Err())
		got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(tc.d), cel2sql.WithMaxOutputLength(1 << 16)}, opts...)...)
		require.NoError(t, err, tc.d.Name())
		want := inner + "_1"
		if tc.limit > 0 && len(want) > tc.limit {
			want = inner[:tc.limit-2] + "_1"
		}
		require.Contains(t, got, want, tc.d.Name())
		require.NotContains(t, got, want[:len(want)-2]+"a_1", tc.d.Name())
	}
}

// The SQL name of a variable, its column alias, counts as a name taken,
// compared ignoring case, and exactly too (SPEC.md, "JSON lists").
func TestV027LoopNameColumnAlias(t *testing.T) {
	env, opts := v023Env(t)
	for _, alias := range []string{"years", "YEARS"} {
		aliased := append(append([]cel2sql.ConvertOption{}, opts...), cel2sql.WithColumnAliases(map[string]string{"age": alias}))
		for _, d := range []dialect.Dialect{postgres.New(), spark.New()} {
			ast, issues := env.Compile(`labels.exists(years, years == "x" || age > 1)`)
			require.NoError(t, issues.Err())
			got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, aliased...)...)
			require.NoError(t, err)
			require.Contains(t, got, "years_1", alias)
			require.Contains(t, got, alias+" > 1", alias)
		}
	}
}
