package cel2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
	"github.com/testcontainers/testcontainers-go/wait"
	_ "modernc.org/sqlite"

	"github.com/spandigital/cel2sql/v3/dialect"
	"github.com/spandigital/cel2sql/v3/dialect/mysql"
	"github.com/spandigital/cel2sql/v3/dialect/postgres"
	"github.com/spandigital/cel2sql/v3/dialect/sqlite"
)

// The rows the checks below select from. Row 1's name is three characters and
// four bytes, its data is two bytes, and its timestamp is 18:30:45 UTC on
// Sunday 31 December 2023: 03:30 on Monday 1 January 2024 in Tokyo, and 00:00
// that Monday in Kolkata.
var castLengthZoneRows = []string{
	`INSERT INTO people (id, name, adult, age, data, created_at) VALUES (1, 'zoë', TRUE, 30, %s, '2023-12-31 18:30:45')`,
	`INSERT INTO people (id, name, adult, age, data, created_at) VALUES (2, 'bob', FALSE, 10, %s, '2024-06-01 12:00:00')`,
	`INSERT INTO people (id, name, adult, age, data, created_at) VALUES (3, 'x', FALSE, 40, %s, '2024-06-01 12:00:00')`,
}

// castLengthChecks maps a CEL condition to the ids it selects. They hold on
// every engine; the ones that need a function SQLite lacks are marked.
var castLengthChecks = []struct {
	cel      string
	ids      []int64
	noSQLite bool
}{
	// int(bool): a column, an expression, and arithmetic with a 64-bit column.
	{cel: `int(adult) == 1`, ids: []int64{1}},
	{cel: `int(adult) == 0`, ids: []int64{2, 3}},
	{cel: `int(age > 18) == 1`, ids: []int64{1, 3}},
	{cel: `int(adult) + age > 30`, ids: []int64{1, 3}},
	{cel: `int(adult && age > 18) * 9000000000 > 1`, ids: []int64{1}},
	// string(bool)
	{cel: `string(adult) == "true"`, ids: []int64{1}},
	{cel: `string(adult) == "false"`, ids: []int64{2, 3}},
	{cel: `string(age > 18) == "true"`, ids: []int64{1, 3}},
	{cel: `string(!adult) + "!" == "true!"`, ids: []int64{2, 3}},
	{cel: `string(age) == "30"`, ids: []int64{1}},
	// size(): characters for a string, bytes for a bytes value.
	{cel: `size(name) == 3`, ids: []int64{1, 2}},
	{cel: `name.size() == 4`, ids: []int64{}},
	{cel: `size(data) == 2`, ids: []int64{1}},
	{cel: `name.lastIndexOf("ë") == 2`, ids: []int64{1}, noSQLite: true},
}

func runCastLengthChecks(ctx context.Context, t *testing.T, conn *sql.Conn, d dialect.Dialect, isSQLite bool) {
	t.Helper()
	env := peopleEnv(t)
	for _, tc := range castLengthChecks {
		if tc.noSQLite && isSQLite {
			continue
		}
		t.Run(tc.cel, func(t *testing.T) {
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

// zoneValues is what each accessor returns for row 1 in the zone given.
// getDayOfYear and getMilliseconds are left out: MySQL has no DOY or
// MILLISECONDS unit for EXTRACT, so they fail there with or without a zone.
var zoneValues = []struct {
	cel  string
	want float64
}{
	{`created_at.getFullYear("Asia/Tokyo")`, 2024},
	{`created_at.getMonth("Asia/Tokyo")`, 0},
	{`created_at.getDate("Asia/Tokyo")`, 1},
	{`created_at.getDayOfMonth("Asia/Tokyo")`, 0},
	{`created_at.getDayOfWeek("Asia/Tokyo")`, 0},
	{`created_at.getHours("Asia/Tokyo")`, 3},
	{`created_at.getMinutes("Asia/Kolkata")`, 0},
	{`created_at.getSeconds("Asia/Tokyo")`, 45},
	// The same accessors in UTC, to show the zone is what changes the answer.
	{`created_at.getFullYear("UTC")`, 2023},
	{`created_at.getDayOfWeek("UTC")`, 6},
	{`created_at.getHours("UTC")`, 18},
	{`created_at.getMinutes("UTC")`, 30},
}

func runZoneValues(ctx context.Context, t *testing.T, conn *sql.Conn, d dialect.Dialect) {
	t.Helper()
	env := peopleEnv(t)
	for _, tc := range zoneValues {
		t.Run(tc.cel, func(t *testing.T) {
			expr, err := convertIn(t, env, d, tc.cel)
			require.NoError(t, err)
			var got sql.NullFloat64
			require.NoError(t, conn.QueryRowContext(ctx, "SELECT "+expr+" FROM people WHERE id = 1").Scan(&got), expr)
			require.True(t, got.Valid, "%s is NULL: are the server's time zone tables loaded?", expr)
			assert.InDelta(t, tc.want, got.Float64, 0, expr)
		})
	}
}

func loadCastLengthZoneRows(ctx context.Context, t *testing.T, conn *sql.Conn, createTable, bytesLiteral, nullBytes string) {
	t.Helper()
	_, err := conn.ExecContext(ctx, createTable)
	require.NoError(t, err)
	for i, insert := range castLengthZoneRows {
		data := nullBytes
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
// string and bytes lengths, and the time zone accessors on PostgreSQL 16 and 17.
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
				`'\xc3ab'`, "NULL")
			runCastLengthChecks(ctx, t, conn, postgres.New(), false)
			runZoneValues(ctx, t, conn, postgres.New())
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
				`X'C3AB'`, "NULL")
			runCastLengthChecks(ctx, t, conn, mysql.New(), false)
			runZoneValues(ctx, t, conn, mysql.New())
		})
	}
}

// TestBoolCastAndLengthOnSQLite runs the boolean conversions and the lengths
// on SQLite. The time zone accessors are rejected at conversion time there.
func TestBoolCastAndLengthOnSQLite(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	conn := singleConn(ctx, t, "sqlite", ":memory:")
	loadCastLengthZoneRows(ctx, t, conn,
		`CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT, adult INTEGER, age INTEGER, data BLOB, created_at TEXT)`,
		`X'C3AB'`, "NULL")
	runCastLengthChecks(ctx, t, conn, sqlite.New(), true)
}
