package cel2sql

import (
	"fmt"

	"cel.dev/cel-go/common/operators"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// This file holds the rules for a key that a JSON value lacks and for a JSON
// null (conformance SPEC.md, "Missing keys and JSON null").
//
// A missing key is an error in CEL, and the SQL must not select the row; a
// JSON null is a value, null, which CEL compares as any other. In SQL both
// are most often NULL. At the top of a condition (converter.nextAtTop) FALSE
// and NULL select the same rows, so a condition keeps its plain form there.
// Elsewhere, under NOT, as the condition of a CASE, as a value in a select
// list, a condition must be TRUE, FALSE and NULL exactly where CEL gives true,
// false and an error.

// errUnsupportedJSONNull is the error of a search-query dialect for a
// comparison that must tell a JSON null from a missing key.
func errUnsupportedJSONNull() error {
	return fmt.Errorf("%w: == or in of a JSON value below the top of a condition, or != of one, on a search-query dialect "+
		"(a JSON null is not indexed, and cannot be told from a missing key)", ErrUnsupportedDialectFeature)
}

// isDynJSONValue reports whether expr is a field of a JSON value whose CEL
// type is dyn: a field of a JSON column (product.metadata.brand), of an
// element of a JSON list (v.color), or of a JSON variable whose values are
// dyn (doc.brand, doc["brand"]), or a constant index into a JSON list whose
// type says nothing of its elements (slots[0], a step of the JSON path) on a
// dialect that can test it (dialect.JSONIndexNullTestWriter). Such a value
// may be JSON null. A value of a map<K, V> variable has the type V, and is
// not one.
func (con *converter) isDynJSONValue(expr *exprpb.Expr) bool {
	if !isDynType(con.getType(expr)) {
		return false
	}
	if _, ok := con.jsonTextAccessPath(expr); ok {
		return true
	}
	return con.isDynJSONIndex(expr)
}

// isDynJSONIndex reports whether expr is a constant index into a JSON list,
// written as a step of the JSON path (isJSONListIndex), whose element is dyn,
// on a dialect that implements dialect.JSONIndexNullTestWriter.
func (con *converter) isDynJSONIndex(expr *exprpb.Expr) bool {
	if _, ok := con.dialect.(dialect.JSONIndexNullTestWriter); !ok {
		return false
	}
	return isDynType(con.getType(expr)) && (con.isJSONListIndex(expr) || con.isJSONComputedIndex(expr))
}

// jsonValueSteps splits the JSON value expr (jsonTextAccessPath) into the
// JSON value it is read from and the fields below that: jsonPathSteps for a
// field selection, and the variable and its key for doc["k"].
func (con *converter) jsonValueSteps(expr *exprpb.Expr) (func() error, []string, error) {
	if con.isJSONFieldAccess(expr) {
		return con.jsonPathSteps(expr)
	}
	path, ok := con.jsonTextAccessPath(expr)
	if !ok {
		return nil, nil, fmt.Errorf("%w: expected a JSON value", ErrInvalidJSONPath)
	}
	m := expr.GetCallExpr().GetArgs()[0]
	return func() error { return con.visit(m) }, path, nil
}

// jsonNullTestOperand returns the operand of the comparison expr that is a
// dyn JSON value whose JSON null the comparison must tell from a missing key:
// an operand of == or != (not compared with null), or the element of in. It
// reports false when the dialect can neither test for JSON null nor is a
// search-query dialect, which rejects the comparisons it cannot write.
func (con *converter) jsonNullTestOperand(expr *exprpb.Expr) (*exprpb.Expr, bool) {
	c := expr.GetCallExpr()
	args := c.GetArgs()
	if len(args) != 2 {
		return nil, false
	}
	if _, ok := con.dialect.(dialect.JSONNullTestWriter); !ok && !con.searchQuery() {
		return nil, false
	}
	switch c.GetFunction() {
	case operators.Equals, operators.NotEquals:
		for i, operand := range args {
			if isNullLiteral(args[1-i]) {
				return nil, false
			}
			if con.isDynJSONValue(operand) {
				return operand, true
			}
		}
	case operators.In:
		if con.isDynJSONValue(args[0]) {
			return args[0], true
		}
	}
	return nil, false
}

// writeJSONNullTested writes CASE WHEN <value is JSON null> THEN <then> ELSE
// <comparison> END, the comparison written by writeComparison: then is FALSE
// for == and in, and TRUE for !=. A search-query dialect cannot tell a JSON
// null, which is not indexed, from a missing key, and fails.
func (con *converter) writeJSONNullTested(value *exprpb.Expr, then string, writeComparison func() error) error {
	return con.writeJSONNullTestedBeside(value, nil, then, writeComparison)
}

// writeJSONNullTestedBeside writes writeJSONNullTested's form, and where
// other is not nil, an operand of the comparison that may fail (mayFail), it
// takes the null branch only where other is present:
// CASE WHEN <value is JSON null> AND other IS NOT NULL THEN <then> ELSE ...
// (conformance SPEC.md, "Missing keys and JSON null", Beside an operand that
// may fail). other is written twice, its parameters bound twice.
func (con *converter) writeJSONNullTestedBeside(value, other *exprpb.Expr, then string, writeComparison func() error) error {
	if _, ok := con.dialect.(dialect.JSONNullTestWriter); !ok {
		return errUnsupportedJSONNull()
	}
	con.str.WriteString("CASE WHEN ")
	if err := con.writeJSONNullTest(value, false); err != nil {
		return err
	}
	if other != nil {
		// The form is NULL where other fails or the key is missing: a
		// predicate that holds it can fail (a Spark filter() is strict).
		con.failureTests++
		con.str.WriteString(" AND ")
		if err := con.visitMaybeNested(other, isComplexOperatorWithRespectTo(operators.Equals, other) || con.bindsLooserThanIsNull(other) ||
			con.jsonAccessOperandNeedsParens(other)); err != nil {
			return err
		}
		con.str.WriteString(" IS NOT NULL")
	}
	return con.writeJSONNullTestedRest(then, writeComparison)
}

// writeJSONNullTest writes the test that value, a dyn JSON value
// (isDynJSONValue), is JSON null, through dialect.JSONNullTestWriter or, for
// an index, dialect.JSONIndexNullTestWriter. With valueTest it writes the null
// test of a value that can be null, which must be NULL for a missing key:
// through dialect.JSONValueNullTestWriter where the dialect implements it.
func (con *converter) writeJSONNullTest(value *exprpb.Expr, valueTest bool) error {
	tw, ok := con.dialect.(dialect.JSONNullTestWriter)
	if !ok {
		return errUnsupportedJSONNull()
	}
	vw, strict := con.dialect.(dialect.JSONValueNullTestWriter)
	strict = strict && valueTest
	if con.chainReadsNothing(value) {
		return con.writeJSONNothingNullTest(value, valueTest)
	}
	if _, _, computed := con.jsonComputedChain(value); computed {
		if strict {
			return fmt.Errorf("%w: this use of a JSON value read through a computed list index", ErrUnsupportedDialectFeature)
		}
		_, err := con.writeJSONComputedRead(value, dialect.JSONComputedIndexNullTest)
		return err
	}
	if con.isDynJSONIndex(value) {
		args := value.GetCallExpr().GetArgs()
		writeBase, path, err := con.jsonArrayPathSteps(args[0])
		if err != nil {
			return err
		}
		isJSONB := !con.jsonRootIsPlainJSON(args[0])
		index, err := constListIndex(args[1].GetConstExpr())
		if err != nil {
			return err
		}
		if strict {
			return vw.WriteJSONIndexValueNullTest(&con.str, isJSONB, writeBase, path, index)
		}
		iw := con.dialect.(dialect.JSONIndexNullTestWriter)
		return iw.WriteJSONIndexNullTest(&con.str, isJSONB, writeBase, path, index)
	}
	writeBase, path, err := con.jsonValueSteps(value)
	if err != nil {
		return err
	}
	if strict {
		return vw.WriteJSONValueNullTest(&con.str, !con.jsonRootIsPlainJSON(value), writeBase, path)
	}
	return tw.WriteJSONNullTest(&con.str, !con.jsonRootIsPlainJSON(value), writeBase, path)
}

// writesTwoNullableForm reports whether the dialect writes the form for two
// values that can be null: its null tests are NULL for a missing key
// (dialect.JSONValueNullTestWriter, or dialect.JSONNullTestNullForMissingOf,
// or else dialect.JSONNullTestNullForMissing, returning true). A
// search-query dialect, which cannot test a JSON null, reports true, and writeTwoNullableComparison refuses the comparison. Any
// other dialect keeps the form from before: a JSON-null test that is FALSE
// for a missing key would make a null beside a missing key compare.
func (con *converter) writesTwoNullableForm() bool {
	if con.searchQuery() {
		return true
	}
	if _, ok := con.dialect.(dialect.JSONValueNullTestWriter); ok {
		return true
	}
	// Asked of the dialect itself, so that a type embedding a built-in
	// dialect does not inherit the built-in's answer.
	if m, ok := con.dialect.(dialect.JSONNullTestNullForMissingOf); ok {
		return m.JSONNullTestIsNullForMissingOf(con.dialect)
	}
	m, ok := con.dialect.(dialect.JSONNullTestNullForMissing)
	return ok && m.JSONNullTestIsNullForMissing()
}

// canBeNull reports whether expr is a value that can be null: a dyn JSON
// value (isDynJSONValue), which may also be missing, or a nullable column
// (isNullableColumn), whose NULL is CEL's null and which is never missing
// (conformance SPEC.md, "Missing keys and JSON null", Two values that can be
// null). It looks at expr's own node only.
func (con *converter) canBeNull(expr *exprpb.Expr) bool {
	return con.isDynJSONValue(expr) || con.isNullableColumn(expr)
}

// mayFail reports whether expr, compared with a dyn JSON value, is an operand
// that is never null in CEL but may fail: neither a literal (nor a parameter)
// nor a value that can be null. A value of a map<K, V> variable, arithmetic,
// a function call and an index are such operands; their SQL is NULL only
// where CEL fails (conformance SPEC.md, "Missing keys and JSON null", Beside
// an operand that may fail).
func (con *converter) mayFail(expr *exprpb.Expr) bool {
	return expr.GetConstExpr() == nil && !con.canBeNull(expr)
}

// writeNullTest writes the null test of expr, a value that can be null
// (canBeNull): TRUE where it is null, FALSE where it is another value and,
// for a dyn JSON value, NULL where it is missing.
func (con *converter) writeNullTest(expr *exprpb.Expr) error {
	if con.isDynJSONValue(expr) {
		return con.writeJSONNullTest(expr, true)
	}
	if err := con.visit(expr); err != nil {
		return err
	}
	con.str.WriteString(" IS NULL")
	return nil
}

// writeTwoNullableComparison writes a == b or a != b, both operands values
// that can be null and one of them a dyn JSON value, wherever it is, the top
// included: CASE WHEN Na OR Nb THEN Na AND Nb ELSE a = b END, and
// CASE WHEN Na OR Nb THEN NOT (Na AND Nb) ELSE a != b END, Na and Nb the null
// tests of the operands (writeNullTest). A missing key on either side gives
// NULL, where CEL fails; otherwise two nulls are equal and a null is unequal
// to a value. The ELSE compares with the plain operators: no operand is null
// there, and one may be missing (conformance SPEC.md, "Missing keys and JSON
// null", Two values that can be null). A search-query dialect fails.
func (con *converter) writeTwoNullableComparison(expr *exprpb.Expr, top bool) error {
	if _, ok := con.dialect.(dialect.JSONNullTestWriter); !ok {
		return errUnsupportedJSONNull()
	}
	args := expr.GetCallExpr().GetArgs()
	a, b := args[0], args[1]
	writeTests := func(op string) error {
		if err := con.writeNullTest(a); err != nil {
			return err
		}
		con.str.WriteString(op)
		return con.writeNullTest(b)
	}
	negate := expr.GetCallExpr().GetFunction() == operators.NotEquals
	// The form is NULL where a key is missing: a predicate that holds it can
	// fail (a Spark filter() is strict; conformance SPEC.md, "Comprehensions
	// on Spark").
	con.failureTests++
	con.str.WriteString("CASE WHEN ")
	if err := writeTests(" OR "); err != nil {
		return err
	}
	con.str.WriteString(" THEN ")
	if negate {
		con.str.WriteString("NOT (")
	}
	if err := writeTests(" AND "); err != nil {
		return err
	}
	if negate {
		con.str.WriteString(")")
	}
	con.str.WriteString(" ELSE ")
	con.plainComparison = true
	if err := con.writeCallBinary(expr, false, top); err != nil {
		return err
	}
	con.str.WriteString(" END")
	return nil
}

// writeJSONNullTestedRest writes the THEN <then> ELSE <comparison> END of
// writeJSONNullTested.
func (con *converter) writeJSONNullTestedRest(then string, writeComparison func() error) error {
	con.str.WriteString(" THEN ")
	con.str.WriteString(then)
	con.str.WriteString(" ELSE ")
	if err := writeComparison(); err != nil {
		return err
	}
	con.str.WriteString(" END")
	return nil
}

// jsonListMembershipPropagatesNull reports whether the dialect's membership in
// a JSON list is NULL for a NULL list or value
// (dialect.JSONListMembershipNullPropagator).
func (con *converter) jsonListMembershipPropagatesNull() bool {
	p, ok := con.dialect.(dialect.JSONListMembershipNullPropagator)
	return ok && p.JSONListMembershipPropagatesNull()
}

// writeJSONListMembership writes the test that elem is in list, a list read
// from a JSON key (isJSONListAccess). The list is NULL where the key is
// missing, and membership in it is false over the no rows it gives, as is a
// NULL elem against an empty list. Below the top of the condition the
// membership is guarded, CASE WHEN <elem> IS NOT NULL AND <list> IS NOT NULL
// THEN ... END, the elem tested where it is a JSON value that may be missing,
// unless the dialect's membership is NULL there already. A JSON value sought
// is written through dialect.JSONValueMembershipWriter where the dialect has
// it: on MySQL v MEMBER OF(list), which is NULL for a NULL v. On a dialect
// whose membership is NULL for a list that holds a null and not the value
// (dialect.JSONListMembershipCoalescer) the guarded form is
// COALESCE(<membership>, FALSE), guarded even where the dialect's membership
// is NULL for a NULL list, since the COALESCE would make that FALSE.
func (con *converter) writeJSONListMembership(elem, list *exprpb.Expr, elemParen, top bool) error {
	writeElem := func() error { return con.visitMaybeNested(elem, elemParen) }
	writeList := func() error { return con.visitNestedJSONForArray(list) }
	_, elemIsJSONValue := con.jsonTextAccessPath(elem)
	writeForm := func() error {
		if elemIsJSONValue {
			if mw, ok := con.dialect.(dialect.JSONValueMembershipWriter); ok {
				return mw.WriteJSONValueMembership(&con.str, writeElem, writeList)
			}
		}
		// A list of numbers is a native array of its declared type
		// (conformance SPEC.md, "JSON lists", JSON lists of numbers).
		if elemType := con.jsonListElemType(list); isNumberTypeName(elemType) {
			if tw, ok := con.dialect.(dialect.TypedJSONListWriter); ok {
				return con.dialect.WriteArrayMembership(&con.str, writeElem, func() error {
					return tw.WriteJSONListAsTypedList(&con.str, con.jsonValueIsJSONB(list), elemType, writeList)
				})
			}
		}
		return con.writeNestedJSONArrayMembership(list, elem, writeElem, writeList)
	}
	cw, ok := con.dialect.(dialect.JSONListMembershipCoalescer)
	coalesce := ok && cw.CoalesceJSONListMembership()
	if top || (con.jsonListMembershipPropagatesNull() && !coalesce) {
		return writeForm()
	}
	if coalesce {
		// The list may hold a null and not the value, for which the form is
		// NULL and CEL's in false (SPEC.md, "NULL columns").
		inner := writeForm
		writeForm = func() error {
			con.str.WriteString("COALESCE(")
			if err := inner(); err != nil {
				return err
			}
			con.str.WriteString(", FALSE)")
			return nil
		}
	}
	con.str.WriteString("CASE WHEN ")
	if elemIsJSONValue {
		if err := con.writeJSONValueIsNotNull(elem); err != nil {
			return err
		}
		con.str.WriteString(" AND ")
	}
	if err := con.writeJSONListIsNotNull(list); err != nil {
		return err
	}
	con.str.WriteString(" THEN ")
	if err := writeForm(); err != nil {
		return err
	}
	con.str.WriteString(" END")
	return nil
}

// jsonMembershipKind says how in reads a JSON value (jsonDynMembershipKind).
type jsonMembershipKind int

const (
	// jsonMembershipNone: the value is not one of the two below.
	jsonMembershipNone jsonMembershipKind = iota
	// jsonMembershipDyn: a JSON value whose type is dyn, a list or a map.
	jsonMembershipDyn
	// jsonMembershipMap: a value of a map type held in JSON.
	jsonMembershipMap
)

// jsonDynMembershipKind reports how in reads list, on a dialect that
// implements dialect.JSONDynMembershipWriter or is a search-query dialect: a
// JSON value whose type is dyn (a dyn variable declared through
// WithJSONVariables, the iteration variable of a comprehension over a JSON
// list, a JSON column of a row, a key below any of them, an element read at a
// constant list index) may be a list or a map, and a map-typed JSON variable
// or key is a map held in JSON (conformance SPEC.md, "JSON lists",
// Membership in a dyn value).
func (con *converter) jsonDynMembershipKind(list *exprpb.Expr) jsonMembershipKind {
	if _, ok := con.dialect.(dialect.JSONDynMembershipWriter); !ok && !con.searchQuery() {
		return jsonMembershipNone
	}
	typ := con.getType(list)
	dyn := isDynType(typ)
	if !dyn && !isMapType(typ) {
		return jsonMembershipNone
	}
	isJSON := false
	switch {
	case con.isJSONFieldAccess(list), con.isJSONPathIndex(list):
		isJSON = true
	case list.GetIdentExpr() != nil:
		isJSON = con.isJSONVariable(list.GetIdentExpr().GetName())
	default:
		if table, column, ok := con.getTableAndFieldFromSelectChain(list); ok && !con.isJSONVariable(table) {
			isJSON = con.isFieldJSON(table, column) && !con.isFieldArray(table, column)
		}
	}
	switch {
	case !isJSON:
		return jsonMembershipNone
	case dyn:
		return jsonMembershipDyn
	default:
		return jsonMembershipMap
	}
}

// isJSONMapKeyMembershipCall reports whether expr is membership in a map held
// in JSON that the dialect writes as a function call
// (dialect.JSONMapKeyMembershipCall).
func (con *converter) isJSONMapKeyMembershipCall(expr *exprpb.Expr) bool {
	c, ok := con.dialect.(dialect.JSONMapKeyMembershipCall)
	if !ok || !c.JSONMapKeyMembershipIsCall() || callFunction(expr) != operators.In {
		return false
	}
	args := expr.GetCallExpr().GetArgs()
	return len(args) == 2 && !isEmptyListLiteral(args[1]) && con.jsonDynMembershipKind(args[1]) == jsonMembershipMap
}

// writeJSONDynMembership writes elem in list, list a JSON value that
// jsonDynMembershipKind classified as kind, through
// dialect.JSONDynMembershipWriter. Away from the top the list's test is
// COALESCE(..., FALSE) on a dialect.JSONListMembershipCoalescer. A
// search-query dialect has no form.
func (con *converter) writeJSONDynMembership(kind jsonMembershipKind, elem, list *exprpb.Expr, elemParen, top bool) error {
	mw, ok := con.dialect.(dialect.JSONDynMembershipWriter)
	if !ok || con.searchQuery() {
		return fmt.Errorf("%w: membership in a JSON value whose type is dyn or a map on the %s dialect", ErrUnsupportedDialectFeature, con.dialect.Name())
	}
	// A variable, or an iteration variable, is the JSON value itself.
	writeBase, path := func() error { return con.visit(list) }, []string(nil)
	if list.GetIdentExpr() == nil {
		var err error
		if writeBase, path, err = con.jsonArrayPathSteps(list); err != nil {
			return err
		}
		if err := con.validateJSONPathKeys(list, path); err != nil {
			return err
		}
	}
	isJSONB := !con.jsonRootIsPlainJSON(list)
	// A compound value sought is one operand: PostgreSQL's -> binds more
	// tightly than ||, so page->name || 'x' would read page->name, and a
	// value read from JSON would continue the chain: page->tree->>'a' reads
	// page->tree (dialect.JSONAccessRightOperandParenthesizer, for ->).
	keyParen := elemParen || isBinaryOrTernaryOperator(elem) || con.jsonAccessRightOperandNeedsParens("->", elem)
	writeKey := func() error { return con.visitMaybeNested(elem, keyParen) }
	outerKey := con.mayNameJSONEachColumn(elem)
	// A NULL column is CEL's null, in no object: FALSE, not the NULL of
	// some dialects' key tests, away from the top (conformance SPEC.md,
	// "NULL columns").
	nullableKey := !top && con.isNullableColumn(elem)
	writeForm := func() error {
		if kind == jsonMembershipMap {
			return mw.WriteJSONMapKeyMembership(&con.str, isJSONB, writeBase, path, writeKey, outerKey, nullableKey)
		}
		cw, ok := con.dialect.(dialect.JSONListMembershipCoalescer)
		coalesce := !top && ok && cw.CoalesceJSONListMembership()
		// The loop element itself takes its type from the loop where the
		// dialect cannot read it from the value.
		if ident := list.GetIdentExpr(); ident != nil && con.jsonLoopElementRoot(list) != "" {
			if lw, ok := con.dialect.(dialect.JSONLoopElementMembershipWriter); ok {
				return lw.WriteJSONLoopElementMembership(&con.str, ident.GetName(), writeBase, writeKey, coalesce, outerKey)
			}
		}
		return mw.WriteJSONDynMembership(&con.str, isJSONB, writeBase, path, writeKey, coalesce, outerKey, nullableKey)
	}
	// A value sought read from JSON is NULL where its key is missing, where
	// CEL fails: the test is then NULL, not the FALSE of an EXISTS, of
	// COALESCE(..., FALSE) or of -> (conformance SPEC.md, "Missing keys and
	// JSON null"). MySQL's JSON_ARRAY(NULL) would even find a JSON null.
	if _, isJSONRead := con.jsonTextAccessPath(elem); isJSONRead || con.isDynJSONIndex(elem) || con.isJSONComputedIndex(elem) {
		con.str.WriteString("CASE WHEN ")
		if err := con.writeJSONValueIsNotNull(elem); err != nil {
			return err
		}
		con.str.WriteString(" THEN ")
		if err := writeForm(); err != nil {
			return err
		}
		con.str.WriteString(" END")
		return nil
	}
	return writeForm()
}

// writeJSONValueIsNotNull writes <value> IS NOT NULL for a JSON value read as
// text (jsonTextAccessPath), in parentheses where the dialect needs a JSON
// access that is an operand in them.
func (con *converter) writeJSONValueIsNotNull(value *exprpb.Expr) error {
	if err := con.visitMaybeNested(value, con.jsonAccessOperandNeedsParens(value)); err != nil {
		return err
	}
	con.str.WriteString(" IS NOT NULL")
	return nil
}

// writeJSONListIsNotNull writes <list> IS NOT NULL for a list read from a
// JSON key, the list read as JSON as membership and comprehensions read it,
// in parentheses where the dialect needs a JSON access that is an operand in
// them.
func (con *converter) writeJSONListIsNotNull(list *exprpb.Expr) error {
	parens := false
	if p, ok := con.dialect.(dialect.JSONAccessOperandParenthesizer); ok {
		if _, path, err := con.jsonArrayPathSteps(list); err == nil && len(path) > 0 {
			parens = p.ParenthesizeJSONAccessOperand(path, false)
		}
	}
	if parens {
		con.str.WriteString("(")
	}
	if err := con.visitNestedJSONForArray(list); err != nil {
		return err
	}
	if parens {
		con.str.WriteString(")")
	}
	con.str.WriteString(" IS NOT NULL")
	return nil
}

// writeJSONListGuarded writes what write writes, guarded where guard is set
// by CASE WHEN <list> IS NOT NULL THEN ... END, so that it is NULL where list,
// a list read from a JSON key, is missing.
func (con *converter) writeJSONListGuarded(list *exprpb.Expr, guard bool, write func() error) error {
	if !guard {
		return write()
	}
	con.str.WriteString("CASE WHEN ")
	if err := con.writeJSONListIsNotNull(list); err != nil {
		return err
	}
	con.str.WriteString(" THEN ")
	if err := write(); err != nil {
		return err
	}
	con.str.WriteString(" END")
	return nil
}

// isJSONNumberInList reports whether elem, sought in a list of type listType,
// is a JSON value that SQL must convert to a number: its own CEL type is a
// number, or the list's elements are numbers (SPEC.md, "JSON numbers").
func (con *converter) isJSONNumberInList(elem *exprpb.Expr, listType *exprpb.Type) bool {
	if _, ok := con.jsonTextAccessPath(elem); !ok {
		return false
	}
	return isNumericType(con.getType(elem)) || isNumericType(listType.GetListType().GetElemType())
}

// comprehensionForm is how an all(), exists() or exists_one() is written, by
// comprehensionFormOf.
type comprehensionForm struct {
	// guard: the range is a list read from a JSON key, which is NULL where
	// the key is missing, and the comprehension is guarded,
	// CASE WHEN <list> IS NOT NULL THEN ... END.
	guard bool
	// columnGuard: the range is a list column that may be NULL, and the
	// comprehension is guarded, CASE WHEN <column> IS NOT NULL THEN ... END
	// (conformance SPEC.md, "NULL list columns").
	columnGuard bool
	// builtGuard: the range is a map() or filter() of a list that may be
	// NULL, whose subquery gives no rows there, and the comprehension is
	// guarded by the NULL test of that list, CASE WHEN T(r) THEN ... END
	// (conformance SPEC.md, "NULL list columns", "NULL lists in a
	// concatenation").
	builtGuard bool
	// anyOf: the range is a list of JSON objects and the predicate reads a
	// field of the element, which is NULL where the element lacks it, or a
	// list of scalars whose predicate compares the element with a dyn JSON
	// value (comparesElementWithDynValue). exists()
	// is then TRUE IN (SELECT <predicate> FROM <elements>) and all()
	// FALSE NOT IN (...), SQL's own any-of, which is NULL where no element
	// decides and one is NULL, as CEL's fails. exists_one() is
	// (SELECT CASE WHEN COUNT(*) = COUNT(p) THEN COUNT(CASE WHEN p THEN 1 END)
	// = 1 END FROM <elements>), NULL unless p is not NULL on every element.
	anyOf bool
}

// guarded reports whether the form is in a CASE that guards its range.
func (f comprehensionForm) guarded() bool {
	return f.guard || f.columnGuard || f.builtGuard
}

// comprehensionFormOf works out how the comprehension expr, of the type info
// names, is written at the top of a condition or below it. all() is guarded
// and written as an any-of wherever it is; exists() only below the top, since
// at the top EXISTS (... WHERE p), which passes over an element whose p is
// NULL, selects the same rows. exists_one() is guarded below the top only,
// and written as an any-of wherever it is: COUNT(*) ... WHERE p passes over
// an element whose p is NULL, which is wrong at the top too. Other
// comprehensions keep their forms.
func (con *converter) comprehensionFormOf(expr *exprpb.Expr, info *ComprehensionInfo, top bool) comprehensionForm {
	guardHere := !top
	switch info.Type {
	case ComprehensionAll:
		guardHere = true
	case ComprehensionExists:
		if top {
			return comprehensionForm{}
		}
	case ComprehensionExistsOne:
	default:
		return comprehensionForm{}
	}
	comprehension := expr.GetComprehensionExpr()
	iterRange := comprehension.GetIterRange()
	objectUse := usesFieldsOf(comprehension.GetLoopStep(), info.IterVar)
	return comprehensionForm{
		guard:       guardHere && con.isJSONListAccess(iterRange),
		columnGuard: guardHere && con.guardsListColumn(iterRange, false),
		builtGuard:  guardHere && iterRange.GetComprehensionExpr() != nil && con.hasListNullTest(iterRange),
		anyOf: info.Predicate != nil && (usesFieldsOf(info.Predicate, info.IterVar) &&
			con.iterRangeYieldsJSON(iterRange, objectUse) ||
			!objectUse && con.comparesElementWithDynValue(expr)),
	}
}

// comparesElementWithDynValue reports whether the predicate of the
// comprehension expr, over a list of scalars, compares the element by == or
// != with a dyn JSON value: the form for two values that can be null is NULL
// where the value is missing, which EXISTS (... WHERE p) passes over and
// NOT EXISTS (... WHERE NOT (p)) counts as true, and COUNT(*) ... WHERE p
// passes over. Such an exists() below the top, an all() and an exists_one()
// are written as an any-of, as over a list of objects
// (conformance SPEC.md, "Missing keys and JSON null", Elements that lack a
// field). It is called in the scope around the comprehension, and looks at
// the comparisons recorded for it (converter.elementComparisons).
func (con *converter) comparesElementWithDynValue(expr *exprpb.Expr) bool {
	for _, other := range con.elementComparisons[expr.GetId()] {
		if con.isDynJSONValue(other) {
			return true
		}
	}
	return false
}

// writeComprehensionGuarded writes what write writes, guarded as form says:
// by a list read from a JSON key (writeJSONListGuarded), by a list column
// (writeListColumnGuarded) or by the NULL test of the list a map() or
// filter() reads (writeListNullGuarded).
func (con *converter) writeComprehensionGuarded(iterRange *exprpb.Expr, iterVar string, form comprehensionForm, write func() error) error {
	if !form.guarded() {
		return write()
	}
	// The guard reads the range in the scope around the comprehension.
	return con.inOuterScope(iterVar, func(inner func(func() error) error) error {
		body := func() error { return inner(write) }
		if form.columnGuard {
			return con.writeListColumnGuarded(iterRange, body)
		}
		if form.builtGuard {
			return con.writeListNullGuarded(iterRange, body)
		}
		return con.writeJSONListGuarded(iterRange, form.guard, body)
	})
}

// writeComprehensionAnyOf writes <prefix> (SELECT <predicate> FROM <source>),
// TRUE IN for exists() and FALSE NOT IN for all(). The predicate is a value
// in a select list, below the top of the condition. Where compare is set and
// the dialect asks for it (dialect.AnyOfComparisonWriter), the form is
// written (<form>) = TRUE.
func (con *converter) writeComprehensionAnyOf(prefix string, iterRange *exprpb.Expr, info *ComprehensionInfo, compare bool) error {
	if cw, ok := con.dialect.(dialect.AnyOfComparisonWriter); compare && ok && cw.CompareAnyOfSubquery() {
		con.str.WriteString("(")
		defer con.str.WriteString(") = TRUE")
	}
	con.str.WriteString(prefix)
	con.str.WriteString(" (SELECT ")
	if err := con.visitCondition(info.Predicate); err != nil {
		return err
	}
	con.str.WriteString(" FROM ")
	if err := con.writeComprehensionSource(iterRange, info.IterVar); err != nil {
		return err
	}
	con.str.WriteString(")")
	return nil
}

// notOperandIsCase reports whether the operand of ! is written, below the
// top of the condition, as a CASE or an any-of that NOT must take in
// parentheses: a membership of a JSON value in an empty list, or an all() or
// exists() that comprehensionFormOf guards or writes as an any-of.
func (con *converter) notOperandIsCase(expr *exprpb.Expr) bool {
	if _, ok := con.foldedJSONValueIn[expr.GetId()]; ok && isBoolLiteral(expr) {
		return true
	}
	if con.isGuardedJSONHas(expr) {
		return true
	}
	if expr.GetComprehensionExpr() == nil {
		return false
	}
	info, err := con.identifyComprehension(expr)
	if err != nil {
		return false
	}
	if _, ok := con.higherOrderWriter(); ok {
		return higherOrderNotOperandIsCase(info)
	}
	form := con.comprehensionFormOf(expr, info, false)
	// exists_one()'s any-of is a scalar subquery, in parentheses already.
	return form.guarded() || (form.anyOf && info.Type != ComprehensionExistsOne)
}

// existsOneIsBareComparison reports whether expr is an exists_one() written,
// as an operand below the top of the condition, as a bare comparison,
// <count> = 1, rather than in a CASE or as a scalar subquery: on a dialect
// that writes comprehensions as higher-order functions, every exists_one()
// that is not counted only where its predicate is not NULL (Spark has no list
// guard since conformance suite v0.20.0); elsewhere one that is neither
// guarded nor an any-of.
func (con *converter) existsOneIsBareComparison(expr *exprpb.Expr) bool {
	if expr.GetComprehensionExpr() == nil {
		return false
	}
	info, err := con.identifyComprehension(expr)
	if err != nil || info.Type != ComprehensionExistsOne {
		return false
	}
	form := con.comprehensionFormOf(expr, info, false)
	if _, ok := con.higherOrderWriter(); ok {
		return !form.anyOf
	}
	return !form.guarded() && !form.anyOf
}

// writeFoldedJSONValueIn writes, below the top of the condition, the literal
// false that foldEmptyLists put in place of elem in [], elem a JSON value
// that may be missing: CASE WHEN <elem> IS NOT NULL THEN FALSE END, NULL where
// CEL fails on elem. A dyn elem may be JSON null, for which null in [] is
// false, and is tested for it first, as in is.
func (con *converter) writeFoldedJSONValueIn(elem *exprpb.Expr) error {
	if _, ok := con.dialect.(dialect.JSONNullTestWriter); ok && con.isDynJSONValue(elem) {
		return con.writeJSONNullTested(elem, "FALSE", func() error { return con.writeFoldedJSONValueGuard(elem) })
	}
	return con.writeFoldedJSONValueGuard(elem)
}

// writeFoldedJSONValueGuard writes CASE WHEN <elem> IS NOT NULL THEN FALSE END.
func (con *converter) writeFoldedJSONValueGuard(elem *exprpb.Expr) error {
	con.str.WriteString("CASE WHEN ")
	if err := con.writeJSONValueIsNotNull(elem); err != nil {
		return err
	}
	con.str.WriteString(" THEN FALSE END")
	return nil
}

// isGuardedJSONHas reports whether expr is a has() of a key of a JSON value
// that, away from the top, is written as a CASE: in the guard of
// writeJSONHasGuarded on a dialect.JSONObjectTestWriter, or, after a list
// index, in the guard the dialect's form makes itself (MySQL, Spark).
func (con *converter) isGuardedJSONHas(expr *exprpb.Expr) bool {
	sel := expr.GetSelectExpr()
	if sel == nil || !sel.GetTestOnly() || con.searchQuery() {
		return false
	}
	if !con.isDirectJSONFieldAccess(sel.GetOperand(), sel.GetField()) && !con.hasJSONFieldInChain(expr) {
		return false
	}
	if _, ok := con.dialect.(dialect.JSONObjectTestWriter); ok {
		return true
	}
	return con.chainHasJSONPathIndex(expr)
}
