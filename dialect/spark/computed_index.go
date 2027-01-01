package spark

import (
	"fmt"
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// WriteJSONIntIndex writes CASE WHEN i BETWEEN 0 AND 2147483647 THEN i END.
// It implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONIntIndex(w *strings.Builder, writeIndex func() error) error {
	return dialect.WriteBoundedIntIndex(w, writeIndex, writeIndex)
}

// WriteJSONNumberIndex writes CASE WHEN v BETWEEN 0 AND 2147483647 AND v =
// FLOOR(v) THEN CAST(v AS INT) END, v from_json(base, 'STRUCT<`n`:
// DOUBLE>').`n`, which is NULL for a string, a null and a missing key, so no
// test of the JSON type is written. It implements
// dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONNumberIndex(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	if err := dialect.CheckJSONComputedIndexPath(path, nil, dialect.JSONComputedIndexText); err != nil {
		return err
	}
	if len(path) == 0 {
		return fmt.Errorf("%w: a computed list index that is a whole JSON value", dialect.ErrUnsupportedFeature)
	}
	v := func() error { return writeFromJSONAs(w, writeBase, path, "DOUBLE") }
	return dialect.WriteJSONNumberIndex(w, nil, v, "INT")
}

// WriteJSONComputedIndexRead writes the read through a computed index with
// the path concat('$.rows[', K, '].a.b'): get_json_object(base, <path>), and
// is_variant_null(variant_get(parse_json(base), <path>)) for the null test.
// has() reads the element with get_json_object and tests the key as for a
// literal index; has() of a key of the element itself fails (conformance
// SPEC.md, "has() on BigQuery and Spark"). It implements
// dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONComputedIndexRead(w *strings.Builder, _ bool, writeBase func() error, list []string, writeIndex func() error, rest []string, form dialect.JSONComputedIndexForm) error {
	if err := dialect.CheckJSONComputedIndexPath(list, rest, form); err != nil {
		return err
	}
	getJSONObject := func(keys []string) func() error {
		return func() error {
			w.WriteString("get_json_object(")
			if err := writeBase(); err != nil {
				return err
			}
			return dialect.WriteConcatJSONPath(w, ", concat(", ", ", "))", list, writeIndex, keys, escapeJSONFieldName)
		}
	}
	switch form {
	case dialect.JSONComputedIndexText:
		return getJSONObject(rest)()
	case dialect.JSONComputedIndexNullTest:
		w.WriteString("is_variant_null(variant_get(parse_json(")
		if err := writeBase(); err != nil {
			return err
		}
		w.WriteString(")")
		if err := dialect.WriteConcatJSONPath(w, ", concat(", ", ", "))", list, writeIndex, rest, escapeJSONFieldName); err != nil {
			return err
		}
		w.WriteString(")")
		return nil
	}
	if len(rest) < 2 {
		return fmt.Errorf("%w: has() of a key of an element of a JSON list", dialect.ErrUnsupportedFeature)
	}
	writeHas := func() error {
		return writeFromJSONExistence(w, d, rest[:len(rest)-1], rest[len(rest)-1], getJSONObject(nil))
	}
	if form == dialect.JSONComputedIndexHas {
		return writeHas()
	}
	w.WriteString("CASE WHEN ")
	if err := getJSONObject(rest[:len(rest)-1])(); err != nil {
		return err
	}
	w.WriteString(" IS NOT NULL THEN ")
	if err := writeHas(); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}
