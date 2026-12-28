package cel2sql_test

import (
	"context"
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
)

// On Spark a comprehension is a higher-order function whose lambda takes the
// iteration variable, beyond the forms the suite covers: a map with a filter
// is transform() of filter(), the size of a built list is size() without
// COALESCE, and lambdas nest with the variables of the lambdas around them in
// scope (SPEC.md, "Comprehensions on Spark").
func TestSparkHigherOrderComprehensions(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`tags.map(x, x.startsWith("a"), x + "!").exists(y, y == "ab!")`: {
			spark.New(): {sql: `exists(transform(filter(tags, x -> x LIKE 'a%' ESCAPE '\\'), x -> concat(x, '!')), y -> y = 'ab!')`},
		},
		`size(tags.filter(x, x != "a")) > age`: {
			spark.New(): {sql: `array_size(filter(tags, x -> NOT (x <=> 'a'))) > age`},
		},
		`tags.all(x, tags.exists(y, x != y))`: {
			spark.New(): {sql: `forall(tags, x -> exists(tags, y -> NOT (x <=> y)))`},
		},
		`tags.exists_one(x, x == "a") || age > 3`: {
			spark.New(): {sql: `array_size(filter(tags, x -> x = 'a')) = 1 OR age > 3`},
		},
		`!tags.exists(x, x == name)`: {
			spark.New(): {
				sql:    `NOT exists(tags, x -> x <=> name)`,
				params: `NOT exists(tags, x -> x <=> name)`,
			},
		},
		`lists.l.exists(x, x == "a")`: {
			spark.New(): {
				sql:    `exists(from_json(get_json_object(lists, '$.l'), 'ARRAY<STRING>'), x -> x = 'a')`,
				params: `exists(from_json(get_json_object(lists, '$.l'), 'ARRAY<STRING>'), x -> x = ?)`,
			},
		},
	})
}

// A duration that is not a whole number of microseconds is refused on every
// dialect, where it was written as an interval of 0 microseconds; on SQLite,
// which computes a time to the millisecond, so is one that is not a whole
// number of milliseconds (SPEC.md, "Durations", Durations finer than a dialect
// keeps).
func TestDurationPrecision(t *testing.T) {
	all := []dialect.Dialect{postgres.New(), mysql.New(), sqlite.New(), duckdb.New(), bigquery.New(), spark.New(), opensearch.New()}
	for _, d := range all {
		requireConvertError(t, `created_at + duration("1ns") > timestamp("2024-01-01T00:00:00Z")`, d, cel2sql.ErrUnsupportedDialectFeature)
		requireConvertError(t, `created_at - duration("1500ns") > timestamp("2024-01-01T00:00:00Z")`, d, cel2sql.ErrUnsupportedDialectFeature)
		requireConvertError(t, `(created_at + duration("1h1ns")).getHours() == 1`, d, cel2sql.ErrUnsupportedDialectFeature)
	}
	requireConvertError(t, `created_at + duration("1500us") > timestamp("2024-01-01T00:00:00Z")`, sqlite.New(), cel2sql.ErrUnsupportedDialectFeature)
	requireConvertError(t, `(created_at - duration("1s1us")).getHours() == 1`, sqlite.New(), cel2sql.ErrUnsupportedDialectFeature)
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`created_at + duration("1500us") > timestamp("2024-01-01T00:00:00Z")`: {
			postgres.New(): {sql: `created_at + INTERVAL '1500 MICROSECOND' > CAST('2024-01-01T00:00:00Z' AS TIMESTAMP WITH TIME ZONE)`},
			duckdb.New():   {sql: `created_at + INTERVAL 1500 MICROSECOND > CAST('2024-01-01T00:00:00Z' AS TIMESTAMPTZ)`},
		},
		`created_at + duration("1001ms") > timestamp("2024-01-01T00:00:00Z")`: {
			sqlite.New(): {sql: `julianday(created_at, '+1.001 seconds') > julianday('2024-01-01T00:00:00Z')`},
		},
	})
}

// Outside a comparison on SQLite every move of a timestamp, by a duration or
// an interval, is one strftime('%Y-%m-%d %H:%M:%f', x, m) call, never
// datetime(x, m), which drops the fraction (SPEC.md, "Durations", Outside a
// comparison on SQLite).
func TestSQLiteTimestampArithmeticOutsideComparison(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`(created_at + interval(2, DAY)).getHours() == 1`: {
			sqlite.New(): {sql: `CAST(strftime('%H', strftime('%Y-%m-%d %H:%M:%f', created_at, '+'||2||' days')) AS INTEGER) = 1`},
		},
		`(created_at - duration("1h") - interval(1, DAY)).getMinutes() == 0`: {
			sqlite.New(): {sql: `CAST(strftime('%M', strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', created_at, '-1 hours'), '-'||1||' days')) AS INTEGER) = 0`},
		},
	})
	if testing.Short() {
		return
	}
	ctx := context.Background()
	conn := singleConn(ctx, t, "sqlite", ":memory:")
	for _, stmt := range []string{
		`CREATE TABLE events (id INTEGER PRIMARY KEY, created_at TEXT)`,
		`INSERT INTO events VALUES (1, '2024-05-01 08:00:07.1')`,
		`INSERT INTO events VALUES (2, '2024-05-01 08:00:07')`,
	} {
		_, err := conn.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	env, err := cel.NewEnv(cel.Variable("created_at", cel.TimestampType))
	require.NoError(t, err)
	// datetime(created_at, '+1 hours') dropped the fraction of row 1.
	checkBothForms(ctx, t, conn, env, sqlite.New(), nil, "events", `(created_at + duration("1h")).getMilliseconds() == 100`, []int64{1})
	checkBothForms(ctx, t, conn, env, sqlite.New(), nil, "events", `(created_at + duration("1h") + duration("100ms")).getMilliseconds() == 100`, []int64{2})
}

// timestamp(ts) of a timestamp is ts, written as ts alone on every dialect,
// in a comparison and outside one; arithmetic inside it keeps its
// parentheses. MySQL's CAST(x AS DATETIME) rounded the fraction of x, and
// SQLite's datetime(x) dropped it (SPEC.md, "Timestamp literals").
func TestTimestampOfTimestamp(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`timestamp(created_at) < timestamp("2024-01-01T00:00:00Z")`: {
			postgres.New():   {sql: `created_at < CAST('2024-01-01T00:00:00Z' AS TIMESTAMP WITH TIME ZONE)`},
			mysql.New():      {sql: `created_at < CAST('2024-01-01T00:00:00Z' AS DATETIME)`},
			duckdb.New():     {sql: `created_at < CAST('2024-01-01T00:00:00Z' AS TIMESTAMPTZ)`},
			bigquery.New():   {sql: `created_at < CAST('2024-01-01T00:00:00Z' AS TIMESTAMP)`},
			spark.New():      {sql: `created_at < CAST('2024-01-01T00:00:00Z' AS TIMESTAMP)`},
			opensearch.New(): {sql: `created_at < CAST('2024-01-01T00:00:00Z' AS TIMESTAMP)`},
			sqlite.New():     {sql: `julianday(created_at) < julianday('2024-01-01T00:00:00Z')`},
		},
		`timestamp(created_at).getHours() == 8`: {
			mysql.New():  {sql: `EXTRACT(HOUR FROM created_at) = 8`},
			sqlite.New(): {sql: `CAST(strftime('%H', created_at) AS INTEGER) = 8`},
		},
		`timestamp(created_at + duration("1h")).getHours() == 8`: {
			postgres.New(): {sql: `EXTRACT(HOUR FROM (created_at + INTERVAL '1 HOUR')) = 8`},
			mysql.New():    {sql: `EXTRACT(HOUR FROM (created_at + INTERVAL 1 HOUR)) = 8`},
		},
	})
}
