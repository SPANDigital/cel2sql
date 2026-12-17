package cel2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
	"github.com/testcontainers/testcontainers-go/wait"
	_ "modernc.org/sqlite"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
)

// The rows the checks below select from.
//
// Row 1's name is three characters and four bytes, its data is two bytes, and
// its timestamp is 18:30:45 UTC on Sunday 31 December 2023: 03:30 on Monday
// 1 January 2024 in Tokyo, and 00:00 that Monday in Kolkata. So a zone moves
// it across a day, a month and a year at once.
//
// Row 4 has a NULL boolean and a fraction of a second: 15:25:07.123 UTC on
// Friday 8 March 2024, the 68th day of a leap year, which is 00:25 on
// Saturday 9 March in Tokyo.
var castLengthZoneRows = []string{
	`INSERT INTO people (id, name, adult, age, data, created_at) VALUES (1, 'zoë', TRUE, 30, %s, '2023-12-31 18:30:45')`,
	`INSERT INTO people (id, name, adult, age, data, created_at) VALUES (2, 'bob', FALSE, 10, %s, '2024-06-01 12:00:00')`,
	`INSERT INTO people (id, name, adult, age, data, created_at) VALUES (3, 'x', FALSE, 40, %s, '2024-06-01 12:00:00')`,
	`INSERT INTO people (id, name, adult, age, data, created_at) VALUES (4, 'nobody', NULL, 50, %s, '2024-03-08 15:25:07.123')`,
}

// castLengthChecks maps a CEL condition to the ids it selects. They hold on
// every engine, except where skip names an engine and says why.
var castLengthChecks = []struct {
	cel  string
	ids  []int64
	skip map[string]string
}{
	// int(bool): a column, an expression, and arithmetic with a 64-bit column.
	{cel: `int(adult) == 1`, ids: []int64{1}},
	{cel: `int(adult) == 0`, ids: []int64{2, 3}},
	{cel: `int(age > 18) == 1`, ids: []int64{1, 3, 4}},
	{cel: `int(adult) + age > 30`, ids: []int64{1, 3}},
	{cel: `int(adult && age > 18) * 9000000000 > 1`, ids: []int64{1}},
	// string(bool). Row 4's NULL is neither "true" nor "false": the row is
	// selected by neither condition, on every engine.
	{cel: `string(adult) == "true"`, ids: []int64{1}},
	{cel: `string(adult) == "false"`, ids: []int64{2, 3}},
	{cel: `string(adult) != "true"`, ids: []int64{2, 3}},
	{cel: `string(adult && age > 18) == "false"`, ids: []int64{2, 3}},
	{cel: `string(true) == "true"`, ids: []int64{1, 2, 3, 4}},
	{cel: `string(age > 18) == "true"`, ids: []int64{1, 3, 4}},
	{cel: `string(!adult) + "!" == "true!"`, ids: []int64{2, 3}},
	{cel: `string(age) == "30"`, ids: []int64{1}},
	// A timestamp accessor inside arithmetic, on the row at 2024-03-08 15:25:07.123.
	{cel: `2 * created_at.getMonth() == 4`, ids: []int64{4}},
	{cel: `10 - created_at.getDayOfMonth() == 3`, ids: []int64{4}},
	{cel: `created_at.getMilliseconds() * 2 == 246`, ids: []int64{4}},
	{cel: `created_at.getDayOfWeek() + 1 == 6`, ids: []int64{4}},
	{cel: `created_at.getSeconds() == 7`, ids: []int64{4}},
	// size(): characters for a string, bytes for a bytes value.
	{cel: `size(name) == 3`, ids: []int64{1, 2}},
	{cel: `name.size() == 4`, ids: []int64{}},
	{cel: `size(data) == 2`, ids: []int64{1}},
	{cel: `name.lastIndexOf("ë") == 2`, ids: []int64{1}, skip: map[string]string{
		"sqlite": "lastIndexOf() needs POSITION and REVERSE, which SQLite lacks",
	}},
}

// bytesLengthChecks measure bytes values: the column (two bytes in row 1,
// NULL elsewhere) and literals, which have nothing else to give them a type
// inside size(). Each is run inline and with parameters.
var bytesLengthChecks = []struct {
	cel  string
	ids  []int64
	skip map[string]string
}{
	{cel: `size(data) == 2`, ids: []int64{1}},
	{cel: `data.size() > 0`, ids: []int64{1}},
	// ë in UTF-8 is two bytes; as text, its escape would be longer.
	{cel: `size(b"\xc3\xab") == 2`, ids: []int64{1, 2, 3, 4}},
	// zoë is three characters in four bytes.
	{cel: `size(b"zoë") == 4`, ids: []int64{1, 2, 3, 4}},
	// A quote, a backslash and a zero byte.
	{cel: `b"a'\\\x00".size() == 4`, ids: []int64{1, 2, 3, 4}},
	{cel: `size(b"") == 0`, ids: []int64{1, 2, 3, 4}},
	{cel: `size(data) == size(b"\xc3\xab")`, ids: []int64{1}},
	// In a comparison the column gives the literal its type.
	{cel: `data == b"\xc3\xab"`, ids: []int64{1}, skip: map[string]string{
		"duckdb": "inline, the untyped '\\xc3ab' is read as the characters, not as two bytes; " +
			"a separate defect (casts/cast_bytes_comparison is unsupported on DuckDB in the conformance suite)",
	}},
}

func runBytesLengthChecks(ctx context.Context, t *testing.T, conn *sql.Conn, d dialect.Dialect) {
	t.Helper()
	env := peopleEnv(t)
	for _, tc := range bytesLengthChecks {
		t.Run(tc.cel, func(t *testing.T) {
			if reason, ok := tc.skip[string(d.Name())]; ok {
				t.Skip(reason)
			}
			ast, issues := env.Compile(tc.cel)
			require.NoError(t, issues.Err())
			inline, err := cel2sql.Convert(ast, cel2sql.WithDialect(d))
			require.NoError(t, err)
			param, err := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(d))
			require.NoError(t, err)
			assert.Equal(t, tc.ids, selectIDs(ctx, t, conn, inline, nil), inline)
			assert.Equal(t, tc.ids, selectIDs(ctx, t, conn, param.SQL, param.Parameters), param.SQL)
		})
	}
}

func selectIDs(ctx context.Context, t *testing.T, conn *sql.Conn, where string, args []any) []int64 {
	t.Helper()
	// #nosec G202 - The condition is the output under test and must run as generated.
	rows, err := conn.QueryContext(ctx, "SELECT id FROM people WHERE "+where+" ORDER BY id", args...)
	require.NoError(t, err, where)
	defer func() { _ = rows.Close() }()
	got := []int64{}
	for rows.Next() {
		var id int64
		require.NoError(t, rows.Scan(&id))
		got = append(got, id)
	}
	require.NoError(t, rows.Err())
	return got
}

func runCastLengthChecks(ctx context.Context, t *testing.T, conn *sql.Conn, d dialect.Dialect) {
	t.Helper()
	env := peopleEnv(t)
	for _, tc := range castLengthChecks {
		t.Run(tc.cel, func(t *testing.T) {
			if reason, ok := tc.skip[string(d.Name())]; ok {
				t.Skip(reason)
			}
			where, err := convertIn(t, env, d, tc.cel)
			require.NoError(t, err)
			// #nosec G202 - The condition is the output under test and must run as generated.
			query := "SELECT id FROM people WHERE " + where + " ORDER BY id"
			rows, err := conn.QueryContext(ctx, query)
			require.NoError(t, err, where)
			defer func() { _ = rows.Close() }()
			got := []int64{}
			for rows.Next() {
				var id int64
				require.NoError(t, rows.Scan(&id))
				got = append(got, id)
			}
			require.NoError(t, rows.Err())
			assert.Equal(t, tc.ids, got, where)
		})
	}
}

// accessorValues is what each timestamp accessor returns for a row, by the CEL
// language definition: getMonth() 0-11, getDate() 1-31, getDayOfMonth() 0-30,
// getDayOfWeek() 0 for Sunday, getDayOfYear() from 0, getSeconds() a whole
// number and getMilliseconds() 0-999.
var accessorValues = []struct {
	row  int
	cel  string
	want float64
}{
	// Row 4, 2024-03-08 15:25:07.123 UTC, a Friday.
	{4, `created_at.getFullYear()`, 2024},
	{4, `created_at.getMonth()`, 2},
	{4, `created_at.getDate()`, 8},
	{4, `created_at.getDayOfMonth()`, 7},
	{4, `created_at.getDayOfWeek()`, 5},
	{4, `created_at.getDayOfYear()`, 67},
	{4, `created_at.getHours()`, 15},
	{4, `created_at.getMinutes()`, 25},
	{4, `created_at.getSeconds()`, 7},
	{4, `created_at.getMilliseconds()`, 123},
	// The same row in Tokyo: 00:25:07.123 on Saturday 9 March.
	{4, `created_at.getDate("Asia/Tokyo")`, 9},
	{4, `created_at.getDayOfMonth("Asia/Tokyo")`, 8},
	{4, `created_at.getDayOfWeek("Asia/Tokyo")`, 6},
	{4, `created_at.getDayOfYear("Asia/Tokyo")`, 68},
	{4, `created_at.getHours("Asia/Tokyo")`, 0},
	{4, `created_at.getSeconds("Asia/Tokyo")`, 7},
	{4, `created_at.getMilliseconds("Asia/Tokyo")`, 123},
	// Row 1, 2023-12-31 18:30:45 UTC, a Sunday and the last day of the year.
	{1, `created_at.getFullYear()`, 2023},
	{1, `created_at.getMonth()`, 11},
	{1, `created_at.getDate()`, 31},
	{1, `created_at.getDayOfMonth()`, 30},
	{1, `created_at.getDayOfWeek()`, 0},
	{1, `created_at.getDayOfYear()`, 364},
	{1, `created_at.getMilliseconds()`, 0},
	{1, `created_at.getFullYear("UTC")`, 2023},
	{1, `created_at.getDayOfWeek("UTC")`, 0},
	{1, `created_at.getHours("UTC")`, 18},
	{1, `created_at.getMinutes("UTC")`, 30},
	// The same row in Tokyo: 03:30:45 on Monday 1 January 2024.
	{1, `created_at.getFullYear("Asia/Tokyo")`, 2024},
	{1, `created_at.getMonth("Asia/Tokyo")`, 0},
	{1, `created_at.getDate("Asia/Tokyo")`, 1},
	{1, `created_at.getDayOfMonth("Asia/Tokyo")`, 0},
	{1, `created_at.getDayOfWeek("Asia/Tokyo")`, 1},
	{1, `created_at.getDayOfYear("Asia/Tokyo")`, 0},
	{1, `created_at.getHours("Asia/Tokyo")`, 3},
	{1, `created_at.getMinutes("Asia/Kolkata")`, 0},
	{1, `created_at.getSeconds("Asia/Tokyo")`, 45},
}

// runAccessorValues evaluates each accessor with the inline and with the
// parameterized conversion. Without zones, the accessors that take one are
// expected to be rejected, as on SQLite.
func runAccessorValues(ctx context.Context, t *testing.T, conn *sql.Conn, d dialect.Dialect, zones bool) {
	t.Helper()
	env := peopleEnv(t)
	for _, tc := range accessorValues {
		t.Run(fmt.Sprintf("row %d/%s", tc.row, tc.cel), func(t *testing.T) {
			ast, issues := env.Compile(tc.cel)
			require.NoError(t, issues.Err())
			inline, err := cel2sql.Convert(ast, cel2sql.WithDialect(d))
			param, paramErr := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(d))
			if !zones && strings.Contains(tc.cel, `("`) {
				require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
				require.ErrorIs(t, paramErr, cel2sql.ErrUnsupportedDialectFeature)
				return
			}
			require.NoError(t, err)
			require.NoError(t, paramErr)

			from := fmt.Sprintf(" FROM people WHERE id = %d", tc.row)
			var got sql.NullFloat64
			require.NoError(t, conn.QueryRowContext(ctx, "SELECT "+inline+from).Scan(&got), inline)
			require.True(t, got.Valid, "%s is NULL: are the server's time zone tables loaded?", inline)
			assert.InDelta(t, tc.want, got.Float64, 0, inline)

			got = sql.NullFloat64{}
			require.NoError(t, conn.QueryRowContext(ctx, "SELECT "+param.SQL+from, param.Parameters...).Scan(&got), param.SQL)
			require.True(t, got.Valid, param.SQL)
			assert.InDelta(t, tc.want, got.Float64, 0, param.SQL)
		})
	}
}

func loadCastLengthZoneRows(ctx context.Context, t *testing.T, conn *sql.Conn, createTable, bytesLiteral string) {
	t.Helper()
	_, err := conn.ExecContext(ctx, createTable)
	require.NoError(t, err)
	for i, insert := range castLengthZoneRows {
		data := "NULL"
		if i == 0 {
			data = bytesLiteral
		}
		_, err := conn.ExecContext(ctx, fmt.Sprintf(insert, data))
		require.NoError(t, err)
	}
}

func singleConn(ctx context.Context, t *testing.T, driver, dsn string) *sql.Conn {
	t.Helper()
	db, err := sql.Open(driver, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// TestBoolCastLengthAndTimeZoneOnPostgreSQL runs the conversions of a boolean,
// string and bytes lengths, and every timestamp accessor, with and without a
// time zone, on PostgreSQL 16 and 17.
func TestBoolCastLengthAndTimeZoneOnPostgreSQL(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	for _, image := range []string{"postgres:16-alpine", "postgres:17-alpine"} {
		t.Run(image, func(t *testing.T) {
			container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
				ContainerRequest: testcontainers.ContainerRequest{
					Image:        image,
					ExposedPorts: []string{"5432/tcp"},
					Env:          map[string]string{"POSTGRES_PASSWORD": "password", "POSTGRES_DB": "testdb"},
					WaitingFor:   wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
				},
				Started: true,
			})
			t.Cleanup(func() { _ = testcontainers.TerminateContainer(container) })
			require.NoError(t, err)
			host, err := container.Host(ctx)
			require.NoError(t, err)
			port, err := container.MappedPort(ctx, "5432")
			require.NoError(t, err)
			conn := singleConn(ctx, t, "postgres",
				"host="+host+" port="+port.Port()+" user=postgres password=password dbname=testdb sslmode=disable")

			_, err = conn.ExecContext(ctx, "SET TIME ZONE 'UTC'")
			require.NoError(t, err)
			loadCastLengthZoneRows(ctx, t, conn,
				`CREATE TABLE people (id BIGINT PRIMARY KEY, name TEXT, adult BOOLEAN, age BIGINT, data BYTEA, created_at TIMESTAMPTZ)`,
				`'\xc3ab'`)
			runCastLengthChecks(ctx, t, conn, postgres.New())
			runBytesLengthChecks(ctx, t, conn, postgres.New())
			runAccessorValues(ctx, t, conn, postgres.New(), true)
		})
	}
}

// TestBoolCastLengthAndTimeZoneOnMySQL runs the same checks on MySQL 8.0 and
// 8.4. The official image loads the time zone tables CONVERT_TZ needs.
func TestBoolCastLengthAndTimeZoneOnMySQL(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	for _, image := range []string{"mysql:8.0", "mysql:8.4"} {
		t.Run(image, func(t *testing.T) {
			container, err := tcmysql.Run(ctx, image,
				tcmysql.WithDatabase("testdb"), tcmysql.WithUsername("testuser"), tcmysql.WithPassword("testpass"))
			t.Cleanup(func() { _ = testcontainers.TerminateContainer(container) })
			require.NoError(t, err)
			host, err := container.Host(ctx)
			require.NoError(t, err)
			port, err := container.MappedPort(ctx, "3306")
			require.NoError(t, err)
			conn := singleConn(ctx, t, "mysql",
				fmt.Sprintf("testuser:testpass@tcp(%s:%s)/testdb?charset=utf8mb4", host, port.Port()))

			_, err = conn.ExecContext(ctx, "SET time_zone = '+00:00'")
			require.NoError(t, err)
			loadCastLengthZoneRows(ctx, t, conn,
				`CREATE TABLE people (id BIGINT PRIMARY KEY, name VARCHAR(255), adult BOOLEAN, age BIGINT, data VARBINARY(255), created_at DATETIME(6))`,
				`X'C3AB'`)
			runCastLengthChecks(ctx, t, conn, mysql.New())
			runBytesLengthChecks(ctx, t, conn, mysql.New())
			runAccessorValues(ctx, t, conn, mysql.New(), true)
		})
	}
}

// TestBoolCastAndLengthOnSQLite runs the boolean conversions, the lengths and
// the timestamp accessors on SQLite. An accessor with a time zone is rejected
// at conversion time there.
func TestBoolCastAndLengthOnSQLite(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	conn := singleConn(ctx, t, "sqlite", ":memory:")
	loadCastLengthZoneRows(ctx, t, conn,
		`CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT, adult INTEGER, age INTEGER, data BLOB, created_at TEXT)`,
		`X'C3AB'`)
	runCastLengthChecks(ctx, t, conn, sqlite.New())
	runBytesLengthChecks(ctx, t, conn, sqlite.New())
	runAccessorValues(ctx, t, conn, sqlite.New(), false)
}
