package cel2sql_test

import (
	"fmt"
	"strings"
	"testing"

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

// accessorSQL is the SQL each dialect writes for one timestamp accessor, with
// %s where the timestamp goes. An empty string means the dialect rejects the
// accessor. The results follow the CEL language definition: getMonth() 0-11,
// getDate() 1-31, getDayOfMonth() 0-30, getDayOfWeek() 0 for Sunday,
// getDayOfYear() from 0, getSeconds() a whole number, getMilliseconds() 0-999.
var accessorSQL = map[string]wantByDialect{
	"getFullYear": {
		postgres: "EXTRACT(YEAR FROM %s)", mysql: "EXTRACT(YEAR FROM %s)", sqlite: "CAST(strftime('%%Y', %s) AS INTEGER)",
		duckdb: "EXTRACT(YEAR FROM %s)", bigquery: "EXTRACT(YEAR FROM %s)", spark: "EXTRACT(YEAR FROM %s)", opensearch: "EXTRACT(YEAR FROM %s)",
	},
	"getMonth": {
		postgres: "EXTRACT(MONTH FROM %s) - 1", mysql: "EXTRACT(MONTH FROM %s) - 1", sqlite: "CAST(strftime('%%m', %s) AS INTEGER) - 1",
		duckdb: "EXTRACT(MONTH FROM %s) - 1", bigquery: "EXTRACT(MONTH FROM %s) - 1", spark: "EXTRACT(MONTH FROM %s) - 1",
		opensearch: "EXTRACT(MONTH FROM %s) - 1",
	},
	"getDate": {
		postgres: "EXTRACT(DAY FROM %s)", mysql: "EXTRACT(DAY FROM %s)", sqlite: "CAST(strftime('%%d', %s) AS INTEGER)",
		duckdb: "EXTRACT(DAY FROM %s)", bigquery: "EXTRACT(DAY FROM %s)", spark: "EXTRACT(DAY FROM %s)", opensearch: "EXTRACT(DAY FROM %s)",
	},
	"getDayOfMonth": {
		postgres: "EXTRACT(DAY FROM %s) - 1", mysql: "EXTRACT(DAY FROM %s) - 1", sqlite: "CAST(strftime('%%d', %s) AS INTEGER) - 1",
		duckdb: "EXTRACT(DAY FROM %s) - 1", bigquery: "EXTRACT(DAY FROM %s) - 1", spark: "EXTRACT(DAY FROM %s) - 1",
		opensearch: "EXTRACT(DAY FROM %s) - 1",
	},
	"getDayOfWeek": {
		postgres: "EXTRACT(DOW FROM %s)", mysql: "DAYOFWEEK(%s) - 1", sqlite: "CAST(strftime('%%w', %s) AS INTEGER)",
		duckdb: "EXTRACT(DOW FROM %s)", bigquery: "(EXTRACT(DAYOFWEEK FROM %s) - 1)", spark: "(dayofweek(%s) - 1)",
		opensearch: "DAYOFWEEK(%s) - 1",
	},
	"getDayOfYear": {
		postgres: "EXTRACT(DOY FROM %s) - 1", mysql: "DAYOFYEAR(%s) - 1", sqlite: "CAST(strftime('%%j', %s) AS INTEGER) - 1",
		duckdb: "EXTRACT(DOY FROM %s) - 1", bigquery: "EXTRACT(DAYOFYEAR FROM %s) - 1", spark: "EXTRACT(DOY FROM %s) - 1",
		opensearch: "DAYOFYEAR(%s) - 1",
	},
	"getHours": {
		postgres: "EXTRACT(HOUR FROM %s)", mysql: "EXTRACT(HOUR FROM %s)", sqlite: "CAST(strftime('%%H', %s) AS INTEGER)",
		duckdb: "EXTRACT(HOUR FROM %s)", bigquery: "EXTRACT(HOUR FROM %s)", spark: "EXTRACT(HOUR FROM %s)", opensearch: "EXTRACT(HOUR FROM %s)",
	},
	"getMinutes": {
		postgres: "EXTRACT(MINUTE FROM %s)", mysql: "EXTRACT(MINUTE FROM %s)", sqlite: "CAST(strftime('%%M', %s) AS INTEGER)",
		duckdb: "EXTRACT(MINUTE FROM %s)", bigquery: "EXTRACT(MINUTE FROM %s)", spark: "EXTRACT(MINUTE FROM %s)",
		opensearch: "EXTRACT(MINUTE FROM %s)",
	},
	"getSeconds": {
		postgres: "FLOOR(EXTRACT(SECOND FROM %s))", mysql: "EXTRACT(SECOND FROM %s)", sqlite: "CAST(strftime('%%S', %s) AS INTEGER)",
		duckdb: "EXTRACT(SECOND FROM %s)", bigquery: "EXTRACT(SECOND FROM %s)", spark: "EXTRACT(SECOND FROM %s)",
		opensearch: "EXTRACT(SECOND FROM %s)",
	},
	"getMilliseconds": {
		postgres: "FLOOR(EXTRACT(MILLISECONDS FROM %s)) %% 1000", mysql: "EXTRACT(MICROSECOND FROM %s) DIV 1000",
		sqlite: "CAST(substr(strftime('%%f', %s), 4) AS INTEGER)", duckdb: "EXTRACT(MILLISECONDS FROM %s) %% 1000",
		bigquery: "EXTRACT(MILLISECOND FROM %s)", spark: "", opensearch: "FLOOR(MICROSECOND(%s) / 1000)",
	},
}

// zoneSource is how each dialect writes created_at in the zone given, with %s
// for the zone. SQLite and OpenSearch cannot convert to a zone.
var zoneSource = wantByDialect{
	postgres: "created_at AT TIME ZONE %s", mysql: "CONVERT_TZ(created_at, '+00:00', %s)",
	duckdb: "created_at AT TIME ZONE %s", bigquery: "created_at AT TIME ZONE %s", spark: "created_at AT TIME ZONE %s",
}

// zonePlaceholder is the first parameter placeholder of each dialect.
var zonePlaceholder = wantByDialect{postgres: "$1", mysql: "?", duckdb: "$1", bigquery: "@p1", spark: "?"}

func TestTimestampAccessorsFollowCEL(t *testing.T) {
	env := peopleEnv(t)
	for accessor, forms := range accessorSQL {
		forms.each(func(name string, d dialect.Dialect, form string) {
			t.Run(accessor+"/"+name, func(t *testing.T) {
				expr := "created_at." + accessor + "()"
				ast, issues := env.Compile(expr)
				require.NoError(t, issues.Err())
				got, err := cel2sql.Convert(ast, cel2sql.WithDialect(d))
				param, paramErr := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(d))
				if form == "" {
					require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
					require.ErrorIs(t, paramErr, cel2sql.ErrUnsupportedDialectFeature)
					return
				}
				require.NoError(t, err)
				require.NoError(t, paramErr)
				want := fmt.Sprintf(form, "created_at")
				assert.Equal(t, want, got)
				assert.Equal(t, want, param.SQL)
				assert.Empty(t, param.Parameters)
			})
		})
	}
}

func TestTimestampAccessorsWithZoneFollowCEL(t *testing.T) {
	env := peopleEnv(t)
	sources := map[string]string{}
	zoneSource.each(func(name string, _ dialect.Dialect, source string) { sources[name] = source })
	placeholders := map[string]string{}
	zonePlaceholder.each(func(name string, _ dialect.Dialect, p string) { placeholders[name] = p })

	for accessor, forms := range accessorSQL {
		forms.each(func(name string, d dialect.Dialect, form string) {
			t.Run(accessor+"/"+name, func(t *testing.T) {
				ast, issues := env.Compile(`created_at.` + accessor + `("Asia/Tokyo")`)
				require.NoError(t, issues.Err())
				got, err := cel2sql.Convert(ast, cel2sql.WithDialect(d))
				param, paramErr := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(d))
				if form == "" || sources[name] == "" {
					require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
					require.ErrorIs(t, paramErr, cel2sql.ErrUnsupportedDialectFeature)
					return
				}
				require.NoError(t, err)
				require.NoError(t, paramErr)
				assert.Equal(t, fmt.Sprintf(form, fmt.Sprintf(sources[name], "'Asia/Tokyo'")), got)
				// The zone is the first bound parameter.
				assert.Equal(t, fmt.Sprintf(form, fmt.Sprintf(sources[name], placeholders[name])), param.SQL)
				assert.Equal(t, []any{"Asia/Tokyo"}, param.Parameters)
			})
		})
	}
}

// The zone is bound before the value the accessor is compared with.
func TestTimestampAccessorZoneParameterOrder(t *testing.T) {
	env := peopleEnv(t)
	ast, issues := env.Compile(`created_at.getDayOfWeek("Asia/Tokyo") == 1`)
	require.NoError(t, issues.Err())
	for d, want := range map[dialect.Dialect]string{
		postgres.New(): "EXTRACT(DOW FROM created_at AT TIME ZONE $1) = $2",
		mysql.New():    "DAYOFWEEK(CONVERT_TZ(created_at, '+00:00', ?)) - 1 = ?",
		duckdb.New():   "EXTRACT(DOW FROM created_at AT TIME ZONE $1) = $2",
		bigquery.New(): "(EXTRACT(DAYOFWEEK FROM created_at AT TIME ZONE @p1) - 1) = @p2",
		spark.New():    "(dayofweek(created_at AT TIME ZONE ?) - 1) = ?",
	} {
		res, err := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(d))
		require.NoError(t, err)
		assert.Equal(t, want, res.SQL)
		assert.Equal(t, []any{"Asia/Tokyo", int64(1)}, res.Parameters)
	}
}

// An accessor is not always one SQL term: getMonth() ends in "- 1", and
// getMilliseconds() in "% 1000" on some dialects. As an operand of arithmetic
// it is put in parentheses unless it is a single term already.
func TestTimestampAccessorInArithmetic(t *testing.T) {
	runByDialect(t, map[string]wantByDialect{
		`2 * created_at.getMonth() == 4`: {
			postgres: "2 * (EXTRACT(MONTH FROM created_at) - 1) = 4", mysql: "2 * (EXTRACT(MONTH FROM created_at) - 1) = 4",
			sqlite: "2 * (CAST(strftime('%m', created_at) AS INTEGER) - 1) = 4", duckdb: "2 * (EXTRACT(MONTH FROM created_at) - 1) = 4",
			bigquery: "2 * (EXTRACT(MONTH FROM created_at) - 1) = 4", spark: "2 * (EXTRACT(MONTH FROM created_at) - 1) = 4",
			opensearch: "2 * (EXTRACT(MONTH FROM created_at) - 1) = 4",
		},
		`10 - created_at.getDayOfMonth() == 3`: {
			postgres: "10 - (EXTRACT(DAY FROM created_at) - 1) = 3", mysql: "10 - (EXTRACT(DAY FROM created_at) - 1) = 3",
			sqlite: "10 - (CAST(strftime('%d', created_at) AS INTEGER) - 1) = 3", duckdb: "10 - (EXTRACT(DAY FROM created_at) - 1) = 3",
			bigquery: "10 - (EXTRACT(DAY FROM created_at) - 1) = 3", spark: "10 - (EXTRACT(DAY FROM created_at) - 1) = 3",
			opensearch: "10 - (EXTRACT(DAY FROM created_at) - 1) = 3",
		},
		`-created_at.getMonth() == -2`: {
			postgres: "-(EXTRACT(MONTH FROM created_at) - 1) = -2", mysql: "-(EXTRACT(MONTH FROM created_at) - 1) = -2",
			sqlite: "-(CAST(strftime('%m', created_at) AS INTEGER) - 1) = -2", duckdb: "-(EXTRACT(MONTH FROM created_at) - 1) = -2",
			bigquery: "-(EXTRACT(MONTH FROM created_at) - 1) = -2", spark: "-(EXTRACT(MONTH FROM created_at) - 1) = -2",
			opensearch: "-(EXTRACT(MONTH FROM created_at) - 1) = -2",
		},
		`created_at.getDayOfWeek() + 1 == 6`: {
			postgres: "EXTRACT(DOW FROM created_at) + 1 = 6", mysql: "(DAYOFWEEK(created_at) - 1) + 1 = 6",
			sqlite: "CAST(strftime('%w', created_at) AS INTEGER) + 1 = 6", duckdb: "EXTRACT(DOW FROM created_at) + 1 = 6",
			bigquery: "(EXTRACT(DAYOFWEEK FROM created_at) - 1) + 1 = 6", spark: "(dayofweek(created_at) - 1) + 1 = 6",
			opensearch: "(DAYOFWEEK(created_at) - 1) + 1 = 6",
		},
		// A single term needs no parentheses, and a comparison never does.
		`created_at.getHours() + 1 == 16`: {
			postgres: "EXTRACT(HOUR FROM created_at) + 1 = 16", mysql: "EXTRACT(HOUR FROM created_at) + 1 = 16",
			sqlite: "CAST(strftime('%H', created_at) AS INTEGER) + 1 = 16", duckdb: "EXTRACT(HOUR FROM created_at) + 1 = 16",
			bigquery: "EXTRACT(HOUR FROM created_at) + 1 = 16", spark: "EXTRACT(HOUR FROM created_at) + 1 = 16",
			opensearch: "EXTRACT(HOUR FROM created_at) + 1 = 16",
		},
	})

	env := peopleEnv(t)
	for d, want := range map[dialect.Dialect]string{
		postgres.New():   "(FLOOR(EXTRACT(MILLISECONDS FROM created_at)) % 1000) * 2 = 246",
		mysql.New():      "(EXTRACT(MICROSECOND FROM created_at) DIV 1000) * 2 = 246",
		sqlite.New():     "CAST(substr(strftime('%f', created_at), 4) AS INTEGER) * 2 = 246",
		duckdb.New():     "(EXTRACT(MILLISECONDS FROM created_at) % 1000) * 2 = 246",
		bigquery.New():   "EXTRACT(MILLISECOND FROM created_at) * 2 = 246",
		opensearch.New(): "FLOOR(MICROSECOND(created_at) / 1000) * 2 = 246",
	} {
		got, err := convertIn(t, env, d, `created_at.getMilliseconds() * 2 == 246`)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}

// Spark's EXTRACT has no millisecond field, so getMilliseconds() is rejected
// there rather than written as SQL Spark does not accept. The other accessors
// are unaffected.
func TestSparkRejectsGetMilliseconds(t *testing.T) {
	env := peopleEnv(t)
	for _, expr := range []string{`created_at.getMilliseconds() == 1`, `created_at.getMilliseconds("Asia/Tokyo") == 1`} {
		_, err := convertIn(t, env, spark.New(), expr)
		require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, expr)
		assert.True(t, strings.Contains(err.Error(), "getMilliseconds"), err.Error())
	}
	got, err := convertIn(t, env, spark.New(), `created_at.getSeconds() == 1`)
	require.NoError(t, err)
	assert.Equal(t, "EXTRACT(SECOND FROM created_at) = 1", got)
}
