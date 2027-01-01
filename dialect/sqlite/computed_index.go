package sqlite

import (
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// WriteJSONIntIndex writes CASE WHEN i BETWEEN 0 AND 2147483647 THEN i END.
// It implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONIntIndex(w *strings.Builder, writeIndex func() error) error {
	return dialect.WriteBoundedIntIndex(w, writeIndex, writeIndex)
}

// WriteJSONNumberIndex writes CASE WHEN json_type(base, '$.n') IN
// ('integer', 'real') THEN CASE WHEN json_extract(base, '$.n') BETWEEN 0 AND
// 2147483647 AND ... THEN CAST(json_extract(base, '$.n') AS INTEGER) END END.
// It implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONNumberIndex(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	if err := dialect.CheckJSONComputedIndexPath(path, nil, dialect.JSONComputedIndexText); err != nil {
		return err
	}
	numberTest := func() error {
		if err := writeJSONType(w, writeBase, path); err != nil {
			return err
		}
		w.WriteString(" IN ('integer', 'real')")
		return nil
	}
	v := func() error {
		w.WriteString("json_extract(")
		if err := writeBase(); err != nil {
			return err
		}
		writeJSONPath(w, path)
		w.WriteString(")")
		return nil
	}
	return dialect.WriteJSONNumberIndex(w, numberTest, v, "INTEGER")
}

// WriteJSONComputedIndexRead writes the read through a computed index with
// the path '$.rows[' || (K) || '].a.b': json_extract(base, <path>), and
// json_type(base, <path>) for the null test and has(). $[0] of SQLite reads
// only an array. It implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONComputedIndexRead(w *strings.Builder, _ bool, writeBase func() error, list []string, writeIndex func() error, rest []string, form dialect.JSONComputedIndexForm) error {
	if err := dialect.CheckJSONComputedIndexPath(list, rest, form); err != nil {
		return err
	}
	// The index stands in parentheses: || binds more tightly than every
	// other binary operator (conformance SPEC.md, "Computed list indexes").
	index := func() error {
		w.WriteString("(")
		if err := writeIndex(); err != nil {
			return err
		}
		w.WriteString(")")
		return nil
	}
	call := func(fn string, keys []string) error {
		w.WriteString(fn)
		w.WriteString("(")
		if err := writeBase(); err != nil {
			return err
		}
		return dialect.WriteConcatJSONPath(w, ", ", " || ", ")", list, index, keys, escapeJSONFieldName)
	}
	switch form {
	case dialect.JSONComputedIndexText:
		return call("json_extract", rest)
	case dialect.JSONComputedIndexNullTest:
		if err := call("json_type", rest); err != nil {
			return err
		}
		w.WriteString(" = 'null'")
		return nil
	case dialect.JSONComputedIndexHasGuarded:
		w.WriteString("CASE WHEN ")
		if err := call("json_type", rest[:len(rest)-1]); err != nil {
			return err
		}
		w.WriteString(" = 'object' THEN ")
		if err := call("json_type", rest); err != nil {
			return err
		}
		w.WriteString(" IS NOT NULL END")
		return nil
	}
	if err := call("json_type", rest); err != nil {
		return err
	}
	w.WriteString(" IS NOT NULL")
	return nil
}
