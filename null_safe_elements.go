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

// hasFailureTest reports whether e has a failure test. Its answer for each
// conditional is kept, so that a chain of conditionals is looked at once.
func (con *converter) hasFailureTest(e *exprpb.Expr) bool {
	switch kind := e.GetExprKind().(type) {
	case *exprpb.Expr_ConstExpr, *exprpb.Expr_IdentExpr:
		return false
	case *exprpb.Expr_SelectExpr:
		sel := kind.SelectExpr
		ident := sel.GetOperand().GetIdentExpr()
		return sel.GetTestOnly() || ident == nil || con.iterVars[ident.GetName()] ||
			con.getType(sel.GetOperand()).GetMessageType() == ""
	case *exprpb.Expr_CallExpr:
		call := kind.CallExpr
		if call.GetFunction() != operators.Conditional || len(call.GetArgs()) != 3 {
			return true
		}
		if has, ok := con.failureTests[e.GetId()]; ok {
			return has
		}
		if con.failureTests == nil {
			con.failureTests = map[int64]bool{}
		}
		// A conditional always has a test: its condition's NULL is CEL's
		// error.
		con.failureTests[e.GetId()] = true
		return true
	}
	return true
}

// writeFailureTest writes F(e), for an e that hasFailureTest. e is written
// as writeE writes it in the comparison.
func (con *converter) writeFailureTest(e *exprpb.Expr, writeE func() error) error {
	call := e.GetCallExpr()
	if call == nil || call.GetFunction() != operators.Conditional || len(call.GetArgs()) != 3 {
		if err := writeE(); err != nil {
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
		paren := isBinaryOrTernaryOperator(c)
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
		return con.writeFailureTest(branch, func() error {
			return con.visitMaybeNested(branch, isComplexOperatorWithRespectTo(operators.Equals, branch))
		})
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
