package duckdb

import (
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// WriteJSONIntIndex writes CASE WHEN i BETWEEN 0 AND 2147483647 THEN i END.
// It implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONIntIndex(w *strings.Builder, writeIndex func() error) error {
	return dialect.WriteBoundedIntIndex(w, writeIndex, writeIndex)
}

// WriteJSONNumberIndex writes CASE WHEN json_type(base->'n') IN ('BIGINT',
// 'UBIGINT', 'DOUBLE') THEN CASE WHEN (base->>'n')::DOUBLE BETWEEN 0 AND
// 2147483647 AND ... THEN CAST((base->>'n')::DOUBLE AS INTEGER) END END. It
// implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONNumberIndex(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	if err := dialect.CheckJSONComputedIndexPath(path, nil, dialect.JSONComputedIndexText); err != nil {
		return err
	}
	numberTest := func() error {
		w.WriteString("json_type(")
		if err := d.WriteJSONPathAccess(w, writeBase, path, false); err != nil {
			return err
		}
		w.WriteString(") IN ('BIGINT', 'UBIGINT', 'DOUBLE')")
		return nil
	}
	v := func() error {
		// WriteJSONPathAccess puts a path of two or more steps in
		// parentheses itself.
		wrap := len(path) < 2
		if wrap {
			w.WriteString("(")
		}
		if err := d.WriteJSONPathAccess(w, writeBase, path, true); err != nil {
			return err
		}
		if wrap {
			w.WriteString(")")
		}
		w.WriteString("::DOUBLE")
		return nil
	}
	return dialect.WriteJSONNumberIndex(w, numberTest, v, "INTEGER")
}

// WriteJSONComputedIndexRead writes the read through a computed index,
// (base->'rows'->(K)->'a'->>'b'), in parentheses as a chain of steps always
// is (conformance SPEC.md, "JSON access on DuckDB"), and has() as
// json_exists(base, '$.rows[' || (K) || '].a.b'). DuckDB's -> with an
// integer reads only an array. It implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONComputedIndexRead(w *strings.Builder, _ bool, writeBase func() error, list []string, writeIndex func() error, rest []string, form dialect.JSONComputedIndexForm) error {
	if err := dialect.CheckJSONComputedIndexPath(list, rest, form); err != nil {
		return err
	}
	index := func() error {
		w.WriteString("(")
		if err := writeIndex(); err != nil {
			return err
		}
		w.WriteString(")")
		return nil
	}
	// access writes (base->'rows'->(K)->'a'...), the last step read as text
	// where final.
	access := func(keys []string, final bool) error {
		w.WriteString("(")
		if err := writeBase(); err != nil {
			return err
		}
		for _, key := range list {
			writeJSONStep(w, key, false)
		}
		if final && len(keys) == 0 {
			w.WriteString("->>")
		} else {
			w.WriteString("->")
		}
		if err := index(); err != nil {
			return err
		}
		for i, key := range keys {
			writeJSONStep(w, key, final && i == len(keys)-1)
		}
		w.WriteString(")")
		return nil
	}
	writeHas := func() error {
		w.WriteString("json_exists(")
		if err := writeBase(); err != nil {
			return err
		}
		return dialect.WriteConcatJSONPath(w, ", ", " || ", ")", list, index, rest, escapeJSONFieldName)
	}
	switch form {
	case dialect.JSONComputedIndexText:
		return access(rest, true)
	case dialect.JSONComputedIndexNullTest:
		w.WriteString("json_type(")
		if err := access(rest, false); err != nil {
			return err
		}
		w.WriteString(") = 'NULL'")
		return nil
	case dialect.JSONComputedIndexHas:
		return writeHas()
	}
	w.WriteString("CASE WHEN json_type(")
	if err := access(rest[:len(rest)-1], false); err != nil {
		return err
	}
	w.WriteString(") = 'OBJECT' THEN ")
	if err := writeHas(); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJSONScalarText implements dialect.JSONScalarTextWriter.
func (d *Dialect) WriteJSONScalarText(w *strings.Builder, writeJSON func() error) error {
	w.WriteString("(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(" ->> '$')")
	return nil
}
