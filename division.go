package cel2sql

import (
	"fmt"
	"strings"

	"cel.dev/cel-go/common/operators"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// Integer division and modulo (conformance SPEC.md, "Integer division").
//
// CEL's / of two ints truncates toward zero and its % takes the sign of the
// dividend. Each dialect has a form that does both (dialect.IntegerDivisionDialect,
// dialect.ModuloOperatorDialect). CEL fails on a zero divisor: a literal 0
// fails conversion, and any other divisor that is not an int literal is
// written NULLIF(d, 0), which is NULL where CEL fails on every engine.
//
// A JSON int, a value CEL types as int read from JSON text, is cast to the
// dialect's integer type as an operand of / or %, and anywhere in the
// argument of timestamp(), at any depth of the arithmetic that forms it
// (SPEC.md, "JSON numbers"). converter.jsonIntCast is set while such an
// operand or argument is written, and cleared by any call that is not
// arithmetic.

// isIntDivision reports whether expr, a call to / or %, divides two ints.
func (con *converter) isIntDivision(expr *exprpb.Expr) bool {
	typ := con.getType(expr)
	return typ.GetPrimitive() == exprpb.Type_INT64 || typ.GetPrimitive() == exprpb.Type_UINT64
}

// intDivisorLiteral reports whether expr is an int or uint literal, and whether it
// is zero.
func intDivisorLiteral(expr *exprpb.Expr) (isLiteral, isZero bool) {
	c := expr.GetConstExpr()
	if c == nil {
		return false, false
	}
	switch v := c.GetConstantKind().(type) {
	case *exprpb.Constant_Int64Value:
		return true, v.Int64Value == 0
	case *exprpb.Constant_Uint64Value:
		return true, v.Uint64Value == 0
	}
	return false, false
}

// checkIntDivisor fails for a divisor that is the literal 0, on which CEL
// fails on every row.
func checkIntDivisor(fun string, divisor *exprpb.Expr) error {
	if _, zero := intDivisorLiteral(divisor); zero {
		op := "/"
		if fun == operators.Modulo {
			op = "%"
		}
		return fmt.Errorf("%w: integer %s by the literal 0 always fails", ErrInvalidArguments, op)
	}
	return nil
}

// enterJSONIntCast sets converter.jsonIntCast to on, and returns the function
// that restores it.
func (con *converter) enterJSONIntCast(on bool) func() {
	saved := con.jsonIntCast
	con.jsonIntCast = on
	return func() { con.jsonIntCast = saved }
}

// isJSONIntAccess reports whether expr is a JSON value that CEL types as int,
// read as text.
func (con *converter) isJSONIntAccess(expr *exprpb.Expr) bool {
	if _, ok := con.jsonTextAccessPath(expr); !ok && !con.isJSONListIndex(expr) {
		return false
	}
	typ := con.getType(expr)
	return typ.GetPrimitive() == exprpb.Type_INT64 || typ.GetPrimitive() == exprpb.Type_UINT64
}

// writeJSONInt writes the JSON int expr cast to the dialect's integer type:
// CAST(x->>'k' AS BIGINT), and for a uint the dialect's unsigned type where it
// has one (UNSIGNED on MySQL, UBIGINT on DuckDB), so that a value above the
// largest signed integer keeps its sign. A cast is one term and takes no
// parentheses. On a search-query dialect the value is a long already, and
// keeps the numeric form of writeJSONNumber.
func (con *converter) writeJSONInt(fun string, expr *exprpb.Expr) error {
	if con.isJSONUintAccess(expr) {
		if uw, ok := con.dialect.(dialect.JSONUintDialect); ok {
			return con.writeJSONUint(uw, expr)
		}
	}
	if con.searchQuery() {
		return con.writeJSONNumeric(fun, expr)
	}
	typeName := "int"
	if con.getType(expr).GetPrimitive() == exprpb.Type_UINT64 {
		typeName = "uint"
	}
	con.str.WriteString("CAST(")
	if err := con.visit(expr); err != nil {
		return err
	}
	con.str.WriteString(" AS ")
	con.dialect.WriteTypeName(&con.str, typeName)
	con.str.WriteString(")")
	return nil
}

// enterIntDivisionOperand sets converter.intDivisionOperand to on, and
// returns the function that restores it.
func (con *converter) enterIntDivisionOperand(on bool) func() {
	saved := con.intDivisionOperand
	con.intDivisionOperand = on
	return func() { con.intDivisionOperand = saved }
}

// enterIntModuloOperand sets converter.intModuloOperand to on, and returns
// the function that restores it.
func (con *converter) enterIntModuloOperand(on bool) func() {
	saved := con.intModuloOperand
	con.intModuloOperand = on
	return func() { con.intModuloOperand = saved }
}

// castsIntDivisionOperand reports whether expr, a call at any depth of the
// arithmetic of an operand of / between ints, is cast to the dialect's
// integer type (dialect.IntegerDivisionOperandCaster).
func (con *converter) castsIntDivisionOperand(expr *exprpb.Expr) bool {
	d, ok := con.dialect.(dialect.IntegerDivisionOperandCaster)
	if !ok {
		return false
	}
	switch {
	case isTimestampAccessor(expr) && con.isDurationAccessor(expr):
		return d.CastsIntegerDivisionOperand(dialect.IntOperandDurationAccessor)
	case con.intModuloOperand:
		return false
	case isTimestampAccessor(expr):
		return d.CastsIntegerDivisionOperand(dialect.IntOperandAccessor)
	case callFunction(expr) == operators.Modulo && con.isIntDivision(expr):
		return d.CastsIntegerDivisionOperand(dialect.IntOperandModulo)
	}
	return false
}

// isDurationAccessor reports whether expr, a timestamp accessor, reads a CEL
// duration.
func (con *converter) isDurationAccessor(expr *exprpb.Expr) bool {
	c := expr.GetCallExpr()
	target := c.GetTarget()
	if target == nil && len(c.GetArgs()) > 0 {
		target = c.GetArgs()[0]
	}
	return target != nil && con.getType(target).GetWellKnown() == exprpb.Type_DURATION
}

// writeIntegerCastCall writes the call expr, which castsIntDivisionOperand
// accepts, cast to the dialect's integer type, so that the division
// truncates: PostgreSQL's EXTRACT is a numeric, and EXTRACT(YEAR FROM x) / 100
// is 20.24 for 2024; SQLite's MOD() is a REAL.
func (con *converter) writeIntegerCastCall(expr *exprpb.Expr) error {
	defer con.enterIntDivisionOperand(false)()
	con.str.WriteString("CAST(")
	if err := con.visitCall(expr); err != nil {
		return err
	}
	con.str.WriteString(" AS ")
	con.dialect.WriteTypeName(&con.str, "int")
	con.str.WriteString(")")
	return nil
}

// isJSONUintAccess reports whether expr is a JSON value that CEL types as
// uint, read as text: a value of a map<string,uint> variable.
func (con *converter) isJSONUintAccess(expr *exprpb.Expr) bool {
	if _, ok := con.jsonTextAccessPath(expr); !ok {
		return false
	}
	return con.getType(expr).GetPrimitive() == exprpb.Type_UINT64
}

// writeJSONUint writes the JSON uint expr cast to the dialect's exact type,
// CAST(x->>'k' AS NUMERIC), wherever it is (conformance SPEC.md, "JSON
// uints"). A cast is one term and takes no parentheses.
func (con *converter) writeJSONUint(uw dialect.JSONUintDialect, expr *exprpb.Expr) error {
	var typeName strings.Builder
	if err := uw.WriteJSONUintType(&typeName); err != nil {
		return err
	}
	con.str.WriteString("CAST(")
	if err := con.visit(expr); err != nil {
		return err
	}
	con.str.WriteString(" AS ")
	con.str.WriteString(typeName.String())
	con.str.WriteString(")")
	return nil
}

// hasJSONUintOperand reports whether expr, an operand of / between uints, is
// or holds in its arithmetic or the branches of a conditional a JSON uint,
// whose division has its own form (dialect.JSONUintDialect).
func (con *converter) hasJSONUintOperand(expr *exprpb.Expr) bool {
	if con.isJSONUintAccess(expr) {
		return true
	}
	c := expr.GetCallExpr()
	if c == nil {
		return false
	}
	args := c.GetArgs()
	switch fun := c.GetFunction(); {
	case isArithmeticOperator(fun):
	case fun == operators.Conditional && len(args) == 3:
		args = args[1:]
	default:
		return false
	}
	for _, arg := range args {
		if con.hasJSONUintOperand(arg) {
			return true
		}
	}
	return false
}

// writeIntDivisionOperand writes an operand of / or % between ints. As an
// operand of an infix operator it is in parentheses if paren says so, and an
// accessor that is not one SQL term is in parentheses too (visitOperand):
// EXTRACT(MONTH FROM x) - 1 / 2 would divide the 1. As a function argument
// (argument set) it needs none. A JSON value is cast or converted to a number
// instead, and needs none either.
func (con *converter) writeIntDivisionOperand(fun string, operand, other *exprpb.Expr, paren, argument bool) error {
	if con.isJSONIntAccess(operand) {
		return con.writeJSONInt(fun, operand)
	}
	if con.isJSONNumberOperand(fun, operand, other) {
		return con.writeJSONNumber(fun, operand)
	}
	if argument {
		return con.visit(operand)
	}
	return con.visitOperand(fun, operand, paren)
}

// writeIntDivisor writes the divisor of / or % between ints: an int literal
// as it stands, in parentheses if paren says so, and anything else as
// NULLIF(d, 0), with d an argument.
func (con *converter) writeIntDivisor(fun string, divisor, dividend *exprpb.Expr, paren bool) error {
	if isLiteral, _ := intDivisorLiteral(divisor); isLiteral {
		return con.visitMaybeNested(divisor, paren)
	}
	con.str.WriteString("NULLIF(")
	if err := con.writeIntDivisionOperand(fun, divisor, dividend, false, true); err != nil {
		return err
	}
	con.str.WriteString(", 0)")
	return nil
}

// writeIntDivision writes a / b or a % b between ints.
func (con *converter) writeIntDivision(expr *exprpb.Expr) error {
	c := expr.GetCallExpr()
	fun := c.GetFunction()
	args := c.GetArgs()
	if len(args) != 2 {
		return fmt.Errorf("%w: %s expects 2 arguments, got %d", ErrInvalidArguments, fun, len(args))
	}
	lhs, rhs := args[0], args[1]
	if err := checkIntDivisor(fun, rhs); err != nil {
		return err
	}
	defer con.enterJSONIntCast(true)()
	// A / starts the casts of dialect.IntegerDivisionOperandCaster in its
	// operands; a % keeps what encloses it, so that an accessor in a % in an
	// operand of / is cast too.
	_, casts := con.dialect.(dialect.IntegerDivisionOperandCaster)
	switch {
	case con.intDivisionOperand && !con.intModuloOperand:
	case fun == operators.Divide && casts:
		defer con.enterIntDivisionOperand(true)()
		defer con.enterIntModuloOperand(false)()
	case casts:
		// A % starts the casts of a duration accessor only.
		defer con.enterIntDivisionOperand(true)()
		defer con.enterIntModuloOperand(true)()
	}

	name, function := "/", false
	if fun == operators.Modulo {
		name, function = "MOD", true
		if mw, ok := con.dialect.(dialect.ModuloOperatorDialect); ok {
			name, function = mw.ModuloOperator(), false
		}
	} else if uw, ok := con.dialect.(dialect.JSONUintDialect); ok && con.getType(expr).GetPrimitive() == exprpb.Type_UINT64 &&
		(con.hasJSONUintOperand(lhs) || con.hasJSONUintOperand(rhs)) {
		// A division of JSON uints is exact on the dialect's exact type
		// (conformance SPEC.md, "JSON uints").
		var err error
		if name, function, err = uw.UintDivision(); err != nil {
			return err
		}
	} else if dw, ok := con.dialect.(dialect.IntegerDivisionDialect); ok {
		name, function = dw.IntegerDivision()
	}

	if function {
		con.str.WriteString(name)
		con.str.WriteString("(")
		if err := con.writeIntDivisionOperand(fun, lhs, rhs, false, true); err != nil {
			return err
		}
		con.str.WriteString(", ")
		if err := con.writeIntDivisor(fun, rhs, lhs, false); err != nil {
			return err
		}
		con.str.WriteString(")")
		return nil
	}

	lhsParen := isComplexOperatorWithRespectTo(fun, lhs)
	rhsParen := isComplexOperatorWithRespectTo(fun, rhs) || isSamePrecedence(fun, rhs)
	if con.searchQuery() {
		con.searchValueDepth++
		defer func() { con.searchValueDepth-- }()
		lhsParen = lhsParen || con.searchOperandNeedsParens(fun, lhs)
		rhsParen = rhsParen || con.searchOperandNeedsParens(fun, rhs)
	}
	if err := con.writeIntDivisionOperand(fun, lhs, rhs, lhsParen, false); err != nil {
		return err
	}
	con.str.WriteString(" ")
	con.str.WriteString(name)
	con.str.WriteString(" ")
	return con.writeIntDivisor(fun, rhs, lhs, rhsParen)
}
