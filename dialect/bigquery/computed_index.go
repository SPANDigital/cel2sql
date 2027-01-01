package bigquery

import (
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// WriteJSONIntIndex writes CASE WHEN i BETWEEN 0 AND 2147483647 THEN i END.
// It implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONIntIndex(w *strings.Builder, writeIndex func() error) error {
	return dialect.WriteBoundedIntIndex(w, writeIndex, writeIndex)
}

// writeJSONPathCall writes fn(X, '$.a.b'), or fn(X) for an empty path.
func writeJSONPathCall(w *strings.Builder, fn string, writeX func() error, path []string) error {
	w.WriteString(fn)
	w.WriteString("(")
	if err := writeX(); err != nil {
		return err
	}
	if len(path) > 0 {
		w.WriteString(", '$")
		dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
		w.WriteString("'")
	}
	w.WriteString(")")
	return nil
}

// WriteJSONNumberIndex writes CASE WHEN JSON_TYPE(JSON_QUERY(base, '$.n')) =
// 'number' THEN CASE WHEN CAST(JSON_VALUE(base, '$.n') AS FLOAT64) BETWEEN 0
// AND 2147483647 AND ... THEN CAST(CAST(JSON_VALUE(base, '$.n') AS FLOAT64)
// AS INT64) END END. It implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONNumberIndex(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	if err := dialect.CheckJSONComputedIndexPath(path, nil, dialect.JSONComputedIndexText); err != nil {
		return err
	}
	numberTest := func() error {
		w.WriteString("JSON_TYPE(")
		if err := writeJSONPathCall(w, "JSON_QUERY", writeBase, path); err != nil {
			return err
		}
		w.WriteString(") = 'number'")
		return nil
	}
	v := func() error {
		w.WriteString("CAST(")
		if err := writeJSONPathCall(w, "JSON_VALUE", writeBase, path); err != nil {
			return err
		}
		w.WriteString(" AS FLOAT64)")
		return nil
	}
	return dialect.WriteJSONNumberIndex(w, numberTest, v, "INT64")
}

// WriteJSONComputedIndexRead writes the read through a computed index below
// the element JSON_QUERY_ARRAY(base, '$.rows')[SAFE_OFFSET(K)], which is NULL
// past the end and where the value is not an array: JSON_VALUE(<element>,
// '$.a.b'). It implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONComputedIndexRead(w *strings.Builder, _ bool, writeBase func() error, list []string, writeIndex func() error, rest []string, form dialect.JSONComputedIndexForm) error {
	if err := dialect.CheckJSONComputedIndexPath(list, rest, form); err != nil {
		return err
	}
	element := func() error {
		w.WriteString("JSON_QUERY_ARRAY(")
		if err := writeBase(); err != nil {
			return err
		}
		w.WriteString(", '$")
		dialect.WriteJSONPathString(w, list, escapeJSONFieldName)
		w.WriteString("')[SAFE_OFFSET(")
		if err := writeIndex(); err != nil {
			return err
		}
		w.WriteString(")]")
		return nil
	}
	// value writes the JSON of keys below the element.
	value := func(keys []string) error {
		if len(keys) == 0 {
			return element()
		}
		return writeJSONPathCall(w, "JSON_QUERY", element, keys)
	}
	switch form {
	case dialect.JSONComputedIndexText:
		return writeJSONPathCall(w, "JSON_VALUE", element, rest)
	case dialect.JSONComputedIndexNullTest:
		w.WriteString("JSON_TYPE(")
		if err := value(rest); err != nil {
			return err
		}
		w.WriteString(") = 'null'")
		return nil
	}
	writeHas := func() error {
		if err := value(rest); err != nil {
			return err
		}
		w.WriteString(" IS NOT NULL")
		return nil
	}
	if form == dialect.JSONComputedIndexHas {
		return writeHas()
	}
	w.WriteString("CASE WHEN JSON_TYPE(")
	if err := value(rest[:len(rest)-1]); err != nil {
		return err
	}
	w.WriteString(") = 'object' THEN ")
	if err := writeHas(); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJSONScalarText implements dialect.JSONScalarTextWriter.
func (d *Dialect) WriteJSONScalarText(w *strings.Builder, writeJSON func() error) error {
	w.WriteString("JSON_VALUE(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}
