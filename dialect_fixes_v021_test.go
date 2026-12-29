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
)

// CEL's / of two ints truncates toward zero and its % takes the sign of the
// dividend; a divisor that is not an int literal is NULLIF(d, 0), and an int
// literal divisor is bound as it is, without NULLIF (SPEC.md, "Integer
// division").
func TestIntegerDivision(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`age / -7 == 4`: {
			postgres.New():   {sql: `age / -7 = 4`, params: `age / $1 = $2`},
			mysql.New():      {sql: `age DIV -7 = 4`, params: `age DIV ? = ?`},
			duckdb.New():     {sql: `age // -7 = 4`},
			bigquery.New():   {sql: `DIV(age, -7) = 4`, params: `DIV(age, @p1) = @p2`},
			spark.New():      {sql: `age div -7 = 4`},
			opensearch.New(): {sql: `age / -7 = 4`},
		},
		`age * 2 / (age % 3) == 1`: {
			mysql.New():      {sql: `age * 2 DIV NULLIF(MOD(age, 3), 0) = 1`},
			bigquery.New():   {sql: `DIV(age * 2, NULLIF(MOD(age, 3), 0)) = 1`},
			opensearch.New(): {sql: `age * 2 / NULLIF(age % 3, 0) = 1`},
		},
		`age - age / 2 == 1`: {
			duckdb.New(): {sql: `age - age // 2 = 1`},
		},
		// Double division is not affected.
		`double(age) / 2.0 > 1.0`: {
			mysql.New(): {sql: `CAST(age AS DOUBLE) / 2.0 > 1.0`},
		},
	})
}

// A literal 0 divisor fails conversion on every dialect.
func TestIntegerDivisionByLiteralZero(t *testing.T) {
	env := fixesEnv(t)
	for _, expr := range []string{`age / 0 == 1`, `age % 0 == 1`, `(age + 1) / 0 > 1`} {
		ast, issues := env.Compile(expr)
		require.NoError(t, issues.Err(), expr)
		for _, d := range []dialect.Dialect{postgres.New(), mysql.New(), sqlite.New(), duckdb.New(), bigquery.New(), spark.New(), opensearch.New()} {
			opts := append(append([]cel2sql.ConvertOption{}, fixesOpts...), cel2sql.WithDialect(d))
			_, err := cel2sql.Convert(ast, opts...)
			require.ErrorIs(t, err, cel2sql.ErrInvalidArguments, "%s on %s", expr, d.Name())
			_, err = cel2sql.ConvertParameterized(ast, opts...)
			require.ErrorIs(t, err, cel2sql.ErrInvalidArguments, "%s on %s (parameterized)", expr, d.Name())
		}
	}
}

// A JSON int is cast to the dialect's integer type as an operand of / or %,
// and in the argument of timestamp(), through arithmetic only; compared, or
// below a call that is not arithmetic, it keeps the numeric form (SPEC.md,
// "JSON numbers").
func TestJSONIntInIntegerDivision(t *testing.T) {
	runFixes(t, numbersEnv(t), numbersOpts, map[string]map[dialect.Dialect]fixWant{
		`counts.one % counts.two == 1`: {
			postgres.New():   {sql: `MOD(CAST(counts->>'one' AS BIGINT), NULLIF(CAST(counts->>'two' AS BIGINT), 0)) = 1`},
			sqlite.New():     {sql: `MOD(CAST(json_extract(counts, '$.one') AS INTEGER), NULLIF(CAST(json_extract(counts, '$.two') AS INTEGER), 0)) = 1`},
			opensearch.New(): {sql: `((counts.one)) % NULLIF(((counts.two)), 0) = 1`},
		},
		`(counts.one * 3) / 2 == counts.two`: {
			mysql.New(): {sql: `CAST(counts->>'$.one' AS SIGNED) * 3 DIV 2 = (counts->>'$.two') + 0`},
		},
		`age / 2 == counts.one`: {
			duckdb.New(): {sql: `age // 2 = (counts->>'one')::DOUBLE`},
		},
		`timestamp(counts.one * 60).getFullYear() == 1970`: {
			bigquery.New(): {sql: `EXTRACT(YEAR FROM TIMESTAMP_SECONDS(CAST(JSON_VALUE(counts, '$.one') AS INT64) * 60)) = 1970`},
		},
	})
}

// size() of map() or filter() is guarded by the list it ranges over when that
// list may be NULL: a list column (not on BigQuery), a list read from a JSON
// key and a split (on BigQuery too). size(a + b) takes no COALESCE (SPEC.md,
// "NULL list columns").
func TestSizeOfListsThatMayBeNull(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`size(lists.labels.filter(l, l != "x")) == 0`: {
			postgres.New(): {sql: `CASE WHEN lists->'labels' IS NOT NULL THEN COALESCE(ARRAY_LENGTH(ARRAY(SELECT l FROM jsonb_array_elements_text(lists->'labels') AS l WHERE l IS DISTINCT FROM 'x'), 1), 0) END = 0`},
			bigquery.New(): {sql: `CASE WHEN JSON_QUERY(lists, '$.labels') IS NOT NULL THEN ARRAY_LENGTH(ARRAY(SELECT l FROM UNNEST(JSON_VALUE_ARRAY(JSON_QUERY(lists, '$.labels'))) AS l WHERE l IS DISTINCT FROM 'x')) END = 0`},
		},
		`size(name.split(" ").map(w, w + "!")) == 0`: {
			bigquery.New(): {sql: `CASE WHEN SPLIT(name, ' ') IS NOT NULL THEN ARRAY_LENGTH(ARRAY(SELECT w || '!' FROM UNNEST(SPLIT(name, ' ')) AS w)) END = 0`},
		},
		`size(tags.filter(x, x != "a")) == 0`: {
			bigquery.New(): {sql: `ARRAY_LENGTH(ARRAY(SELECT x FROM UNNEST(tags) AS x WHERE x IS DISTINCT FROM 'a')) = 0`},
		},
		`size(tags + tags) == 0`: {
			postgres.New(): {sql: `CARDINALITY(tags || tags) = 0`},
			duckdb.New():   {sql: `array_length(tags || tags) = 0`},
			bigquery.New(): {sql: `ARRAY_LENGTH(tags || tags) = 0`},
			spark.New():    {sql: `array_size(tags || tags) = 0`},
		},
	})
}

// A timestamp moved by a sum or difference of durations is moved by each in
// turn, with the sign it has in the whole; a conditional duration is an
// interval value, refused on MySQL (SPEC.md, "Durations").
func TestTimestampMovedByComputedDuration(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`created_at - (duration("1h") - duration("1m")) < created_at`: {
			postgres.New():   {sql: `created_at - INTERVAL '1 HOUR' + INTERVAL '1 MINUTE' < created_at`},
			sqlite.New():     {sql: `julianday(created_at, '-1 hours', '+1 minutes') < julianday(created_at)`},
			bigquery.New():   {sql: `TIMESTAMP_ADD(TIMESTAMP_SUB(created_at, INTERVAL 1 HOUR), INTERVAL 1 MINUTE) < created_at`},
			opensearch.New(): {sql: `DATE_ADD(DATE_SUB(created_at, INTERVAL 1 HOUR), INTERVAL 1 MINUTE) < created_at`},
		},
		`created_at + (duration("1h") + (duration("1m") - duration("1s"))) < created_at`: {
			mysql.New(): {sql: `created_at + INTERVAL 1 HOUR + INTERVAL 1 MINUTE - INTERVAL 1 SECOND < created_at`},
		},
		`(created_at - (duration("1h") + duration("1m"))).getHours() == 1`: {
			sqlite.New(): {sql: `CAST(strftime('%H', strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', created_at, '-1 hours'), '-1 minutes')) AS INTEGER) = 1`},
		},
		`created_at - (age > 30 ? duration("1h") : duration("2h")) < created_at`: {
			bigquery.New(): {sql: `created_at - (CASE age > 30 WHEN TRUE THEN INTERVAL 1 HOUR WHEN FALSE THEN INTERVAL 2 HOUR END) < created_at`},
		},
	})
}

// A duration that is a value, in a list or a conditional moving a timestamp,
// fails where the dialect has no interval value.
func TestDurationValuesRefused(t *testing.T) {
	env := fixesEnv(t)
	cases := map[string][]dialect.Dialect{
		`duration("1h") in [duration("60m")]`:                                    {mysql.New(), sqlite.New(), opensearch.New()},
		`created_at + (age > 30 ? duration("1h") : duration("2h")) < created_at`: {mysql.New()},
	}
	for expr, dialects := range cases {
		ast, issues := env.Compile(expr)
		require.NoError(t, issues.Err(), expr)
		for _, d := range dialects {
			opts := append(append([]cel2sql.ConvertOption{}, fixesOpts...), cel2sql.WithDialect(d))
			_, err := cel2sql.Convert(ast, opts...)
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, "%s on %s", expr, d.Name())
		}
	}
}

// On Spark an element compared with an operand that CEL may reject is
// compared only where the operand's failure test is TRUE; a literal, a
// column and another element have none, and a conditional tests its
// condition, or each branch that has a test (SPEC.md, "Comprehensions on
// Spark").
func TestSparkElementFailureTest(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`!tags.exists(x, x == (age > 30 ? name + "!" : "x"))`: {
			spark.New(): {sql: `NOT exists(tags, x -> CASE WHEN CASE age > 30 WHEN TRUE THEN concat(name, '!') IS NOT NULL WHEN FALSE THEN TRUE END THEN x <=> (CASE age > 30 WHEN TRUE THEN concat(name, '!') WHEN FALSE THEN 'x' END) END)`},
		},
		`!tags.exists(x, x == (age > 30 ? name : "x"))`: {
			spark.New(): {sql: `NOT exists(tags, x -> CASE WHEN (age > 30) IS NOT NULL THEN x <=> (CASE age > 30 WHEN TRUE THEN name WHEN FALSE THEN 'x' END) END)`},
		},
		`!tags.exists(x, x == name)`: {
			spark.New(): {sql: `NOT exists(tags, x -> x <=> name)`},
		},
		`tags.all(x, tags.exists(y, y != x))`: {
			spark.New(): {sql: `forall(tags, x -> exists(tags, y -> NOT (y <=> x)))`},
		},
		`size(tags.filter(x, x != name + "!")) == 0`: {
			spark.New(): {sql: `array_size(filter(tags, x -> CASE WHEN concat(name, '!') IS NOT NULL THEN NOT (x <=> concat(name, '!')) END)) = 0`},
		},
		`![["a"]].exists(l, l == tags + ["b"])`: {
			spark.New(): {sql: `NOT exists(array(array('a')), l -> CASE WHEN tags || array('b') IS NOT NULL THEN l <=> tags || array('b') END)`},
		},
	})
}

// Review of the v0.21.0 sync (PR #276): a JSON uint is cast to the dialect's
// unsigned type; an accessor that is more than one SQL term keeps its
// grouping as an operand of integer division; and on PostgreSQL, whose
// EXTRACT is a numeric, an accessor in an operand of / is cast to BIGINT so
// that the division truncates, at any depth of the arithmetic.
func TestIntegerDivisionReviewFollowUps(t *testing.T) {
	env, err := cel.NewEnv(cel.Variable("ucounts", cel.MapType(cel.StringType, cel.UintType)))
	require.NoError(t, err)
	runFixes(t, env, []cel2sql.ConvertOption{cel2sql.WithJSONVariables("ucounts")}, map[string]map[dialect.Dialect]fixWant{
		`ucounts.big / 2u == 4611686018427387904u`: {
			mysql.New():    {sql: `CAST(ucounts->>'$.big' AS UNSIGNED) DIV 2 = 4611686018427387904`},
			duckdb.New():   {sql: `CAST(ucounts->>'big' AS UBIGINT) // 2 = 4611686018427387904`},
			postgres.New(): {sql: `CAST(ucounts->>'big' AS BIGINT) / 2 = 4611686018427387904`},
		},
	})
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`created_at.getMonth() / 2 == 2`: {
			postgres.New():   {sql: `CAST(EXTRACT(MONTH FROM created_at) - 1 AS BIGINT) / 2 = 2`},
			mysql.New():      {sql: `(EXTRACT(MONTH FROM created_at) - 1) DIV 2 = 2`},
			sqlite.New():     {sql: `(CAST(strftime('%m', created_at) AS INTEGER) - 1) / 2 = 2`},
			duckdb.New():     {sql: `(EXTRACT(MONTH FROM created_at) - 1) // 2 = 2`},
			spark.New():      {sql: `(EXTRACT(MONTH FROM created_at) - 1) div 2 = 2`},
			opensearch.New(): {sql: `(EXTRACT(MONTH FROM created_at) - 1) / 2 = 2`},
		},
		`created_at.getDayOfWeek() % 2 == 1`: {
			mysql.New():      {sql: `MOD(DAYOFWEEK(created_at) - 1, 2) = 1`},
			postgres.New():   {sql: `MOD(EXTRACT(DOW FROM created_at), 2) = 1`},
			opensearch.New(): {sql: `(DAYOFWEEK(created_at) - 1) % 2 = 1`},
		},
		`created_at.getFullYear() / 100 == 20`: {
			postgres.New(): {sql: `CAST(EXTRACT(YEAR FROM created_at) AS BIGINT) / 100 = 20`},
			duckdb.New():   {sql: `EXTRACT(YEAR FROM created_at) // 100 = 20`},
		},
		`(created_at.getFullYear() + 1) / 100 == 20`: {
			postgres.New(): {sql: `(CAST(EXTRACT(YEAR FROM created_at) AS BIGINT) + 1) / 100 = 20`},
		},
		`age / (created_at.getMonth() + 1) == 1`: {
			postgres.New(): {sql: `age / NULLIF(CAST(EXTRACT(MONTH FROM created_at) - 1 AS BIGINT) + 1, 0) = 1`},
			mysql.New():    {sql: `age DIV NULLIF((EXTRACT(MONTH FROM created_at) - 1) + 1, 0) = 1`},
		},
		// Only / is affected: MOD of a numeric keeps the sign of the dividend.
		`created_at.getFullYear() * 2 > 1`: {
			postgres.New(): {sql: `EXTRACT(YEAR FROM created_at) * 2 > 1`},
		},
	})
}
