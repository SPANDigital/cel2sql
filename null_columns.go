package cel2sql

import (
	"cel.dev/cel-go/common/operators"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// This file holds the rules for a column that is NULL (conformance SPEC.md,
// "NULL columns", "NULL list columns" and "Comparisons with true and false").
//
// A NULL column is CEL's null, and so is an element of a list of scalars that
// is NULL: null == "a" is false, null != "a" true and null in ["a"] false.
// SQL's =, != and IN give NULL for a NULL operand. At the top of a condition
// (converter.nextAtTop) FALSE and NULL select the same rows, so == of a
// column and a literal or parameter, and in, keep their plain forms there;
// != gives NULL where CEL gives true, and == of two columns or elements NULL
// where CEL's null == null is true, and each is written null-safe wherever it
// is.

// isNullableColumn reports whether expr is a value whose NULL is CEL's null:
// a column, which is a variable of the environment or a field of a row-typed
// variable that is not JSON (product.name), or the iteration variable of a
// comprehension over a list of scalars (an element). A JSON value, a list, a
// map or a row is not one, nor is any other expression, which is NULL only
// where CEL fails.
func (con *converter) isNullableColumn(expr *exprpb.Expr) bool {
	typ := con.getType(expr)
	if typ == nil || isListType(typ) || typ.GetMapType() != nil || typ.GetMessageType() != "" ||
		typ.GetNull() != 0 || typ.GetType() != nil {
		return false
	}
	switch e := expr.GetExprKind().(type) {
	case *exprpb.Expr_IdentExpr:
		name := e.IdentExpr.GetName()
		if con.iterVars[name] {
			// An element of a list of scalars; the elements of a list of
			// objects, whose fields are read, are JSON values.
			return !con.objectIterVars[name]
		}
		return !isDynType(typ) && !con.jsonVars[name]
	case *exprpb.Expr_SelectExpr:
		sel := e.SelectExpr
		if sel.GetTestOnly() || isDynType(typ) {
			return false
		}
		operand := sel.GetOperand()
		ident := operand.GetIdentExpr()
		if ident == nil || con.iterVars[ident.GetName()] || con.shouldUseJSONPath(operand, sel.GetField()) {
			return false
		}
		rowType := con.getType(operand).GetMessageType()
		if rowType == "" {
			return false
		}
		// Without a schema the field's checked type, a scalar, says it is a
		// column; a schema may say it is held in JSON.
		s, ok := con.schemas[rowType]
		if !ok {
			return true
		}
		field, found := s.FindField(sel.GetField())
		return !found || (!field.IsJSON && !field.IsJSONB && !field.Repeated && !isJSONSQLType(field.Type))
	}
	return false
}

// isNullSafeOperand reports whether expr, an operand of == or != whose other
// operand is a nullable column, makes the comparison one that must be
// null-safe: a literal other than null and a boolean (each of which has
// forms of its own), which a parameterized conversion binds, or another
// nullable column.
func (con *converter) isNullSafeOperand(expr *exprpb.Expr) bool {
	if c := expr.GetConstExpr(); c != nil {
		return !isNullLiteral(expr) && !isBoolLiteral(expr)
	}
	return con.isNullableColumn(expr)
}

// isNullSafeComparison reports whether ==, != or in with the operands lhs and
// rhs compares a nullable column with a literal, a parameter or another
// nullable column (conformance SPEC.md, "NULL columns").
//
// On a dialect that writes comprehensions as higher-order functions (Spark),
// an element compared with any other expression is null-safe too: exists()
// is NULL where the predicate is NULL on an element and true on none, so with
// x = concat(y, '!') a NULL element makes it NULL where CEL's is false
// (conformance SPEC.md, "Comprehensions on Spark").
func (con *converter) isNullSafeComparison(lhs, rhs *exprpb.Expr) bool {
	// An element that is itself a list is compared the same way.
	if (con.isHigherOrderElement(lhs) && con.isHigherOrderElementComparison(lhs, rhs)) ||
		(con.isHigherOrderElement(rhs) && con.isHigherOrderElementComparison(rhs, lhs)) {
		return true
	}
	switch {
	case con.isNullableColumn(lhs):
		return con.isNullSafeOperand(rhs) || con.isHigherOrderElementComparison(lhs, rhs)
	case con.isNullableColumn(rhs):
		return con.isNullSafeOperand(lhs) || con.isHigherOrderElementComparison(rhs, lhs)
	}
	return false
}

// isTwoNullableColumns reports whether lhs and rhs are both values whose
// NULL is CEL's null: two columns, a column and an element, or two elements.
// Their == is null-safe at the top of the condition too, where the plain
// x = y misses the row on which both are NULL and CEL's null == null is true
// (conformance SPEC.md, "NULL columns").
func (con *converter) isTwoNullableColumns(lhs, rhs *exprpb.Expr) bool {
	return con.isNullableColumn(lhs) && con.isNullableColumn(rhs)
}

// isHigherOrderElementComparison reports, on a dialect that writes
// comprehensions as higher-order functions, whether elem is the element of a
// comprehension over a list of scalars and other is an expression that is
// neither null nor a boolean literal, each of which has forms of its own.
func (con *converter) isHigherOrderElementComparison(elem, other *exprpb.Expr) bool {
	if _, ok := con.higherOrderWriter(); !ok {
		return false
	}
	ident := elem.GetIdentExpr()
	if ident == nil || !con.iterVars[ident.GetName()] {
		return false
	}
	return !isNullLiteral(other) && !isBoolLiteral(other)
}

// writeNullSafeComparison writes x == v (negate false) or x != v (negate
// true), x or v a nullable column, so that a NULL column compares as CEL's
// null: through dialect.NullSafeComparisonWriter (x IS DISTINCT FROM v,
// NOT (x <=> v), x IS NOT v). It reports false where the dialect has no
// null-safe comparison, and the plain operators are written.
//
// On a search-query dialect x != v is NOT x = v, a must_not query that
// selects a document with no x, as CEL's null != v is true. x == v is plain,
// except in a conditional, which runs as a script, where x = v is NULL for a
// missing x: there it is x IS NOT NULL AND x = v.
func (con *converter) writeNullSafeComparison(fun string, lhs, rhs *exprpb.Expr, lhsParen, rhsParen bool) (bool, error) {
	writeLHS := func() error { return con.visitMaybeNested(lhs, lhsParen) }
	writeRHS := func() error { return con.visitMaybeNested(rhs, rhsParen) }
	if con.searchQuery() {
		switch {
		case fun == operators.NotEquals:
			con.str.WriteString("NOT ")
		case con.searchValueDepth > 1:
			// Inside a conditional (writeCallBinary has counted the
			// comparison itself).
			for _, operand := range []*exprpb.Expr{lhs, rhs} {
				if con.isNullableColumn(operand) {
					if err := con.visit(operand); err != nil {
						return true, err
					}
					con.str.WriteString(" IS NOT NULL AND ")
				}
			}
		default:
			return false, nil
		}
		if err := writeLHS(); err != nil {
			return true, err
		}
		con.str.WriteString(" = ")
		return true, writeRHS()
	}
	nw, ok := con.dialect.(dialect.NullSafeComparisonWriter)
	if !ok {
		return false, nil
	}
	// An element compared with an operand whose NULL may be CEL's error is
	// compared only where the operand's failure test is TRUE (null_safe_elements.go).
	var other *exprpb.Expr
	otherParen := rhsParen
	switch {
	case con.isHigherOrderElement(lhs) && !con.isHigherOrderElement(rhs):
		other = rhs
	case con.isHigherOrderElement(rhs) && !con.isHigherOrderElement(lhs):
		other, otherParen = lhs, lhsParen
	}
	if other == nil || isNullLiteral(other) || isBoolLiteral(other) || !con.hasFailureTest(other) {
		return true, nw.WriteNullSafeComparison(&con.str, fun == operators.NotEquals, writeLHS, writeRHS)
	}
	con.str.WriteString("CASE WHEN ")
	if err := con.writeFailureTest(other, otherParen); err != nil {
		return true, err
	}
	con.str.WriteString(" THEN ")
	if err := nw.WriteNullSafeComparison(&con.str, fun == operators.NotEquals, writeLHS, writeRHS); err != nil {
		return true, err
	}
	con.str.WriteString(" END")
	return true, nil
}

// writeNullSafeMembership writes x in <list>, x a nullable column and the
// list a literal, below the top of the condition: CASE WHEN x IS NULL THEN
// FALSE ELSE <membership> END, since = ANY, IN (SELECT ...) and IN UNNEST are
// NULL for a NULL x, where CEL's null in [...] is false. A dialect whose
// membership is already false for a NULL x
// (dialect.NullSafeArrayMembershipDialect: MySQL's JSON_OVERLAPS) is written
// as it is.
func (con *converter) writeNullSafeMembership(elem *exprpb.Expr, writeMembership func() error) error {
	if d, ok := con.dialect.(dialect.NullSafeArrayMembershipDialect); ok && d.ArrayMembershipIsNullSafe() {
		return writeMembership()
	}
	con.str.WriteString("CASE WHEN ")
	if err := con.visit(elem); err != nil {
		return err
	}
	con.str.WriteString(" IS NULL THEN FALSE ELSE ")
	if err := writeMembership(); err != nil {
		return err
	}
	con.str.WriteString(" END")
	return nil
}

// writeBoolLiteralComparison writes e == b or e != b, b a boolean literal and
// e a boolean expression that is not a column. Such an e is NULL only where
// CEL fails, and IS gives a value for NULL: e IS NOT TRUE and NOT (e IS FALSE)
// are true there. So e != b is (e) != B wherever it is, and e == b (e) = B
// below the top of the condition; at the top e IS B selects the same rows,
// and the converter keeps it. On a search-query dialect the literal is in
// lower case. It reports false where the comparison keeps its IS form
// (conformance SPEC.md, "Comparisons with true and false").
func (con *converter) writeBoolLiteralComparison(fun string, lhs, rhs *exprpb.Expr, top bool) (bool, error) {
	if !isBoolLiteral(rhs) || isBoolLiteral(lhs) || con.isBooleanField(lhs) {
		return false, nil
	}
	// A dyn value read from JSON, which may be JSON null or missing, is not
	// covered, and keeps its form.
	if _, isJSONValue := con.jsonTextAccessPath(lhs); isJSONValue {
		return false, nil
	}
	if fun == operators.Equals && top {
		return false, nil
	}
	con.str.WriteString("(")
	con.nextIsWhole = true
	if err := con.visit(lhs); err != nil {
		return true, err
	}
	con.str.WriteString(")")
	if fun == operators.NotEquals {
		con.str.WriteString(" != ")
	} else {
		con.str.WriteString(" = ")
	}
	value := rhs.GetConstExpr().GetBoolValue()
	switch {
	case con.searchQuery() && value:
		con.str.WriteString("true")
	case con.searchQuery():
		con.str.WriteString("false")
	case value:
		con.str.WriteString("TRUE")
	default:
		con.str.WriteString("FALSE")
	}
	return true, nil
}

// isListColumn reports whether expr is a column of a list type: a variable of
// the environment declared as a list, not JSON. A NULL one is CEL's null, on
// which every operation fails (conformance SPEC.md, "NULL list columns").
func (con *converter) isListColumn(expr *exprpb.Expr) bool {
	ident := expr.GetIdentExpr()
	if ident == nil || con.iterVars[ident.GetName()] || con.jsonVars[ident.GetName()] {
		return false
	}
	return isListType(con.getType(expr))
}

// listColumnsMayBeNull reports whether a list column may be NULL on the
// dialect (dialect.NonNullListColumnsDialect).
func (con *converter) listColumnsMayBeNull() bool {
	d, ok := con.dialect.(dialect.NonNullListColumnsDialect)
	return !ok || !d.ListColumnsAreNeverNull()
}

// guardsListColumn reports whether a comprehension or a membership over
// iterRange is guarded, CASE WHEN <column> IS NOT NULL THEN ... END, as
// iterRange is a list column that may be NULL. membership says the guard is
// for a membership test, which is not guarded on a dialect whose membership
// is NULL for a NULL list already (dialect.ListMembershipNullPropagator).
//
// The rule covers every list that may be NULL, whatever declares it: a list
// variable, a native repeated field of a row-typed variable (product.sizes),
// guarded as a list column is, and a repeated JSON field (product.notes),
// guarded on every dialect, BigQuery included, and for membership on a
// dialect whose membership in a JSON array is not NULL for a NULL one
// (conformance SPEC.md, "NULL list columns").
func (con *converter) guardsListColumn(iterRange *exprpb.Expr, membership bool) bool {
	if con.isJSONArrayField(iterRange) && isListType(con.getType(iterRange)) {
		if membership {
			p, ok := con.dialect.(dialect.JSONListMembershipNullPropagator)
			return !ok || !p.JSONListMembershipPropagatesNull()
		}
		return true
	}
	if !con.isListColumn(iterRange) && !con.isNativeListField(iterRange) || !con.listColumnsMayBeNull() {
		return false
	}
	if membership {
		p, ok := con.dialect.(dialect.ListMembershipNullPropagator)
		return !ok || !p.ListMembershipPropagatesNull()
	}
	return true
}

// isNativeListField reports whether expr is a repeated field of a row-typed
// variable that is not held in JSON, such as product.sizes, a TEXT[] column
// on PostgreSQL. A NULL one is CEL's null, as a NULL list column is.
func (con *converter) isNativeListField(expr *exprpb.Expr) bool {
	sel := expr.GetSelectExpr()
	if sel == nil || sel.GetTestOnly() || !isListType(con.getType(expr)) {
		return false
	}
	ident := sel.GetOperand().GetIdentExpr()
	if ident == nil || con.iterVars[ident.GetName()] || con.jsonVars[ident.GetName()] {
		return false
	}
	rowType := con.getType(sel.GetOperand()).GetMessageType()
	if rowType == "" {
		return false
	}
	s, ok := con.schemas[rowType]
	if !ok {
		return false
	}
	field, found := s.FindField(sel.GetField())
	return found && field.Repeated && !field.IsJSON && !field.IsJSONB && !isJSONSQLType(field.Type)
}

// writeListColumnGuarded writes what write writes, in
// CASE WHEN <column> IS NOT NULL THEN ... END, so that it is NULL where the
// list is.
func (con *converter) writeListColumnGuarded(column *exprpb.Expr, write func() error) error {
	con.str.WriteString("CASE WHEN ")
	if err := con.visit(column); err != nil {
		return err
	}
	con.str.WriteString(" IS NOT NULL THEN ")
	if err := write(); err != nil {
		return err
	}
	con.str.WriteString(" END")
	return nil
}
