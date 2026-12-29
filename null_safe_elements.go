package cel2sql

import (
	"cel.dev/cel-go/common/operators"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
)

// The failure test F(e) of an operand compared with an element on a dialect
// that writes comprehensions as higher-order functions (conformance SPEC.md,
// "Comprehensions on Spark", The other operand). x <=> e gives a value where
// e is NULL because CEL fails on it, so the comparison is
// CASE WHEN F(e) THEN x <=> e END, F(e) being TRUE where CEL evaluates e and
// NULL where it fails. It is defined by the form of e:
//
//   - a literal, a parameter, a variable of the environment, a field of a
//     row-typed variable or an element: no test;
//   - a field of an element that is a row, r.name over a list of rows:
//     r IS NOT NULL;
//   - a conditional c ? a : b: c IS NOT NULL when neither branch has a test,
//     otherwise CASE c WHEN TRUE THEN F(a) WHEN FALSE THEN F(b) END, with
//     TRUE for a branch that has none;
//   - anything else: e IS NOT NULL.

// isHigherOrderElement reports, on a dialect that writes comprehensions as
// higher-order functions, whether expr is the iteration variable of a
// comprehension around it over a list of scalars or of lists: an element.
func (con *converter) isHigherOrderElement(expr *exprpb.Expr) bool {
	if _, ok := con.higherOrderWriter(); !ok {
		return false
	}
	ident := expr.GetIdentExpr()
	return ident != nil && con.iterVars[ident.GetName()] && !con.objectIterVars[ident.GetName()]
}

// hasFailureTest reports whether e has a failure test. It looks at e's own
// node only: a conditional always has one, its condition's NULL being CEL's
// error, so nothing below is searched.
func (con *converter) hasFailureTest(e *exprpb.Expr) bool {
	switch kind := e.GetExprKind().(type) {
	case *exprpb.Expr_ConstExpr, *exprpb.Expr_IdentExpr:
		return false
	case *exprpb.Expr_SelectExpr:
		// A field of a row-typed variable, or of an element that is a row
		// of a native list, is a column. A field of an element read from
		// JSON is a field of a JSON value.
		sel := kind.SelectExpr
		ident := sel.GetOperand().GetIdentExpr()
		if sel.GetTestOnly() || ident == nil || con.getType(sel.GetOperand()).GetMessageType() == "" {
			return true
		}
		// A field of an element that is a row fails on a null row; a field
		// of a row-typed variable is a column.
		return con.iterVars[ident.GetName()]
	}
	return true
}

// rowElementOfField returns the element whose field e is, where e is a field
// of an element that is a row of a native list (r.name over a list of rows),
// and nil otherwise. Its failure test is r IS NOT NULL: CEL fails on a field
// of a null row, and a NULL field of a row that is present is CEL's null
// (conformance SPEC.md, "Comprehensions on Spark").
func (con *converter) rowElementOfField(e *exprpb.Expr) *exprpb.Expr {
	sel := e.GetSelectExpr()
	if sel == nil || sel.GetTestOnly() {
		return nil
	}
	operand := sel.GetOperand()
	ident := operand.GetIdentExpr()
	if ident == nil || con.getType(operand).GetMessageType() == "" {
		return nil
	}
	name := ident.GetName()
	if !con.iterVars[name] || con.jsonIterVars[name] || con.shouldUseJSONPath(operand, sel.GetField()) {
		return nil
	}
	return operand
}

// bindsLooserThanIsNull reports whether e, written before IS NOT NULL, needs
// parentheses: a call whose value is a boolean, such as NOT, a comparison,
// AND, OR or a predicate written as an infix operator (LIKE), which binds
// more loosely than IS NOT NULL; NOT active IS NOT NULL is
// NOT (active IS NOT NULL). Arithmetic, a concatenation and a function call
// whose value is not a boolean bind more tightly, and need none.
func (con *converter) bindsLooserThanIsNull(e *exprpb.Expr) bool {
	return e.GetCallExpr() != nil && con.getType(e).GetPrimitive() == exprpb.Type_BOOL
}

// writeFailureTest writes F(e), for an e that hasFailureTest. e is written
// as in the comparison, in parentheses where paren says so, and also where
// its SQL may bind more loosely than IS NOT NULL (bindsLooserThanIsNull).
func (con *converter) writeFailureTest(e *exprpb.Expr, paren bool) error {
	con.failureTests++
	if row := con.rowElementOfField(e); row != nil {
		if err := con.visit(row); err != nil {
			return err
		}
		con.str.WriteString(" IS NOT NULL")
		return nil
	}
	call := e.GetCallExpr()
	if call == nil || call.GetFunction() != operators.Conditional || len(call.GetArgs()) != 3 {
		if err := con.visitMaybeNested(e, paren || con.bindsLooserThanIsNull(e)); err != nil {
			return err
		}
		con.str.WriteString(" IS NOT NULL")
		return nil
	}
	// The conditional is not visited here, so it counts toward the depth
	// limit, as visiting it would.
	con.depth++
	defer func() { con.depth-- }()
	if err := con.checkLimits(); err != nil {
		return err
	}
	args := call.GetArgs()
	c, a, b := args[0], args[1], args[2]
	aTest, bTest := con.hasFailureTest(a), con.hasFailureTest(b)
	if !aTest && !bTest {
		// Any operator, NOT included, binds more loosely than IS NOT NULL.
		paren := c.GetCallExpr() != nil
		if paren {
			con.str.WriteString("(")
			con.nextIsWhole = true
		}
		if err := con.visitPredicate(c); err != nil {
			return err
		}
		if paren {
			con.str.WriteString(")")
		}
		con.str.WriteString(" IS NOT NULL")
		return nil
	}
	writeBranch := func(branch *exprpb.Expr, test bool) error {
		if !test {
			con.str.WriteString("TRUE")
			return nil
		}
		return con.writeFailureTest(branch, isComplexOperatorWithRespectTo(operators.Equals, branch))
	}
	con.str.WriteString("CASE ")
	if err := con.visitPredicate(c); err != nil {
		return err
	}
	con.str.WriteString(" WHEN TRUE THEN ")
	if err := writeBranch(a, aTest); err != nil {
		return err
	}
	con.str.WriteString(" WHEN FALSE THEN ")
	if err := writeBranch(b, bTest); err != nil {
		return err
	}
	con.str.WriteString(" END")
	return nil
}
