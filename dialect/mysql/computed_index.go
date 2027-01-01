package mysql

import (
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// WriteJSONIntIndex writes CASE WHEN i BETWEEN 0 AND 2147483647 THEN i END.
// It implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONIntIndex(w *strings.Builder, writeIndex func() error) error {
	return dialect.WriteBoundedIntIndex(w, writeIndex, writeIndex)
}

// WriteJSONNumberIndex writes CASE WHEN JSON_TYPE(base->'$.n') IN
// ('INTEGER', 'UNSIGNED INTEGER', 'DOUBLE', 'DECIMAL') THEN CASE WHEN
// (base->>'$.n') + 0 BETWEEN 0 AND 2147483647 AND ... THEN
// CAST((base->>'$.n') + 0 AS SIGNED) END END. It implements
// dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONNumberIndex(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	if err := dialect.CheckJSONComputedIndexPath(path, nil, dialect.JSONComputedIndexText); err != nil {
		return err
	}
	numberTest := func() error {
		w.WriteString("JSON_TYPE(")
		if err := writeJSONValue(w, writeBase, path); err != nil {
			return err
		}
		w.WriteString(") IN ('INTEGER', 'UNSIGNED INTEGER', 'DOUBLE', 'DECIMAL')")
		return nil
	}
	v := func() error {
		w.WriteString("(")
		if len(path) == 0 {
			if err := writeBase(); err != nil {
				return err
			}
		} else if err := writeJSONPathAccess(w, writeBase, path, true); err != nil {
			return err
		}
		w.WriteString(") + 0")
		return nil
	}
	return dialect.WriteJSONNumberIndex(w, numberTest, v, "SIGNED")
}

// WriteJSONComputedIndexRead writes the read through a computed index with
// the path CONCAT('$.rows[', K, '].a.b'), made only where the list is an
// array, as for a literal index: CASE WHEN JSON_TYPE(base->'$.rows') =
// 'ARRAY' THEN JSON_UNQUOTE(JSON_EXTRACT(base, CONCAT(...))) END. It
// implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONComputedIndexRead(w *strings.Builder, _ bool, writeBase func() error, list []string, writeIndex func() error, rest []string, form dialect.JSONComputedIndexForm) error {
	if err := dialect.CheckJSONComputedIndexPath(list, rest, form); err != nil {
		return err
	}
	// call writes fn(base, CONCAT('$.list[', K, ']<keys>')).
	call := func(fn string, keys []string) func() error {
		return func() error {
			w.WriteString(fn)
			w.WriteString("(")
			if err := writeBase(); err != nil {
				return err
			}
			if err := dialect.WriteConcatJSONPath(w, ", CONCAT(", ", ", ")", list, writeIndex, keys, escapeJSONFieldName); err != nil {
				return err
			}
			w.WriteString(")")
			return nil
		}
	}
	writeHas := func() error {
		w.WriteString("JSON_CONTAINS_PATH(")
		if err := writeBase(); err != nil {
			return err
		}
		w.WriteString(", 'one'")
		return dialect.WriteConcatJSONPath(w, ", CONCAT(", ", ", "))", list, writeIndex, rest, escapeJSONFieldName)
	}
	switch form {
	case dialect.JSONComputedIndexText:
		return writeElementGuarded(w, writeBase, list, func() error {
			w.WriteString("JSON_UNQUOTE(")
			if err := call("JSON_EXTRACT", rest)(); err != nil {
				return err
			}
			w.WriteString(")")
			return nil
		})
	case dialect.JSONComputedIndexNullTest:
		w.WriteString("JSON_TYPE(")
		if err := writeElementGuarded(w, writeBase, list, call("JSON_EXTRACT", rest)); err != nil {
			return err
		}
		w.WriteString(") = 'NULL'")
		return nil
	case dialect.JSONComputedIndexHas:
		return writeElementGuarded(w, writeBase, list, writeHas)
	}
	// The test of the list joins the test of the parent:
	// CASE WHEN JSON_TYPE(base->'$.rows') = 'ARRAY' AND
	// JSON_TYPE(JSON_EXTRACT(base, CONCAT('$.rows[', K, '].a'))) = 'OBJECT'
	// THEN <has> END.
	w.WriteString("CASE WHEN JSON_TYPE(")
	if err := writeJSONValue(w, writeBase, list); err != nil {
		return err
	}
	w.WriteString(") = 'ARRAY' AND JSON_TYPE(")
	if err := call("JSON_EXTRACT", rest[:len(rest)-1])(); err != nil {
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
	w.WriteString("JSON_UNQUOTE(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}
