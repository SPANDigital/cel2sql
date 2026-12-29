package cel2sql

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// isTimestampRelatedType checks if a type is timestamp-related (DATE, TIME, DATETIME, TIMESTAMP)
func isTimestampRelatedType(typ *exprpb.Type) bool {
	abstractType := typ.GetAbstractType()
	if abstractType != nil {
		name := abstractType.GetName()
		return name == "DATE" || name == "TIME" || name == "DATETIME"
	}
	return typ.GetWellKnown() == exprpb.Type_TIMESTAMP
}

// isTimestampType checks if a type is specifically a TIMESTAMP
func isTimestampType(typ *exprpb.Type) bool {
	return typ.GetWellKnown() == exprpb.Type_TIMESTAMP
}

// isIntType reports whether typ is CEL's int.
func isIntType(typ *exprpb.Type) bool {
	return typ.GetPrimitive() == exprpb.Type_INT64
}

// isDurationRelatedType checks if a type is duration-related (INTERVAL, DURATION)
func isDurationRelatedType(typ *exprpb.Type) bool {
	abstractType := typ.GetAbstractType()
	if abstractType != nil {
		name := abstractType.GetName()
		return name == "INTERVAL"
	}
	return typ.GetWellKnown() == exprpb.Type_DURATION
}

// checkDurationValue fails, on a dialect whose durations are not values
// (dialect.DurationValuesDialect), for the operator fun when it compares two
// durations or subtracts a timestamp from a timestamp (conformance SPEC.md,
// "Durations outside timestamp arithmetic").
func (con *converter) checkDurationValue(fun string, lhsType, rhsType *exprpb.Type) error {
	d, ok := con.dialect.(dialect.DurationValuesDialect)
	if !ok || d.DurationsAreValues() {
		return nil
	}
	switch {
	case isNumericComparison(fun) && (lhsType.GetWellKnown() == exprpb.Type_DURATION || rhsType.GetWellKnown() == exprpb.Type_DURATION):
		return fmt.Errorf("%w: a comparison of durations on the %s dialect", ErrUnsupportedDialectFeature, con.dialect.Name())
	case (fun == operators.In || fun == operators.OldIn) && lhsType.GetWellKnown() == exprpb.Type_DURATION:
		return fmt.Errorf("%w: a duration in a list on the %s dialect", ErrUnsupportedDialectFeature, con.dialect.Name())
	case fun == operators.Subtract && isTimestampType(lhsType) && isTimestampType(rhsType):
		return fmt.Errorf("%w: the difference of two timestamps on the %s dialect", ErrUnsupportedDialectFeature, con.dialect.Name())
	}
	return nil
}

// callTimestampOperation handles timestamp arithmetic (addition/subtraction with durations)
func (con *converter) callTimestampOperation(fun string, lhs *exprpb.Expr, rhs *exprpb.Expr) error {
	lhsParen := isComplexOperatorWithRespectTo(fun, lhs)
	rhsParen := isComplexOperatorWithRespectTo(fun, rhs)
	lhsType := con.getType(lhs)
	rhsType := con.getType(rhs)

	var timestamp, duration *exprpb.Expr
	var timestampParen, durationParen bool
	switch {
	case isTimestampRelatedType(lhsType) || isSQLDateTimeType(lhsType):
		timestamp, duration = lhs, rhs
		timestampParen, durationParen = lhsParen, rhsParen
	case isTimestampRelatedType(rhsType) || isSQLDateTimeType(rhsType):
		timestamp, duration = rhs, lhs
		timestampParen, durationParen = rhsParen, lhsParen
	default:
		return newConversionError(errMsgInvalidTimestampOp, "timestamp operation requires at least one timestamp operand")
	}

	var sqlOp string
	switch fun {
	case operators.Add:
		sqlOp = "+"
	case operators.Subtract:
		sqlOp = "-"
	default:
		return newConversionError(errMsgInvalidTimestampOp, "unsupported timestamp operation")
	}

	moves, err := con.durationMoves(sqlOp, duration, durationParen)
	if err != nil {
		return err
	}
	return con.writeTimestampMoves(func() error { return con.visitMaybeNested(timestamp, timestampParen) }, moves)
}

// durationMoves splits dur, a duration added to or subtracted from a
// timestamp by op, into the moves the timestamp takes, each with the sign it
// has in the whole: x - (d1 + d2) is x - d1 - d2, and x - (d1 - d2) is
// x - d1 + d2. A duration that is not a sum or difference of durations is one
// move (conformance SPEC.md, "Durations", A timestamp moved by a computed
// duration). Each sum or difference counts toward the depth limit, as
// visiting it would, and each duration is written at the depth of its node.
func (con *converter) durationMoves(op string, dur *exprpb.Expr, paren bool) ([]dialect.TimestampMove, error) {
	start := con.depth
	defer func() { con.depth = start }()
	var moves []dialect.TimestampMove
	var split func(op string, dur *exprpb.Expr, paren bool) error
	split = func(op string, dur *exprpb.Expr, paren bool) error {
		if call := dur.GetCallExpr(); call != nil && len(call.GetArgs()) == 2 &&
			(call.GetFunction() == operators.Add || call.GetFunction() == operators.Subtract) &&
			isDurationRelatedType(con.getType(call.GetArgs()[0])) && isDurationRelatedType(con.getType(call.GetArgs()[1])) {
			con.depth++
			if err := con.checkLimits(); err != nil {
				return err
			}
			defer func() { con.depth-- }()
			lhs, rhs := call.GetArgs()[0], call.GetArgs()[1]
			if err := split(op, lhs, isComplexOperatorWithRespectTo(operators.Add, lhs)); err != nil {
				return err
			}
			rhsOp := op
			if call.GetFunction() == operators.Subtract {
				rhsOp = map[string]string{"+": "-", "-": "+"}[op]
			}
			return split(rhsOp, rhs, isComplexOperatorWithRespectTo(operators.Add, rhs))
		}
		depth := con.depth
		moves = append(moves, dialect.TimestampMove{Op: op, Conditional: callFunction(dur) == operators.Conditional, Write: func() error {
			saved := con.depth
			con.depth = depth
			defer func() { con.depth = saved }()
			return con.visitMaybeNested(dur, paren)
		}})
		return nil
	}
	if err := split(op, dur, paren); err != nil {
		return nil, err
	}
	return moves, nil
}

// writeTimestampMoves writes the timestamp writeTS writes moved by each of
// moves in turn: x + d1 + d2 on PostgreSQL, TIMESTAMP_ADD(TIMESTAMP_ADD(x, d1),
// d2) on BigQuery. A move by a conditional, an interval value, is written by
// dialect.TimestampIntervalValueWriter where the dialect has it.
func (con *converter) writeTimestampMoves(writeTS func() error, moves []dialect.TimestampMove) error {
	if len(moves) == 0 {
		return writeTS()
	}
	last := moves[len(moves)-1]
	inner := func() error { return con.writeTimestampMoves(writeTS, moves[:len(moves)-1]) }
	if vw, ok := con.dialect.(dialect.TimestampIntervalValueWriter); ok && last.Conditional {
		return vw.WriteTimestampIntervalValue(&con.str, last.Op, inner, last.Write)
	}
	return con.dialect.WriteTimestampArithmetic(&con.str, last.Op, inner, last.Write)
}

// callDuration converts CEL duration expressions to PostgreSQL INTERVAL
func (con *converter) callDuration(_ *exprpb.Expr, args []*exprpb.Expr) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: duration function requires exactly 1 argument, got %d", ErrInvalidArguments, len(args))
	}
	arg := args[0]
	var durationString string
	switch arg.ExprKind.(type) {
	case *exprpb.Expr_ConstExpr:
		switch arg.GetConstExpr().ConstantKind.(type) {
		case *exprpb.Constant_StringValue:
			durationString = arg.GetConstExpr().GetStringValue()
		default:
			return newConversionError(errMsgInvalidDuration, "unsupported constant type for duration")
		}
	default:
		return newConversionError(errMsgInvalidDuration, "unsupported expression type for duration")
	}
	d, err := time.ParseDuration(durationString)
	if err != nil {
		return err
	}
	// No dialect keeps less than a microsecond, and some less than that
	// (conformance SPEC.md, "Durations", Durations finer than a dialect keeps).
	precision := time.Microsecond
	if pd, ok := con.dialect.(dialect.DurationPrecisionDialect); ok && pd.DurationPrecision() > precision {
		precision = pd.DurationPrecision()
	}
	if d%precision != 0 {
		return fmt.Errorf("%w: duration %q is not a whole number of %s, the precision of the %s dialect",
			ErrUnsupportedDialectFeature, durationString, precisionName(precision), con.dialect.Name())
	}
	var value int64
	var unit string
	switch d {
	case d.Round(time.Hour):
		value = int64(d.Hours())
		unit = "HOUR"
	case d.Round(time.Minute):
		value = int64(d.Minutes())
		unit = "MINUTE"
	case d.Round(time.Second):
		value = int64(d.Seconds())
		unit = "SECOND"
	case d.Round(time.Millisecond):
		value = d.Milliseconds()
		unit = "MILLISECOND"
	default:
		value = d.Microseconds()
		unit = "MICROSECOND"
	}
	con.dialect.WriteDuration(&con.str, value, unit)
	return nil
}

// precisionName names the unit of a duration precision: "microseconds",
// "milliseconds", or the duration itself for any other.
func precisionName(precision time.Duration) string {
	switch precision {
	case time.Microsecond:
		return "microseconds"
	case time.Millisecond:
		return "milliseconds"
	}
	return precision.String()
}

// callInterval creates INTERVAL expressions using the dialect
func (con *converter) callInterval(_ *exprpb.Expr, args []*exprpb.Expr) error {
	datePart := args[1]
	unit := datePart.GetIdentExpr().GetName()
	return con.dialect.WriteInterval(&con.str, func() error {
		return con.visit(args[0])
	}, unit)
}

// callExtractFromTimestamp handles timestamp field extraction (YEAR, MONTH, DAY, etc.)
func (con *converter) callExtractFromTimestamp(function string, target *exprpb.Expr, args []*exprpb.Expr) error {
	var part string
	switch function {
	case overloads.TimeGetFullYear:
		part = "YEAR"
	case overloads.TimeGetMonth:
		part = "MONTH"
	case overloads.TimeGetDate:
		part = "DAY"
	case overloads.TimeGetHours:
		part = "HOUR"
	case overloads.TimeGetMinutes:
		part = "MINUTE"
	case overloads.TimeGetSeconds:
		part = "SECOND"
	case overloads.TimeGetMilliseconds:
		part = "MILLISECONDS"
	case overloads.TimeGetDayOfYear:
		part = "DOY"
	case overloads.TimeGetDayOfMonth:
		part = "DAY"
	case overloads.TimeGetDayOfWeek:
		part = "DOW"
	}

	writeExpr := func() error {
		return con.visit(target)
	}

	// An accessor of a duration is the whole number of units in it, not a
	// field of an interval (conformance SPEC.md, "Duration accessors").
	if con.getType(target).GetWellKnown() == exprpb.Type_DURATION {
		if d, ok := con.dialect.(dialect.DurationValuesDialect); ok && !d.DurationsAreValues() {
			return fmt.Errorf("%w: %s of a duration on the %s dialect", ErrUnsupportedDialectFeature, function, con.dialect.Name())
		}
		if dw, ok := con.dialect.(dialect.DurationAccessorWriter); ok {
			unit := part
			if part == "MILLISECONDS" {
				unit = "MILLISECOND"
			}
			return dw.WriteDurationAccessor(&con.str, unit, func(operand bool) error {
				return con.visitMaybeNested(target, operand && isBinaryOrTernaryOperator(target))
			})
		}
	}

	var writeTZ func() error
	if isTimestampType(con.getType(target)) && len(args) == 1 {
		writeTZ = func() error {
			return con.visit(args[0])
		}
	}

	if err := con.dialect.WriteExtract(&con.str, part, writeExpr, writeTZ); err != nil {
		return err
	}

	// Apply CEL-specific adjustments (these are universal, not dialect-specific)
	switch function {
	case overloads.TimeGetMonth, overloads.TimeGetDayOfYear, overloads.TimeGetDayOfMonth:
		con.str.WriteString(" - 1")
	}
	return nil
}

// callTimestampFromString converts string literals to timestamps using the dialect
func (con *converter) callTimestampFromString(_ *exprpb.Expr, args []*exprpb.Expr) error {
	if len(args) == 1 {
		// timestamp(ts) of a timestamp is ts, and is written as ts alone: a
		// cast of a timestamp is not the identity everywhere, as MySQL's
		// CAST(x AS DATETIME) rounds a fraction and SQLite's datetime(x) drops
		// it (conformance SPEC.md, "Timestamp literals").
		if isTimestampType(con.getType(args[0])) {
			return con.visitMaybeNested(args[0], isBinaryOrTernaryOperator(args[0]))
		}
		writeArg := func() error { return con.visit(args[0]) }
		// timestamp(n) of an int is n seconds after the Unix epoch, which
		// is not the cast of a string on most engines (conformance SPEC.md,
		// "Timestamps from numbers").
		if isIntType(con.getType(args[0])) {
			writeSeconds := func() error { return con.writeTimestampSeconds(args[0]) }
			if sw, ok := con.dialect.(dialect.TimestampFromSecondsWriter); ok {
				return sw.WriteTimestampFromSeconds(&con.str, writeSeconds)
			}
			return con.dialect.WriteTimestampCast(&con.str, writeSeconds)
		}
		// A dialect whose form depends on the fraction of a second gets the
		// literal's text (conformance SPEC.md, "Timestamp literals").
		if lw, ok := con.dialect.(dialect.TimestampLiteralWriter); ok {
			if c := args[0].GetConstExpr(); c != nil {
				if _, isString := c.GetConstantKind().(*exprpb.Constant_StringValue); isString {
					return lw.WriteTimestampLiteral(&con.str, c.GetStringValue(), writeArg)
				}
			}
		}
		return con.dialect.WriteTimestampCast(&con.str, writeArg)
	} else if len(args) == 2 {
		// Handle timestamp(datetime, timezone) format
		// For most dialects: datetime AT TIME ZONE timezone
		err := con.visit(args[0])
		if err != nil {
			return err
		}
		con.str.WriteString(" AT TIME ZONE ")
		err = con.visit(args[1])
		if err != nil {
			return err
		}
		return nil
	}

	return fmt.Errorf("%w: timestamp function expects 1 or 2 arguments, got %d", ErrInvalidArguments, len(args))
}

// writeTimestampSeconds writes n, the int argument of timestamp(n). A JSON
// int anywhere in the arithmetic of n is cast to the dialect's integer type:
// BigQuery's TIMESTAMP_SECONDS takes no FLOAT64, and the rule is one on every
// dialect (conformance SPEC.md, "JSON numbers").
func (con *converter) writeTimestampSeconds(n *exprpb.Expr) error {
	defer con.enterJSONIntCast(true)()
	if con.isJSONIntAccess(n) {
		return con.writeJSONInt(overloads.TypeConvertTimestamp, n)
	}
	return con.visit(n)
}

// isTimestampAccessor reports whether expr is a call to one of the timestamp
// accessors, such as getMonth() or getDayOfWeek().
func isTimestampAccessor(expr *exprpb.Expr) bool {
	call := expr.GetCallExpr()
	if call == nil {
		return false
	}
	switch call.GetFunction() {
	case overloads.TimeGetFullYear, overloads.TimeGetMonth, overloads.TimeGetDate,
		overloads.TimeGetHours, overloads.TimeGetMinutes, overloads.TimeGetSeconds,
		overloads.TimeGetMilliseconds, overloads.TimeGetDayOfYear,
		overloads.TimeGetDayOfMonth, overloads.TimeGetDayOfWeek:
		return true
	}
	return false
}

// isArithmeticOperator reports whether fun is an arithmetic operator.
func isArithmeticOperator(fun string) bool {
	switch fun {
	case operators.Add, operators.Subtract, operators.Multiply, operators.Divide,
		operators.Modulo, operators.Negate:
		return true
	}
	return false
}

// visitAccessorOperand writes a timestamp accessor that is an operand of an
// arithmetic operator.
//
// An accessor is not always one SQL term: getMonth() is EXTRACT(MONTH FROM x) - 1,
// and getMilliseconds() ends in % 1000 on some dialects. Written bare beside
// another operator, 2 * EXTRACT(MONTH FROM x) - 1 would mean something else,
// so anything that is not a single term is put in parentheses.
func (con *converter) visitAccessorOperand(expr *exprpb.Expr) error {
	before := con.str.String()
	con.str.Reset()
	err := con.visit(expr)
	written := con.str.String()
	con.str.Reset()
	con.str.WriteString(before)
	if err != nil {
		return err
	}
	if isSingleSQLTerm(written) {
		con.str.WriteString(written)
		return nil
	}
	con.str.WriteString("(")
	con.str.WriteString(written)
	con.str.WriteString(")")
	return nil
}

// isSingleSQLTerm reports whether sql is one term, such as a function call or
// a parenthesized expression: it has no white space outside parentheses and
// quoted strings.
func isSingleSQLTerm(sql string) bool {
	depth := 0
	quoted := false
	for _, r := range sql {
		switch {
		case r == '\'':
			quoted = !quoted
		case quoted:
		case r == '(':
			depth++
		case r == ')':
			depth--
		case r == ' ' && depth == 0:
			return false
		}
	}
	return true
}

// intervalValueType names the type of a value that an interval can be added
// to or subtracted from: "DATE", "TIME" or "DATETIME" for the SQL date types,
// "TIMESTAMP" for a CEL timestamp, and "" for any other type.
func intervalValueType(typ *exprpb.Type) string {
	switch {
	case isSQLDateTimeType(typ):
		name := typ.GetAbstractType().GetName()
		if name == "" {
			name = typ.GetMessageType()
		}
		return name
	case isTimestampType(typ):
		return "TIMESTAMP"
	}
	return ""
}

// isIntervalArithmetic reports whether fun, + or -, applies to a date, time,
// datetime or timestamp and an interval: value op interval, or interval + value.
func isIntervalArithmetic(fun string, lhsType, rhsType *exprpb.Type) bool {
	if intervalValueType(lhsType) != "" && isSQLIntervalType(rhsType) {
		return true
	}
	return fun == operators.Add && isSQLIntervalType(lhsType) && intervalValueType(rhsType) != ""
}

// writeIntervalArithmetic writes a date, time, datetime or timestamp plus or
// minus an interval through a dialect's IntervalArithmeticWriter, with the
// value first. Both operands are function arguments there, so neither needs
// parentheses.
func (con *converter) writeIntervalArithmetic(w dialect.IntervalArithmeticWriter, fun string, lhs, rhs *exprpb.Expr, lhsType *exprpb.Type) error {
	value, interval := lhs, rhs
	if isSQLIntervalType(lhsType) {
		value, interval = rhs, lhs
	}
	op := "+"
	if fun == operators.Subtract {
		op = "-"
	}
	return w.WriteIntervalArithmetic(&con.str, op, intervalValueType(con.getType(value)),
		func() error { return con.visit(value) },
		func() error { return con.visit(interval) },
	)
}

// callTimeFromString writes time(s), the SQL TIME of a string, as
// CAST(s AS TIME), or through the dialect's dialect.TimeFromStringWriter.
// TIME(s) does not parse on PostgreSQL, where TIME(p) is a type with a
// precision, nor on DuckDB, and BigQuery's TIME() does not take a string
// (conformance SPEC.md, "Intervals", Times).
func (con *converter) callTimeFromString(arg *exprpb.Expr) error {
	writeExpr := func() error { return con.visit(arg) }
	if tw, ok := con.dialect.(dialect.TimeFromStringWriter); ok {
		return tw.WriteTimeFromString(&con.str, writeExpr)
	}
	con.str.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	con.str.WriteString(" AS TIME)")
	return nil
}

// intervalOperandType is intervalValueType of the operand of interval
// arithmetic that is not the interval.
func intervalOperandType(lhsType, rhsType *exprpb.Type) string {
	if isSQLIntervalType(lhsType) {
		return intervalValueType(rhsType)
	}
	return intervalValueType(lhsType)
}

// timeIntervalArithmetic adapts a dialect.TimeIntervalArithmeticWriter, which
// writes a time plus or minus an interval, to the interface
// writeIntervalArithmetic takes.
type timeIntervalArithmetic struct {
	w dialect.TimeIntervalArithmeticWriter
}

func (t timeIntervalArithmetic) WriteIntervalArithmetic(w *strings.Builder, op, _ string, writeValue, writeInterval func() error) error {
	return t.w.WriteTimeIntervalArithmetic(w, op, writeValue, writeInterval)
}

// markTimestampComparisonOperands marks lhs and rhs, the operands of fun, to
// be written through dialect.TimestampComparisonWriter where fun is a
// comparison of two timestamps and the dialect implements it (conformance
// SPEC.md, "Timestamp comparisons on SQLite"). visit writes a marked operand
// with writeTimestampComparisonOperand, wherever writeCallBinary writes it.
func (con *converter) markTimestampComparisonOperands(fun string, lhs, rhs *exprpb.Expr, lhsType, rhsType *exprpb.Type) {
	if !isNumericComparison(fun) || !isTimestampType(lhsType) || !isTimestampType(rhsType) {
		return
	}
	if _, ok := con.dialect.(dialect.TimestampComparisonWriter); !ok {
		return
	}
	if con.timestampComparisonOperands == nil {
		con.timestampComparisonOperands = map[int64]bool{}
	}
	con.timestampComparisonOperands[lhs.GetId()] = true
	con.timestampComparisonOperands[rhs.GetId()] = true
}

// writeTimestampComparisonOperand writes expr, a marked operand of a
// comparison of two timestamps, through dialect.TimestampComparisonWriter.
// visit has entered expr. The operand is normalized from the top down: a
// timestamp moved by a duration or an interval, x + d, x - d or d + x, gives
// a move and goes on with x, and timestamp(ts) of a timestamp, an identity
// cast, goes on with ts, in any order (timestamp(created_at + d) - e). Each
// step enters a child of the node before it, so it counts toward the depth
// limit and passes the checks of visit, as visiting that child would. What is
// left is described by timestampOperand. The mark is lifted while expr is
// written, so that writing it as it otherwise is does not come back here,
// and put back after, as an operand may be written more than once.
func (con *converter) writeTimestampComparisonOperand(expr *exprpb.Expr) error {
	tw, _ := con.dialect.(dialect.TimestampComparisonWriter)
	id := expr.GetId()
	delete(con.timestampComparisonOperands, id)
	defer func() { con.timestampComparisonOperands[id] = true }()

	start := con.depth
	defer func() { con.depth = start }()
	var moves []dialect.TimestampMove
	ts := expr
	for {
		next, tsMoves, ok, err := con.timestampMove(ts)
		if err != nil {
			return err
		}
		if ok {
			// The moves of one node are in order; moves is reversed below.
			slices.Reverse(tsMoves)
			moves = append(moves, tsMoves...)
		} else if arg, cast := identityTimestampCast(con, ts); cast {
			next = arg
		} else {
			break
		}
		ts = next
		con.depth++
		if err := con.checkLimits(); err != nil {
			return err
		}
		con.exprIsWhole, con.exprAtTop, con.exprUnderNot = false, false, false
	}
	slices.Reverse(moves)
	operand := con.timestampOperand(ts)
	operand.Moves = moves
	return tw.WriteTimestampComparisonOperand(&con.str, operand)
}

// identityTimestampCast reports whether expr is timestamp(ts) of an argument
// ts that is already a timestamp, and returns ts.
func identityTimestampCast(con *converter, expr *exprpb.Expr) (*exprpb.Expr, bool) {
	call := expr.GetCallExpr()
	if call == nil || call.GetFunction() != overloads.TypeConvertTimestamp ||
		call.GetTarget() != nil || len(call.GetArgs()) != 1 {
		return nil, false
	}
	arg := call.GetArgs()[0]
	return arg, isTimestampType(con.getType(arg))
}

// timestampMove splits expr, where it is a timestamp plus or minus a duration
// or an interval, x + d, x - d or d + x, into x and the moves by d, more than
// one where d is a sum or difference of durations (durationMoves).
func (con *converter) timestampMove(expr *exprpb.Expr) (*exprpb.Expr, []dialect.TimestampMove, bool, error) {
	call := expr.GetCallExpr()
	if call == nil || len(call.GetArgs()) != 2 ||
		(call.GetFunction() != operators.Add && call.GetFunction() != operators.Subtract) {
		return nil, nil, false, nil
	}
	fun := call.GetFunction()
	lhs, rhs := call.GetArgs()[0], call.GetArgs()[1]
	isMove := func(t *exprpb.Type) bool { return isDurationRelatedType(t) || isSQLIntervalType(t) }
	var ts, dur *exprpb.Expr
	switch lhsType, rhsType := con.getType(lhs), con.getType(rhs); {
	case isTimestampType(lhsType) && isMove(rhsType):
		ts, dur = lhs, rhs
	case fun == operators.Add && isTimestampType(rhsType) && isMove(lhsType):
		ts, dur = rhs, lhs
	default:
		return nil, nil, false, nil
	}
	op := "+"
	if fun == operators.Subtract {
		op = "-"
	}
	// The duration is a child of expr, and is visited at the depth of expr,
	// whatever depth the normalization has reached when it is written.
	moves, err := con.durationMoves(op, dur, isComplexOperatorWithRespectTo(fun, dur))
	return ts, moves, true, err
}

// timestampOperand describes the timestamp expr for a
// dialect.TimestampComparisonWriter. timestamp(s) of a string is written as
// s alone: a literal, with Literal and Text set, and any other value that is
// not already a timestamp too, a string column or a dyn JSON value such as
// page.seen, since the dialect's cast of one, such as SQLite's datetime(x),
// may drop its fraction of a second before the comparison reads it. Anything
// else, entered already by visit or by writeTimestampComparisonOperand, is
// written as it otherwise is, without being counted again.
func (con *converter) timestampOperand(expr *exprpb.Expr) dialect.TimestampOperand {
	if call := expr.GetCallExpr(); call != nil && call.GetFunction() == overloads.TypeConvertTimestamp &&
		call.GetTarget() == nil && len(call.GetArgs()) == 1 {
		arg := call.GetArgs()[0]
		if c := arg.GetConstExpr(); c != nil {
			if _, isString := c.GetConstantKind().(*exprpb.Constant_StringValue); isString {
				return dialect.TimestampOperand{
					Write:   func() error { return con.visit(arg) },
					Literal: true,
					Text:    c.GetStringValue(),
				}
			}
		}
		if isIntType(con.getType(arg)) {
			return dialect.TimestampOperand{Write: func() error { return con.writeTimestampSeconds(arg) }, UnixSeconds: true}
		}
		if !isTimestampType(con.getType(arg)) {
			return dialect.TimestampOperand{Write: func() error { return con.visit(arg) }}
		}
	}
	depth := con.depth
	return dialect.TimestampOperand{Write: func() error {
		saved := con.depth
		con.depth = depth
		defer func() { con.depth = saved }()
		return con.visitKind(expr)
	}}
}
