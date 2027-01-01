package dialect

import (
	"errors"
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
