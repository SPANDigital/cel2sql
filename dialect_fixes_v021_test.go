package cel2sql_test

import (
	"testing"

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
