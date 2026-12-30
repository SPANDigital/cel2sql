package cel2sql_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"github.com/opensearch-project/opensearch-go/v4"
	"github.com/opensearch-project/opensearch-go/v4/opensearchapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcopensearch "github.com/testcontainers/testcontainers-go/modules/opensearch"

	"github.com/spandigital/cel2sql/v4"
	opensearchDialect "github.com/spandigital/cel2sql/v4/dialect/opensearch"
	osprovider "github.com/spandigital/cel2sql/v4/opensearch"
)

const opensearchImage = "opensearchproject/opensearch:3.5.0"

const productsIndexBody = `{
  "mappings": {
    "properties": {
      "name":        {"type": "keyword"},
      "description": {"type": "text"},
      "price":       {"type": "double"},
      "stock":       {"type": "long"},
      "active":      {"type": "boolean"},
      "created_at":  {"type": "date"},
      "dims": {
        "properties": {
          "width":  {"type": "double"},
          "height": {"type": "double"}
        }
      },
      "variants": {
        "type": "nested",
        "properties": {
          "sku": {"type": "keyword"},
          "qty": {"type": "long"}
        }
      }
    }
  }
}`

var productDocs = []string{
	`{"name":"Widget","description":"a small blue widget","price":9.5,"stock":3,"active":true,"created_at":"2024-01-15T10:00:00Z","dims":{"width":4,"height":2},"variants":[{"sku":"W-1","qty":2},{"sku":"W-2","qty":0}]}`,
	`{"name":"Gadget","description":"a large red gadget","price":25,"stock":0,"active":true,"created_at":"2024-03-10T08:30:00Z","dims":{"width":12,"height":6},"variants":[{"sku":"G-1","qty":5}]}`,
	`{"name":"Gizmo","description":"blue gizmo, discontinued","price":40,"stock":1,"active":false,"created_at":"2024-07-01T00:00:00Z","dims":{"width":8},"variants":[{"sku":"A-1","qty":1},{"sku":"A-2","qty":3}]}`,
	`{"name":"Doohickey","description":"plain doohickey","price":3,"stock":99,"active":true,"created_at":"2023-11-20T16:45:00Z","dims":{"width":1,"height":1},"variants":[]}`,
}

type sqlResponse struct {
	Datarows [][]any `json:"datarows"`
	Error    *struct {
		Reason  string `json:"reason"`
		Details string `json:"details"`
		Type    string `json:"type"`
	} `json:"error"`
	Status int `json:"status"`
}

// runSQL posts a query to the SQL plugin and returns the rows.
func runSQL(t *testing.T, addr, query string, params []map[string]any) ([][]any, error) {
	t.Helper()
	body := map[string]any{"query": query}
	if params != nil {
		body["parameters"] = params
	}
	payload, err := json.Marshal(body)
	require.NoError(t, err)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, addr+"/_plugins/_sql", bytes.NewReader(payload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	var parsed sqlResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("unparseable response %q: %w", raw, err)
	}
	if parsed.Error != nil {
		return nil, fmt.Errorf("%s: %s (%s)", parsed.Error.Type, parsed.Error.Reason, parsed.Error.Details)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d: %s", resp.StatusCode, raw)
	}
	return parsed.Datarows, nil
}

// onCurrentEngine reports whether the SQL plugin runs query on its current
// engine. A query the current engine cannot plan falls back to the legacy
// engine, which the generated SQL must not rely on: its explain output has no
// "root" plan.
func onCurrentEngine(t *testing.T, addr, query string) bool {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"query": query})
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, addr+"/_plugins/_sql/_explain", bytes.NewReader(payload))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var plan map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &plan), "explain: %s", raw)
	_, ok := plan["root"]
	return ok
}

func names(rows [][]any) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, fmt.Sprint(r[0]))
	}
	return out
}

// TestOpenSearchIntegration runs generated SQL against a real OpenSearch node.
func TestOpenSearchIntegration(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	ctx := context.Background()
	container, err := tcopensearch.Run(ctx, opensearchImage)
	// Terminate (stop and remove) the container when the test ends, also
	// where Run returned an error with a container that was created but
	// not started. TerminateContainer does nothing for a nil container.
	t.Cleanup(func() {
		if termErr := testcontainers.TerminateContainer(container); termErr != nil {
			t.Logf("failed to terminate container: %v", termErr)
		}
	})
	if err != nil {
		t.Skipf("Skipping OpenSearch integration test: container unavailable (is Docker reachable?): %v", err)
	}

	addr, err := container.Address(ctx)
	require.NoError(t, err)

	client, err := opensearchapi.NewClient(opensearchapi.Config{
		Client: opensearch.Config{Addresses: []string{addr}},
	})
	require.NoError(t, err)

	_, err = client.Indices.Create(ctx, opensearchapi.IndicesCreateReq{
		Index: "products",
		Body:  strings.NewReader(productsIndexBody),
	})
	require.NoError(t, err)

	for i, doc := range productDocs {
		_, err = client.Document.Create(ctx, opensearchapi.DocumentCreateReq{
			Index:      "products",
			DocumentID: strconv.Itoa(i + 1),
			Body:       strings.NewReader(doc),
			Params:     opensearchapi.DocumentCreateParams{Refresh: "true"},
		})
		require.NoError(t, err)
	}

	// The SQL plugin reads from the index's search shards; give the refresh a moment.
	time.Sleep(500 * time.Millisecond)

	// --- Provider: load the mapping from the live cluster ---
	provider, err := osprovider.NewTypeProviderWithClient(ctx, client)
	require.NoError(t, err)
	require.NoError(t, provider.LoadTableSchema(ctx, "products"))

	ft, found := provider.FindStructFieldType("products", "dims")
	require.True(t, found)
	assert.True(t, types.NewObjectType("products.dims").IsExactType(ft.Type))
	ft, found = provider.FindStructFieldType("products", "variants")
	require.True(t, found)
	assert.True(t, types.NewListType(types.NewObjectType("products.variants")).IsExactType(ft.Type))

	require.ErrorIs(t, provider.LoadTableSchema(ctx, "does-not-exist"), osprovider.ErrInvalidSchema)

	env, err := cel.NewEnv(
		cel.CustomTypeProvider(provider),
		cel.Variable("p", cel.ObjectType("products")),
	)
	require.NoError(t, err)

	// --- Generated SQL executes on the current engine and returns the expected documents ---
	tests := []struct {
		name string
		cel  string
		sql  string // the generated condition, where the form matters
		want []string
	}{
		{"numeric and boolean", `p.price > 10.0 && p.active`, "", []string{"Gadget"}},
		{"bare boolean", `p.active`, "p.active = true", []string{"Doohickey", "Gadget", "Widget"}},
		{"not active", `!p.active`, "p.active = false", []string{"Gizmo"}},
		{"boolean equality", `p.active == false`, "p.active = false", []string{"Gizmo"}},
		{"is not true", `p.active != true`, "NOT p.active = true", []string{"Gizmo"}},
		{"inequality", `p.name != "Widget" && p.stock > 0`, "", []string{"Doohickey", "Gizmo"}},
		{"negated comparison", `!(p.dims.width > 5.0)`, "p.dims.width <= 5.0", []string{"Doohickey", "Widget"}},
		{"negated conjunction", `!(p.active && p.stock > 0)`, "p.active = false OR p.stock <= 0", []string{"Gadget", "Gizmo"}},
		{"negated disjunction under AND", `p.price > 5.0 && !(p.name == "Gadget" || p.stock == 1)`,
			"p.price > 5.0 AND NOT p.name = 'Gadget' AND NOT p.stock = 1", []string{"Widget"}},
		{"negated in", `!(p.name in ["Widget", "Gadget"])`, "NOT p.name = 'Widget' AND NOT p.name = 'Gadget'", []string{"Doohickey", "Gizmo"}},
		// != of a column is a must_not query, which also selects a document
		// with no value, as CEL's null != v is true.
		{"inequality of a column", `p.name != "Widget"`, "NOT p.name = 'Widget'", []string{"Doohickey", "Gadget", "Gizmo"}},
		{"negated equality", `!(p.stock == 0)`, "NOT p.stock = 0", []string{"Doohickey", "Gizmo", "Widget"}},
		// In a conditional, which runs as a script, == of a column is NULL
		// for a missing value, and is written x IS NOT NULL AND x = v.
		{"ternary on an equality", `(p.name == "Gizmo" ? "y" : "n") == "y"`,
			"(CASE p.name IS NOT NULL AND p.name = 'Gizmo' WHEN TRUE THEN 'y' WHEN FALSE THEN 'n' END) = 'y'", []string{"Gizmo"}},
		// A comparison compared with true or false is (e) != true; its
		// negation takes the inverse operator.
		{"comparison not equal to true", `(p.stock > 1) != true`, "(p.stock > 1) != true", []string{"Gadget", "Gizmo"}},
		{"negated comparison equal to false", `!((p.stock > 1) == false)`, "(p.stock > 1) != false", []string{"Doohickey", "Widget"}},
		// An integer literal next to a LONG branch is cast to LONG.
		{"ternary with an int column and a literal", `(p.stock > 1 ? p.stock : 100) > 50`,
			"(CASE p.stock > 1 WHEN TRUE THEN p.stock WHEN FALSE THEN CAST(100 AS LONG) END) > 50", []string{"Doohickey", "Gadget", "Gizmo"}},
		{"ternary on bare boolean", `(p.active ? "y" : "n") == "n"`, "", []string{"Gizmo"}},
		{"startsWith", `p.name.startsWith("Wid")`, "LOCATE('Wid', p.name) = 1", []string{"Widget"}},
		{"startsWith is case-sensitive", `p.name.startsWith("wid")`, "", []string{}},
		{"negated startsWith", `!p.name.startsWith("G")`, "LOCATE('G', p.name) != 1", []string{"Doohickey", "Widget"}},
		{"endsWith", `p.name.endsWith("et")`, "LOCATE(REVERSE('et'), REVERSE(p.name)) = 1", []string{"Gadget", "Widget"}},
		{"in list", `p.name in ["Widget", "Gadget"]`, "", []string{"Gadget", "Widget"}},
		{"regex", `p.name.matches("^G.*o$")`, "", []string{"Gizmo"}},
		{"regex matches part of the string", `p.name.matches("dg")`,
			`(p.name REGEXP '[\\s\\S]*(?:dg)[\\s\\S]*') = 1`, []string{"Gadget", "Widget"}},
		{"regex case-insensitive", `p.name.matches("(?i)^gadget$")`, "", []string{"Gadget"}},
		{"contains", `p.name.contains("dg")`, "", []string{"Gadget", "Widget"}},
		{"ternary", `(p.stock > 0 ? "in" : "out") == "out"`,
			"(CASE p.stock > 0 WHEN TRUE THEN 'in' WHEN FALSE THEN 'out' END) = 'out'", []string{"Gadget"}},
		// The simple CASE is NULL where the condition is: Gizmo has no height,
		// and CEL fails there. CASE WHEN ... ELSE 0 END selected it.
		{"ternary on a missing field", `(p.dims.height > 1.0 ? 1 : 0) == 0`,
			"(CASE p.dims.height > 1.0 WHEN TRUE THEN 1 WHEN FALSE THEN 0 END) = 0", []string{"Doohickey"}},
		{"unary minus", `-p.stock < -50`, "0 - p.stock < -50", []string{"Doohickey"}},
		{"year extract", `p.created_at.getFullYear() == 2023`, "", []string{"Doohickey"}},
		{"month extract", `p.created_at.getMonth() == 2`, "", []string{"Gadget"}},
		{"timestamp literal compare", `p.created_at < timestamp("2024-02-01T00:00:00Z")`, "", []string{"Doohickey", "Widget"}},
		{"timestamp arithmetic", `p.created_at + duration("24h") > timestamp("2024-06-30T12:00:00Z")`, "", []string{"Gizmo"}},
		{"object dot path", `p.dims.width > 5.0`, "", []string{"Gadget", "Gizmo"}},
		{"has on object field", `has(p.dims.height)`, "", []string{"Doohickey", "Gadget", "Widget"}},
		{"nested exists", `p.variants.exists(v, v.sku == "A-1")`, "nested(p.variants.sku, p.variants) = 'A-1'", []string{"Gizmo"}},
		{"nested exists with predicate", `p.variants.exists(v, v.qty > 2)`, "nested(p.variants.qty, p.variants) > 2", []string{"Gadget", "Gizmo"}},
		{"nested exists, constant on the left", `p.variants.exists(v, 2 < v.qty)`, "nested(p.variants.qty, p.variants) > 2", []string{"Gadget", "Gizmo"}},
		{"exists over a literal list", `["Gizmo", "Widget"].exists(n, p.name == n)`, "(p.name = 'Gizmo' OR p.name = 'Widget')", []string{"Gizmo", "Widget"}},
		// A boolean literal that is a condition is 1 = 0 or 1 = 1: the plugin
		// drops a bare TRUE or FALSE. So is a condition on an empty list.
		{"true as an operand of OR", `p.stock > 50 || true`, "p.stock > 50 OR 1 = 1", []string{"Doohickey", "Gadget", "Gizmo", "Widget"}},
		{"negated false", `!false && p.stock > 50`, "1 = 1 AND p.stock > 50", []string{"Doohickey"}},
		{"in an empty list", `p.name in [] || p.stock > 50`, "1 = 0 OR p.stock > 50", []string{"Doohickey"}},
		{"not in an empty list", `!(p.name in [])`, "1 = 1", []string{"Doohickey", "Gadget", "Gizmo", "Widget"}},
		{"all over an empty list", `[].all(n, p.name == n) && p.active`, "1 = 1 AND p.active = true", []string{"Doohickey", "Gadget", "Widget"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ast, issues := env.Compile(tc.cel)
			require.NoError(t, issues.Err())
			where, err := cel2sql.Convert(ast, cel2sql.WithDialect(opensearchDialect.New()))
			require.NoError(t, err)
			if tc.sql != "" {
				assert.Equal(t, tc.sql, where)
			}

			query := "SELECT name FROM products AS p WHERE " + where + " ORDER BY name"
			rows, err := runSQL(t, addr, query, nil)
			require.NoError(t, err, "query: %s", query)
			assert.Equal(t, tc.want, names(rows), "query: %s", query)
			assert.True(t, onCurrentEngine(t, addr, query), "runs on the legacy engine: %s", query)
		})
	}

	// --- Forms the engine cannot run, or that select the wrong documents, are rejected before reaching it ---
	for _, expr := range []string{
		`p.variants.all(v, v.qty > 0)`,                              // all() has no form
		`p.variants.exists(v, v.qty > 0 && v.sku == "W-2")`,         // may match two elements
		`p.variants.exists(v, v.qty != 1)`,                          // != does not serialize
		`!p.variants.exists(v, v.qty > 2)`,                          // must_not selects an element without qty
		`p.variants.exists(v, v.sku.startsWith("A"))`,               // string functions of nested()
		`size(p.name) == 5`,                                         // LENGTH counts bytes
		`!(p.stock > 0 ? true : false)`,                             // negation of a ternary
		`(p.variants.exists(v, v.qty > 2) ? 1 : 0) == 1`,            // nested() has no value in a script
		`p.variants.exists(v, v.qty > 2) == true`,                   // nor as an operand of a comparison
		`p.variants.map(v, v.qty).exists(q, q > 1)`,                 // no subquery
		`p.variants.exists(v, p.variants.exists(w, w.qty > v.qty))`, // nested comprehension
	} {
		t.Run("rejected: "+expr, func(t *testing.T) {
			ast, issues := env.Compile(expr)
			require.NoError(t, issues.Err())
			_, err := cel2sql.Convert(ast, cel2sql.WithDialect(opensearchDialect.New()))
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
		})
	}

	// --- Parameterized SQL through the request's parameters array ---
	t.Run("parameterized", func(t *testing.T) {
		ast, issues := env.Compile(`p.name == "Widget" && p.stock > 1`)
		require.NoError(t, issues.Err())
		res, err := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(opensearchDialect.New()))
		require.NoError(t, err)
		assert.Equal(t, "p.name = ? AND p.stock > ?", res.SQL)

		params := []map[string]any{
			{"type": "string", "value": res.Parameters[0]},
			{"type": "long", "value": res.Parameters[1]},
		}
		rows, err := runSQL(t, addr, "SELECT name FROM products AS p WHERE "+res.SQL, params)
		require.NoError(t, err)
		assert.Equal(t, []string{"Widget"}, names(rows))
	})
}
