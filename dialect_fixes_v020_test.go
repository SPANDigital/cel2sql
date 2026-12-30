package cel2sql_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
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

// timestamp(n) of an int is the instant n seconds after the Unix epoch,
// written with each dialect's function from Unix seconds; Spark's cast reads
// seconds. On SQLite, in a comparison, a move of it follows 'unixepoch'
// (SPEC.md, "Timestamps from numbers").
func TestTimestampFromSeconds(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`timestamp(age) < created_at`: {
			postgres.New():   {sql: `to_timestamp(age) < created_at`},
			mysql.New():      {sql: `TIMESTAMP '1970-01-01 00:00:00' + INTERVAL age SECOND < created_at`},
			sqlite.New():     {sql: `julianday(age, 'unixepoch') < julianday(created_at)`},
			duckdb.New():     {sql: `to_timestamp(age) < created_at`},
			bigquery.New():   {sql: `TIMESTAMP_SECONDS(age) < created_at`},
			spark.New():      {sql: `CAST(age AS TIMESTAMP) < created_at`},
			opensearch.New(): {sql: `FROM_UNIXTIME(age) < created_at`},
		},
		`timestamp(1704067200) + duration("1h") < created_at`: {
			sqlite.New(): {
				sql:    `julianday(1704067200, 'unixepoch', '+1 hours') < julianday(created_at)`,
				params: `julianday(?, 'unixepoch', '+1 hours') < julianday(created_at)`,
			},
			postgres.New(): {
				sql:    `to_timestamp(1704067200) + INTERVAL '1 HOUR' < created_at`,
				params: `to_timestamp($1) + INTERVAL '1 HOUR' < created_at`,
			},
		},
		`timestamp(age).getHours() == 1`: {
			sqlite.New(): {sql: `CAST(strftime('%H', datetime(age, 'unixepoch')) AS INTEGER) = 1`},
		},
		// A string is still a cast.
		`timestamp(name) < created_at`: {
			postgres.New(): {sql: `CAST(name AS TIMESTAMP WITH TIME ZONE) < created_at`},
		},
	})
}

// On Spark every list length is array_size(), NULL for a NULL array whatever
// the settings, and exists_one() takes no list guard; size() of map() or
// filter() over a list column is guarded on PostgreSQL, MySQL, SQLite and
// DuckDB, chained ones by the list at the bottom (SPEC.md, "NULL list
// columns", "Comprehensions on Spark").
func TestListLengthsOfNullLists(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`!(tags.exists_one(x, x == "a") && age > 1)`: {
			spark.New(): {sql: `NOT (array_size(filter(tags, x -> x = 'a')) = 1 AND age > 1)`},
		},
		`!["a", "b"].exists_one(x, x == name)`: {
			spark.New(): {sql: `NOT (array_size(filter(array('a', 'b'), x -> x <=> name)) = 1)`},
		},
		`size(tags.map(x, x + "!").filter(y, y != "a!")) == 0`: {
			postgres.New(): {sql: `CASE WHEN tags IS NOT NULL THEN COALESCE(ARRAY_LENGTH(ARRAY(SELECT y FROM UNNEST(ARRAY(SELECT x || '!' FROM UNNEST(tags) AS x)) AS y WHERE y IS DISTINCT FROM 'a!'), 1), 0) END = 0`},
			bigquery.New(): {sql: `ARRAY_LENGTH(ARRAY(SELECT y FROM UNNEST(ARRAY(SELECT x || '!' FROM UNNEST(tags) AS x)) AS y WHERE y IS DISTINCT FROM 'a!')) = 0`},
			spark.New():    {sql: `array_size(filter(transform(tags, x -> concat(x, '!')), y -> NOT (y <=> 'a!'))) = 0`},
		},
		// filter() keeps an element only where the predicate is true, so it
		// stays plain; a literal list is never NULL.
		`size(["a", "b"].filter(x, x != name)) == 0`: {
			duckdb.New(): {sql: `COALESCE(array_length(ARRAY(SELECT x FROM UNNEST(['a', 'b']) AS _t(x) WHERE x IS DISTINCT FROM name)), 0) = 0`},
		},
	})
}

// On Spark an element compared with any expression is null-safe where the
// comparison is not at the top, in forall() as in exists(), and from suite
// v0.21.0 only where the expression's failure test is TRUE (SPEC.md,
// "Comprehensions on Spark").
func TestSparkElementComparedWithExpression(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`tags.all(x, x == name + "!")`: {
			spark.New():    {sql: `forall(tags, x -> CASE WHEN concat(name, '!') IS NOT NULL THEN x <=> concat(name, '!') END)`},
			postgres.New(): {sql: `CASE WHEN tags IS NOT NULL THEN NOT EXISTS (SELECT 1 FROM UNNEST(tags) AS x WHERE NOT (x = name || '!')) END`},
		},
		`tags.exists(x, x == name + "!")`: {
			spark.New(): {sql: `exists(tags, x -> x = concat(name, '!'))`},
		},
	})
}

// On MySQL, SQLite and OpenSearch a duration outside timestamp arithmetic, a
// comparison of two durations or the difference of two timestamps, has no
// value and is refused; a timestamp plus or minus a duration is not (SPEC.md,
// "Durations outside timestamp arithmetic").
func TestDurationsOutsideTimestampArithmetic(t *testing.T) {
	for _, d := range []dialect.Dialect{mysql.New(), sqlite.New(), opensearch.New()} {
		requireConvertError(t, `duration("2h") > duration("1h")`, d, cel2sql.ErrUnsupportedDialectFeature)
		requireConvertError(t, `created_at - created_at == duration("0s")`, d, cel2sql.ErrUnsupportedDialectFeature)
		requireConvertError(t, `created_at - (created_at - created_at) < created_at`, d, cel2sql.ErrUnsupportedDialectFeature)
	}
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`created_at - duration("1h") < timestamp("2024-01-01T00:00:00Z")`: {
			mysql.New(): {sql: `created_at - INTERVAL 1 HOUR < CAST('2024-01-01T00:00:00Z' AS DATETIME)`},
		},
		`duration("2h") > duration("1h")`: {
			duckdb.New():   {sql: `INTERVAL 2 HOUR > INTERVAL 1 HOUR`},
			postgres.New(): {sql: `INTERVAL '2 HOUR' > INTERVAL '1 HOUR'`},
		},
	})
}

// A timestamp minus a moved timestamp is the difference of two timestamps,
// not a move: the operand (created_at + duration) is a timestamp, not the
// duration of a shift. It is refused on MySQL, SQLite and OpenSearch, and
// BigQuery keeps the moved timestamp as an operand of -. A regression test for
// a defect found in another port (SPEC.md, "Durations outside timestamp
// arithmetic").
func TestDifferenceWithMovedTimestamp(t *testing.T) {
	const expr = `created_at - (created_at + duration("1h")) == created_at - (created_at + duration("2h"))`
	// The outer comparison here is of two timestamps, so the refusal must come
	// from the difference itself, not from a comparison of durations.
	const bare = `created_at + (created_at - (created_at + duration("1h"))) > created_at`
	for _, d := range []dialect.Dialect{mysql.New(), sqlite.New(), opensearch.New()} {
		requireConvertError(t, expr, d, cel2sql.ErrUnsupportedDialectFeature)
		requireConvertError(t, bare, d, cel2sql.ErrUnsupportedDialectFeature)
	}
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		expr: {
			bigquery.New(): {sql: `created_at - (TIMESTAMP_ADD(created_at, INTERVAL 1 HOUR)) = created_at - (TIMESTAMP_ADD(created_at, INTERVAL 2 HOUR))`},
			postgres.New(): {sql: `created_at - (created_at + INTERVAL '1 HOUR') = created_at - (created_at + INTERVAL '2 HOUR')`},
			duckdb.New():   {sql: `created_at - (created_at + INTERVAL 1 HOUR) = created_at - (created_at + INTERVAL 2 HOUR)`},
			spark.New():    {sql: `created_at - (created_at + INTERVAL 1 HOUR) = created_at - (created_at + INTERVAL 2 HOUR)`},
		},
	})
}

// size() of filter() then map() over a list column is guarded by the list at
// the bottom of the chain, in the function and the method form. A regression
// test for a defect found in another port (SPEC.md, "NULL list columns").
func TestSizeOfFilterThenMapIsGuarded(t *testing.T) {
	const pgSQL = `CASE WHEN tags IS NOT NULL THEN COALESCE(ARRAY_LENGTH(ARRAY(SELECT y FROM UNNEST(ARRAY(SELECT x FROM UNNEST(tags) AS x WHERE x IS DISTINCT FROM 'bad')) AS y), 1), 0) END = 0`
	const mySQL = `CASE WHEN tags IS NOT NULL THEN COALESCE(JSON_LENGTH((SELECT JSON_ARRAYAGG(y.value) FROM (SELECT x.value AS value FROM JSON_TABLE(tags, '$[*]' COLUMNS(value TEXT PATH '$')) AS x WHERE NOT (x.value <=> 'bad')) AS y)), 0) END = 0`
	const sqliteSQL = `CASE WHEN tags IS NOT NULL THEN COALESCE(json_array_length((SELECT json_group_array(y.value) FROM json_each((SELECT json_group_array(x.value) FROM json_each(tags) AS x WHERE x.value IS NOT 'bad')) AS y)), 0) END = 0`
	const duckSQL = `CASE WHEN tags IS NOT NULL THEN COALESCE(array_length(ARRAY(SELECT y FROM UNNEST(ARRAY(SELECT x FROM UNNEST(tags) AS _t(x) WHERE x IS DISTINCT FROM 'bad')) AS _t(y))), 0) END = 0`
	want := map[dialect.Dialect]fixWant{
		postgres.New(): {sql: pgSQL},
		mysql.New():    {sql: mySQL},
		sqlite.New():   {sql: sqliteSQL},
		duckdb.New():   {sql: duckSQL},
	}
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`size(tags.filter(x, x != "bad").map(y, y)) == 0`:  want,
		`tags.filter(x, x != "bad").map(y, y).size() == 0`: want,
	})
}

// A long chain of moves converts in linear time: telling a difference of two
// timestamps from a move reads each operand's checked type, never re-infers a
// subtree. A regression test for a defect found in another port.
func TestLongMoveChainConvertsQuickly(t *testing.T) {
	expr := "created_at" + strings.Repeat(` - duration("1h")`, 50) + " < created_at"
	ast, issues := fixesEnv(t).Compile(expr)
	require.NoError(t, issues.Err())
	for _, d := range []dialect.Dialect{postgres.New(), mysql.New(), sqlite.New(), duckdb.New(), bigquery.New(), spark.New(), opensearch.New()} {
		start := time.Now()
		_, err := cel2sql.Convert(ast, cel2sql.WithDialect(d))
		require.NoError(t, err, d.Name())
		assert.Less(t, time.Since(start), 2*time.Second, d.Name())
	}
}

// A parenthesised receiver is the same AST as a bare one, so size() of it is
// guarded likewise.
func TestSizeOfParenthesisedChainIsGuarded(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`size((tags.filter(x, x != "bad")).map(y, y)) == 0`: {
			postgres.New(): {sql: `CASE WHEN tags IS NOT NULL THEN COALESCE(ARRAY_LENGTH(ARRAY(SELECT y FROM UNNEST(ARRAY(SELECT x FROM UNNEST(tags) AS x WHERE x IS DISTINCT FROM 'bad')) AS y), 1), 0) END = 0`},
		},
	})
}

// A sum of durations is a duration, so a comparison of two sums is refused
// on MySQL, SQLite and OpenSearch like a comparison of two durations. A
// regression test for a case found in another port (SPEC.md, "Durations
// outside timestamp arithmetic").
func TestComparisonOfDurationSums(t *testing.T) {
	const expr = `duration("10s") + duration("1s") == duration("9s") + duration("2s")`
	for _, d := range []dialect.Dialect{mysql.New(), sqlite.New(), opensearch.New()} {
		requireConvertError(t, expr, d, cel2sql.ErrUnsupportedDialectFeature)
	}
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		expr: {
			postgres.New(): {sql: `INTERVAL '10 SECOND' + INTERVAL '1 SECOND' = INTERVAL '9 SECOND' + INTERVAL '2 SECOND'`},
			duckdb.New():   {sql: `INTERVAL 10 SECOND + INTERVAL 1 SECOND = INTERVAL 9 SECOND + INTERVAL 2 SECOND`},
		},
	})
}

// timestamp() of a list's size(), an int, is Unix seconds in the function and
// the method form. A regression test for a case found in another port
// (SPEC.md, "Timestamps from numbers").
func TestTimestampFromListSize(t *testing.T) {
	want := map[dialect.Dialect]fixWant{
		postgres.New(): {sql: `to_timestamp(CARDINALITY(tags)) > created_at`},
		mysql.New():    {sql: `TIMESTAMP '1970-01-01 00:00:00' + INTERVAL JSON_LENGTH(tags) SECOND > created_at`},
		sqlite.New():   {sql: `julianday(json_array_length(tags), 'unixepoch') > julianday(created_at)`},
		duckdb.New():   {sql: `to_timestamp(array_length(tags)) > created_at`},
		bigquery.New(): {sql: `TIMESTAMP_SECONDS(ARRAY_LENGTH(tags)) > created_at`},
		spark.New():    {sql: `CAST(array_size(tags) AS TIMESTAMP) > created_at`},
	}
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`timestamp(size(tags)) > created_at`:  want,
		`timestamp(tags.size()) > created_at`: want,
	})
}

// An exists_one() written as a bare comparison, <count> = 1, takes
// parentheses as the operand of another comparison, not only under NOT: on
// Spark, where it has no list guard since suite v0.20.0, and over a list
// that takes no guard elsewhere. A guarded one is a CASE already. A
// regression test for a case found in another port (SPEC.md, "Comprehensions
// on Spark").
func TestExistsOneAsComparisonOperand(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`active == tags.exists_one(x, x == "a")`: {
			spark.New():    {sql: `active = (array_size(filter(tags, x -> x = 'a')) = 1)`},
			bigquery.New(): {sql: `active = ((SELECT COUNT(*) FROM UNNEST(tags) AS x WHERE x = 'a') = 1)`},
			postgres.New(): {sql: `active = CASE WHEN tags IS NOT NULL THEN (SELECT COUNT(*) FROM UNNEST(tags) AS x WHERE x = 'a') = 1 END`},
		},
		`tags.exists_one(x, x == "a") != active`: {
			spark.New(): {sql: `(array_size(filter(tags, x -> x = 'a')) = 1) != active`},
		},
		`["a", "b"].exists_one(x, x == name) == active`: {
			postgres.New(): {sql: `((SELECT COUNT(*) FROM UNNEST(ARRAY['a', 'b']) AS x WHERE x IS NOT DISTINCT FROM name) = 1) = active`},
			spark.New():    {sql: `(array_size(filter(array('a', 'b'), x -> x <=> name)) = 1) = active`},
		},
		// Under AND it needs none.
		`tags.exists_one(x, x == "a") && active`: {
			spark.New(): {sql: `array_size(filter(tags, x -> x = 'a')) = 1 AND active`},
		},
	})
}

// size() of a conditional is the conditional of the sizes of its branches,
// each written as size() of that list by itself: NULL where the condition is
// NULL, as CEL fails there, or where the list column it picks is (no
// COALESCE(..., 0) for a list column). A regression test for a case found in
// another port (SPEC.md, "NULL list columns").
func TestSizeOfConditionalList(t *testing.T) {
	want := map[dialect.Dialect]fixWant{
		postgres.New(): {sql: `CASE active WHEN TRUE THEN CARDINALITY(tags) WHEN FALSE THEN COALESCE(ARRAY_LENGTH(ARRAY['a'], 1), 0) END = 0`},
		mysql.New():    {sql: `CASE active WHEN TRUE THEN JSON_LENGTH(tags) WHEN FALSE THEN COALESCE(JSON_LENGTH(JSON_ARRAY('a')), 0) END = 0`},
		sqlite.New():   {sql: `CASE active WHEN TRUE THEN json_array_length(tags) WHEN FALSE THEN COALESCE(json_array_length(json_array('a')), 0) END = 0`},
		duckdb.New():   {sql: `CASE active WHEN TRUE THEN array_length(tags) WHEN FALSE THEN COALESCE(array_length(['a']), 0) END = 0`},
		bigquery.New(): {sql: `CASE active WHEN TRUE THEN ARRAY_LENGTH(tags) WHEN FALSE THEN ARRAY_LENGTH(['a']) END = 0`},
		spark.New():    {sql: `CASE active WHEN TRUE THEN array_size(tags) WHEN FALSE THEN COALESCE(array_size(array('a')), 0) END = 0`},
	}
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`size(active ? tags : ["a"]) == 0`:    want,
		`(active ? tags : ["a"]).size() == 0`: want,
		// A nested conditional is written the same way, branch by branch.
		`size(active ? (age > 1 ? tags : ["b"]) : ["a"]) == 0`: {
			postgres.New(): {sql: `CASE active WHEN TRUE THEN CASE age > 1 WHEN TRUE THEN CARDINALITY(tags) WHEN FALSE THEN COALESCE(ARRAY_LENGTH(ARRAY['b'], 1), 0) END WHEN FALSE THEN COALESCE(ARRAY_LENGTH(ARRAY['a'], 1), 0) END = 0`},
		},
	})
}

// size() of a conditional of lists of lists counts the lists its branch
// holds, not their elements: CARDINALITY of the whole CASE counted every
// scalar of the two-dimensional array on PostgreSQL, 4 for [[1, 2], [3, 4]].
// Found in review of the change above.
func TestSizeOfConditionalNestedList(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`size(active ? [[1, 2], [3, 4]] : [[5, 6]]) == 2`: {
			postgres.New(): {sql: `CASE active WHEN TRUE THEN COALESCE(ARRAY_LENGTH(ARRAY[ARRAY[1, 2], ARRAY[3, 4]], 1), 0) WHEN FALSE THEN COALESCE(ARRAY_LENGTH(ARRAY[ARRAY[5, 6]], 1), 0) END = 2`},
			duckdb.New():   {sql: `CASE active WHEN TRUE THEN COALESCE(array_length([[1, 2], [3, 4]]), 0) WHEN FALSE THEN COALESCE(array_length([[5, 6]]), 0) END = 2`},
		},
	})
}

// size() of a conditional that picks an empty filter() or map() is 0: on
// MySQL JSON_ARRAYAGG over no rows is NULL, which JSON_LENGTH of the whole
// CASE kept. Each branch takes the length of its own list, COALESCE(..., 0)
// for a list a comprehension builds, guarded by the list column it ranges
// over, so that it stays NULL for a NULL column. SQLite's json_group_array
// and the ARRAY(SELECT ...) of the other dialects give an empty list there.
// Found in review of the change above.
func TestSizeOfConditionalEmptyComprehension(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`size(active ? ["a"].filter(x, x == "b") : ["c"]) == 0`: {
			mysql.New(): {sql: `CASE active WHEN TRUE THEN COALESCE(JSON_LENGTH((SELECT JSON_ARRAYAGG(x.value) FROM JSON_TABLE(JSON_ARRAY('a'), '$[*]' COLUMNS(value TEXT PATH '$')) AS x WHERE x.value = 'b')), 0) WHEN FALSE THEN COALESCE(JSON_LENGTH(JSON_ARRAY('c')), 0) END = 0`},
		},
		`size(active ? tags.filter(x, x == "b") : tags) == 0`: {
			mysql.New():    {sql: `CASE active WHEN TRUE THEN CASE WHEN tags IS NOT NULL THEN COALESCE(JSON_LENGTH((SELECT JSON_ARRAYAGG(x.value) FROM JSON_TABLE(tags, '$[*]' COLUMNS(value TEXT PATH '$')) AS x WHERE x.value = 'b')), 0) END WHEN FALSE THEN JSON_LENGTH(tags) END = 0`},
			postgres.New(): {sql: `CASE active WHEN TRUE THEN CASE WHEN tags IS NOT NULL THEN COALESCE(ARRAY_LENGTH(ARRAY(SELECT x FROM UNNEST(tags) AS x WHERE x = 'b'), 1), 0) END WHEN FALSE THEN CARDINALITY(tags) END = 0`},
			sqlite.New():   {sql: `CASE active WHEN TRUE THEN CASE WHEN tags IS NOT NULL THEN COALESCE(json_array_length((SELECT json_group_array(x.value) FROM json_each(tags) AS x WHERE x.value = 'b')), 0) END WHEN FALSE THEN json_array_length(tags) END = 0`},
			duckdb.New():   {sql: `CASE active WHEN TRUE THEN CASE WHEN tags IS NOT NULL THEN COALESCE(array_length(ARRAY(SELECT x FROM UNNEST(tags) AS _t(x) WHERE x = 'b')), 0) END WHEN FALSE THEN array_length(tags) END = 0`},
			spark.New():    {sql: `CASE active WHEN TRUE THEN array_size(filter(tags, x -> x = 'b')) WHEN FALSE THEN array_size(tags) END = 0`},
		},
	})
}

// size() of a conditional, written branch by branch, counts each conditional
// toward the depth limit, as visiting it would: size() of n nested
// conditionals of a one-element list converts at depth n + 4 and not at
// n + 3. Without the count it converted at depth 4 for every n. Found in
// review of other ports.
func TestSizeOfConditionalDepth(t *testing.T) {
	env := fixesEnv(t)
	for n := 1; n <= 4; n++ {
		list := "[1]"
		for range n {
			list = "(active ? " + list + " : [2])"
		}
		ast, issues := env.Compile("size(" + list + ") == 1")
		require.NoError(t, issues.Err())
		for _, d := range []dialect.Dialect{postgres.New(), mysql.New()} {
			_, err := cel2sql.Convert(ast, cel2sql.WithDialect(d), cel2sql.WithMaxDepth(n+4))
			require.NoError(t, err, "n=%d %s", n, d.Name())
			_, err = cel2sql.Convert(ast, cel2sql.WithDialect(d), cel2sql.WithMaxDepth(n+3))
			require.ErrorIs(t, err, cel2sql.ErrMaxDepthExceeded, "n=%d %s", n, d.Name())
		}
	}
}

// size() of an empty literal list is 0, also as a branch of a conditional:
// PostgreSQL rejects ARRAY[] ("cannot determine type of empty array") even
// in a branch that is not taken, so COALESCE(ARRAY_LENGTH(ARRAY[], 1), 0)
// failed every query. Found in review of the change above.
func TestSizeOfEmptyLiteralList(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`size(active ? tags : []) == 0`: {
			postgres.New(): {sql: `CASE active WHEN TRUE THEN CARDINALITY(tags) WHEN FALSE THEN 0 END = 0`},
			mysql.New():    {sql: `CASE active WHEN TRUE THEN JSON_LENGTH(tags) WHEN FALSE THEN 0 END = 0`},
			sqlite.New():   {sql: `CASE active WHEN TRUE THEN json_array_length(tags) WHEN FALSE THEN 0 END = 0`},
			duckdb.New():   {sql: `CASE active WHEN TRUE THEN array_length(tags) WHEN FALSE THEN 0 END = 0`},
			bigquery.New(): {sql: `CASE active WHEN TRUE THEN ARRAY_LENGTH(tags) WHEN FALSE THEN 0 END = 0`},
			spark.New():    {sql: `CASE active WHEN TRUE THEN array_size(tags) WHEN FALSE THEN 0 END = 0`},
		},
		`size([]) == 0`: {
			postgres.New(): {sql: `0 = 0`},
			mysql.New():    {sql: `0 = 0`},
		},
		`[].size() + size(tags) > 0`: {
			postgres.New(): {sql: `0 + CARDINALITY(tags) > 0`},
		},
	})
}
