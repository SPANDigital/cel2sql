package cel2sql_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/spandigital/cel2sql/v4/dialect/postgres"
)

// The rows of the docs table of jsonColumnsEnv. Each JSON value is stored in
// the json column and in the jsonb one: j and b, jtags and btags, jitems and
// bitems. Row 1 holds a value under a.b and k, row 2 JSON null, row 3 has a
// but no a.b and an element without k, and row 4 has no a at all.
var jsonColumnRows = []struct {
	id               int
	doc, tags, items string
}{
	{1, `{"a":{"b":1}}`, `["x","y"]`, `[{"k":1}]`},
	{2, `{"a":{"b":null}}`, `[]`, `[{"k":null}]`},
	{3, `{"a":{}}`, `["y"]`, `[{}]`},
	{4, `{}`, `[]`, `[]`},
}

// jsonColumnChecks maps a CEL condition to the ids it selects. Each is run
// on the json columns and, with j, jtags and jitems spelled b, btags and
// bitems, on the jsonb ones, which must select the same rows.
var jsonColumnChecks = []struct {
	json, jsonb string
	ids         []int64
}{
	// A key whose value is JSON null is present.
	{`has(docs.j.a.b)`, `has(docs.b.a.b)`, []int64{1, 2}},
	// Row 4 has no a, where CEL's has(docs.j.a.b) fails: neither has() nor
	// !has() selects it (conformance suite v0.33.0).
	{`!has(docs.j.a.b)`, `!has(docs.b.a.b)`, []int64{3}},
	{`has(docs.j.a)`, `has(docs.b.a)`, []int64{1, 2, 3}},
	{`has(docs.j.a.b) && docs.id > 1`, `has(docs.b.a.b) && docs.id > 1`, []int64{2}},
	{`size(docs.jtags) == 0`, `size(docs.btags) == 0`, []int64{2, 4}},
	{`size(docs.jtags) > 1`, `size(docs.btags) > 1`, []int64{1}},
	{`"x" in docs.jtags`, `"x" in docs.btags`, []int64{1}},
	{`docs.jitems.exists(i, has(i.k))`, `docs.bitems.exists(i, has(i.k))`, []int64{1, 2}},
	{`docs.jitems.all(i, !has(i.k))`, `docs.bitems.all(i, !has(i.k))`, []int64{3, 4}},
}

// TestPostgreSQLJSONColumnsOnPostgreSQL runs the checks on PostgreSQL 16 and
// 17 against json and jsonb columns holding the same values. Before, has() on
// a nested path, size() and has() on an array element failed on the json
// columns with "function jsonb_extract_path(json, unknown, unknown) does not
// exist", "function jsonb_array_length(json) does not exist" and "operator
// does not exist: json ? unknown".
func TestPostgreSQLJSONColumnsOnPostgreSQL(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	env, opts := jsonColumnsEnv(t)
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
			_, err = conn.ExecContext(ctx, `CREATE TABLE docs (id BIGINT PRIMARY KEY, `+
				`j JSON, b JSONB, jtags JSON, btags JSONB, jitems JSON, bitems JSONB)`)
			require.NoError(t, err)
			for _, r := range jsonColumnRows {
				_, err = conn.ExecContext(ctx,
					`INSERT INTO docs VALUES ($1, $2::text::json, $2::text::jsonb, `+
						`$3::text::json, $3::text::jsonb, $4::text::json, $4::text::jsonb)`,
					r.id, r.doc, r.tags, r.items)
				require.NoError(t, err)
			}
			for _, tc := range jsonColumnChecks {
				t.Run(tc.json, func(t *testing.T) {
					checkBothForms(ctx, t, conn, env, postgres.New(), opts, "docs", tc.json, tc.ids)
					checkBothForms(ctx, t, conn, env, postgres.New(), opts, "docs", tc.jsonb, tc.ids)
				})
			}
		})
	}
}
