// Package conformance_test runs the shared cel2sql conformance suite against
// this library.
//
// The suite is data: cases/, environments.yaml and fixtures/ are a pinned copy
// of https://github.com/SPANDigital/cel2sql-conformance at the ref recorded in
// VERSION (see scripts/sync-conformance.sh). Its SPEC.md is normative; this
// runner follows it. The cases this library is known to fail are listed in
// gaps.yaml, which belongs to this repository and is never overwritten by a
// sync.
package conformance_test

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"cel.dev/cel-go/cel"
	"gopkg.in/yaml.v3"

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

// dialectNames is every dialect the suite defines, in reporting order. This
// library implements all seven.
var dialectNames = []string{"postgresql", "mysql", "sqlite", "duckdb", "bigquery", "spark", "opensearch"}

// engineNames is the subset of dialects whose SQL the suite also executes.
var engineNames = []string{"postgresql", "mysql", "sqlite", "duckdb"}

func newDialect(name string) dialect.Dialect {
	switch name {
	case "postgresql":
		return postgres.New()
	case "mysql":
		return mysql.New()
	case "sqlite":
		return sqlite.New()
	case "duckdb":
		return duckdb.New()
	case "bigquery":
		return bigquery.New()
	case "spark":
		return spark.New()
	case "opensearch":
		return opensearch.New()
	}
	return nil
}

// errorKinds maps a suite error kind to the sentinel errors of this library
// that satisfy it. A dialect that cannot write a construct returns
// dialect.ErrUnsupportedFeature, which is a different value from
// cel2sql.ErrUnsupportedDialectFeature, so both stand for that kind. compile-error has no sentinel: it is a failure of the CEL
// type checker, before cel2sql is called.
var errorKinds = map[string][]error{
	"unsupported-expression":      {cel2sql.ErrUnsupportedExpression, cel2sql.ErrUnsupportedOperation, cel2sql.ErrUnsupportedType, cel2sql.ErrInvalidComprehension},
	"unsupported-dialect-feature": {cel2sql.ErrUnsupportedDialectFeature, dialect.ErrUnsupportedFeature},
	"invalid-field-name":          {cel2sql.ErrInvalidFieldName},
	"invalid-arguments":           {cel2sql.ErrInvalidArguments},
	"invalid-regex":               {cel2sql.ErrInvalidRegexPattern},
	"invalid-duration":            {cel2sql.ErrInvalidDuration},
	"limit-exceeded":              {cel2sql.ErrMaxDepthExceeded, cel2sql.ErrMaxOutputLengthExceeded, cel2sql.ErrMaxComprehensionDepthExceeded},
}

const kindCompileError = "compile-error"

// The suite's data model. Unknown fields are ignored on purpose: SPEC.md lets
// a minor release add optional fields without breaking an older runner.

type suiteCase struct {
	ID          string            `yaml:"id"`
	CEL         string            `yaml:"cel"`
	Env         string            `yaml:"env"`
	Requires    []string          `yaml:"requires"`
	SQL         map[string]string `yaml:"sql"`
	Params      *paramsSpec       `yaml:"params"`
	Error       *errorSpec        `yaml:"error"`
	Unsupported map[string]string `yaml:"unsupported"`
	Rows        *rowsSpec         `yaml:"rows"`
	// Unexecuted is why a case has no rows. A runner does nothing with it:
	// without rows there is no rows check, and the text checks apply as usual.
	Unexecuted string `yaml:"unexecuted"`
}

type paramsSpec struct {
	SQL    map[string]string `yaml:"sql"`
	Values []paramValue      `yaml:"values"`
}

// paramValue is a one-entry map naming the value's type.
type paramValue struct {
	String   *string  `yaml:"string"`
	Int      *int64   `yaml:"int"`
	Double   *float64 `yaml:"double"`
	Bool     *bool    `yaml:"bool"`
	BytesHex *string  `yaml:"bytes_hex"`
}

type errorSpec struct {
	Kind     string   `yaml:"kind"`
	Dialects []string `yaml:"dialects"`
}

type rowsSpec struct {
	Dataset string            `yaml:"dataset"`
	IDs     []int64           `yaml:"ids"`
	Except  map[string]string `yaml:"except"`
}

type gap struct {
	ID       string   `yaml:"id"`
	Dialects []string `yaml:"dialects"`
	Reason   string   `yaml:"reason"`
	Issue    string   `yaml:"issue"`

	matched int // case/dialect units this entry covered in the run
}

func (g *gap) covers(d string) bool {
	return len(g.Dialects) == 0 || slices.Contains(g.Dialects, d)
}

func readYAML(t *testing.T, path string, out any) {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // G304: paths are fixed names inside this package's directory
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := yaml.Unmarshal(data, out); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
}

func loadCases(t *testing.T) []suiteCase {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("cases", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no case files under cases/ (err: %v)", err)
	}
	sort.Strings(files)
	all := make([]suiteCase, 0, 16*len(files))
	seen := map[string]bool{}
	for _, f := range files {
		var cases []suiteCase
		readYAML(t, f, &cases)
		group := strings.TrimSuffix(filepath.Base(f), ".yaml")
		for _, c := range cases {
			if !strings.HasPrefix(c.ID, group+"/") || strings.Count(c.ID, "/") != 1 {
				t.Fatalf("%s: case id %q is not %s/<name>", f, c.ID, group)
			}
			if seen[c.ID] {
				t.Fatalf("%s: duplicate case id %q", f, c.ID)
			}
			seen[c.ID] = true
			all = append(all, c)
		}
	}
	return all
}

func loadGaps(t *testing.T, cases []suiteCase) map[string][]*gap {
	t.Helper()
	var gaps []*gap
	readYAML(t, "gaps.yaml", &gaps)
	known := map[string]bool{}
	for _, c := range cases {
		known[c.ID] = true
	}
	byID := map[string][]*gap{}
	for _, g := range gaps {
		if !known[g.ID] {
			t.Errorf("gaps.yaml: %q is not a case in the suite; remove the entry", g.ID)
		}
		if strings.TrimSpace(g.Reason) == "" {
			t.Errorf("gaps.yaml: %q has no reason", g.ID)
		}
		for _, d := range g.Dialects {
			if !slices.Contains(dialectNames, d) {
				t.Errorf("gaps.yaml: %q lists unknown dialect %q", g.ID, d)
			}
		}
		byID[g.ID] = append(byID[g.ID], g)
	}
	return byID
}

// outcome of one case on one dialect.
type outcome int

const (
	passed outcome = iota
	expectedFailure
	skipped
	failed
)

type tally struct {
	counts     map[string]*[4]int // dialect -> count per outcome
	rowsInline map[string]int     // engine -> rows checks executed with inline SQL
	rowsParams map[string]int     // engine -> rows checks executed with bound parameters
}

type runner struct {
	envs     map[string]environment
	datasets map[string]any
	gaps     map[string][]*gap
	engines  map[string]*engine
	tally    tally
}

// TestConformance runs every case of the suite on every dialect.
//
// One case on one dialect is one unit: its text, parameter and rows checks
// pass or fail together, and gaps.yaml lists units. They are not split because
// SPEC.md defines a gap per case and dialect, and because the checks are not
// independent: a rows failure is nearly always the same defect as a text
// difference seen from the other side.
func TestConformance(t *testing.T) {
	cases := loadCases(t)
	r := &runner{
		envs:     map[string]environment{},
		datasets: map[string]any{},
		gaps:     loadGaps(t, cases),
		tally:    tally{counts: map[string]*[4]int{}, rowsInline: map[string]int{}, rowsParams: map[string]int{}},
	}
	readYAML(t, "environments.yaml", &r.envs)
	readYAML(t, filepath.Join("fixtures", "datasets.yaml"), &r.datasets)
	for _, d := range dialectNames {
		r.tally.counts[d] = &[4]int{}
	}
	r.engines = openEngines(t)

	// Subtests are named <group>/<name>/<dialect>, so a case id is also a
	// -run pattern. loadCases returns each group's cases together.
	for start := 0; start < len(cases); {
		group, _, _ := strings.Cut(cases[start].ID, "/")
		end := start
		for end < len(cases) && strings.HasPrefix(cases[end].ID, group+"/") {
			end++
		}
		t.Run(group, func(t *testing.T) {
			for _, c := range cases[start:end] {
				t.Run(strings.TrimPrefix(c.ID, group+"/"), func(t *testing.T) { r.runCase(t, c) })
			}
		})
		start = end
	}

	for _, entries := range r.gaps {
		for _, g := range entries {
			if g.matched == 0 {
				t.Errorf("gaps.yaml: the entry for %q (dialects %v) matched no asserted case and dialect; remove it", g.ID, g.Dialects)
			}
		}
	}
	r.report(t, len(cases))
}

func (r *runner) report(t *testing.T, cases int) {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "conformance suite %s — %d cases\n", suiteVersion(), cases)
	fmt.Fprintf(&b, "%-11s %7s %13s %8s %7s\n", "dialect", "passed", "expected-fail", "skipped", "failed")
	for _, d := range dialectNames {
		n := r.tally.counts[d]
		fmt.Fprintf(&b, "%-11s %7d %13d %8d %7d\n", d, n[passed], n[expectedFailure], n[skipped], n[failed])
	}
	b.WriteString("rows checks executed (inline SQL / bound parameters):\n")
	for _, e := range engineNames {
		if reason := r.engines[e].unavailable; reason != "" {
			fmt.Fprintf(&b, "%-11s not run: %s\n", e, reason)
			continue
		}
		fmt.Fprintf(&b, "%-11s %d / %d\n", e, r.tally.rowsInline[e], r.tally.rowsParams[e])
	}
	t.Log("\n" + b.String())
}

func suiteVersion() string {
	v, err := os.ReadFile("VERSION")
	if err != nil {
		return "(VERSION missing)"
	}
	return strings.TrimSpace(string(v))
}

func (r *runner) runCase(t *testing.T, c suiteCase) {
	// A missing capability skips the case on every dialect. It is not a gap.
	var skipAll string
	envSpec, envKnown := r.envs[c.Env]
	for _, need := range append(slices.Clone(envSpec.Requires), c.Requires...) {
		if _, ok := capabilities[need]; !ok {
			skipAll = "missing capability: " + need
		}
	}

	var env *builtEnv
	var ast *cel.Ast
	var compileErr error
	if skipAll == "" {
		if !envKnown {
			t.Fatalf("case %s names environment %q, which is not in environments.yaml", c.ID, c.Env)
		}
		var err error
		env, err = buildEnv(c.Env, envSpec, needsStringsExt(c.Requires))
		if err != nil {
			t.Fatalf("build environment %q: %v", c.Env, err)
		}
		var iss *cel.Issues
		ast, iss = env.env.Compile(c.CEL)
		if iss != nil && iss.Err() != nil {
			ast, compileErr = nil, iss.Err()
		}
	}

	for _, d := range dialectNames {
		t.Run(d, func(t *testing.T) {
			if skipAll != "" {
				r.finish(t, c, d, unitResult{skip: skipAll})
				return
			}
			r.finish(t, c, d, r.runUnit(c, d, env, ast, compileErr))
		})
	}
}

// unitResult is what the checks for one case on one dialect found.
type unitResult struct {
	skip        string   // non-empty: the unit is not asserted, and why
	failures    []string // every check that failed
	rowsSkipped string   // non-empty: a rows check applied but could not be executed, and why
}

func (u *unitResult) failf(format string, args ...any) {
	u.failures = append(u.failures, fmt.Sprintf(format, args...))
}

func (r *runner) runUnit(c suiteCase, d string, env *builtEnv, ast *cel.Ast, compileErr error) unitResult {
	var u unitResult
	if reason, ok := c.Unsupported[d]; ok {
		u.skip = "unsupported by the suite on this dialect: " + reason
		return u
	}
	wantSQL, hasSQL := c.SQL[d]
	var wantParamSQL string
	hasParams := false
	if c.Params != nil {
		wantParamSQL, hasParams = c.Params.SQL[d]
	}
	wantErr := c.Error != nil && slices.Contains(c.Error.Dialects, d)
	switch {
	case wantErr && (hasSQL || hasParams):
		u.failf("malformed case: %s is listed under error and under sql/params", d)
		return u
	case wantErr:
		r.checkError(&u, c, d, env, ast, compileErr)
		return u
	case !hasSQL && !hasParams:
		u.skip = "not asserted by the suite on this dialect"
		return u
	}
	if compileErr != nil {
		u.failf("CEL compile failed: %v", compileErr)
		return u
	}
	opts := append(slices.Clone(env.opts), cel2sql.WithDialect(newDialect(d)))

	var gotSQL string
	var inlineOK bool
	if hasSQL {
		var err error
		gotSQL, err = cel2sql.Convert(ast, opts...)
		switch {
		case err != nil:
			u.failf("sql: conversion failed: %v", err)
		case gotSQL != wantSQL:
			inlineOK = true
			u.failf("sql: text differs\n    want: %s\n    got:  %s", wantSQL, gotSQL)
		default:
			inlineOK = true
		}
	}

	var gotParams *cel2sql.Result
	if hasParams {
		res, err := cel2sql.ConvertParameterized(ast, opts...)
		if err != nil {
			u.failf("params: conversion failed: %v", err)
		} else {
			gotParams = res
			if res.SQL != wantParamSQL {
				u.failf("params: text differs\n    want: %s\n    got:  %s", wantParamSQL, res.SQL)
			}
			if want, got := describeWant(c.Params.Values), describeGot(res.Parameters); !slices.Equal(want, got) {
				u.failf("params: values differ\n    want: %v\n    got:  %v", want, got)
			}
		}
	}

	// rows: SPEC.md asserts it on each engine listed under sql and not under
	// rows.except, using the SQL this library generated, and again with the
	// parameterized SQL when the case has params for the engine.
	if c.Rows == nil || !hasSQL || !slices.Contains(engineNames, d) {
		return u
	}
	if _, excepted := c.Rows.Except[d]; excepted {
		return u
	}
	if _, ok := r.datasets[c.Rows.Dataset]; !ok {
		u.failf("rows: dataset %q is not in fixtures/datasets.yaml", c.Rows.Dataset)
		return u
	}
	eng := r.engines[d]
	if eng.unavailable != "" {
		u.rowsSkipped = eng.unavailable
		return u
	}
	if inlineOK {
		r.tally.rowsInline[d]++
		r.checkRows(&u, eng, "rows", c.Rows, gotSQL, nil)
	}
	if gotParams != nil {
		r.tally.rowsParams[d]++
		r.checkRows(&u, eng, "rows (parameterized)", c.Rows, gotParams.SQL, gotParams.Parameters)
	}
	return u
}

// checkError asserts that conversion fails, in both the inline and the
// parameterized API, with the kind the case names. A compile failure satisfies
// only compile-error or an absent kind.
func (r *runner) checkError(u *unitResult, c suiteCase, d string, env *builtEnv, ast *cel.Ast, compileErr error) {
	kind := c.Error.Kind
	if compileErr != nil {
		if kind != "" && kind != kindCompileError {
			u.failf("error: want kind %s, but the expression failed to compile: %v", kind, compileErr)
		}
		return
	}
	if kind == kindCompileError {
		u.failf("error: want a compile error, but the expression compiled")
		return
	}
	sentinels, known := errorKinds[kind]
	if kind != "" && !known {
		// A kind added by a later suite version: this library cannot tell it
		// apart, so SPEC.md asks only that conversion fails.
		sentinels = nil
	}
	opts := append(slices.Clone(env.opts), cel2sql.WithDialect(newDialect(d)))
	_, inlineErr := cel2sql.Convert(ast, opts...)
	_, paramErr := cel2sql.ConvertParameterized(ast, opts...)
	for api, err := range map[string]error{"Convert": inlineErr, "ConvertParameterized": paramErr} {
		switch {
		case err == nil:
			u.failf("error: %s succeeded, want failure", api)
		case len(sentinels) > 0 && !slices.ContainsFunc(sentinels, func(s error) bool { return errors.Is(err, s) }):
			u.failf("error: %s failed with %q, which is not kind %s", api, err, kind)
		}
	}
}

func (r *runner) checkRows(u *unitResult, eng *engine, label string, rows *rowsSpec, where string, args []any) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The dataset name was checked against fixtures/datasets.yaml, and the
	// condition is the output under test: it must run exactly as generated.
	query := "SELECT id FROM " + rows.Dataset + " WHERE " + where
	got, err := queryIDs(ctx, eng.conn, query, args)
	if err != nil {
		u.failf("%s: query failed: %v\n    query: %s", label, err, query)
		return
	}
	want := slices.Clone(rows.IDs)
	slices.Sort(want)
	want = slices.Compact(want)
	if !slices.Equal(want, got) {
		u.failf("%s: selected ids %v, want %v\n    query: %s", label, got, want, query)
	}
}

// queryIDs returns the distinct ids a query selects, sorted.
func queryIDs(ctx context.Context, conn *sql.Conn, query string, args []any) (ids []int64, err error) {
	res, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, res.Close()) }()
	ids = []int64{}
	for res.Next() {
		var id int64
		if err := res.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return slices.Compact(ids), res.Err()
}

// finish applies the gaps rule to one unit and records its outcome.
func (r *runner) finish(t *testing.T, c suiteCase, d string, u unitResult) {
	var g *gap
	for _, entry := range r.gaps[c.ID] {
		if entry.covers(d) {
			g = entry
		}
	}
	count := func(o outcome) { r.tally.counts[d][o]++ }

	switch {
	case u.skip != "":
		// A gap is for behaviour. An entry naming a dialect on which the case
		// is not asserted is a mistake; one with no dialects simply does not
		// apply here.
		if g != nil && len(g.Dialects) > 0 {
			count(failed)
			t.Fatalf("gaps.yaml lists %s on %s, but the case is not run there (%s); remove the entry", c.ID, d, u.skip)
		}
		count(skipped)
		t.Skip(u.skip)
	case len(u.failures) > 0 && g != nil:
		g.matched++
		count(expectedFailure)
		t.Skipf("expected failure (gaps.yaml): %s\n%s", g.Reason, strings.Join(u.failures, "\n"))
	case len(u.failures) > 0:
		count(failed)
		t.Errorf("%s on %s failed and is not listed in gaps.yaml:\n%s", c.ID, d, strings.Join(u.failures, "\n"))
	case g != nil && u.rowsSkipped != "":
		// The text matched, but the rows check that may be what fails did not
		// run, so the gap can neither be confirmed nor called stale.
		g.matched++
		count(skipped)
		t.Skipf("listed in gaps.yaml and not verifiable without the rows check (%s)", u.rowsSkipped)
	case g != nil:
		g.matched++
		count(failed)
		t.Errorf("stale gap: %s on %s is listed in gaps.yaml but passes; remove the entry (reason given: %s)", c.ID, d, g.Reason)
	default:
		count(passed)
	}
}

// describeWant and describeGot put parameter values in one comparable form,
// "<type>:<value>", so that both the type and the value are compared. Every Go
// integer type is "int" and every floating-point type is "double".

func describeWant(values []paramValue) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		switch {
		case v.String != nil:
			out = append(out, "string:"+strconv.Quote(*v.String))
		case v.Int != nil:
			out = append(out, "int:"+strconv.FormatInt(*v.Int, 10))
		case v.Double != nil:
			out = append(out, "double:"+strconv.FormatFloat(*v.Double, 'g', -1, 64))
		case v.Bool != nil:
			out = append(out, "bool:"+strconv.FormatBool(*v.Bool))
		case v.BytesHex != nil:
			out = append(out, "bytes_hex:"+strings.ToLower(*v.BytesHex))
		default:
			out = append(out, "unknown value type in the suite")
		}
	}
	return out
}

func describeGot(values []any) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		rv := reflect.ValueOf(v)
		switch {
		case !rv.IsValid():
			out = append(out, "null")
		case rv.Kind() == reflect.String:
			out = append(out, "string:"+strconv.Quote(rv.String()))
		case rv.CanInt():
			out = append(out, "int:"+strconv.FormatInt(rv.Int(), 10))
		case rv.CanUint():
			out = append(out, "int:"+strconv.FormatUint(rv.Uint(), 10))
		case rv.CanFloat():
			out = append(out, "double:"+strconv.FormatFloat(rv.Float(), 'g', -1, 64))
		case rv.Kind() == reflect.Bool:
			out = append(out, "bool:"+strconv.FormatBool(rv.Bool()))
		case rv.Kind() == reflect.Slice && rv.Type().Elem().Kind() == reflect.Uint8:
			out = append(out, "bytes_hex:"+hex.EncodeToString(rv.Bytes()))
		default:
			out = append(out, fmt.Sprintf("%T:%v", v, v))
		}
	}
	return out
}
