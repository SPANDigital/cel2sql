package cel2sql_test

import (
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v3"
	"github.com/spandigital/cel2sql/v3/dialect"
	"github.com/spandigital/cel2sql/v3/dialect/bigquery"
	"github.com/spandigital/cel2sql/v3/dialect/duckdb"
	"github.com/spandigital/cel2sql/v3/dialect/mysql"
	"github.com/spandigital/cel2sql/v3/dialect/opensearch"
	"github.com/spandigital/cel2sql/v3/dialect/postgres"
	"github.com/spandigital/cel2sql/v3/dialect/spark"
	"github.com/spandigital/cel2sql/v3/dialect/sqlite"
)

// literalDialects lists every dialect with whether a backslash is an escape
// character inside one of its quoted string literals by default.
var literalDialects = []struct {
	name             string
	dialect          dialect.Dialect
	backslashEscapes bool
}{
	{"postgres", postgres.New(), false},
	{"sqlite", sqlite.New(), false},
	{"duckdb", duckdb.New(), false},
	{"mysql", mysql.New(), true},
	{"bigquery", bigquery.New(), true},
	{"spark", spark.New(), true},
	{"opensearch", opensearch.New(), true},
}

func convertFor(t *testing.T, d dialect.Dialect, expr string) string {
	t.Helper()
	env, err := cel.NewEnv(
		cel.Variable("name", cel.StringType),
		cel.Variable("created_at", cel.TimestampType),
	)
	require.NoError(t, err)
	ast, issues := env.Compile(expr)
	require.NoError(t, issues.Err())
	sql, err := cel2sql.Convert(ast, cel2sql.WithDialect(d))
	require.NoError(t, err)
	return sql
}

// closesLiteralEarly reports whether sql, read by a database with the given
// backslash rule, contains anything other than a single string literal after
// prefix. It is a small model of how each database scans a quoted string.
func closesLiteralEarly(t *testing.T, sql, prefix string, backslashEscapes bool) bool {
	t.Helper()
	require.Greater(t, len(sql), len(prefix))
	require.Equal(t, prefix, sql[:len(prefix)])
	rest := sql[len(prefix):]
	require.Equal(t, byte('\''), rest[0], "expected a string literal after %q in %q", prefix, sql)
	i := 1
	for i < len(rest) {
		switch {
		case backslashEscapes && rest[i] == '\\':
			i += 2
		case rest[i] == '\'' && i+1 < len(rest) && rest[i+1] == '\'':
			i += 2
		case rest[i] == '\'':
			return i != len(rest)-1
		default:
			i++
		}
	}
	return true // never closed
}

// A value ending in a backslash followed by a quote must stay one literal.
// Where backslash is an escape character, doubling the quote alone lets the
// backslash consume it and the remainder of the value run on as SQL.
func TestStringLiteralBackslashCannotCloseLiteral(t *testing.T) {
	const expr = `name == "x\\' OR 1=1 -- "`
	want := map[string]string{
		"postgres":   `name = 'x\'' OR 1=1 -- '`,
		"sqlite":     `name = 'x\'' OR 1=1 -- '`,
		"duckdb":     `name = 'x\'' OR 1=1 -- '`,
		"mysql":      `name = 'x\\'' OR 1=1 -- '`,
		"opensearch": `name = 'x\\'' OR 1=1 -- '`,
		"bigquery":   `name = 'x\\\' OR 1=1 -- '`,
		"spark":      `name = 'x\\\' OR 1=1 -- '`,
	}
	for _, tc := range literalDialects {
		t.Run(tc.name, func(t *testing.T) {
			sql := convertFor(t, tc.dialect, expr)
			require.Equal(t, want[tc.name], sql)
			require.False(t, closesLiteralEarly(t, sql, "name = ", tc.backslashEscapes),
				"literal closes early in %q", sql)
		})
	}
}

// The same value inside a LIKE pattern needs both levels of escaping: the
// pattern's own, then the literal's.
func TestLikePatternBackslashCannotCloseLiteral(t *testing.T) {
	const expr = `name.startsWith("x\\' OR 1=1 -- ")`
	want := map[string]string{
		"postgres":   `name LIKE 'x\\'' OR 1=1 -- %' ESCAPE E'\\'`,
		"sqlite":     `name LIKE 'x\\'' OR 1=1 -- %' ESCAPE '\'`,
		"duckdb":     `name LIKE 'x\\'' OR 1=1 -- %' ESCAPE '\'`,
		"mysql":      `name LIKE 'x\\\\'' OR 1=1 -- %' ESCAPE '\\'`,
		"opensearch": `name LIKE 'x\\\\'' OR 1=1 -- %'`,
		"bigquery":   `name LIKE 'x\\\\\' OR 1=1 -- %'`,
		"spark":      `name LIKE 'x\\\\\' OR 1=1 -- %' ESCAPE '\\'`,
	}
	for _, tc := range literalDialects {
		t.Run(tc.name, func(t *testing.T) {
			sql := convertFor(t, tc.dialect, expr)
			require.Equal(t, want[tc.name], sql)
		})
	}
}

// Wildcards in the value are escaped for LIKE, and the backslashes that does
// are themselves escaped where the literal needs it.
func TestLikeWildcardEscapingPerDialect(t *testing.T) {
	const expr = `name.endsWith("50%_")`
	want := map[string]string{
		"postgres":   `name LIKE '%50\%\_' ESCAPE E'\\'`,
		"sqlite":     `name LIKE '%50\%\_' ESCAPE '\'`,
		"duckdb":     `name LIKE '%50\%\_' ESCAPE '\'`,
		"mysql":      `name LIKE '%50\\%\\_' ESCAPE '\\'`,
		"opensearch": `name LIKE '%50\\%\\_'`,
		"bigquery":   `name LIKE '%50\\%\\_'`,
		"spark":      `name LIKE '%50\\%\\_' ESCAPE '\\'`,
	}
	for _, tc := range literalDialects {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, want[tc.name], convertFor(t, tc.dialect, expr))
		})
	}
}

func TestStringLiteralQuoteEscapingPerDialect(t *testing.T) {
	want := map[string]string{
		"postgres": `name = 'it''s'`, "sqlite": `name = 'it''s'`, "duckdb": `name = 'it''s'`,
		"mysql": `name = 'it''s'`, "opensearch": `name = 'it''s'`,
		// Neither accepts a doubled quote on every version, so both use a backslash.
		"bigquery": `name = 'it\'s'`, "spark": `name = 'it\'s'`,
	}
	for _, tc := range literalDialects {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, want[tc.name], convertFor(t, tc.dialect, `name == "it's"`))
		})
	}
}

// BigQuery rejects a quoted string that contains a raw newline.
func TestBigQueryStringLiteralEscapesNewlines(t *testing.T) {
	require.Equal(t, `name = 'a\nb\rc'`, convertFor(t, bigquery.New(), `name == "a\nb\rc"`))
}

// PostgreSQL needs the quantity and unit quoted; SQLite needs one signed
// modifier, because '-+1 hours' makes datetime() return NULL.
func TestDurationArithmeticPerDialect(t *testing.T) {
	tests := []struct {
		expr string
		want map[string]string
	}{
		{
			expr: `created_at - duration("60m") < timestamp("2021-09-01T18:00:00Z")`,
			want: map[string]string{
				"postgres": `created_at - INTERVAL '1 HOUR' < CAST('2021-09-01T18:00:00Z' AS TIMESTAMP WITH TIME ZONE)`,
				"sqlite":   `datetime(created_at, '-1 hours') < datetime('2021-09-01T18:00:00Z')`,
				"mysql":    `created_at - INTERVAL 1 HOUR < CAST('2021-09-01T18:00:00Z' AS DATETIME)`,
			},
		},
		{
			expr: `created_at + duration("90s") < timestamp("2021-09-01T18:00:00Z")`,
			want: map[string]string{
				"postgres": `created_at + INTERVAL '90 SECOND' < CAST('2021-09-01T18:00:00Z' AS TIMESTAMP WITH TIME ZONE)`,
				"sqlite":   `datetime(created_at, '+90 seconds') < datetime('2021-09-01T18:00:00Z')`,
				"mysql":    `created_at + INTERVAL 90 SECOND < CAST('2021-09-01T18:00:00Z' AS DATETIME)`,
			},
		},
	}
	for _, tt := range tests {
		for _, tc := range literalDialects {
			want, ok := tt.want[tc.name]
			if !ok {
				continue
			}
			t.Run(tc.name+"/"+tt.expr, func(t *testing.T) {
				require.Equal(t, want, convertFor(t, tc.dialect, tt.expr))
			})
		}
	}
}
