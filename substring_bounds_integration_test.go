package cel2sql_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
)

// The rows of the strs table of stringBoundsEnv: n is a BIGINT column, as a
// CEL int is, and doc a JSONB document.
var stringBoundsRows = []struct {
	id   int
	name string
	n    int
	doc  string
}{
	{1, "Carol", 3, `{"a":{"b":1}}`},
	{2, "Bob", 1, `{"a":{"b":null}}`},
	{3, "hello mellow", 20, `{"a":{}}`},
	{4, "Hugo", 0, `{}`},
}

// stringBoundsChecks maps a CEL condition to the ids it selects. Where CEL
// fails on a row (an index past the end of the string), the row is not
// expected, and the SQL does not select it either.
var stringBoundsChecks = []struct {
	cel string
	ids []int64
}{
	// A bound that is a BIGINT column.
	{`name.substring(n) == "ol"`, []int64{1}},
	{`name.substring(0, n) == "Car"`, []int64{1}},
	{`name.charAt(n) == "o"`, []int64{1, 2}},
	{`name.indexOf("o", n) == 3`, []int64{1, 4}},
	// The last o at or before the offset; an offset at or past the end is -1.
	{`name.lastIndexOf("o", n) == 1`, []int64{2}},
	{`name.lastIndexOf("o", n) == -1`, []int64{3, 4}},
	{`name.lastIndexOf("o", n) == 3`, []int64{1}},
	// A bound with an int literal in it, which the parameterized form binds as
	// a bigint parameter.
	{`name.substring(size(name) - 2) == "ol"`, []int64{1}},
	{`name.substring(size(name) - 2, size(name)) == "ow"`, []int64{3}},
	{`name.lastIndexOf("o", size(name) - 2) == 10`, []int64{3}},
	{`name.lastIndexOf("o", n + 1) == 3`, []int64{1}},
	// has() on a path below a JSON variable: a key whose value is JSON null
	// is present.
	{`has(doc.a.b)`, []int64{1, 2}},
	// Row 4 has no a, where CEL's has(doc.a.b) fails: neither has() nor
	// !has() selects it (conformance suite v0.33.0).
	{`!has(doc.a.b)`, []int64{3}},
}

// TestSubstringBoundsOnPostgreSQL runs the checks on PostgreSQL 16 and 17,
// inline and parameterized. Before, a bound that was a BIGINT column or held a
// bound int failed ("function substring(text, bigint) does not exist"),
// lastIndexOf ignored its offset, and has(doc.a.b) failed ("operator does not
// exist: text -> unknown").
func TestSubstringBoundsOnPostgreSQL(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	env := stringBoundsEnv(t)
	opts := []cel2sql.ConvertOption{cel2sql.WithJSONVariables("doc")}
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
			_, err = conn.ExecContext(ctx, `CREATE TABLE strs (id BIGINT PRIMARY KEY, name TEXT, n BIGINT, doc JSONB)`)
			require.NoError(t, err)
			for _, r := range stringBoundsRows {
				_, err = conn.ExecContext(ctx, `INSERT INTO strs VALUES ($1, $2, $3, $4::text::jsonb)`, r.id, r.name, r.n, r.doc)
				require.NoError(t, err)
			}
			for _, tc := range stringBoundsChecks {
				t.Run(tc.cel, func(t *testing.T) {
					checkBothForms(ctx, t, conn, env, postgres.New(), opts, "strs", tc.cel, tc.ids)
				})
			}
		})
	}
}
