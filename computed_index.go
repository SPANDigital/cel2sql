package cel2sql

import (
	"fmt"

	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// jsonComputedChain splits expr, a chain of field selections ending at, or
// being, a list index step whose index is not a constant
// (isJSONComputedIndex), into that step and the keys after it. It reports
// false where the chain holds no such step.
func (con *converter) jsonComputedChain(expr *exprpb.Expr) (*exprpb.Expr, []string, bool) {
	var rest []string
	for e := expr; e != nil; {
		if con.isJSONComputedIndex(e) {
			// The keys were gathered from the last one back.
			for i, j := 0, len(rest)-1; i < j; i, j = i+1, j-1 {
				rest[i], rest[j] = rest[j], rest[i]
			}
			return e, rest, true
		}
		sel := e.GetSelectExpr()
		if sel == nil {
			return nil, nil, false
		}
		rest = append(rest, sel.GetField())
		e = sel.GetOperand()
	}
	return nil, nil, false
}

// writeJSONComputedRead writes form of expr, a read through a computed index
// into a JSON list (jsonComputedChain), through
// dialect.JSONComputedIndexWriter (conformance SPEC.md, "Computed list
// indexes", An index into a JSON list). It reports false, and writes
// nothing, where expr holds no computed index step.
func (con *converter) writeJSONComputedRead(expr *exprpb.Expr, form dialect.JSONComputedIndexForm) (bool, error) {
	step, rest, ok := con.jsonComputedChain(expr)
	if !ok {
		return false, nil
	}
	cw, ok := con.dialect.(dialect.JSONComputedIndexWriter)
	if !ok || con.searchQuery() {
		return true, fmt.Errorf("%w: a computed index into a JSON list", ErrUnsupportedDialectFeature)
	}
	args := step.GetCallExpr().GetArgs()
	writeBase, list, err := con.jsonArrayPathSteps(args[0])
	if err != nil {
		return true, err
	}
	if err := con.validateJSONPathKeys(args[0], list); err != nil {
		return true, err
	}
	if err := con.validateJSONPathKeys(expr, rest); err != nil {
		return true, err
	}
	writeIndex, err := con.jsonComputedIndex(cw, args[1])
	if err != nil {
		return true, err
	}
	return true, cw.WriteJSONComputedIndexRead(&con.str, !con.jsonRootIsPlainJSON(args[0]), writeBase, list, writeIndex, rest, form)
}

// jsonComputedIndex returns the writer of K, the index of a computed step
// that is NULL wherever CEL fails on the index itself: for an int or a uint,
// the index bounded to 0..2147483647, and for a dyn JSON value, the JSON
// number checked for being integral and in that range. Any other index, a
// double or a dyn value not read from JSON, fails.
func (con *converter) jsonComputedIndex(cw dialect.JSONComputedIndexWriter, index *exprpb.Expr) (func() error, error) {
	switch con.getType(index).GetPrimitive() {
	case exprpb.Type_INT64, exprpb.Type_UINT64:
		return func() error {
			return cw.WriteJSONIntIndex(&con.str, func() error { return con.visit(index) })
		}, nil
	}
	if !con.isDynJSONValue(index) || con.isDynJSONIndex(index) {
		return nil, fmt.Errorf("%w: a computed index into a JSON list that is neither an int nor a JSON number", ErrUnsupportedDialectFeature)
	}
	writeBase, path, err := con.jsonValueSteps(index)
	if err != nil {
		return nil, err
	}
	if err := con.validateJSONPathKeys(index, path); err != nil {
		return nil, err
	}
	isJSONB := !con.jsonRootIsPlainJSON(index)
	return func() error {
		return cw.WriteJSONNumberIndex(&con.str, isJSONB, writeBase, path)
	}, nil
}

// writeJSONNothingRead writes NULL, a read through a list index that reads
// nothing (chainReadsNothing), on a dialect with JSON paths; a search-query
// dialect has no list index and fails (conformance SPEC.md, "JSON key
// chains", List indexes that read nothing).
func (con *converter) writeJSONNothingRead() error {
	if con.searchQuery() {
		return fmt.Errorf("%w: a list index of a JSON value", ErrUnsupportedDialectFeature)
	}
	con.str.WriteString("NULL")
	return nil
}

// writeJSONNothingNullTest writes the JSON null test of NULL, a read through
// a list index that reads nothing, keeping the form of the test:
// jsonb_typeof(NULL) = 'null' (dialect.JSONNullTestOfWriter).
func (con *converter) writeJSONNothingNullTest(value *exprpb.Expr, strict bool) error {
	isJSONB := !con.jsonRootIsPlainJSON(value)
	writeNull := func() error { return con.writeJSONNothingRead() }
	if strict {
		if vw, ok := con.dialect.(dialect.JSONValueNullTestOfWriter); ok {
			return vw.WriteJSONValueNullTestOf(&con.str, isJSONB, writeNull)
		}
		if _, ok := con.dialect.(dialect.JSONValueNullTestWriter); ok {
			return fmt.Errorf("%w: this use of a JSON value read through a list index that reads nothing", ErrUnsupportedDialectFeature)
		}
	}
	tw, ok := con.dialect.(dialect.JSONNullTestOfWriter)
	if !ok {
		return fmt.Errorf("%w: this use of a JSON value read through a list index that reads nothing", ErrUnsupportedDialectFeature)
	}
	return tw.WriteJSONNullTestOf(&con.str, isJSONB, writeNull)
}
