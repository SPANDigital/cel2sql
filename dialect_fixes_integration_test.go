package cel2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcmysql "github.com/testcontainers/testcontainers-go/modules/mysql"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
)

// The rows the checks below select from, as (id, name, tags, doc, lists,
// pattern, created_at). Row 3 lacks every key of doc and lists, on which CEL
// fails; row 4 holds JSON nulls, which CEL compares as null. tags is written as a JSON array; each engine's loader
// turns it into its own list type. An empty pattern is NULL.
var fixesRows = []struct {
	id         int
	name, tags string
	doc, lists string
	pattern    string
	createdAt  string
}{
	{1, "alice", `["a","b"]`, `{"brand":"Acme","specs":{"color":"red"},"n":2,"variants":[{"color":"red"},{"color":"blue","sku":{"code":null}}]}`, `{"labels":["x","y"]}`, "li", "2024-01-01 00:20:00"},
	{2, "bob", `["x","x!"]`, `{"brand":"Globex","specs":{"color":"blue"},"n":5,"variants":[{"color":"green"}]}`, `{"labels":["xx","x y"]}`, "^x", "2024-01-01 00:40:00"},
	{3, "555-1234 ext", `[]`, `{}`, `{}`, "", "2023-12-31 23:00:00"},
	// JSON nulls where row 1 has values, and an empty list where it has one.
	{4, "dave", `["n"]`, `{"brand":null,"specs":{"color":null},"variants":[{"color":null}]}`, `{"labels":[]}`, "", "2024-01-02 00:00:00"},
}

// fixesChecks maps a CEL condition to the ids it selects. Each was wrong on at
// least one engine version before: an error, or other rows. They hold on every
// engine, except where skip names one and says why.
var fixesChecks = []struct {
	cel  string
	ids  []int64
	skip map[string]string
}{
	// MySQL: JSON_CONTAINS(list, CAST(name AS JSON)) failed with error 3141.
	{cel: `name in ["alice", "carol"]`, ids: []int64{1}},
	{cel: `name in ["x\\' OR 1=1 -- ", "bob"]`, ids: []int64{2}},
	{cel: `"x" in tags`, ids: []int64{2}},
	{cel: `!(name in ["alice"])`, ids: []int64{2, 3, 4}},
	// PostgreSQL: ARRAY[1, 2, 3][1] was a syntax error.
	{cel: `[1, 2, 3][0] == 1`, ids: []int64{1, 2, 3, 4}},
	{cel: `[name, "z"][0] == "bob"`, ids: []int64{2}},
	{cel: `name.split(" ")[0] == "555-1234"`, ids: []int64{3}, skip: map[string]string{
		"sqlite": "split() is not supported on SQLite",
		"mysql":  "split() is not supported on MySQL",
	}},
	// Conformance suite v0.15.0: a split with a limit of 1 is a CASE, which an
	// index puts in parentheses, (CASE ... END)[1]; the suite indexes a limit
	// of 2 only.
	{cel: `name.split(" ", 1)[0] == "555-1234 ext"`, ids: []int64{3}, skip: map[string]string{
		"sqlite": "split() is not supported on SQLite",
		"mysql":  "split() is not supported on MySQL",
	}},
	// DuckDB before 2.0: ~ matched the whole string, and ~* did not exist.
	{cel: `name.matches("li")`, ids: []int64{1}, skip: map[string]string{"sqlite": "no regex on SQLite"}},
	{cel: `name.matches("\\d{3}-\\d{4}")`, ids: []int64{3}, skip: map[string]string{"sqlite": "no regex on SQLite"}},
	// MySQL: (?i) was dropped, and REGEXP followed the case-sensitive collation.
	{cel: `name.matches("(?i)ALICE")`, ids: []int64{1}, skip: map[string]string{"sqlite": "no regex on SQLite"}},
	// DuckDB before 2.0: UNNEST(list) AS x bound x to a struct.
	{cel: `tags.exists(t, t == "b")`, ids: []int64{1}},
	{cel: `tags.all(t, t != "x")`, ids: []int64{1, 3, 4}},
	{cel: `tags.exists_one(t, t == "x")`, ids: []int64{2}},
	{cel: `size(tags.filter(t, t != "x")) == 1`, ids: []int64{2, 4}},
	// size() of a conditional: CARDINALITY of the whole CASE counted every
	// scalar of a list of lists on PostgreSQL, and JSON_LENGTH of it was NULL
	// for an empty filter() on MySQL, whose JSON_ARRAYAGG is NULL.
	{cel: `size(name == "alice" ? [[1, 2], [3, 4]] : [[5, 6]]) == 2`, ids: []int64{1}},
	{cel: `size(name == "alice" ? ["a"].filter(t, t == "z") : ["c"]) == 0`, ids: []int64{1}},
	{cel: `size(name == "bob" ? tags.filter(t, t == "z") : tags) == 0`, ids: []int64{2, 3}},
	// PostgreSQL rejected ARRAY[] in a branch that is not taken.
	{cel: `size(name == "alice" ? tags : []) == 0`, ids: []int64{2, 3, 4}},
	{cel: `size([]) == 0`, ids: []int64{1, 2, 3, 4}},
	{cel: `tags.exists(a, tags.exists(b, b == a + "!"))`, ids: []int64{2}},
	{cel: `"x!_s" in tags.map(t, t + "_s")`, ids: []int64{2}, skip: map[string]string{
		"duckdb": "DuckDB 2.0 rejects 'v' = ANY(ARRAY(SELECT ...)); a separate defect " +
			"(comprehensions/map_transform_membership is unsupported on DuckDB in the conformance suite)",
	}},
	// DuckDB: INTERVAL -30 MINUTE was a syntax error.
	{cel: `created_at - duration("-30m") < timestamp("2024-01-01T00:55:00Z")`, ids: []int64{1, 3}},
	// Conformance suite v0.15.0 (SPEC.md, "Intervals"), for a timestamp, which
	// its cases do not cover. SQLite: created_at + '+'||-2||' days' was
	// arithmetic on text, and '+-2 days' is no modifier; it is
	// datetime(created_at, (-2)||' days'), negated for a subtraction.
	{cel: `created_at + interval(-2, DAY) < timestamp("2023-12-30T00:30:00Z")`, ids: []int64{1, 3}},
	{cel: `created_at - interval(-1, DAY) > timestamp("2024-01-02T12:00:00Z")`, ids: []int64{4}},
	{cel: `created_at - interval(size(name) - 3, DAY) < timestamp("2023-12-30T00:30:00Z")`, ids: []int64{1, 3}},
	// MySQL: doc->'$.specs'->>'$.color' was a syntax error. DuckDB 2.0:
	// doc->'specs'->>'color' = 'red' was a binder error.
	{cel: `doc.specs.color == "red"`, ids: []int64{1}},
	{cel: `"red" == doc.specs.color`, ids: []int64{1}},
	{cel: `doc.brand == "Acme"`, ids: []int64{1}},
	// DuckDB before 2.0: a JSON access with something to its left was
	// misparsed ("Failed to cast value to numerical", "Malformed JSON").
	{cel: `name != "x" && doc.brand == "Acme"`, ids: []int64{1}},
	{cel: `doc.brand == "Acme" || doc.brand == "Globex"`, ids: []int64{1, 2}},
	{cel: `"Acme" == doc.brand`, ids: []int64{1}},
	{cel: `!(doc.brand == "Acme")`, ids: []int64{2, 4}},
	{cel: `name == "x" || doc["brand"] == "Globex"`, ids: []int64{2}},
	{cel: `name != "x" && doc.brand.startsWith("Gl")`, ids: []int64{2}},
	{cel: `doc.brand == "Acme" ? name == "alice" : name == "bob"`, ids: []int64{1, 2}},
	// PostgreSQL, DuckDB: a list held in a JSON value was read as text.
	{cel: `"x" in lists.labels`, ids: []int64{1}},
	{cel: `name != "z" && "x y" in lists.labels`, ids: []int64{2}},
	{cel: `size(lists.labels) == 2`, ids: []int64{1, 2}},
	// MySQL: || is logical OR, not list concatenation.
	{cel: `"z" in tags + ["z"]`, ids: []int64{1, 2, 3, 4}, skip: map[string]string{
		"sqlite": "SQLite has no function that joins two JSON arrays (not asserted by the conformance suite)",
	}},
	{cel: `"x!" in ["q"] + tags`, ids: []int64{2}, skip: map[string]string{
		"sqlite": "SQLite has no function that joins two JSON arrays (not asserted by the conformance suite)",
	}},
	// A pattern held in a column was matched with ~ on every dialect: a
	// syntax error on MySQL, and a whole-string match on DuckDB before 2.0.
	{cel: `name.matches(pattern)`, ids: []int64{1}, skip: map[string]string{"sqlite": "no regex on SQLite"}},
	{cel: `!name.matches(pattern)`, ids: []int64{2}, skip: map[string]string{"sqlite": "no regex on SQLite"}},
	// PostgreSQL: ~ and || have the same precedence, so the pattern
	// expression is parenthesized.
	{cel: `name.matches(pattern + "ce")`, ids: []int64{1}, skip: map[string]string{"sqlite": "no regex on SQLite"}},
	// Conformance suite v0.5.0. A JSON number in arithmetic, on either side:
	// PostgreSQL read doc->>'n' * 2 as doc->>('n' * 2), and DuckDB has no
	// arithmetic on VARCHAR.
	{cel: `doc.n * 2 == 4`, ids: []int64{1}},
	{cel: `10 - doc.n == 5`, ids: []int64{2}},
	// PostgreSQL: 'x' || doc->>'brand' is ('x' || doc)->>'brand'; and so for ~.
	{cel: `"x" + doc.brand == "xAcme"`, ids: []int64{1}},
	{cel: `name + doc.brand == "aliceAcme"`, ids: []int64{1}},
	{cel: `"Acme".matches(doc.brand)`, ids: []int64{1}, skip: map[string]string{"sqlite": "no regex on SQLite"}},
	// PostgreSQL, DuckDB: a comprehension over a list held in a JSON value
	// unnested its text.
	{cel: `lists.labels.exists(l, l == "x")`, ids: []int64{1}},
	{cel: `name != "z" && lists.labels.exists_one(l, l.startsWith("x "))`, ids: []int64{2}},
	// SQLite: POSITION(x IN y) was read as a subquery; it has no REVERSE.
	{cel: `name.indexOf("li") == 1`, ids: []int64{1}},
	{cel: `name.indexOf("b", 1) == 2`, ids: []int64{2}},
	{cel: `name.lastIndexOf("b") == 2`, ids: []int64{2}, skip: map[string]string{"sqlite": "SQLite has no REVERSE"}},
	// MySQL: pattern || '%' was logical OR, a syntax error before ESCAPE.
	{cel: `name.endsWith(pattern + "ce")`, ids: []int64{1}},
	{cel: `name.startsWith(name)`, ids: []int64{1, 2, 3, 4}},
	// MySQL: a subquery inside JSON_TABLE's argument did not see the row.
	{cel: `tags.map(t, t + "!").exists(y, y == "x!!")`, ids: []int64{2}},
	{cel: `tags.filter(t, t != "a").exists(y, y == "b")`, ids: []int64{1}},
	{cel: `tags.map(t, t != "x", t + "!").exists(y, y == "x!!")`, ids: []int64{2}},
	// Conformance suite v0.7.0. MySQL: a comprehension over a dyn list of
	// objects read its elements through a TEXT column of JSON_TABLE, which is
	// NULL for an object, so nothing matched.
	{cel: `doc.variants.exists(v, v.color == "red")`, ids: []int64{1}},
	{cel: `doc.variants.exists(v, has(v.sku.code))`, ids: []int64{1}},
	{cel: `doc.variants.all(v, v.color != "red")`, ids: []int64{2, 4}},
	{cel: `size(doc.variants.filter(v, has(v.color))) == 2`, ids: []int64{1}},
	{cel: `doc.variants.map(v, v.color).exists(c, c == "green")`, ids: []int64{2}},
	// Conformance suite v0.12.0. PostgreSQL: an empty array could not be
	// typed ("cannot determine type of empty array"); MySQL: JSON_TABLE over
	// JSON_ARRAY() met a column of another collation. An empty list is now
	// the constant that is its value; the suite covers in and exists().
	{cel: `[].all(t, t == name) && name == "bob"`, ids: []int64{2}},
	{cel: `[].exists_one(t, t == name) || name == "bob"`, ids: []int64{2}},
	{cel: `!([].exists(t, t == name)) && name != "bob"`, ids: []int64{1, 3, 4}},
	// Conformance suite v0.12.1. MySQL: the negated membership of a JSON
	// value was NOT JSON_OVERLAPS(JSON_ARRAY(v), ...), which selected a row
	// that lacks the key (row 3), where CEL fails.
	{cel: `!(doc.specs.color in ["red"])`, ids: []int64{2, 4}},
	{cel: `!(doc["brand"] in ["Acme"])`, ids: []int64{2, 4}},
	// Conformance suite v0.13.0 (SPEC.md, "Missing keys and JSON null"). Row
	// 3 lacks the keys, and CEL fails there; row 4's JSON nulls are null in
	// CEL. Below the top of a condition, and for != everywhere, a dyn JSON
	// value is tested for JSON null, and a list read from a JSON key is
	// guarded; NOT selected row 3, and the comparisons missed row 4. These
	// forms are beyond the suite's cases: a path of two keys, an index, a
	// comparison under NOT through OR, an all() over a list of objects read
	// from a key.
	{cel: `doc.brand != "Acme"`, ids: []int64{2, 4}},
	{cel: `doc.specs.color != "red"`, ids: []int64{2, 4}},
	{cel: `!(doc.specs.color == "red")`, ids: []int64{2, 4}},
	{cel: `!(name == "x" || doc.brand == "Acme")`, ids: []int64{2, 4}},
	{cel: `doc["brand"] != "Acme"`, ids: []int64{2, 4}},
	{cel: `!(doc.brand in [])`, ids: []int64{1, 2, 4}},
	{cel: `!doc.variants.exists(v, v.color == "red")`, ids: []int64{2, 4}},
	{cel: `doc.variants.exists(v, v.color != "red")`, ids: []int64{1, 2, 4}},
	{cel: `!(doc.brand in lists.labels)`, ids: []int64{1, 2, 4}},
	{cel: `!("x" in lists.labels)`, ids: []int64{2, 4}},
	{cel: `!lists.labels.exists(l, l == "x")`, ids: []int64{2, 4}},
	{cel: `lists.labels.all(l, l != "x")`, ids: []int64{2, 4}},
	{cel: `size(lists.labels) == 0`, ids: []int64{4}},
	// Conformance suite v0.14.1 (SPEC.md, "Splitting a string"). The length
	// of a split was COALESCE(..., 0), which made the length of a NULL
	// string's split 0 and selected rows 3 and 4, whose pattern is NULL,
	// where CEL fails on null.split(). The suite has no NULL string and no
	// split with a limit.
	{cel: `pattern.split(" ").size() < 1`, ids: []int64{}, skip: splitUnsupported},
	{cel: `pattern.split(" ", 2).size() < 1`, ids: []int64{}, skip: splitUnsupported},
	{cel: `name.split(" ", 2).size() == 2`, ids: []int64{3}, skip: splitUnsupported},
	{cel: `name.split(" ").size() == 1`, ids: []int64{1, 2, 4}, skip: splitUnsupported},
	// Conformance suite v0.17.0 (SPEC.md, "Rewriting regular expressions"),
	// in forms the suite does not cover. PostgreSQL wrote \B as
	// [^[:alnum:]_], which consumes a character and fails where the
	// position is inside a word; it is ARE's zero-width \Y.
	{cel: `name.matches("\\Bli")`, ids: []int64{1}, skip: noRegex},
	{cel: `name.matches("o\\B")`, ids: []int64{2}, skip: noRegex},
	{cel: `name.matches("\\bext")`, ids: []int64{3}, skip: noRegex},
	// A class escape inside a bracket expression, a ] first in one, and
	// quoted text are passed as written.
	{cel: `name.matches("^[\\d-]+ ")`, ids: []int64{3}, skip: noRegex},
	{cel: `name.matches("^[]\\d]{3}-")`, ids: []int64{3}, skip: noRegex},
	{cel: `name.matches("^(?:al)+i")`, ids: []int64{1}, skip: noRegex},
	// Conformance suite v0.17.0 (SPEC.md, "Timestamp literals"). MySQL's
	// CAST(s AS DATETIME) rounded 00:19:59.600 to 00:20:00 and selected
	// row 1 too.
	{cel: `created_at <= timestamp("2024-01-01T00:19:59.600Z")`, ids: []int64{3}},
	{cel: `created_at < timestamp("2024-01-01T00:20:00.600Z")`, ids: []int64{1, 3}},
	// SQLite: arithmetic on a literal with a fraction was datetime(), which
	// dropped it: 00:19:59.600 plus a second was 00:20:00, and row 1 was not
	// selected; and the sum below equalled no literal.
	{cel: `created_at < timestamp("2024-01-01T00:19:59.600Z") + duration("1s")`, ids: []int64{1, 3}},
	{cel: `created_at < timestamp("2023-12-31T00:20:00.600Z") + interval(1, DAY)`, ids: []int64{1, 3}},
	{cel: `timestamp("2024-03-08T15:25:07.500Z") + duration("1s") == timestamp("2024-03-08T15:25:08.500Z")`, ids: []int64{1, 2, 3, 4}},
	{cel: `timestamp("2024-03-08T15:25:09.500Z") - duration("1s") == timestamp("2024-03-08T15:25:08.500Z")`, ids: []int64{1, 2, 3, 4}},
	// SQLite: in a comparison, timestamp(x) of a string that is not a
	// literal was julianday(datetime(x)), and datetime() dropped the
	// fraction of x: 00:20:00.500 was 00:20:00, and row 1 was not selected,
	// and the equality below selected nothing. MySQL keeps
	// CAST(x AS DATETIME) for such an x, which rounds the fraction (SPEC.md,
	// "Timestamp literals").
	{cel: `created_at < timestamp("2024-01-01T00:20:00" + ".500Z")`, ids: []int64{1, 3}},
	{cel: `timestamp("2024-05-01T08:00:07" + ".100Z") + duration("100ms") == timestamp("2024-05-01T08:00:07.200Z")`, ids: []int64{1, 2, 3, 4},
		skip: map[string]string{"mysql": "CAST(x AS DATETIME) of a string that is not a literal rounds its fraction"}},
}

// noRegex skips a check of matches() on SQLite, which has no regex.
var noRegex = map[string]string{"sqlite": "no regex on SQLite"}

// splitUnsupported skips a check of split() on the engines without it.
var splitUnsupported = map[string]string{
	"sqlite": "split() is not supported on SQLite",
	"mysql":  "split() is not supported on MySQL",
}

func runFixesChecks(ctx context.Context, t *testing.T, conn *sql.Conn, d dialect.Dialect) {
	t.Helper()
	env := fixesEnv(t)
	for _, tc := range fixesChecks {
		t.Run(tc.cel, func(t *testing.T) {
			if reason, ok := tc.skip[string(d.Name())]; ok {
				t.Skip(reason)
			}
			checkBothForms(ctx, t, conn, env, d, fixesOpts, "people", tc.cel, tc.ids)
		})
	}
}

// productChecks run on the conformance suite's product table, whose columns
// are typed by a schema.
var productChecks = []struct {
	cel string
	ids []int64
}{
	// DuckDB: json_each's value is JSON, and value = 'electronics' failed.
	{cel: `"electronics" in product.tags`, ids: []int64{1, 3}},
	{cel: `product.metadata.specs.color == "red"`, ids: []int64{1}},
	// Conformance suite v0.5.0. DuckDB: json_each(product.tags) AS t bound t
	// to a struct.
	{cel: `product.tags.exists(t, t.startsWith("elec"))`, ids: []int64{1, 3}},
	{cel: `product.tags.all(t, t != "toys")`, ids: []int64{1, 3}},
	// Conformance suite v0.14.0 (SPEC.md, "Missing keys and JSON null",
	// MySQL). MySQL 8.0 and 8.4: under a NOT that is not at the top,
	// NOT NOT (TRUE IN (SELECT ... FROM JSON_TABLE(...))) selected nothing.
	// Row 3's item has no qty, so CEL fails there.
	{cel: `!(!product.items.exists(i, i.qty > 5))`, ids: []int64{1}},
	{cel: `!(product.name == "x" || !product.items.exists(i, i.qty > 5))`, ids: []int64{1}},
}

func runProductChecks(ctx context.Context, t *testing.T, conn *sql.Conn, d dialect.Dialect) {
	t.Helper()
	env, opts := productEnv(t)
	for _, tc := range productChecks {
		t.Run(tc.cel, func(t *testing.T) {
			checkBothForms(ctx, t, conn, env, d, opts, "product", tc.cel, tc.ids)
		})
	}
}

// checkBothForms runs the inline and the parameterized conversion of expr and
// compares the ids each selects with want.
func checkBothForms(ctx context.Context, t *testing.T, conn *sql.Conn, env *cel.Env, d dialect.Dialect,
	opts []cel2sql.ConvertOption, table, expr string, want []int64,
) {
	t.Helper()
	ast, issues := env.Compile(expr)
	require.NoError(t, issues.Err())
	all := append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, opts...)
	inline, err := cel2sql.Convert(ast, all...)
	require.NoError(t, err)
	param, err := cel2sql.ConvertParameterized(ast, all...)
	require.NoError(t, err)
	assert.Equal(t, want, selectIDsFrom(ctx, t, conn, table, inline, nil), inline)
	assert.Equal(t, want, selectIDsFrom(ctx, t, conn, table, param.SQL, param.Parameters), param.SQL)
}

func selectIDsFrom(ctx context.Context, t *testing.T, conn *sql.Conn, table, where string, args []any) []int64 {
	t.Helper()
	// #nosec G202 - The table is a constant of this file, and the condition is
	// the output under test, which must run as generated.
	rows, err := conn.QueryContext(ctx, "SELECT id FROM "+table+" WHERE "+where+" ORDER BY id", args...)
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

// fixesSchema is the DDL for one engine: the people and product tables, and
// how a JSON array of strings is written as that engine's list value.
type fixesSchema struct {
	people, product string
	list            func(jsonArray string) string
}

func loadFixesRows(ctx context.Context, t *testing.T, conn *sql.Conn, s fixesSchema) {
	t.Helper()
	exec := func(stmt string) {
		_, err := conn.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	exec(s.people)
	for _, r := range fixesRows {
		pattern := "NULL"
		if r.pattern != "" {
			pattern = "'" + r.pattern + "'"
		}
		exec(fmt.Sprintf("INSERT INTO people (id, name, tags, doc, lists, pattern, created_at) VALUES (%d, '%s', %s, '%s', '%s', %s, '%s')",
			r.id, r.name, s.list(r.tags), r.doc, r.lists, pattern, r.createdAt))
	}
	exec(s.product)
	for _, stmt := range []string{
		`INSERT INTO product (id, name, metadata, tags, items) VALUES (1, 'Widget', '{"specs":{"color":"red"}}', '["electronics","sale"]', '[{"qty":10}]')`,
		`INSERT INTO product (id, name, metadata, tags, items) VALUES (2, 'Gadget', '{"specs":{"color":"blue"}}', '["toys"]', '[{"qty":1}]')`,
		`INSERT INTO product (id, name, metadata, tags, items) VALUES (3, 'Thing', '{}', '["electronics"]', '[{}]')`,
	} {
		exec(stmt)
	}
}

func jsonListAsIs(jsonArray string) string { return "'" + jsonArray + "'" }

// TestDialectFixesOnPostgreSQL runs the checks on PostgreSQL 16 and 17.
func TestDialectFixesOnPostgreSQL(t *testing.T) {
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
			loadFixesRows(ctx, t, conn, fixesSchema{
				people:  `CREATE TABLE people (id BIGINT PRIMARY KEY, name TEXT, tags TEXT[], doc JSONB, lists JSONB, pattern TEXT, created_at TIMESTAMPTZ)`,
				product: `CREATE TABLE product (id BIGINT PRIMARY KEY, name TEXT, metadata JSONB, tags JSONB, items JSONB)`,
				list: func(jsonArray string) string {
					return "ARRAY(SELECT jsonb_array_elements_text('" + jsonArray + "'))"
				},
			})
			runFixesChecks(ctx, t, conn, postgres.New())
			runProductChecks(ctx, t, conn, postgres.New())
		})
	}
}

// TestDialectFixesOnMySQL runs the checks on MySQL 8.0 and 8.4. Strings
// compare exactly, as in the conformance suite's fixtures.
func TestDialectFixesOnMySQL(t *testing.T) {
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
			loadFixesRows(ctx, t, conn, fixesSchema{
				people: `CREATE TABLE people (id BIGINT PRIMARY KEY, name VARCHAR(255) COLLATE utf8mb4_0900_as_cs, ` +
					`tags JSON, doc JSON, lists JSON, pattern VARCHAR(255) COLLATE utf8mb4_0900_as_cs, created_at DATETIME(6))`,
				product: `CREATE TABLE product (id BIGINT PRIMARY KEY, name VARCHAR(255) COLLATE utf8mb4_0900_as_cs, metadata JSON, tags JSON, items JSON)`,
				list:    jsonListAsIs,
			})
			runFixesChecks(ctx, t, conn, mysql.New())
			runProductChecks(ctx, t, conn, mysql.New())
		})
	}
}

// TestDialectFixesOnSQLite runs the checks on SQLite, where lists and JSON
// are JSON text.
func TestDialectFixesOnSQLite(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	conn := singleConn(ctx, t, "sqlite", ":memory:")
	loadFixesRows(ctx, t, conn, fixesSchema{
		people:  `CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT, tags TEXT, doc TEXT, lists TEXT, pattern TEXT, created_at TEXT)`,
		product: `CREATE TABLE product (id INTEGER PRIMARY KEY, name TEXT, metadata TEXT, tags TEXT, items TEXT)`,
		list:    jsonListAsIs,
	})
	runFixesChecks(ctx, t, conn, sqlite.New())
	runProductChecks(ctx, t, conn, sqlite.New())
}
