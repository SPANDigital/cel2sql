package dialect

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// A JSON path that the converter passes to a dialect ([]string, as in
// JSONPathAccessWriter, JSONListIndexWriter, JSONNullTestWriter,
// JSONTypeWriter and WriteJSONExtractPath) holds field names in order. From
// conformance suite v0.33.0 a segment may also be a list index step, as in
// tree.rows[0].a.b, whose path is rows, [0], a, b (conformance SPEC.md,
// "JSON key chains", A chain after a list index). Such a segment is written
// by JSONPathIndex and recognized by JSONPathIndexOf, which accepts only the
// exact text JSONPathIndex writes: [, the index in decimal without a sign or
// a leading zero, and ]. Every other segment is a key. A dialect writes an
// index step from the number JSONPathIndexOf returns, never from the
// segment's text, so no text of a segment reaches the SQL as an index, and it
// writes a key escaped, or refuses it (IsJSONPathKey) where it has no escape
// for it. The converter tells the two apart by the expression each segment
// comes from, and passes only keys that are plain names (letters, digits and
// _, not starting with a digit), which never have the form of an index step.
// It passes an index step only to a dialect that implements
// JSONListIndexWriter, and only in a path that has more steps after the
// index.

// ErrInvalidJSONPathKey is returned by a dialect for a key of a JSON path
// that it cannot write safely where it must write it, such as a key that is
// not a plain name (IsJSONPathKey) inside a quoted identifier.
var ErrInvalidJSONPathKey = errors.New("invalid JSON path key")

// JSONPathIndex returns the segment of a JSON path that is the list index
// step index: "[0]" for index 0.
func JSONPathIndex(index uint64) string {
	return "[" + strconv.FormatUint(index, 10) + "]"
}

// JSONPathIndexOf reports whether segment is a list index step, exactly as
// JSONPathIndex writes it, and returns its index. Any other text, such as
// "[00]", "[+0]", "[-1]", "[ 0]", an index that does not fit a uint64 or
// "[0]') OR 1=1 --", is not an index step.
func JSONPathIndexOf(segment string) (uint64, bool) {
	if len(segment) < 3 || segment[0] != '[' || segment[len(segment)-1] != ']' {
		return 0, false
	}
	digits := segment[1 : len(segment)-1]
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	if len(digits) > 1 && digits[0] == '0' {
		return 0, false
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

// JSONPathHasIndex reports whether a segment of path is a list index step.
func JSONPathHasIndex(path []string) bool {
	for _, segment := range path {
		if _, ok := JSONPathIndexOf(segment); ok {
			return true
		}
	}
	return false
}

// IsJSONPathKey reports whether segment is a key that is a plain name: a
// letter or _, then letters, digits and _. It is the only kind of key the
// converter passes in a JSON path, and the only kind a dialect may write
// where it has no escape for the key's text.
func IsJSONPathKey(segment string) bool {
	if segment == "" {
		return false
	}
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		switch {
		case c == '_', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// WriteJSONPathString writes path as the steps of a JSONPath string after
// its $: .key for a key, with escape applied, and [n] for a list index step,
// written from its number. escape must make the key safe inside the quoted
// SQL string the path is written in. It is a helper for the dialects whose
// JSON functions take a path string.
func WriteJSONPathString(w *strings.Builder, path []string, escape func(string) string) {
	for _, segment := range path {
		if n, ok := JSONPathIndexOf(segment); ok {
			w.WriteString("[")
			w.WriteString(strconv.FormatUint(n, 10))
			w.WriteString("]")
			continue
		}
		w.WriteString(".")
		w.WriteString(escape(segment))
	}
}

// JSONObjectTestWriter is an optional interface for a dialect that can test
// whether a JSON value is an object. has(e.f) is an error in CEL where e is
// not an object (a number, a string, a list or null) and where reaching e
// fails, and away from the top of a condition the SQL must be NULL there, so
// the converter writes CASE WHEN <e is an object> THEN <has() form> END
// (conformance SPEC.md, "JSON key chains", has() where CEL fails). A dialect
// that does not implement it gets the has() form alone, which is right where
// the form is already NULL wherever the parent is not an object.
type JSONObjectTestWriter interface {
	// WriteJSONObjectTest writes the condition that the JSON value at path
	// (zero or more segments) below the JSON value writeBase writes is an
	// object: TRUE there, and FALSE or NULL for a value of another type, a
	// missing key and a NULL base. The value is read as JSON, as the JSON
	// null test reads it. isJSONB is false for a PostgreSQL json value. For
	// PostgreSQL: jsonb_typeof(base->'a') = 'object'.
	WriteJSONObjectTest(w *strings.Builder, isJSONB bool, writeBase func() error, path []string) error
}

// JSONObjectGuardedExistenceWriter is an optional interface for a dialect
// whose has() form of a path with a list index step carries a guard of its
// own, which the test of JSONObjectTestWriter already makes. MySQL reads [0]
// of a value that is not an array as the value, so it reads such a path only
// where each list indexed is an array, and its WriteJSONObjectTest tests the
// lists beside the parent. Away from the top of a condition, inside the guard
// of WriteJSONObjectTest, the converter writes the has() form with this method
// in place of WriteJSONExtractPath (conformance SPEC.md, "JSON key chains", A
// chain after a list index).
type JSONObjectGuardedExistenceWriter interface {
	// WriteJSONExtractPathInObjectGuard writes the has() form of
	// WriteJSONExtractPath without the guard of the lists.
	WriteJSONExtractPathInObjectGuard(w *strings.Builder, isJSONB bool, pathSegments []string, writeRoot func() error) error
}

// JSONLoopElementTestWriter is an optional interface for a dialect whose
// has() of a key below the iteration variable of a comprehension over a JSON
// list cannot tell, from the element's value alone, an object from a string
// whose text is JSON (conformance SPEC.md, "JSON key chains", has() on a loop
// element). In CEL has() fails on such a string. The converter writes the
// test before the has() form, at the top of a condition too:
// CASE WHEN <test> THEN <has() form> END, and away from the top the test
// joins the test of the parent, or replaces it for one key.
type JSONLoopElementTestWriter interface {
	// WriteJSONLoopElementObjectTest writes the condition that the element
	// the iteration variable alias names is a JSON object. SQLite:
	// alias.type = 'object'. A dialect with no such test returns an error
	// wrapping ErrUnsupportedFeature (Spark).
	WriteJSONLoopElementObjectTest(w *strings.Builder, alias string) error
}

// JSONScalarTextWriter is an optional interface for a dialect whose JSON
// loop element, kept as JSON where the body also reads keys of it or tests
// membership in it, is JSON and not a scalar: compared or in arithmetic, the
// element is read as the text of the scalar it holds, as a JSON access with
// ->> is (conformance SPEC.md, "JSON lists"). PostgreSQL has no = between
// jsonb and text.
type JSONScalarTextWriter interface {
	// WriteJSONScalarText writes the text of the JSON scalar writeJSON
	// writes. PostgreSQL: (x #>> '{}').
	WriteJSONScalarText(w *strings.Builder, writeJSON func() error) error
}

// JSONLoopElementMembershipWriter is an optional interface for a dialect
// whose JSON loop element cannot be tested for its type from its value: on
// SQLite json_each gives a string element as its text, which json_type would
// parse, so a string holding JSON text would read as an array or an object.
// It writes v in r, r the loop element itself (conformance SPEC.md, "JSON
// lists", Membership in a dyn value).
type JSONLoopElementMembershipWriter interface {
	// WriteJSONLoopElementMembership writes the membership of the value
	// writeKey writes in the element the iteration variable alias names,
	// whose value writeX writes, as JSONDynMembershipWriter's
	// WriteJSONDynMembership does, with the element's type read from the
	// loop: SQLite CASE alias.type WHEN 'array' THEN ... WHEN 'object' THEN
	// ... END. A dialect with no such test returns an error wrapping
	// ErrUnsupportedFeature (Spark).
	WriteJSONLoopElementMembership(w *strings.Builder, alias string, writeX, writeKey func() error, coalesce, outerKey bool) error
}

// WriteCoalescedFalse writes what write writes, in COALESCE(..., FALSE) where
// coalesce is set: the membership of a list that holds a JSON null and not the
// value is NULL, where CEL's in is false (conformance SPEC.md, "NULL
// columns").
func WriteCoalescedFalse(w *strings.Builder, coalesce bool, write func() error) error {
	if !coalesce {
		return write()
	}
	w.WriteString("COALESCE(")
	if err := write(); err != nil {
		return err
	}
	w.WriteString(", FALSE)")
	return nil
}

// JSONComputedIndexForm says what a dialect.JSONComputedIndexWriter writes of
// the read through a computed list index.
type JSONComputedIndexForm int

const (
	// JSONComputedIndexText is the value read as text, as
	// JSONPathAccessWriter writes it where isFinal.
	JSONComputedIndexText JSONComputedIndexForm = iota
	// JSONComputedIndexNullTest is the test that the value is JSON null, as
	// JSONNullTestWriter writes it.
	JSONComputedIndexNullTest
	// JSONComputedIndexHas is has() of the last key of the keys after the
	// index, at the top of the condition.
	JSONComputedIndexHas
	// JSONComputedIndexHasGuarded is has() of the last key of the keys after
	// the index away from the top: CASE WHEN <its parent is an object> THEN
	// <has> END (conformance SPEC.md, "Missing keys and JSON null").
	JSONComputedIndexHasGuarded
)

// MaxJSONListIndex is the bound of a computed index into a JSON list, 2^31-1:
// PostgreSQL's -> of jsonb takes an int4, and no list reaches it
// (conformance SPEC.md, "Computed list indexes", An index into a JSON list).
const MaxJSONListIndex = "2147483647"

// CheckJSONComputedIndexPath checks the keys of a read through a computed
// list index: list, the keys from the JSON value to the list, and rest, the
// keys after the index, each a plain name (IsJSONPathKey), and for has() at
// least one key after the index. A list index step in either is not written
// here, and fails with ErrUnsupportedFeature.
func CheckJSONComputedIndexPath(list, rest []string, form JSONComputedIndexForm) error {
	for _, segment := range append(append([]string{}, list...), rest...) {
		if _, ok := JSONPathIndexOf(segment); ok {
			return fmt.Errorf("%w: a list index beside a computed list index of a JSON value", ErrUnsupportedFeature)
		}
		if !IsJSONPathKey(segment) {
			return fmt.Errorf("%w: JSON key %q must be a plain name", ErrInvalidJSONPathKey, segment)
		}
	}
	if (form == JSONComputedIndexHas || form == JSONComputedIndexHasGuarded) && len(rest) == 0 {
		return fmt.Errorf("%w: has() of a computed list index", ErrUnsupportedFeature)
	}
	return nil
}

// WriteBoundedIntIndex writes CASE WHEN i BETWEEN 0 AND 2147483647 THEN i
// END, i written by writeIndex, with the THEN i written by writeThen: an
// index whose CEL type is int, NULL where CEL fails on it (conformance
// SPEC.md, "Computed list indexes", An index into a JSON list).
func WriteBoundedIntIndex(w *strings.Builder, writeIndex, writeThen func() error) error {
	w.WriteString("CASE WHEN ")
	if err := writeIndex(); err != nil {
		return err
	}
	w.WriteString(" BETWEEN 0 AND " + MaxJSONListIndex + " THEN ")
	if err := writeThen(); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJSONNumberIndex writes CASE WHEN <number test> THEN CASE WHEN v
// BETWEEN 0 AND 2147483647 AND v = FLOOR(v) THEN CAST(v AS <intType>) END
// END, an index read from a JSON number, with no outer CASE where
// writeNumberTest is nil (conformance SPEC.md, "Computed list indexes", An
// index into a JSON list).
func WriteJSONNumberIndex(w *strings.Builder, writeNumberTest, writeV func() error, intType string) error {
	if writeNumberTest != nil {
		w.WriteString("CASE WHEN ")
		if err := writeNumberTest(); err != nil {
			return err
		}
		w.WriteString(" THEN ")
	}
	w.WriteString("CASE WHEN ")
	for _, step := range []func() error{
		writeV, func() error { w.WriteString(" BETWEEN 0 AND " + MaxJSONListIndex + " AND "); return nil },
		writeV, func() error { w.WriteString(" = FLOOR("); return nil },
		writeV, func() error { w.WriteString(") THEN CAST("); return nil },
		writeV,
	} {
		if err := step(); err != nil {
			return err
		}
	}
	w.WriteString(" AS " + intType + ") END")
	if writeNumberTest != nil {
		w.WriteString(" END")
	}
	return nil
}

// WriteConcatJSONPath writes the parts of the JSON path text '$.list[' K
// '].rest' with the index written by writeIndex: open, then '$<list>[' sep,
// the index, sep ']<rest>', then closing. MySQL and Spark write
// CONCAT('$.rows[', K, '].a.b'), SQLite '$.rows[' || (K) || '].a.b'. The keys
// are plain names (CheckJSONComputedIndexPath).
func WriteConcatJSONPath(w *strings.Builder, open, sep, closing string, list []string, writeIndex func() error, rest []string, escape func(string) string) error {
	w.WriteString(open)
	w.WriteString("'$")
	WriteJSONPathString(w, list, escape)
	w.WriteString("['")
	w.WriteString(sep)
	if err := writeIndex(); err != nil {
		return err
	}
	w.WriteString(sep)
	w.WriteString("']")
	WriteJSONPathString(w, rest, escape)
	w.WriteString("'")
	w.WriteString(closing)
	return nil
}
