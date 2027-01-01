package cel2sql_test

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
)

// injectionKeys are JSON keys that would change the SQL if a key were
// written as an index step or without its escape: the bracket-wrapped
// exploit and its variants, keys with quotes, path and identifier
// delimiters, backslashes and newlines, and keys that start with a digit.
var injectionKeys = []string{
	"[0]') IS NULL OR 1=1 -- ]", "[0]') OR 1=1 --", "[0]", "[00]", "[+0]", "[-1]", "[0]' OR '1'='1",
	"a'b", "a\"b", "a]b", "a$b", "a.b", "a\\b", "a\\'b", "a`b", "a\nb",
	"0abc", "1'--", "0", "a`: STRING>>') OR 1=1 --",
}

// TestJSONKeyInjectionIsRefused: a key that is not a plain name is refused
// in every form that reads a key, after a list index too, on every dialect,
// inline and parameterized; the key "[0]" is a key, not an index step.
func TestJSONKeyInjectionIsRefused(t *testing.T) {
	env, opts := keyChainEnv(t)
	forms := []string{
		`tree.a[%s].b == "blocked"`, `tree[%s].b == "blocked"`, `tree.a[%s] == "blocked"`,
		`tree.rows[0][%s].b == "blocked"`, `tree.rows[0].a[%s] == "blocked"`,
		`has(tree.a[%s].b)`, `!has(tree.rows[0][%s].b)`, `has(tree.rows[0].a[%s].b)`,
		`tree.rows.exists(r, r[%s].b == "x")`, `size(tree.a[%s].b) == 1`, `"x" in tree.a[%s].b`,
		`t.doc[%s].b == "x"`, `t.raw.rows[0][%s].b == "x"`,
	}
	for _, f := range forms {
		for _, key := range injectionKeys {
			src := fmt.Sprintf(f, strconv.Quote(key))
			ast, iss := env.Compile(src)
			require.NoError(t, iss.Err(), src)
			for name, d := range sevenDialects() {
				o := append(append([]cel2sql.ConvertOption{}, opts...), cel2sql.WithDialect(d))
				sql, err := cel2sql.Convert(ast, o...)
				assert.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, "%s on %s: %s", src, name, sql)
				p, err := cel2sql.ConvertParameterized(ast, o...)
				if p != nil {
					sql = p.SQL
				}
				assert.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, "%s on %s (parameterized): %s", src, name, sql)
			}
		}
	}
}

// outsideStringLiterals returns sql with each string literal and quoted
// identifier replaced by a placeholder, read with the quoting rules of the
// dialect, and false where one is not closed.
func outsideStringLiterals(sql, dialectName string) (string, bool) {
	backslash := dialectName == "mysql" || dialectName == "bigquery" || dialectName == "spark"
	doubled := dialectName != "bigquery" && dialectName != "spark"
	var out strings.Builder
	for i := 0; i < len(sql); i++ {
		switch c := sql[i]; {
		case c == '\'':
			for i++; ; i++ {
				if i >= len(sql) {
					return "", false
				}
				if backslash && sql[i] == '\\' {
					i++
					continue
				}
				if sql[i] == '\'' {
					if doubled && i+1 < len(sql) && sql[i+1] == '\'' {
						i++
						continue
					}
					break
				}
			}
			out.WriteString("'S'")
		case c == '`' && backslash, c == '"' && !backslash:
			for i++; ; i++ {
				if i >= len(sql) {
					return "", false
				}
				if sql[i] == c {
					if i+1 < len(sql) && sql[i+1] == c {
						i++
						continue
					}
					break
				}
			}
			out.WriteString("_I_")
		default:
			out.WriteByte(c)
		}
	}
	return out.String(), true
}

var injectedText = regexp.MustCompile(`OR 1=1|--|\n|\\|STRING>>|abc|\[\+|\[-|\[00`)

// TestDialectJSONPathWritersEscapeKeys calls the JSON path writers of every
// dialect directly with keys that are not plain names, in paths with and
// without a list index step. Each either refuses the path or writes every
// key inside a string literal or quoted identifier, and writes an index step
// only from exactly JSONPathIndex's text.
func TestDialectJSONPathWritersEscapeKeys(t *testing.T) {
	for name, d := range sevenDialects() {
		for _, key := range injectionKeys {
			for _, path := range [][]string{{key}, {key, "b"}, {"a", key, "b"}, {"rows", "[0]", key}, {"rows", "[0]", key, "b"}, {"rows", key, "b"}} {
				check := func(method string, write func(w *strings.Builder, base func() error) error) {
					var w strings.Builder
					err := write(&w, func() error { w.WriteString("tree"); return nil })
					if err != nil {
						return
					}
					rest, ok := outsideStringLiterals(w.String(), name)
					if assert.True(t, ok, "%s %s %q: unterminated literal in %s", name, method, path, w.String()) {
						assert.NotRegexp(t, injectedText, rest, "%s %s %q: %s", name, method, path, w.String())
					}
				}
				check("WriteJSONFieldAccess", func(w *strings.Builder, base func() error) error {
					return d.WriteJSONFieldAccess(w, base, path[0], true)
				})
				check("WriteJSONExtractPath", func(w *strings.Builder, base func() error) error {
					return d.WriteJSONExtractPath(w, path, base)
				})
				if x, ok := d.(dialect.JSONPathAccessWriter); ok {
					for _, final := range []bool{true, false} {
						check("WriteJSONPathAccess", func(w *strings.Builder, base func() error) error {
							return x.WriteJSONPathAccess(w, base, path, final)
						})
					}
				}
				for _, isJSONB := range []bool{true, false} {
					if x, ok := d.(dialect.JSONTypeWriter); ok {
						check("WriteJSONExtractPathTyped", func(w *strings.Builder, base func() error) error {
							return x.WriteJSONExtractPathTyped(w, isJSONB, path, base)
						})
					}
					if x, ok := d.(dialect.JSONNullTestWriter); ok {
						check("WriteJSONNullTest", func(w *strings.Builder, base func() error) error {
							return x.WriteJSONNullTest(w, isJSONB, base, path)
						})
					}
					if x, ok := d.(dialect.JSONIndexNullTestWriter); ok {
						check("WriteJSONIndexNullTest", func(w *strings.Builder, base func() error) error {
							return x.WriteJSONIndexNullTest(w, isJSONB, base, path, 0)
						})
					}
					if x, ok := d.(dialect.JSONObjectTestWriter); ok {
						check("WriteJSONObjectTest", func(w *strings.Builder, base func() error) error {
							return x.WriteJSONObjectTest(w, isJSONB, base, path)
						})
					}
					if x, ok := d.(dialect.JSONObjectGuardedExistenceWriter); ok {
						check("WriteJSONExtractPathInObjectGuard", func(w *strings.Builder, base func() error) error {
							return x.WriteJSONExtractPathInObjectGuard(w, isJSONB, path, base)
						})
					}
				}
				if x, ok := d.(dialect.JSONListIndexWriter); ok {
					check("WriteJSONListIndex", func(w *strings.Builder, base func() error) error {
						return x.WriteJSONListIndex(w, base, path, 0)
					})
				}
				// The writers of suite v0.34.0's forms.
				for _, isJSONB := range []bool{true, false} {
					if x, ok := d.(dialect.JSONListIndexTypedWriter); ok {
						check("WriteJSONListIndexTyped", func(w *strings.Builder, base func() error) error {
							return x.WriteJSONListIndexTyped(w, isJSONB, base, path, 0)
						})
					}
					if x, ok := d.(dialect.JSONPathAccessTypedWriter); ok {
						for _, final := range []bool{true, false} {
							check("WriteJSONPathAccessTyped", func(w *strings.Builder, base func() error) error {
								return x.WriteJSONPathAccessTyped(w, isJSONB, base, path, final)
							})
						}
					}
					if x, ok := d.(dialect.JSONDynMembershipWriter); ok {
						check("WriteJSONDynMembership", func(w *strings.Builder, base func() error) error {
							return x.WriteJSONDynMembership(w, isJSONB, base, path, func() error { w.WriteString("'q'"); return nil }, true, false, false)
						})
						check("WriteJSONMapKeyMembership", func(w *strings.Builder, base func() error) error {
							return x.WriteJSONMapKeyMembership(w, isJSONB, base, path, func() error { w.WriteString("'q'"); return nil }, false, false)
						})
					}
					if x, ok := d.(dialect.JSONComputedIndexWriter); ok {
						check("WriteJSONNumberIndex", func(w *strings.Builder, base func() error) error {
							return x.WriteJSONNumberIndex(w, isJSONB, base, path)
						})
						for _, form := range []dialect.JSONComputedIndexForm{dialect.JSONComputedIndexText, dialect.JSONComputedIndexNullTest, dialect.JSONComputedIndexHas, dialect.JSONComputedIndexHasGuarded} {
							check("WriteJSONComputedIndexRead list", func(w *strings.Builder, base func() error) error {
								return x.WriteJSONComputedIndexRead(w, isJSONB, base, path, func() error { w.WriteString("k"); return nil }, []string{"b"}, form)
							})
							check("WriteJSONComputedIndexRead rest", func(w *strings.Builder, base func() error) error {
								return x.WriteJSONComputedIndexRead(w, isJSONB, base, []string{"rows"}, func() error { w.WriteString("k"); return nil }, path, form)
							})
						}
					}
				}
			}
		}
	}
}

// TestSparkHasPathRefusesKeysItCannotQuote: Spark's has() of a path writes
// each key before the last as a backquoted name, in the from_json schema
// string and in the field access, so a key that is not a plain name is
// refused there.
func TestSparkHasPathRefusesKeysItCannotQuote(t *testing.T) {
	d := spark.New()
	for _, key := range []string{"a`b", "a`: STRING>>') OR 1=1 --", "a'b", "0abc", "[0]') OR 1=1 --"} {
		var w strings.Builder
		err := d.WriteJSONExtractPath(&w, []string{key, "b"}, func() error { w.WriteString("tree"); return nil })
		assert.True(t, errors.Is(err, dialect.ErrInvalidJSONPathKey), "%q: %v %s", key, err, w.String())
	}
	var w strings.Builder
	require.NoError(t, d.WriteJSONExtractPath(&w, []string{"a", "b"}, func() error { w.WriteString("tree"); return nil }))
	assert.Equal(t, "map_contains_key(from_json(tree, 'STRUCT<`a`: MAP<STRING, STRING>>').`a`, 'b')", w.String())
}

// TestListIndexNeverWraps: a constant list index is read as the index it
// is, whether an int, a uint or an integral double; one above the int range
// is refused as math.MaxInt64 is, and a fraction is refused. Before, a uint
// or double index read element 0.
func TestListIndexNeverWraps(t *testing.T) {
	env, opts := keyChainEnv(t)
	for _, pair := range [][2]string{
		{`tree.rows[1u] == "x"`, `tree.rows[1] == "x"`},
		{`tree.rows[1.0] == "x"`, `tree.rows[1] == "x"`},
		{`tree.rows[1u].a == "x"`, `tree.rows[1].a == "x"`},
		{`tree.rows[9223372036854775807u].a == "x"`, `tree.rows[9223372036854775807].a == "x"`},
		{`tree.rows[1u] == null`, `tree.rows[1] == null`},
	} {
		sameOnEveryDialect(t, env, opts, pair[0], pair[1])
	}
	// An index that reads nothing, negative, a fraction or past 2^31-1,
	// is a read written NULL (conformance SPEC.md, "JSON key chains", List
	// indexes that read nothing): the index itself never reaches the SQL.
	for _, tc := range []struct{ src, index string }{
		{`tree.rows[9223372036854775808u] == "x"`, "9223372036854775808"},
		{`tree.rows[18446744073709551615u] == "x"`, "18446744073709551615"},
		{`tree.rows[18446744073709551615u].a == "x"`, "18446744073709551615"},
		{`tree.rows[18446744073709551615u] == null`, "18446744073709551615"},
		{`tree.rows[2147483648].a == "x"`, "2147483648"},
		{`tree.rows[-1].a == "x"`, "-1"},
		{`tree.rows[1.5] == "x"`, "1.5"},
		{`tree.rows[1e300] == "x"`, "e300"},
	} {
		for name, d := range sevenDialects() {
			sql, err := convertOn(t, env, tc.src, d, opts...)
			if name == "opensearch" {
				assert.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, "%s on %s", tc.src, name)
				continue
			}
			if assert.NoError(t, err, "%s on %s", tc.src, name) {
				assert.Contains(t, sql, "NULL", "%s on %s", tc.src, name)
				assert.NotContains(t, sql, tc.index, "%s on %s", tc.src, name)
			}
		}
	}
}

// TestComputedIndexWritersRefuseKeysThatAreNotPlain: the writers of a read
// through a computed list index put the keys into a path string or a quoted
// name, so each refuses a key that is not a plain name, and a segment that is
// an index step, whatever the dialect.
func TestComputedIndexWritersRefuseKeysThatAreNotPlain(t *testing.T) {
	for name, d := range sevenDialects() {
		x, ok := d.(dialect.JSONComputedIndexWriter)
		if !ok {
			continue
		}
		for _, key := range []string{"a'b", "[0]", "a]b", "a.b", "0abc", ""} {
			for _, paths := range [][2][]string{{{key}, {"b"}}, {{"rows"}, {key}}, {{"rows"}, {"a", key}}} {
				var w strings.Builder
				err := x.WriteJSONComputedIndexRead(&w, true, func() error { w.WriteString("tree"); return nil }, paths[0], func() error { w.WriteString("k"); return nil }, paths[1], dialect.JSONComputedIndexText)
				assert.Error(t, err, "%s %q: %s", name, paths, w.String())
			}
			var w strings.Builder
			err := x.WriteJSONNumberIndex(&w, true, func() error { w.WriteString("tree"); return nil }, []string{key})
			assert.Error(t, err, "%s %q: %s", name, key, w.String())
		}
	}
}
