package conformance_test

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
	"github.com/testcontainers/testcontainers-go/wait"
	_ "modernc.org/sqlite"
)

// engine is one database the rows checks run on.
//
// conn is a single session, not a pool: the fixture SQL sets the session time
// zone, so SPEC.md requires the queries to run in the session that loaded the
// fixtures. For the in-memory engines it is also the only connection that
// sees the tables.
type engine struct {
	conn        *sql.Conn
	unavailable string // non-empty: rows checks are not run on this engine, and why
}

// openEngines starts the four engines and loads the fixtures into each. In
// short mode nothing is started and every rows check is reported as not run,
// as the repository's other integration tests do.
func openEngines(t *testing.T) map[string]*engine {
	t.Helper()
	engines := map[string]*engine{}
	if testing.Short() {
		for _, name := range engineNames {
			engines[name] = &engine{unavailable: "short mode"}
		}
		return engines
	}
	ctx := context.Background()
	engines["sqlite"] = connect(ctx, t, "sqlite", "sqlite", ":memory:")
	engines["duckdb"] = openDuckDB(ctx, t)
	engines["postgresql"] = openPostgreSQL(ctx, t)
	engines["mysql"] = openMySQL(ctx, t)
	return engines
}

func openPostgreSQL(ctx context.Context, t *testing.T) *engine {
	t.Helper()
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "postgres:" + engineVersion("postgresql", "17") + "-alpine",
			ExposedPorts: []string{"5432/tcp"},
			Env:          map[string]string{"POSTGRES_PASSWORD": "password", "POSTGRES_DB": "conformance"},
			WaitingFor:   wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
		},
		Started: true,
	})
	terminateOnCleanup(t, container)
	if err != nil {
		t.Fatalf("start PostgreSQL container: %v", err)
	}
	t.Logf("started PostgreSQL container %s", container.GetContainerID())
	host, port := endpoint(ctx, t, container, "5432")
	return connect(ctx, t, "postgresql", "postgres",
		"host="+host+" port="+port+" user=postgres password=password dbname=conformance sslmode=disable")
}

func openMySQL(ctx context.Context, t *testing.T) *engine {
	t.Helper()
	container, err := tcmysql.Run(ctx, "mysql:"+engineVersion("mysql", "8.4"),
		tcmysql.WithDatabase("conformance"),
		tcmysql.WithUsername("conformance"),
		tcmysql.WithPassword("conformance"),
	)
	terminateOnCleanup(t, container)
	if err != nil {
		t.Fatalf("start MySQL container: %v", err)
	}
	t.Logf("started MySQL container %s", container.GetContainerID())
	host, port := endpoint(ctx, t, container, "3306")
	return connect(ctx, t, "mysql", "mysql",
		// The fixtures hold text outside ASCII, so the connection is utf8mb4.
		fmt.Sprintf("conformance:conformance@tcp(%s:%s)/conformance?charset=utf8mb4", host, port))
}

// engineVersion is the image tag of an engine the runner starts: the value of
// CEL2SQL_CONFORMANCE_<ENGINE>_VERSION when it is set, as SPEC.md ("Tested
// engines") asks, and def otherwise. SQLite and DuckDB are linked into the test
// binary, so their versions are those of the drivers in go.mod.
func engineVersion(engineName, def string) string {
	if v := strings.TrimSpace(os.Getenv("CEL2SQL_CONFORMANCE_" + strings.ToUpper(engineName) + "_VERSION")); v != "" {
		return v
	}
	return def
}

func terminateOnCleanup(t *testing.T, container testcontainers.Container) {
	t.Helper()
	t.Cleanup(func() {
		if err := testcontainers.TerminateContainer(container); err != nil {
			t.Logf("terminate container: %v", err)
		}
	})
}

func endpoint(ctx context.Context, t *testing.T, container testcontainers.Container, port string) (string, string) {
	t.Helper()
	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("container host: %v", err)
	}
	mapped, err := container.MappedPort(ctx, port+"/tcp")
	if err != nil {
		t.Fatalf("container port: %v", err)
	}
	return host, mapped.Port()
}

// connect opens one session on an empty database and loads the engine's
// fixtures into it.
func connect(ctx context.Context, t *testing.T, engineName, driver, dsn string) *engine {
	t.Helper()
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatalf("%s: open: %v", engineName, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("%s: connect: %v", engineName, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	loadFixtures(ctx, t, conn, engineName)
	return &engine{conn: conn}
}

// loadFixtures executes fixtures/ddl/<engine>.sql one line at a time, skipping
// blank lines and lines that begin with "--", as SPEC.md prescribes.
func loadFixtures(ctx context.Context, t *testing.T, conn *sql.Conn, engineName string) {
	t.Helper()
	path := filepath.Join("fixtures", "ddl", engineName+".sql")
	f, err := os.Open(path) //nolint:gosec // G304: the engine name is one of four constants
	if err != nil {
		t.Fatalf("open fixtures: %v", err)
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for line := 1; scanner.Scan(); line++ {
		stmt := scanner.Text()
		if strings.TrimSpace(stmt) == "" || strings.HasPrefix(stmt, "--") {
			continue
		}
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s:%d: %v", path, line, err)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
}
