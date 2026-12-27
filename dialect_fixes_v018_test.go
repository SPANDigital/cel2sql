package cel2sql_test

import (
	"context"
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/opensearch"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
)

// Outside a comparison a timestamp literal on SQLite keeps its form of
// "Timestamp literals", and arithmetic on one keeps the fraction: the operand
// of an accessor is not compared, so it is not julianday().
func TestSQLiteTimestampOutsideComparison(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`(timestamp("2024-03-08T15:25:07.500Z") + duration("1s")).getMilliseconds() == 500`: {
			sqlite.New(): {
				sql:    `CAST(substr(strftime('%f', strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', '2024-03-08T15:25:07.500Z'), '+1 seconds')), 4) AS INTEGER) = 500`,
				params: `CAST(substr(strftime('%f', strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', ?), '+1 seconds')), 4) AS INTEGER) = ?`,
			},
		},
		`timestamp("2024-03-08T15:25:07Z").getSeconds() == 7`: {
			sqlite.New(): {sql: `CAST(strftime('%S', datetime('2024-03-08T15:25:07Z')) AS INTEGER) = 7`},
		},
	})
}

// Every comparison operator compares julianday() of each side, and a
// timestamp moved by a duration and an interval keeps every modifier.
func TestSQLiteTimestampComparisonForms(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`created_at != timestamp("2024-03-08T15:25:07.5Z")`: {
			sqlite.New(): {
				sql:    `julianday(created_at) != julianday('2024-03-08T15:25:07.5Z')`,
				params: `julianday(created_at) != julianday(?)`,
			},
		},
		`created_at + duration("1h") - interval(2, DAY) >= timestamp("2024-01-01T00:00:00Z")`: {
			sqlite.New(): {sql: `julianday(created_at, '+1 hours', '-'||2||' days') >= julianday('2024-01-01T00:00:00Z')`},
		},
		`duration("90s") + created_at < timestamp("2024-01-01T00:00:00Z")`: {
			sqlite.New(): {sql: `julianday(created_at, '+90 seconds') < julianday('2024-01-01T00:00:00Z')`},
		},
	})
	requireConvertError(t, `created_at + duration("1s") < timestamp("2024-03-08T15:25:07.1234Z")`, sqlite.New(), cel2sql.ErrUnsupportedDialectFeature)
}

// A duration with a part finer than a millisecond is in microseconds, which
// SQLite takes as seconds with six decimals; the suite covers milliseconds
// only (SPEC.md, "Durations").
func TestSubSecondDurations(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`created_at + duration("1500us") < timestamp("2024-01-01T00:00:00Z")`: {
			sqlite.New():     {sql: `julianday(created_at, '+0.0015 seconds') < julianday('2024-01-01T00:00:00Z')`},
			mysql.New():      {sql: `created_at + INTERVAL 1500 MICROSECOND < CAST('2024-01-01T00:00:00Z' AS DATETIME)`},
			postgres.New():   {sql: `created_at + INTERVAL '1500 MICROSECOND' < CAST('2024-01-01T00:00:00Z' AS TIMESTAMP WITH TIME ZONE)`},
			opensearch.New(): {sql: `DATE_ADD(created_at, INTERVAL 1500 MICROSECOND) < CAST('2024-01-01T00:00:00Z' AS TIMESTAMP)`},
		},
		`created_at - duration("2001ms") < timestamp("2024-01-01T00:00:00Z")`: {
			sqlite.New(): {sql: `julianday(created_at, '-2.001 seconds') < julianday('2024-01-01T00:00:00Z')`},
			mysql.New():  {sql: `created_at - INTERVAL 2001000 MICROSECOND < CAST('2024-01-01T00:00:00Z' AS DATETIME)`},
			spark.New():  {sql: `created_at - INTERVAL 2001 MILLISECOND < CAST('2024-01-01T00:00:00Z' AS TIMESTAMP)`},
		},
		`created_at - duration("-250ms") < timestamp("2024-01-01T00:00:00Z")`: {
			sqlite.New(): {sql: `julianday(created_at, '+0.25 seconds') < julianday('2024-01-01T00:00:00Z')`},
			mysql.New():  {sql: `created_at - INTERVAL -250000 MICROSECOND < CAST('2024-01-01T00:00:00Z' AS DATETIME)`},
		},
	})
}

// Rule 8 of "Regular expression safety" beyond the suite's cases: a [ or && in
// a bracket expression is refused on MySQL, Spark and OpenSearch, wherever the
// bracket expression is, and accepted on PostgreSQL; an escaped \[ or a & that
// is not doubled is fine everywhere.
func TestNestedSetSyntaxInRegex(t *testing.T) {
	for _, d := range []dialect.Dialect{mysql.New(), spark.New(), opensearch.New()} {
		requireConvertError(t, `name.matches("a[^[]b")`, d, cel2sql.ErrInvalidRegexPattern)
		requireConvertError(t, `name.matches("(?i)x[0-9[:space:]]")`, d, cel2sql.ErrInvalidRegexPattern)
		requireConvertError(t, `name.matches("[a-z&&[^aeiou]]")`, d, cel2sql.ErrInvalidRegexPattern)
	}
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name.matches("a[^[]b")`: {
			postgres.New(): {sql: `name ~ 'a[^[]b'`},
		},
		`name.matches("[a&b\\[]")`: {
			mysql.New():    {sql: `name REGEXP '[a&b\\[]'`},
			spark.New():    {sql: `name RLIKE '[a&b\\[]'`},
			postgres.New(): {sql: `name ~ '[a&b\[]'`},
		},
	})
}

// The null-safe forms of == and != between two columns apply to the
// julianday() of each side (SPEC.md, "Timestamp comparisons on SQLite").
func TestSQLiteTimestampNullSafeComparison(t *testing.T) {
	env, err := cel.NewEnv(
		cel.Variable("created_at", cel.TimestampType),
		cel.Variable("updated_at", cel.TimestampType),
	)
	require.NoError(t, err)
	runFixes(t, env, nil, map[string]map[dialect.Dialect]fixWant{
		`updated_at != created_at`: {
			sqlite.New(): {sql: `julianday(updated_at) IS NOT julianday(created_at)`},
		},
		`!(updated_at == created_at)`: {
			sqlite.New(): {sql: `NOT (julianday(updated_at) IS julianday(created_at))`},
		},
	})
}

// Outside a comparison, arithmetic by a duration with a fraction of a second
// keeps the fraction: strftime('%Y-%m-%d %H:%M:%f', x, m), where datetime()
// would add it and drop it. A whole duration keeps datetime() on a column, as
// SPEC.md "Intervals" writes it.
func TestSQLiteFractionalDurationOutsideComparison(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`(timestamp("2024-03-08T15:25:07Z") + duration("100ms")).getMilliseconds() == 100`: {
			sqlite.New(): {
				sql:    `CAST(substr(strftime('%f', strftime('%Y-%m-%d %H:%M:%f', datetime('2024-03-08T15:25:07Z'), '+0.1 seconds')), 4) AS INTEGER) = 100`,
				params: `CAST(substr(strftime('%f', strftime('%Y-%m-%d %H:%M:%f', datetime(?), '+0.1 seconds')), 4) AS INTEGER) = ?`,
			},
		},
		`(created_at - duration("1500ms")).getMilliseconds() == 500`: {
			sqlite.New(): {sql: `CAST(substr(strftime('%f', strftime('%Y-%m-%d %H:%M:%f', created_at, '-1.5 seconds')), 4) AS INTEGER) = 500`},
		},
		`(created_at - duration("-250ms") + duration("1h")).getHours() == 1`: {
			sqlite.New(): {sql: `CAST(strftime('%H', strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', created_at, '+0.25 seconds'), '+1 hours')) AS INTEGER) = 1`},
		},
		`(created_at + duration("1h")).getMilliseconds() == 0`: {
			sqlite.New(): {sql: `CAST(substr(strftime('%f', datetime(created_at, '+1 hours')), 4) AS INTEGER) = 0`},
		},
	})
}

// In a comparison, timestamp(x) of a string that is not a literal is
// julianday(x): datetime(x) would drop the fraction of x first. Outside a
// comparison it keeps datetime(x) (SPEC.md, "Timestamp literals").
func TestSQLiteNonLiteralTimestampComparison(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`timestamp(pattern) == timestamp("2024-05-01T08:00:07.100Z")`: {
			sqlite.New(): {
				sql:    `julianday(pattern) = julianday('2024-05-01T08:00:07.100Z')`,
				params: `julianday(pattern) = julianday(?)`,
			},
		},
		`timestamp(pattern) - duration("1h") < created_at`: {
			sqlite.New(): {sql: `julianday(pattern, '-1 hours') < julianday(created_at)`},
		},
		`timestamp(pattern).getHours() == 8`: {
			sqlite.New(): {sql: `CAST(strftime('%H', datetime(pattern)) AS INTEGER) = 8`},
		},
	})
}

// In a comparison, timestamp(x) of a dyn value, such as a field of a JSON
// map, is julianday(x) too, and keeps the fraction that datetime(x) would
// drop; timestamp(ts) of a timestamp is ts, without datetime(ts).
func TestSQLiteDynTimestampComparison(t *testing.T) {
	env, err := cel.NewEnv(
		cel.Variable("page", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("created_at", cel.TimestampType),
	)
	require.NoError(t, err)
	opts := []cel2sql.ConvertOption{cel2sql.WithJSONVariables("page")}
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		`timestamp(page.seen) == created_at`: {
			sqlite.New(): {sql: `julianday(json_extract(page, '$.seen')) = julianday(created_at)`},
		},
		`timestamp(page.seen) + duration("1s") > created_at`: {
			sqlite.New(): {sql: `julianday(json_extract(page, '$.seen'), '+1 seconds') > julianday(created_at)`},
		},
		`timestamp(timestamp("2024-01-01T00:20:00.1Z")) < created_at`: {
			sqlite.New(): {sql: `julianday('2024-01-01T00:20:00.1Z') < julianday(created_at)`},
		},
		`timestamp(created_at + duration("1s")) == timestamp("2024-01-01T00:20:01.100Z")`: {
			sqlite.New(): {sql: `julianday(created_at, '+1 seconds') = julianday('2024-01-01T00:20:01.100Z')`},
		},
		`timestamp(timestamp(created_at - duration("1h")) + duration("2h")) - duration("1s") > created_at`: {
			sqlite.New(): {sql: `julianday(created_at, '-1 hours', '+2 hours', '-1 seconds') > julianday(created_at)`},
		},
		`timestamp(created_at) == created_at`: {
			sqlite.New(): {sql: `julianday(created_at) = julianday(created_at)`},
		},
	})
	if testing.Short() {
		return
	}
	// Rows on SQLite: page.seen and created_at hold fractions written with
	// other numbers of digits. CEL selects rows 1 and 2 for the equality,
	// and row 3 for <.
	ctx := context.Background()
	conn := singleConn(ctx, t, "sqlite", ":memory:")
	for _, stmt := range []string{
		`CREATE TABLE events (id INTEGER PRIMARY KEY, page TEXT, created_at TEXT)`,
		`INSERT INTO events VALUES (1, '{"seen":"2024-01-01T00:20:00.100Z"}', '2024-01-01 00:20:00.1')`,
		`INSERT INTO events VALUES (2, '{"seen":"2024-01-01 00:20:00.25"}', '2024-01-01 00:20:00.250')`,
		`INSERT INTO events VALUES (3, '{"seen":"2024-01-01T00:20:00Z"}', '2024-01-01 00:20:00.5')`,
	} {
		_, err := conn.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	checkBothForms(ctx, t, conn, env, sqlite.New(), opts, "events", `timestamp(page.seen) == created_at`, []int64{1, 2})
	checkBothForms(ctx, t, conn, env, sqlite.New(), opts, "events", `timestamp(page.seen) < created_at`, []int64{3})
	// An identity cast around arithmetic, and between two moves, was
	// datetime(created_at, '+1 seconds'), which dropped the fraction.
	checkBothForms(ctx, t, conn, env, sqlite.New(), opts, "events", `timestamp(created_at + duration("1s")) == timestamp("2024-01-01T00:20:01.100Z")`, []int64{1})
	checkBothForms(ctx, t, conn, env, sqlite.New(), opts, "events", `timestamp(created_at + duration("1s")) - duration("1s") == created_at`, []int64{1, 2, 3})
	// datetime(created_at) dropped the fraction of every row.
	checkBothForms(ctx, t, conn, env, sqlite.New(), opts, "events", `timestamp(created_at) == created_at`, []int64{1, 2, 3})
}

// The comparison writer counts each node toward the depth limit once: a
// comparison of two columns is depth 2, and each identity cast or move it
// steps through is one level more, as visiting it would be.
func TestSQLiteTimestampComparisonDepth(t *testing.T) {
	env, err := cel.NewEnv(
		cel.Variable("created_at", cel.TimestampType),
		cel.Variable("updated_at", cel.TimestampType),
	)
	require.NoError(t, err)
	convert := func(expr string, d dialect.Dialect, depth int) error {
		ast, issues := env.Compile(expr)
		require.NoError(t, issues.Err())
		opts := []cel2sql.ConvertOption{cel2sql.WithDialect(d), cel2sql.WithMaxDepth(depth)}
		if _, err := cel2sql.Convert(ast, opts...); err != nil {
			return err
		}
		_, err := cel2sql.ConvertParameterized(ast, opts...)
		return err
	}
	for _, d := range []dialect.Dialect{sqlite.New(), postgres.New()} {
		require.NoError(t, convert(`created_at == updated_at`, d, 2), d.Name())
		require.ErrorIs(t, convert(`created_at == updated_at`, d, 1), cel2sql.ErrMaxDepthExceeded, d.Name())
		require.NoError(t, convert(`created_at + duration("1s") == updated_at`, d, 3), d.Name())
		require.ErrorIs(t, convert(`created_at + duration("1s") == updated_at`, d, 2), cel2sql.ErrMaxDepthExceeded, d.Name())
		nested := "created_at"
		for range 20 {
			nested = "timestamp(" + nested + ")"
		}
		require.ErrorIs(t, convert(nested+" == updated_at", d, 10), cel2sql.ErrMaxDepthExceeded, d.Name())
		require.NoError(t, convert(nested+" == updated_at", d, 22), d.Name())
	}
	// A canceled context fails the conversion of such an operand.
	ast, issues := env.Compile(`timestamp(timestamp(created_at)) == updated_at`)
	require.NoError(t, issues.Err())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = cel2sql.Convert(ast, cel2sql.WithDialect(sqlite.New()), cel2sql.WithContext(ctx))
	require.ErrorIs(t, err, cel2sql.ErrContextCanceled)
}
