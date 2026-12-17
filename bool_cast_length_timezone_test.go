package cel2sql_test

import (
	"errors"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/ext"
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

// peopleEnv declares the variables the tests in this file use. int(bool) is
// not a CEL conversion; it is declared as the conformance suite declares it.
func peopleEnv(t *testing.T) *cel.Env {
	t.Helper()
	env, err := cel.NewEnv(
		ext.Strings(),
		cel.Variable("name", cel.StringType),
		cel.Variable("adult", cel.BoolType),
		cel.Variable("age", cel.IntType),
		cel.Variable("height", cel.DoubleType),
		cel.Variable("data", cel.BytesType),
		cel.Variable("created_at", cel.TimestampType),
		cel.Function("int", cel.Overload("int_from_bool", []*cel.Type{cel.BoolType}, cel.IntType)),
	)
	require.NoError(t, err)
	return env
}

func convertIn(t *testing.T, env *cel.Env, d dialect.Dialect, expr string) (string, error) {
	t.Helper()
	ast, issues := env.Compile(expr)
	require.NoError(t, issues.Err(), expr)
	return cel2sql.Convert(ast, cel2sql.WithDialect(d))
}

// wantByDialect is the expected SQL for one expression on each dialect.
type wantByDialect struct {
	postgres, mysql, sqlite, duckdb, bigquery, spark, opensearch string
}

func (w wantByDialect) each(yield func(name string, d dialect.Dialect, want string)) {
	yield("postgres", postgres.New(), w.postgres)
	yield("mysql", mysql.New(), w.mysql)
	yield("sqlite", sqlite.New(), w.sqlite)
	yield("duckdb", duckdb.New(), w.duckdb)
	yield("bigquery", bigquery.New(), w.bigquery)
	yield("spark", spark.New(), w.spark)
	yield("opensearch", opensearch.New(), w.opensearch)
}

func runByDialect(t *testing.T, cases map[string]wantByDialect) {
	t.Helper()
	env := peopleEnv(t)
	for expr, want := range cases {
		want.each(func(name string, d dialect.Dialect, wantSQL string) {
			t.Run(expr+"/"+name, func(t *testing.T) {
				got, err := convertIn(t, env, d, expr)
				require.NoError(t, err)
				assert.Equal(t, wantSQL, got)
			})
		})
	}
}

// PostgreSQL casts boolean to integer but not to bigint. The source type
// decides, so a boolean column or expression is cast like the literal, and
// every other source keeps the dialect's 64-bit integer type.
func TestIntFromBool(t *testing.T) {
	runByDialect(t, map[string]wantByDialect{
		`int(adult) == 1`: {
			postgres: "CAST(adult AS INTEGER) = 1", mysql: "CAST(adult AS SIGNED) = 1", sqlite: "CAST(adult AS INTEGER) = 1",
			duckdb: "CAST(adult AS BIGINT) = 1", bigquery: "CAST(adult AS INT64) = 1", spark: "CAST(adult AS BIGINT) = 1",
			opensearch: "CAST(adult AS LONG) = 1",
		},
		`int(age > 18) + age > 5`: {
			postgres: "CAST(age > 18 AS INTEGER) + age > 5", mysql: "CAST(age > 18 AS SIGNED) + age > 5",
			sqlite: "CAST(age > 18 AS INTEGER) + age > 5", duckdb: "CAST(age > 18 AS BIGINT) + age > 5",
			bigquery: "CAST(age > 18 AS INT64) + age > 5", spark: "CAST(age > 18 AS BIGINT) + age > 5",
			opensearch: "CAST(age > 18 AS LONG) + age > 5",
		},
		`int(name) == 1`: {
			postgres: "CAST(name AS BIGINT) = 1", mysql: "CAST(name AS SIGNED) = 1", sqlite: "CAST(name AS INTEGER) = 1",
			duckdb: "CAST(name AS BIGINT) = 1", bigquery: "CAST(name AS INT64) = 1", spark: "CAST(name AS BIGINT) = 1",
			opensearch: "CAST(name AS LONG) = 1",
		},
		`int(height) == 1`: {
			postgres: "CAST(height AS BIGINT) = 1", mysql: "CAST(height AS SIGNED) = 1", sqlite: "CAST(height AS INTEGER) = 1",
			duckdb: "CAST(height AS BIGINT) = 1", bigquery: "CAST(height AS INT64) = 1", spark: "CAST(height AS BIGINT) = 1",
			opensearch: "CAST(height AS LONG) = 1",
		},
	})
	// int(timestamp) is the epoch, not a cast, and is unchanged.
	got, err := convertIn(t, peopleEnv(t), postgres.New(), `int(created_at) == 1`)
	require.NoError(t, err)
	assert.Equal(t, "EXTRACT(EPOCH FROM created_at)::bigint = 1", got)
}

// MySQL and SQLite have no boolean type: TRUE is the integer 1 and casts to
// the string '1', where CEL's string(true) is "true". The CASE they use has a
// branch for false as well as for true, so that NULL stays NULL.
func TestStringFromBool(t *testing.T) {
	runByDialect(t, map[string]wantByDialect{
		`string(adult) == "true"`: {
			postgres: "CAST(adult AS TEXT) = 'true'",
			mysql:    "CASE WHEN adult THEN 'true' WHEN NOT adult THEN 'false' END = 'true'",
			sqlite:   "CASE WHEN adult THEN 'true' WHEN NOT adult THEN 'false' END = 'true'",
			duckdb:   "CAST(adult AS VARCHAR) = 'true'", bigquery: "CAST(adult AS STRING) = 'true'",
			spark: "CAST(adult AS STRING) = 'true'", opensearch: "CAST(adult AS STRING) = 'true'",
		},
		`string(age > 18 || !adult) == "false"`: {
			postgres: "CAST(age > 18 OR NOT adult AS TEXT) = 'false'",
			mysql:    "CASE WHEN age > 18 OR NOT adult THEN 'true' WHEN NOT (age > 18 OR NOT adult) THEN 'false' END = 'false'",
			sqlite:   "CASE WHEN age > 18 OR NOT adult THEN 'true' WHEN NOT (age > 18 OR NOT adult) THEN 'false' END = 'false'",
			duckdb:   "CAST(age > 18 OR NOT adult AS VARCHAR) = 'false'", bigquery: "CAST(age > 18 OR NOT adult AS STRING) = 'false'",
			spark: "CAST(age > 18 OR NOT adult AS STRING) = 'false'", opensearch: "CAST(age > 18 OR NOT adult = true AS STRING) = 'false'",
		},
		// A literal cannot be NULL, so it keeps the shorter form.
		`string(false) == "false"`: {
			postgres: "CAST(FALSE AS TEXT) = 'false'",
			mysql:    "CASE WHEN FALSE THEN 'true' ELSE 'false' END = 'false'",
			sqlite:   "CASE WHEN FALSE THEN 'true' ELSE 'false' END = 'false'",
			duckdb:   "CAST(FALSE AS VARCHAR) = 'false'", bigquery: "CAST(FALSE AS STRING) = 'false'",
			spark: "CAST(FALSE AS STRING) = 'false'", opensearch: "CAST(FALSE AS STRING) = 'false'",
		},
		// A source that is not a boolean is still a plain cast.
		`string(age) == "1"`: {
			postgres: "CAST(age AS TEXT) = '1'", mysql: "CAST(age AS CHAR) = '1'", sqlite: "CAST(age AS TEXT) = '1'",
			duckdb: "CAST(age AS VARCHAR) = '1'", bigquery: "CAST(age AS STRING) = '1'", spark: "CAST(age AS STRING) = '1'",
			opensearch: "CAST(age AS STRING) = '1'",
		},
	})
}

// size() of a string counts characters, and LENGTH counts bytes on MySQL.
// size() of a bytes value counts bytes: LENGTH, or octet_length on DuckDB,
// which has no LENGTH for a BLOB.
func TestStringAndBytesLength(t *testing.T) {
	runByDialect(t, map[string]wantByDialect{
		`size(name) == 3`: {
			postgres: "LENGTH(name) = 3", mysql: "CHAR_LENGTH(name) = 3", sqlite: "LENGTH(name) = 3", duckdb: "LENGTH(name) = 3",
			bigquery: "LENGTH(name) = 3", spark: "LENGTH(name) = 3", opensearch: "LENGTH(name) = 3",
		},
		`name.size() == 3`: {
			postgres: "LENGTH(name) = 3", mysql: "CHAR_LENGTH(name) = 3", sqlite: "LENGTH(name) = 3", duckdb: "LENGTH(name) = 3",
			bigquery: "LENGTH(name) = 3", spark: "LENGTH(name) = 3", opensearch: "LENGTH(name) = 3",
		},
		`size(name + "x") == 3`: {
			postgres: "LENGTH((name || 'x')) = 3", mysql: "CHAR_LENGTH((CONCAT(name, 'x'))) = 3", sqlite: "LENGTH((name || 'x')) = 3",
			duckdb: "LENGTH((name || 'x')) = 3", bigquery: "LENGTH((name || 'x')) = 3", spark: "LENGTH((concat(name, 'x'))) = 3",
			opensearch: "LENGTH((CONCAT(name, 'x'))) = 3",
		},
		`size(data) == 3`: {
			postgres: "LENGTH(data) = 3", mysql: "LENGTH(data) = 3", sqlite: "LENGTH(data) = 3", duckdb: "octet_length(data) = 3",
			bigquery: "LENGTH(data) = 3", spark: "LENGTH(data) = 3", opensearch: "LENGTH(data) = 3",
		},
		`data.size() == 3`: {
			postgres: "LENGTH(data) = 3", mysql: "LENGTH(data) = 3", sqlite: "LENGTH(data) = 3", duckdb: "octet_length(data) = 3",
			bigquery: "LENGTH(data) = 3", spark: "LENGTH(data) = 3", opensearch: "LENGTH(data) = 3",
		},
	})

	env := peopleEnv(t)
	got, err := convertIn(t, env, mysql.New(), `size(b"ab") == 2`)
	require.NoError(t, err)
	assert.Equal(t, "LENGTH(X'6162') = 2", got)

	// lastIndexOf computes a position from two string lengths.
	got, err = convertIn(t, env, mysql.New(), `name.lastIndexOf("a") == 1`)
	require.NoError(t, err)
	assert.Equal(t, "CASE WHEN POSITION(REVERSE('a') IN REVERSE(name)) > 0 THEN CHAR_LENGTH(name) - "+
		"POSITION(REVERSE('a') IN REVERSE(name)) - CHAR_LENGTH('a') + 1 ELSE -1 END = 1", got)
	got, err = convertIn(t, env, postgres.New(), `name.lastIndexOf("a") == 1`)
	require.NoError(t, err)
	assert.Equal(t, "CASE WHEN POSITION(REVERSE('a') IN REVERSE(name)) > 0 THEN LENGTH(name) - "+
		"POSITION(REVERSE('a') IN REVERSE(name)) - LENGTH('a') + 1 ELSE -1 END = 1", got)
}

// A bytes literal inside size() has nothing else to give it a type, so it is
// written as a binary value by itself: '\x...'::bytea on PostgreSQL and
// '\xHH...'::BLOB on DuckDB, where an untyped '\x...' is text. The literals of
// MySQL, SQLite, Spark and BigQuery are binary already. Elsewhere, as in a
// comparison with a bytes column, the literal stays untyped.
func TestBytesLiteralLength(t *testing.T) {
	cases := map[string]wantByDialect{
		// b"\xc3\xab" is ë in UTF-8: two bytes.
		`size(b"\xc3\xab") == 2`: {
			postgres: `LENGTH('\xc3ab'::bytea) = 2`, mysql: `LENGTH(X'c3ab') = 2`, sqlite: `LENGTH(X'c3ab') = 2`,
			duckdb: `octet_length('\xC3\xAB'::BLOB) = 2`, bigquery: `LENGTH(b"\303\253") = 2`, spark: `LENGTH(X'C3AB') = 2`,
		},
		// UTF-8 text: zoë is three characters in four bytes.
		`size(b"zoë") == 4`: {
			postgres: `LENGTH('\x7a6fc3ab'::bytea) = 4`, mysql: `LENGTH(X'7a6fc3ab') = 4`, sqlite: `LENGTH(X'7a6fc3ab') = 4`,
			duckdb: `octet_length('\x7A\x6F\xC3\xAB'::BLOB) = 4`, bigquery: `LENGTH(b"\172\157\303\253") = 4`,
			spark: `LENGTH(X'7A6FC3AB') = 4`,
		},
		// A quote, a backslash and a zero byte are written as hex like any other byte.
		`b"a'\\\x00".size() == 4`: {
			postgres: `LENGTH('\x61275c00'::bytea) = 4`, mysql: `LENGTH(X'61275c00') = 4`, sqlite: `LENGTH(X'61275c00') = 4`,
			duckdb: `octet_length('\x61\x27\x5C\x00'::BLOB) = 4`, bigquery: `LENGTH(b"\141\047\134\000") = 4`,
			spark: `LENGTH(X'61275C00') = 4`,
		},
		`size(b"") == 0`: {
			postgres: `LENGTH('\x'::bytea) = 0`, mysql: `LENGTH(X'') = 0`, sqlite: `LENGTH(X'') = 0`,
			duckdb: `octet_length(''::BLOB) = 0`, bigquery: `LENGTH(b"") = 0`, spark: `LENGTH(X'') = 0`,
		},
		// In a comparison the other operand gives the literal its type.
		`data == b"ab"`: {
			postgres: `data = '\x6162'`, mysql: `data = X'6162'`, sqlite: `data = X'6162'`,
			duckdb: `data = '\x6162'`, bigquery: `data = b"\141\142"`, spark: `data = X'6162'`,
		},
	}
	env := peopleEnv(t)
	for expr, want := range cases {
		want.each(func(name string, d dialect.Dialect, wantSQL string) {
			if name == "opensearch" {
				return
			}
			t.Run(expr+"/"+name, func(t *testing.T) {
				got, err := convertIn(t, env, d, expr)
				require.NoError(t, err)
				assert.Equal(t, wantSQL, got)
			})
		})
	}

	// OpenSearch SQL has no binary literal syntax.
	_, err := convertIn(t, env, opensearch.New(), `size(b"ab") == 2`)
	require.Error(t, err)

	// With parameters a bytes literal is a bound []byte. PostgreSQL types a
	// parameter by the statement, and resolves LENGTH($1) to LENGTH(text), so
	// the placeholder is cast there; the other drivers bind a binary value.
	ast, issues := env.Compile(`size(b"\xc3\xab") == 2`)
	require.NoError(t, issues.Err())
	for d, want := range map[dialect.Dialect]string{
		postgres.New(): "LENGTH($1::bytea) = $2",
		mysql.New():    "LENGTH(?) = ?",
		sqlite.New():   "LENGTH(?) = ?",
		duckdb.New():   "octet_length($1) = $2",
		bigquery.New(): "LENGTH(@p1) = @p2",
		spark.New():    "LENGTH(?) = ?",
	} {
		res, err := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(d))
		require.NoError(t, err)
		assert.Equal(t, want, res.SQL)
		assert.Equal(t, []any{[]byte{0xc3, 0xab}, int64(2)}, res.Parameters)
	}

	// In a comparison the column gives the placeholder its type.
	ast, issues = env.Compile(`data == b"ab"`)
	require.NoError(t, issues.Err())
	res, err := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(postgres.New()))
	require.NoError(t, err)
	assert.Equal(t, "data = $1", res.SQL)
}

// Spark's EXTRACT(SECOND ...) keeps the fraction of a second, so getSeconds()
// is second(...), with the zone inside it. It is one term, so arithmetic does
// not parenthesize it, and with parameters the zone is bound first.
func TestSparkGetSeconds(t *testing.T) {
	env := peopleEnv(t)
	for expr, want := range map[string]string{
		`created_at.getSeconds() == 7`:                           "second(created_at) = 7",
		`created_at.getSeconds("Asia/Tokyo") == 7`:               "second(created_at AT TIME ZONE 'Asia/Tokyo') = 7",
		`created_at.getSeconds() * 2 == 14`:                      "second(created_at) * 2 = 14",
		`60 - created_at.getSeconds("UTC") == 53`:                "60 - second(created_at AT TIME ZONE 'UTC') = 53",
		`created_at.getSeconds() + created_at.getMinutes() == 1`: "second(created_at) + EXTRACT(MINUTE FROM created_at) = 1",
	} {
		got, err := convertIn(t, env, spark.New(), expr)
		require.NoError(t, err, expr)
		assert.Equal(t, want, got, expr)
	}

	ast, issues := env.Compile(`created_at.getSeconds("Asia/Tokyo") == 7`)
	require.NoError(t, issues.Err())
	res, err := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(spark.New()))
	require.NoError(t, err)
	assert.Equal(t, "second(created_at AT TIME ZONE ?) = ?", res.SQL)
	assert.Equal(t, []any{"Asia/Tokyo", int64(7)}, res.Parameters)
}

// timezoneAccessors is every timestamp accessor that takes a time zone, with
// the SQL MySQL writes for created_at.<accessor>("Asia/Tokyo").
var timezoneAccessors = []struct {
	accessor string
	mysql    string
}{
	{"getFullYear", "EXTRACT(YEAR FROM CONVERT_TZ(created_at, '+00:00', 'Asia/Tokyo'))"},
	{"getMonth", "EXTRACT(MONTH FROM CONVERT_TZ(created_at, '+00:00', 'Asia/Tokyo')) - 1"},
	{"getDate", "EXTRACT(DAY FROM CONVERT_TZ(created_at, '+00:00', 'Asia/Tokyo'))"},
	{"getDayOfMonth", "EXTRACT(DAY FROM CONVERT_TZ(created_at, '+00:00', 'Asia/Tokyo')) - 1"},
	{"getDayOfWeek", "DAYOFWEEK(CONVERT_TZ(created_at, '+00:00', 'Asia/Tokyo')) - 1"},
	{"getDayOfYear", "DAYOFYEAR(CONVERT_TZ(created_at, '+00:00', 'Asia/Tokyo')) - 1"},
	{"getHours", "EXTRACT(HOUR FROM CONVERT_TZ(created_at, '+00:00', 'Asia/Tokyo'))"},
	{"getMinutes", "EXTRACT(MINUTE FROM CONVERT_TZ(created_at, '+00:00', 'Asia/Tokyo'))"},
	{"getSeconds", "EXTRACT(SECOND FROM CONVERT_TZ(created_at, '+00:00', 'Asia/Tokyo'))"},
	{"getMilliseconds", "EXTRACT(MICROSECOND FROM CONVERT_TZ(created_at, '+00:00', 'Asia/Tokyo')) DIV 1000"},
}

// MySQL has no AT TIME ZONE and converts with CONVERT_TZ. SQLite has no time
// zone data, so it rejects the accessor instead of returning the UTC value.
func TestTimestampAccessorsWithTimeZone(t *testing.T) {
	env := peopleEnv(t)
	for _, tc := range timezoneAccessors {
		expr := `created_at.` + tc.accessor + `("Asia/Tokyo")`
		t.Run(tc.accessor+"/mysql", func(t *testing.T) {
			got, err := convertIn(t, env, mysql.New(), expr)
			require.NoError(t, err)
			assert.Equal(t, tc.mysql, got)
			assert.NotContains(t, got, "AT TIME ZONE")
		})
		for name, d := range map[string]dialect.Dialect{"sqlite": sqlite.New(), "opensearch": opensearch.New()} {
			t.Run(tc.accessor+"/"+name, func(t *testing.T) {
				_, err := convertIn(t, env, d, expr)
				require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
				require.ErrorIs(t, err, dialect.ErrUnsupportedFeature)

				ast, issues := env.Compile(expr)
				require.NoError(t, issues.Err())
				_, err = cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(d))
				require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
			})
		}
		// Without a zone the accessor is unchanged on both dialects.
		t.Run(tc.accessor+"/no zone", func(t *testing.T) {
			got, err := convertIn(t, env, mysql.New(), `created_at.`+tc.accessor+`()`)
			require.NoError(t, err)
			assert.NotContains(t, got, "CONVERT_TZ")
			_, err = convertIn(t, env, sqlite.New(), `created_at.`+tc.accessor+`()`)
			require.NoError(t, err)
		})
	}
}

// The dialects return dialect.ErrUnsupportedFeature. It is the same error as
// cel2sql.ErrUnsupportedDialectFeature, so a caller can test for either.
func TestUnsupportedDialectFeatureIsOneError(t *testing.T) {
	require.Same(t, dialect.ErrUnsupportedFeature, cel2sql.ErrUnsupportedDialectFeature) //nolint:testifylint // identity is the point
	assert.True(t, errors.Is(cel2sql.ErrUnsupportedDialectFeature, dialect.ErrUnsupportedFeature))

	env := peopleEnv(t)
	for expr, d := range map[string]dialect.Dialect{
		`name.matches("a+")`:    sqlite.New(),     // regex on SQLite
		`size(name.split(","))`: opensearch.New(), // split on OpenSearch
	} {
		_, err := convertIn(t, env, d, expr)
		require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, expr)
		require.ErrorIs(t, err, dialect.ErrUnsupportedFeature, expr)
	}
}
