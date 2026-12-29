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
	"github.com/spandigital/cel2sql/v4/pg"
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
			sqlite.New():     {sql: `CAST(json_extract(counts, '$.one') AS INTEGER) % NULLIF(CAST(json_extract(counts, '$.two') AS INTEGER), 0) = 1`},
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
			postgres.New(): {sql: `CARDINALITY(CASE WHEN tags IS NOT NULL AND tags IS NOT NULL THEN tags || tags END) = 0`},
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
			spark.New(): {sql: `array_size(CASE WHEN forall(tags, x -> (CASE WHEN concat(name, '!') IS NOT NULL THEN NOT (x <=> concat(name, '!')) END) IS NOT NULL) THEN filter(tags, x -> CASE WHEN concat(name, '!') IS NOT NULL THEN NOT (x <=> concat(name, '!')) END) END) = 0`},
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
			postgres.New(): {sql: `DIV(CAST(ucounts->>'big' AS NUMERIC), 2) = 4611686018427387904`},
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

// Review of the Rust port (applies to Go): a concatenation of lists of lists
// counts its outer elements on PostgreSQL; on MySQL an empty map() or filter()
// in a concatenation is an empty list, not NULL, and stays NULL for a NULL
// list; SQLite's MOD() is cast to INTEGER in an operand of /; a JSON int that
// is a branch of a conditional is cast; a duration conditional in a list is
// refused where durations are not values.
func TestRustPortReviewFollowUps(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`size([[1, 2], [3, 4]] + [[5, 6]]) == 3`: {
			postgres.New(): {sql: `COALESCE(ARRAY_LENGTH(ARRAY[ARRAY[1, 2], ARRAY[3, 4]] || ARRAY[ARRAY[5, 6]], 1), CARDINALITY(ARRAY[ARRAY[1, 2], ARRAY[3, 4]] || ARRAY[ARRAY[5, 6]])) = 3`},
			duckdb.New():   {sql: `array_length([[1, 2], [3, 4]] || [[5, 6]]) = 3`},
		},
		`size([1].filter(x, x > 1) + [2]) == 1`: {
			mysql.New(): {sql: `JSON_LENGTH(JSON_MERGE_PRESERVE(COALESCE((SELECT JSON_ARRAYAGG(x.value) FROM JSON_TABLE(JSON_ARRAY(1), '$[*]' COLUMNS(value TEXT PATH '$')) AS x WHERE x.value > 1), JSON_ARRAY()), JSON_ARRAY(2))) = 1`},
		},
		`size(tags.filter(x, x != "a") + tags) == 0`: {
			mysql.New(): {sql: `JSON_LENGTH(JSON_MERGE_PRESERVE(CASE WHEN tags IS NOT NULL THEN COALESCE((SELECT JSON_ARRAYAGG(x.value) FROM JSON_TABLE(tags, '$[*]' COLUMNS(value TEXT PATH '$')) AS x WHERE NOT (x.value <=> 'a')), JSON_ARRAY()) END, tags)) = 0`},
		},
		`(7 % 4) / 2 == 1`: {
			sqlite.New():   {sql: `7 % 4 / 2 = 1`},
			postgres.New(): {sql: `MOD(7, 4) / 2 = 1`},
		},
		`(age % 4) * 2 == 2`: {
			sqlite.New(): {sql: `age % 4 * 2 = 2`},
		},
		`(active ? created_at.getFullYear() : age) / 100 == 20`: {
			postgres.New(): {sql: `(CASE active WHEN TRUE THEN CAST(EXTRACT(YEAR FROM created_at) AS BIGINT) WHEN FALSE THEN age END) / 100 = 20`},
		},
		`(created_at.getFullYear() > 2000 ? age : 1) / 2 == 1`: {
			postgres.New(): {sql: `(CASE EXTRACT(YEAR FROM created_at) > 2000 WHEN TRUE THEN age WHEN FALSE THEN 1 END) / 2 = 1`},
		},
		`!tags.exists(x, x == (!active ? name : "x"))`: {
			spark.New(): {sql: `NOT exists(tags, x -> CASE WHEN (NOT active) IS NOT NULL THEN x <=> (CASE NOT active WHEN TRUE THEN name WHEN FALSE THEN 'x' END) END)`},
		},
	})
	runFixes(t, numbersEnv(t), numbersOpts, map[string]map[dialect.Dialect]fixWant{
		`(age > 1 ? counts.one : counts.two) / 2 == 0`: {
			postgres.New():   {sql: `(CASE age > 1 WHEN TRUE THEN CAST(counts->>'one' AS BIGINT) WHEN FALSE THEN CAST(counts->>'two' AS BIGINT) END) / 2 = 0`},
			bigquery.New():   {sql: `DIV(CASE age > 1 WHEN TRUE THEN CAST(JSON_VALUE(counts, '$.one') AS INT64) WHEN FALSE THEN CAST(JSON_VALUE(counts, '$.two') AS INT64) END, 2) = 0`},
			opensearch.New(): {sql: `(CASE age > 1 WHEN TRUE THEN (counts.one) WHEN FALSE THEN (counts.two) END) / 2 = 0`},
		},
		`timestamp(age > 1 ? counts.one : counts.two) < timestamp(0)`: {
			bigquery.New(): {sql: `TIMESTAMP_SECONDS(CASE age > 1 WHEN TRUE THEN CAST(JSON_VALUE(counts, '$.one') AS INT64) WHEN FALSE THEN CAST(JSON_VALUE(counts, '$.two') AS INT64) END) < TIMESTAMP_SECONDS(0)`},
		},
		// The condition is not an operand: its JSON int keeps the numeric form.
		`(counts.one > 1 ? age : 1) / 2 == 0`: {
			postgres.New(): {sql: `(CASE (counts->>'one')::numeric > 1 WHEN TRUE THEN age WHEN FALSE THEN 1 END) / 2 = 0`},
		},
	})
	for _, d := range []dialect.Dialect{mysql.New(), sqlite.New(), opensearch.New()} {
		requireConvertError(t, `(active ? duration("1h") : duration("2h")) in [duration("1h")]`, d, cel2sql.ErrUnsupportedDialectFeature)
	}
}

// On Spark a field of an element that is a row of a native list fails on a
// null row: its failure test is the row's, e IS NOT NULL, since a NULL field
// of a row that is present is CEL's null (SPEC.md, "Comprehensions on Spark";
// suite v0.22.0).
func TestSparkRowElementFieldTestsTheRow(t *testing.T) {
	provider := pg.NewTypeProvider(map[string]pg.Schema{"Employee": pg.NewSchema([]pg.FieldSchema{
		{Name: "name", Type: "text"},
		{Name: "tags", Type: "text", Repeated: true},
	})})
	env, err := cel.NewEnv(
		cel.CustomTypeProvider(provider),
		cel.Variable("employees", cel.ListType(cel.ObjectType("Employee"))),
	)
	require.NoError(t, err)
	runFixes(t, env, nil, map[string]map[dialect.Dialect]fixWant{
		`employees.exists(e, !e.tags.exists(t, t == e.name))`: {
			spark.New(): {sql: `exists(employees, e -> NOT exists(e.tags, t -> CASE WHEN e IS NOT NULL THEN t <=> e.name END))`},
		},
	})
}

// A % inside an operand of / keeps the integer casts of the /: on PostgreSQL
// the accessor in the MOD is cast. SQLite writes %, an INTEGER, which needs
// no cast (review of PR #276; suite v0.22.0).
func TestModuloInsideIntegerDivisionKeepsCasts(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`created_at.getFullYear() % 100 / 10 == 2`: {
			postgres.New(): {sql: `MOD(CAST(EXTRACT(YEAR FROM created_at) AS BIGINT), 100) / 10 = 2`},
			sqlite.New():   {sql: `CAST(strftime('%Y', created_at) AS INTEGER) % 100 / 10 = 2`},
			duckdb.New():   {sql: `MOD(EXTRACT(YEAR FROM created_at), 100) // 10 = 2`},
		},
		// Outside a division % casts nothing.
		`created_at.getFullYear() % 100 == 24`: {
			postgres.New(): {sql: `MOD(EXTRACT(YEAR FROM created_at), 100) = 24`},
			sqlite.New():   {sql: `CAST(strftime('%Y', created_at) AS INTEGER) % 100 = 24`},
		},
	})
}

// On Spark an operand of the failure test whose SQL is a boolean operator is
// parenthesised before IS NOT NULL, in a branch of a conditional as in the
// condition and the operand itself (review of PR #276).
func TestSparkFailureTestParenthesisesBooleanOperands(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`![true].exists(x, x == (active ? !active : false))`: {
			spark.New(): {sql: `NOT exists(array(TRUE), x -> CASE WHEN CASE active WHEN TRUE THEN (NOT active) IS NOT NULL WHEN FALSE THEN TRUE END THEN x <=> (CASE active WHEN TRUE THEN NOT active WHEN FALSE THEN FALSE END) END)`},
		},
		`![true].exists(x, x == (age > 1 && active))`: {
			spark.New(): {sql: `NOT exists(array(TRUE), x -> CASE WHEN (age > 1 AND active) IS NOT NULL THEN x <=> (age > 1 AND active) END)`},
		},
		// Arithmetic and a function call bind more tightly, and stay bare.
		`!tags.exists(x, x == (active ? name + "!" : "x"))`: {
			spark.New(): {sql: `NOT exists(tags, x -> CASE WHEN CASE active WHEN TRUE THEN concat(name, '!') IS NOT NULL WHEN FALSE THEN TRUE END THEN x <=> (CASE active WHEN TRUE THEN concat(name, '!') WHEN FALSE THEN 'x' END) END)`},
		},
	})
}
