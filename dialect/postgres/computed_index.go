package postgres

import (
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// WriteJSONIntIndex writes CASE WHEN i BETWEEN 0 AND 2147483647 THEN
// CAST(i AS INTEGER) END: -> of jsonb takes an int4, and jsonb -> bigint does
// not exist. It implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONIntIndex(w *strings.Builder, writeIndex func() error) error {
	return dialect.WriteBoundedIntIndex(w, writeIndex, func() error {
		w.WriteString("CAST(")
		if err := writeIndex(); err != nil {
			return err
		}
		w.WriteString(" AS INTEGER)")
		return nil
	})
}

// WriteJSONNumberIndex writes CASE WHEN jsonb_typeof(base->'n') = 'number'
// THEN CASE WHEN (base->>'n')::numeric BETWEEN 0 AND 2147483647 AND ... THEN
// CAST((base->>'n')::numeric AS INTEGER) END END. It implements
// dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONNumberIndex(w *strings.Builder, isJSONB bool, writeBase func() error, path []string) error {
	if err := dialect.CheckJSONComputedIndexPath(path, nil, dialect.JSONComputedIndexText); err != nil {
		return err
	}
	access := func(final bool) func() error {
		return func() error { return d.WriteJSONPathAccess(w, writeBase, path, final) }
	}
	numberTest := func() error {
		if err := writeJSONTypeof(w, isJSONB, access(false)); err != nil {
			return err
		}
		w.WriteString(" = 'number'")
		return nil
	}
	v := func() error {
		w.WriteString("(")
		if err := access(true)(); err != nil {
			return err
		}
		w.WriteString(")::numeric")
		return nil
	}
	return dialect.WriteJSONNumberIndex(w, numberTest, v, "INTEGER")
}

// WriteJSONComputedIndexRead writes the read through a computed index,
// base->'rows'->(K)->'a'->>'b'. A key after the index finds nothing in a
// scalar; where the index is the last step, the read is made on jsonb only
// where the list is an array, as for a literal index: CASE WHEN
// jsonb_typeof(base->'labels') = 'array' THEN base->'labels'->>(K) END. It
// implements dialect.JSONComputedIndexWriter.
func (d *Dialect) WriteJSONComputedIndexRead(w *strings.Builder, isJSONB bool, writeBase func() error, list []string, writeIndex func() error, rest []string, form dialect.JSONComputedIndexForm) error {
	if err := dialect.CheckJSONComputedIndexPath(list, rest, form); err != nil {
		return err
	}
	// access writes base->'rows'->(K) and the keys of keys after it, the last
	// one read as text where final.
	access := func(keys []string, final bool) func() error {
		return func() error {
			if err := d.WriteJSONPathAccess(w, writeBase, list, false); err != nil {
				return err
			}
			if final && len(keys) == 0 {
				w.WriteString("->>(")
			} else {
				w.WriteString("->(")
			}
			if err := writeIndex(); err != nil {
				return err
			}
			w.WriteString(")")
			for i, key := range keys {
				writeJSONStep(w, key, final && i == len(keys)-1)
			}
			return nil
		}
	}
	guarded := func(write func() error) func() error {
		if len(rest) > 0 {
			return write
		}
		return func() error { return writeJSONBGuarded(w, isJSONB, writeBase, [][]string{list}, write) }
	}
	switch form {
	case dialect.JSONComputedIndexText:
		return guarded(access(rest, true))()
	case dialect.JSONComputedIndexNullTest:
		if err := writeJSONTypeof(w, isJSONB, guarded(access(rest, false))); err != nil {
			return err
		}
		w.WriteString(" = 'null'")
		return nil
	}
	writeHas := func() error {
		if err := access(rest, false)(); err != nil {
			return err
		}
		w.WriteString(" IS NOT NULL")
		return nil
	}
	if form == dialect.JSONComputedIndexHas {
		return writeHas()
	}
	w.WriteString("CASE WHEN ")
	if err := writeJSONTypeof(w, isJSONB, access(rest[:len(rest)-1], false)); err != nil {
		return err
	}
	w.WriteString(" = 'object' THEN ")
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
	w.WriteString(" #>> '{}')")
	return nil
}
