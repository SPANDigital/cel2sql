package cel2sql

import (
	"fmt"

	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// This file writes comprehensions as array higher-order functions, on a
// dialect that implements dialect.HigherOrderComprehensionWriter (conformance
// SPEC.md, "Comprehensions on Spark"):
//
//	l.exists(x, p)     exists(L, x -> p)
//	l.all(x, p)        forall(L, x -> p)
//	l.exists_one(x, p) array_size(filter(L, x -> p)) = 1
//	l.map(x, e)        transform(L, x -> e)
//	l.filter(x, p)     filter(L, x -> p)
//
// exists() and forall() are three-valued: NULL where no element decides and
// the predicate is NULL on one, as CEL's fail, and NULL for a NULL list. So
// neither takes the guard of a list read from a JSON key or of a list column,
// nor the any-of form over a list of objects; the predicate of an exists()
// that is not at the top of the condition, and of every forall(), is not at
// the top either. filter() keeps an element only where the predicate is true,
// so its predicate is at the top; where the predicate can fail it is one pass
// of the dialect's strict filter (dialect.HigherOrderStrictFilterWriter),
// aggregate() on Spark. exists_one() takes no guard either: the
// dialect's list length (array_size() on Spark) is NULL for a NULL list. Over
// a list of objects whose predicate reads a field it is counted only where
// the predicate is not NULL on any element: CASE WHEN forall(L, x -> (p) IS
// NOT NULL) THEN array_size(filter(L, x -> p)) = 1 END.

// higherOrderWriter returns the dialect's dialect.HigherOrderComprehensionWriter,
// if it has one.
func (con *converter) higherOrderWriter() (dialect.HigherOrderComprehensionWriter, bool) {
	hw, ok := con.dialect.(dialect.HigherOrderComprehensionWriter)
	return hw, ok
}

// visitHigherOrderComprehension writes the comprehension expr, of the type
// info names, as a higher-order function. It reports false, having written
// nothing, for a type it does not write that way.
func (con *converter) visitHigherOrderComprehension(hw dialect.HigherOrderComprehensionWriter, expr *exprpb.Expr, info *ComprehensionInfo, top bool) (bool, error) {
	switch info.Type {
	case ComprehensionAll, ComprehensionExists, ComprehensionExistsOne, ComprehensionMap, ComprehensionFilter:
	default:
		return false, nil
	}
	comprehension := expr.GetComprehensionExpr()
	if info.Type != ComprehensionMap && info.Predicate == nil {
		return true, newConversionErrorf(errMsgUnsupportedComprehension, "%s comprehension without a predicate", info.Type)
	}

	// The form is worked out before the name is bound: the range is read in
	// the scope outside the comprehension.
	form := con.comprehensionFormOf(expr, info, top)
	iterRange := comprehension.GetIterRange()
	elemType, elemTypeKnown := con.higherOrderElemType(iterRange)
	defer con.bindIterVar(info.IterVar, comprehension)()

	// The list is read in the scope around the comprehension.
	writeList := func() error {
		return con.inOuterScope(info.IterVar, func(func(func() error) error) error {
			return con.writeHigherOrderList(hw, iterRange)
		})
	}
	call := func(fn dialect.HigherOrderFunction, writeList, writeBody func() error) func() error {
		return func() error {
			return hw.WriteHigherOrderFunction(&con.str, fn, writeList, info.IterVar, writeBody)
		}
	}
	condition := func(c *exprpb.Expr, atTop bool) func() error {
		return func() error {
			con.nextAtTop = atTop
			return con.visitCondition(c)
		}
	}

	switch info.Type {
	case ComprehensionExists:
		return true, call(dialect.HigherOrderExists, writeList, condition(info.Predicate, top))()
	case ComprehensionAll:
		return true, call(dialect.HigherOrderForall, writeList, condition(info.Predicate, false))()
	case ComprehensionFilter:
		readsObjectFields := usesFieldsOf(info.Predicate, info.IterVar) && con.iterRangeYieldsJSON(iterRange, true)
		if sw, ok := con.dialect.(dialect.HigherOrderStrictFilterWriter); ok {
			if elemTypeKnown {
				return true, con.writeHigherOrderStrictFilter(hw, sw, info, elemType, writeList, condition(info.Predicate, true), readsObjectFields)
			}
		}
		// Only the failure tests of this filter's predicate count, not those
		// of the list it filters, which guards itself.
		predicateTests := 0
		predicate := func() error {
			before := con.failureTests
			err := condition(info.Predicate, true)()
			predicateTests += con.failureTests - before
			return err
		}
		return true, con.writeHigherOrderFilter(call(dialect.HigherOrderFilter, writeList, predicate), &predicateTests,
			call(dialect.HigherOrderForall, writeList, func() error {
				con.str.WriteString("(")
				if err := con.visitCondition(info.Predicate); err != nil {
					return err
				}
				con.str.WriteString(") IS NOT NULL")
				return nil
			}),
			readsObjectFields)
	case ComprehensionMap:
		list := writeList
		if info.Filter != nil {
			list = call(dialect.HigherOrderFilter, writeList, condition(info.Filter, true))
		}
		return true, call(dialect.HigherOrderTransform, list, func() error {
			if info.Transform == nil {
				return con.dialect.WriteIterVarRef(&con.str, info.IterVar)
			}
			return con.visit(info.Transform)
		})()
	}

	// exists_one()
	lw, ok := con.dialect.(dialect.ListLengthWriter)
	if !ok {
		return true, fmt.Errorf("%w: exists_one comprehension needs the length of a list on the %s dialect", ErrUnsupportedDialectFeature, con.dialect.Name())
	}
	writeCount := func(predicateAtTop bool) error {
		if err := lw.WriteListLength(&con.str, call(dialect.HigherOrderFilter, writeList, condition(info.Predicate, predicateAtTop))); err != nil {
			return err
		}
		con.str.WriteString(" = 1")
		return nil
	}
	if form.anyOf {
		// The forall() is NULL for a NULL list, and so is the CASE: it needs
		// no guard of its own.
		con.str.WriteString("CASE WHEN ")
		if err := call(dialect.HigherOrderForall, writeList, func() error {
			con.str.WriteString("(")
			if err := con.visitCondition(info.Predicate); err != nil {
				return err
			}
			con.str.WriteString(") IS NOT NULL")
			return nil
		})(); err != nil {
			return true, err
		}
		con.str.WriteString(" THEN ")
		if err := writeCount(false); err != nil {
			return true, err
		}
		con.str.WriteString(" END")
		return true, nil
	}
	// The length of filter() of a NULL list is NULL, so exists_one() needs
	// no guard (conformance SPEC.md, "Comprehensions on Spark").
	return true, writeCount(true)
}

// writeHigherOrderStrictFilter writes l.filter(x, p) on a dialect.HigherOrderStrictFilterWriter.
// The list and the predicate are each written once, before the form is
// chosen: filter(L, x -> p) where p cannot fail, and the dialect's strict
// filter where p has a failure test or reads a field of an element of a list
// of JSON objects (readsObjectFields), since filter() drops an element on
// which p is NULL, where CEL fails (conformance SPEC.md, "Comprehensions on
// Spark").
func (con *converter) writeHigherOrderStrictFilter(hw dialect.HigherOrderComprehensionWriter, sw dialect.HigherOrderStrictFilterWriter,
	info *ComprehensionInfo, elemType string, writeList, writePredicate func() error, readsObjectFields bool) error {
	list, err := con.capture(writeList)
	if err != nil {
		return err
	}
	// Only the failure tests of this filter's predicate count, not those of
	// the list it filters, which guards itself.
	before := con.failureTests
	predicate, err := con.capture(writePredicate)
	if err != nil {
		return err
	}
	writeString := func(sql string) func() error {
		return func() error {
			con.str.WriteString(sql)
			return nil
		}
	}
	if !readsObjectFields && con.failureTests == before {
		return hw.WriteHigherOrderFunction(&con.str, dialect.HigherOrderFilter, writeString(list), info.IterVar, writeString(predicate))
	}
	return sw.WriteHigherOrderStrictFilter(&con.str, writeString(list), elemType, info.IterVar, writeString(predicate))
}

// higherOrderElemType returns the CEL type name of an element of iterRange
// as the higher-order list holds it: "string" for a list read from JSON,
// which writeHigherOrderList makes a list of text, and the element type of a
// list of scalars. It reports false for any other element, such as a row or
// a list.
func (con *converter) higherOrderElemType(iterRange *exprpb.Expr) (string, bool) {
	if con.isJSONArrayField(iterRange) || con.isJSONListAccess(iterRange) {
		return "string", true
	}
	typ := con.getType(iterRange)
	if !isListType(typ) {
		return "", false
	}
	switch typ.GetListType().GetElemType().GetPrimitive() {
	case exprpb.Type_STRING:
		return "string", true
	case exprpb.Type_INT64:
		return "int", true
	case exprpb.Type_UINT64:
		return "uint", true
	case exprpb.Type_DOUBLE:
		return "double", true
	case exprpb.Type_BOOL:
		return "bool", true
	case exprpb.Type_BYTES:
		return "bytes", true
	}
	return "", false
}

// writeHigherOrderFilter writes filter(L, x -> p), which writeFilter writes,
// on a dialect that is not a dialect.HigherOrderStrictFilterWriter.
// filter() drops an element on which p is NULL, where CEL's filter() fails.
// So where p has a failure test (null_safe_elements.go), or reads a field of
// an element of a list of JSON objects (readsObjectFields), the filter is
// taken only where p is not NULL on any element, as exists_one() is:
// CASE WHEN forall(L, x -> (p) IS NOT NULL) THEN filter(L, x -> p) END, which
// writeForall writes the forall() of (conformance SPEC.md, "Comprehensions on
// Spark", filter() whose predicate can fail). p is written twice, and its
// parameters bound twice. Whether p has a failure test is known once it is
// written: the filter is written first, and again inside the CASE when it
// has one. predicateTests counts the failure tests written in the predicate
// itself, not in the list it filters.
func (con *converter) writeHigherOrderFilter(writeFilter func() error, predicateTests *int, writeForall func() error, readsObjectFields bool) error {
	start, params, paramCount := con.str.Len(), len(con.parameters), con.paramCount
	if err := writeFilter(); err != nil {
		return err
	}
	if !readsObjectFields && *predicateTests == 0 {
		return nil
	}
	// Write it again, guarded: drop what was written and bound.
	written := con.str.String()[:start]
	con.str.Reset()
	con.str.WriteString(written)
	con.parameters = con.parameters[:params]
	con.paramCount = paramCount
	con.str.WriteString("CASE WHEN ")
	if err := writeForall(); err != nil {
		return err
	}
	con.str.WriteString(" THEN ")
	if err := writeFilter(); err != nil {
		return err
	}
	con.str.WriteString(" END")
	return nil
}

// writeHigherOrderList writes the range of a comprehension as the list a
// higher-order function takes, the list as membership reads it: a column, a
// literal, the result of another comprehension, or a list in JSON through
// WriteJSONArrayAsList.
func (con *converter) writeHigherOrderList(hw dialect.HigherOrderComprehensionWriter, iterRange *exprpb.Expr) error {
	if con.isJSONArrayField(iterRange) {
		return hw.WriteJSONArrayAsList(&con.str, func() error { return con.visit(iterRange) })
	}
	if con.isJSONListAccess(iterRange) {
		return hw.WriteJSONArrayAsList(&con.str, func() error { return con.visitNestedJSONForArray(iterRange) })
	}
	return con.visit(iterRange)
}

// higherOrderNotOperandIsCase reports, on a dialect that writes comprehensions
// as higher-order functions, whether the comprehension of type info is written
// as a comparison or a CASE that NOT takes in parentheses: every exists_one(),
// array_size(filter(...)) = 1 or, counted only where its predicate is not
// NULL, a CASE. exists() and forall() need none of their own.
func higherOrderNotOperandIsCase(info *ComprehensionInfo) bool {
	return info.Type == ComprehensionExistsOne
}
