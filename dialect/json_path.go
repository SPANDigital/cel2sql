package dialect

import (
	"strconv"
	"strings"
)

// A JSON path that the converter passes to a dialect ([]string, as in
// JSONPathAccessWriter, JSONListIndexWriter, JSONNullTestWriter,
// JSONTypeWriter and WriteJSONExtractPath) holds field names in order. From
// conformance suite v0.33.0 a segment may also be a list index step, as in
// tree.rows[0].a.b, whose path is rows, [0], a, b (conformance SPEC.md,
// "JSON key chains", A chain after a list index). Such a segment is written
// by JSONPathIndex and recognized by JSONPathIndexOf; it cannot be mistaken
// for a key, since a JSON key is a plain name (letters, digits and _). The
// converter passes one only to a dialect that implements JSONListIndexWriter,
// and only in a path that has more steps after the index.

// JSONPathIndex returns the segment of a JSON path that is the list index
// step index: "[0]" for index 0.
func JSONPathIndex(index int64) string {
	return "[" + strconv.FormatInt(index, 10) + "]"
}

// JSONPathIndexOf reports whether segment is a list index step written by
// JSONPathIndex, and returns its index.
func JSONPathIndexOf(segment string) (int64, bool) {
	if len(segment) < 3 || segment[0] != '[' || segment[len(segment)-1] != ']' {
		return 0, false
	}
	n, err := strconv.ParseInt(segment[1:len(segment)-1], 10, 64)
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

// WriteJSONPathString writes path as the steps of a JSONPath string after
// its $: .key for a key, with escape applied, and [n] for a list index step.
// It is a helper for the dialects whose JSON functions take a path string.
func WriteJSONPathString(w *strings.Builder, path []string, escape func(string) string) {
	for _, segment := range path {
		if n, ok := JSONPathIndexOf(segment); ok {
			w.WriteString("[")
			w.WriteString(strconv.FormatInt(n, 10))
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
