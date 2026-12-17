package cel2sql_test

import (
	"errors"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/ext"
	"github.com/stretchr/testify/assert"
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
// size() of a bytes value counts bytes, which LENGTH does everywhere.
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
			postgres: "LENGTH(data) = 3", mysql: "LENGTH(data) = 3", sqlite: "LENGTH(data) = 3", duckdb: "LENGTH(data) = 3",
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
