package cel2sql

import (
	"fmt"
	"strings"

	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
	"google.golang.org/protobuf/proto"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// This file holds the rules for a dialect whose engine translates a WHERE
// condition to a search query (dialect.SearchQueryDialect): OpenSearch's SQL
// plugin. The conformance suite's SPEC.md, "OpenSearch", gives them, each
// settled on OpenSearch 3.5.0.

// searchQuery reports whether the dialect runs a WHERE condition as a search
// query.
func (con *converter) searchQuery() bool {
	sq, ok := con.dialect.(dialect.SearchQueryDialect)
	return ok && sq.SearchQuerySemantics()
}

// inverseComparison maps each comparison operator to the one that selects
// exactly the rows it does not, among rows where both operands have a value.
var inverseComparison = map[string]string{
	operators.Equals:        operators.NotEquals,
	operators.NotEquals:     operators.Equals,
	operators.Less:          operators.GreaterEquals,
	operators.GreaterEquals: operators.Less,
	operators.Greater:       operators.LessEquals,
	operators.LessEquals:    operators.Greater,
}

// mirroredComparison maps each comparison operator to the one that means the
// same with its operands swapped: 5 < x is x > 5.
var mirroredComparison = map[string]string{
	operators.Equals:        operators.Equals,
	operators.Less:          operators.Greater,
	operators.LessEquals:    operators.GreaterEquals,
	operators.Greater:       operators.Less,
	operators.GreaterEquals: operators.LessEquals,
}

// negatedPredicateSuffixes maps the comparison that ends a function predicate
// (LOCATE(p, s) = 1, LOCATE(q, s) > 0, (s REGEXP p) = 1, x IS NOT NULL) to the
// one that ends its negation.
var negatedPredicateSuffixes = [][2]string{
	{" IS NOT NULL", " IS NULL"},
	{" = 1", " != 1"},
	{" > 0", " <= 0"},
}

// writeSearchConstantCondition writes a boolean literal that is a condition,
// as the whole condition or as an operand of AND, OR or NOT: 1 = 0 for false
// and 1 = 1 for true. The plugin drops a boolean literal there, so that
// WHERE false and age > 40 AND FALSE select what they would without it, and
// FALSE OR c runs on the legacy engine only, which fails; a comparison of two
// constants is planned as any other comparison (conformance SPEC.md,
// "OpenSearch", "Constant conditions"). A literal that is an operand of a
// comparison is not a condition, and is written as it is: adult = true.
func (con *converter) writeSearchConstantCondition(value bool) {
	if value {
		con.str.WriteString("1 = 1")
	} else {
		con.str.WriteString("1 = 0")
	}
}

func errUnsupportedNegation(what string) error {
	return fmt.Errorf("%w: negation of %s on a search-query dialect (NOT is a must_not query, which also selects a missing field)",
		ErrUnsupportedDialectFeature, what)
}

// callFunction returns the function name of a call expression, or "".
func callFunction(expr *exprpb.Expr) string {
	if c := expr.GetCallExpr(); c != nil {
		return c.GetFunction()
	}
	return ""
}

// searchNegationIsOr reports whether the negation of expr is written as a
// disjunction at its top level, so that it needs parentheses as an operand of
// AND.
func searchNegationIsOr(expr *exprpb.Expr) bool {
	switch callFunction(expr) {
	case operators.LogicalAnd:
		return true
	case operators.LogicalNot:
		return searchPositiveIsOr(expr.GetCallExpr().GetArgs()[0])
	}
	return false
}

// searchPositiveIsOr reports whether expr is written as a disjunction at its
// top level.
func searchPositiveIsOr(expr *exprpb.Expr) bool {
	switch callFunction(expr) {
	case operators.LogicalOr:
		return true
	case operators.LogicalNot:
		return searchNegationIsOr(expr.GetCallExpr().GetArgs()[0])
	}
	return false
}

// searchOperandNeedsParens reports whether an operand of the binary operator
// fun is written, on a search-query dialect, in a form that binds more loosely
// than fun although its CEL form does not: a negation that becomes a
// disjunction under AND, and a unary minus, written 0 - x, under arithmetic.
func (con *converter) searchOperandNeedsParens(fun string, operand *exprpb.Expr) bool {
	if callFunction(operand) == operators.LogicalNot && fun == operators.LogicalAnd {
		return searchNegationIsOr(operand.GetCallExpr().GetArgs()[0])
	}
	if isNonLiteralNegation(operand) {
		switch fun {
		case operators.Add, operators.Subtract, operators.Multiply, operators.Divide, operators.Modulo:
			return true
		}
	}
	return false
}

// isNonLiteralNegation reports whether expr is a unary minus of anything but a
// number literal, which a search-query dialect writes 0 - x.
func isNonLiteralNegation(expr *exprpb.Expr) bool {
	if callFunction(expr) != operators.Negate {
		return false
	}
	args := expr.GetCallExpr().GetArgs()
	return len(args) == 1 && args[0].GetConstExpr() == nil
}

// visitSearchNegation writes the negation of expr with the negation pushed
// down to its leaves. On a search-query dialect NOT c is a must_not query: it
// selects every document that c does not match, one whose field is missing or
// null included, where SQL's NOT selects none of those.
func (con *converter) visitSearchNegation(expr *exprpb.Expr) error {
	if err := con.checkContext(); err != nil {
		return err
	}
	con.depth++
	defer func() { con.depth-- }()
	if con.depth > con.maxDepth {
		return fmt.Errorf("%w: depth %d exceeds limit of %d", ErrMaxDepthExceeded, con.depth, con.maxDepth)
	}

	if con.isBooleanField(expr) {
		// A boolean column b: NOT b selects a document without b; b = false
		// does not.
		if err := con.visit(expr); err != nil {
			return err
		}
		con.str.WriteString(" = false")
		return nil
	}

	switch e := expr.GetExprKind().(type) {
	case *exprpb.Expr_ConstExpr:
		if elem, ok := con.foldedJSONValueIn[expr.GetId()]; ok && isBoolLiteral(expr) {
			// !(x in []), x a JSON value: CEL fails where x is missing, and
			// is true elsewhere. A value of a map<K, V> variable is indexed,
			// and x IS NOT NULL selects it; a dyn value may be a JSON null,
			// which is not (conformance SPEC.md, "Missing keys and JSON
			// null").
			if con.isDynJSONValue(elem) {
				return errUnsupportedJSONNull()
			}
			if err := con.visit(elem); err != nil {
				return err
			}
			con.str.WriteString(" IS NOT NULL")
			return nil
		}
		if isBoolLiteral(expr) {
			// A constant condition is negated as the other constant.
			con.writeSearchConstantCondition(!e.ConstExpr.GetBoolValue())
			return nil
		}
		return errUnsupportedNegation("a literal that is not a boolean")
	case *exprpb.Expr_ComprehensionExpr:
		return con.visitSearchNegatedComprehension(expr)
	case *exprpb.Expr_SelectExpr:
		if e.SelectExpr.GetTestOnly() {
			return con.visitNegatedPredicate(expr)
		}
		return errUnsupportedNegation("a value that is not a boolean column")
	case *exprpb.Expr_CallExpr:
	default:
		return errUnsupportedNegation("this expression")
	}

	c := expr.GetCallExpr()
	fun := c.GetFunction()
	args := c.GetArgs()
	switch fun {
	case operators.LogicalNot:
		// NOT NOT a is a.
		return con.visitPredicate(args[0])
	case operators.LogicalAnd, operators.LogicalOr:
		// De Morgan: NOT (a AND b) is NOT a OR NOT b, NOT (a OR b) is
		// NOT a AND NOT b. A disjunction that is an operand of AND is
		// written in parentheses.
		joiner := " OR "
		if fun == operators.LogicalOr {
			joiner = " AND "
		}
		for i, arg := range args {
			if i > 0 {
				con.str.WriteString(joiner)
			}
			paren := fun == operators.LogicalOr && searchNegationIsOr(arg)
			if paren {
				con.str.WriteString("(")
			}
			if err := con.visitSearchNegation(arg); err != nil {
				return err
			}
			if paren {
				con.str.WriteString(")")
			}
		}
		return nil
	case operators.Equals, operators.NotEquals, operators.Less, operators.LessEquals,
		operators.Greater, operators.GreaterEquals:
		return con.visitNegatedComparison(expr)
	case operators.In:
		return con.visitNegatedIn(expr)
	case overloads.StartsWith, overloads.EndsWith, overloads.Contains, overloads.Matches:
		return con.visitNegatedPredicate(expr)
	}
	return errUnsupportedNegation(fmt.Sprintf("%q", fun))
}

// visitNegatedPredicate writes a predicate that ends in a comparison of a
// function's result, or in IS NOT NULL, with that comparison inverted. A
// function of a missing field is NULL, which no comparison selects, so the
// inverse comparison selects what CEL's negation does.
func (con *converter) visitNegatedPredicate(expr *exprpb.Expr) error {
	start := con.str.Len()
	if err := con.visit(expr); err != nil {
		return err
	}
	written := con.str.String()
	for _, pair := range negatedPredicateSuffixes {
		if strings.HasSuffix(written, pair[0]) && len(written)-len(pair[0]) >= start {
			con.str.Reset()
			con.str.WriteString(written[:len(written)-len(pair[0])])
			con.str.WriteString(pair[1])
			return nil
		}
	}
	return errUnsupportedNegation("this predicate")
}

// visitNegatedComparison writes the negation of a comparison with the inverse
// operator: IS NULL for IS NOT NULL and the reverse, and for a boolean literal
// the forms of SPEC.md's Booleans table, under which x = true (IS TRUE) and
// NOT x = true (IS NOT TRUE) are each other's negation, as are x = false and
// NOT x = false.
func (con *converter) visitNegatedComparison(expr *exprpb.Expr) error {
	// The comparison stands under the NOT it replaces, below the top of the
	// condition (converter.nextAtTop).
	con.exprAtTop = false
	return con.visitCallBinary(withFunction(expr, inverseComparison[callFunction(expr)]))
}

// withFunction returns a copy of the call expr with another function, the
// same id and the same arguments, so that the types of its operands are
// unchanged.
func withFunction(expr *exprpb.Expr, fun string) *exprpb.Expr {
	c := expr.GetCallExpr()
	return &exprpb.Expr{
		Id: expr.GetId(),
		ExprKind: &exprpb.Expr_CallExpr{CallExpr: &exprpb.Expr_Call{
			Target:   c.GetTarget(),
			Function: fun,
			Args:     c.GetArgs(),
		}},
	}
}

// visitNegatedIn writes NOT (x IN (a, b)) as x != a AND x != b: NOT IN is a
// must_not query, which also selects a document without x.
func (con *converter) visitNegatedIn(expr *exprpb.Expr) error {
	args := expr.GetCallExpr().GetArgs()
	elem, list := args[0], args[1]
	elems := list.GetListExpr().GetElements()
	if list.GetListExpr() == nil || len(elems) == 0 {
		return errUnsupportedNegation("membership in a list that is not a literal")
	}
	for i, e := range elems {
		if i > 0 {
			con.str.WriteString(" AND ")
		}
		cmp := &exprpb.Expr{
			Id: expr.GetId(),
			ExprKind: &exprpb.Expr_CallExpr{CallExpr: &exprpb.Expr_Call{
				Function: operators.NotEquals,
				Args:     []*exprpb.Expr{elem, e},
			}},
		}
		con.exprAtTop = false
		if err := con.visitCallBinary(cmp); err != nil {
			return err
		}
	}
	return nil
}

// searchExistsShape is what visitSearchExists found an exists() to be.
type searchExistsShape struct {
	// literalList: the range is a list literal.
	literalList bool
	// path is the path of the field of the element that the predicate
	// compares, for a list of objects; nil when it compares the element
	// itself.
	path []string
	// op is the comparison with the element, or its field, on the left.
	op string
	// constant is the other operand.
	constant *exprpb.Expr
}

// searchExistsShapeOf works out the shape of an exists() comprehension, or
// returns the error that says it has no form on a search-query dialect.
func (con *converter) searchExistsShapeOf(expr *exprpb.Expr) (*ComprehensionInfo, *searchExistsShape, error) {
	info, err := con.identifyComprehension(expr)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: failed to identify comprehension: %w", ErrInvalidComprehension, err)
	}
	if info.Type != ComprehensionExists {
		return nil, nil, fmt.Errorf("%w: %s comprehension: only exists() has a form on a search-query dialect",
			ErrUnsupportedDialectFeature, info.Type)
	}
	comprehension := expr.GetComprehensionExpr()
	if comprehension.GetIterRange().GetListExpr() != nil {
		return info, &searchExistsShape{literalList: true}, nil
	}
	if !isFieldAccessExpression(comprehension.GetIterRange()) && comprehension.GetIterRange().GetIdentExpr() == nil {
		return nil, nil, fmt.Errorf("%w: exists() over a list that is not a field", ErrUnsupportedDialectFeature)
	}
	unsupported := fmt.Errorf("%w: exists() whose predicate is not one comparison of the element, or a field of it, with a constant by ==, <, <=, > or >=",
		ErrUnsupportedDialectFeature)
	pred := info.Predicate
	op := callFunction(pred)
	if _, ok := mirroredComparison[op]; !ok || pred == nil {
		return nil, nil, unsupported
	}
	args := pred.GetCallExpr().GetArgs()
	if len(args) != 2 {
		return nil, nil, unsupported
	}
	for side := range 2 {
		elem, other := args[side], args[1-side]
		path, ok := iterVarPath(elem, info.IterVar)
		if !ok || !isComparableConstant(other) {
			continue
		}
		cmp := op
		if side == 1 {
			cmp = mirroredComparison[op]
		}
		return info, &searchExistsShape{path: path, op: cmp, constant: other}, nil
	}
	return nil, nil, unsupported
}

// iterVarPath reports whether expr is the iteration variable name, or a field
// of it (i.f or i.f.g), and the path of field names.
func iterVarPath(expr *exprpb.Expr, name string) ([]string, bool) {
	var path []string
	for {
		switch e := expr.GetExprKind().(type) {
		case *exprpb.Expr_IdentExpr:
			if e.IdentExpr.GetName() != name {
				return nil, false
			}
			return path, true
		case *exprpb.Expr_SelectExpr:
			if e.SelectExpr.GetTestOnly() {
				return nil, false
			}
			path = append([]string{e.SelectExpr.GetField()}, path...)
			expr = e.SelectExpr.GetOperand()
		default:
			return nil, false
		}
	}
}

// isComparableConstant reports whether expr is a literal that is not null.
func isComparableConstant(expr *exprpb.Expr) bool {
	c := expr.GetConstExpr()
	if c == nil {
		return false
	}
	_, isNull := c.GetConstantKind().(*exprpb.Constant_NullValue)
	return !isNull
}

// isNumberConstant reports whether expr is an int, uint or double literal.
func isNumberConstant(expr *exprpb.Expr) bool {
	switch expr.GetConstExpr().GetConstantKind().(type) {
	case *exprpb.Constant_Int64Value, *exprpb.Constant_Uint64Value, *exprpb.Constant_DoubleValue:
		return true
	}
	return false
}

// visitSearchComprehension writes a comprehension on a search-query dialect,
// where the plugin's current engine has no subquery: only exists() of the
// shapes searchExistsShapeOf accepts has a form. top says whether it is at the
// top of the condition (converter.nextAtTop).
func (con *converter) visitSearchComprehension(expr *exprpb.Expr, top bool) error {
	info, shape, err := con.searchExistsShapeOf(expr)
	if err != nil {
		return err
	}
	comprehension := expr.GetComprehensionExpr()
	if shape.literalList {
		return con.visitSearchExistsLiteralList(comprehension, info, top)
	}
	// Over a list held in a field, exists() is a query on a multi-valued or
	// nested field, and has no value in the script that a conditional or a
	// comparison runs as (conformance SPEC.md, "Conditionals").
	if con.searchValueDepth > 0 {
		return fmt.Errorf("%w: exists() over a list held in a field used as a value", ErrUnsupportedDialectFeature)
	}
	return con.writeSearchExistsComparison(comprehension.GetIterRange(), shape)
}

// visitSearchExistsLiteralList writes exists() over a list literal as the OR
// of the predicate with each element in place of the iteration variable, in
// parentheses: [17, 45].exists(a, a == age) is (17 = age OR 45 = age). Each
// predicate is an operand of OR, at the top where the exists() is.
func (con *converter) visitSearchExistsLiteralList(comprehension *exprpb.Expr_Comprehension, info *ComprehensionInfo, top bool) error {
	elems := comprehension.GetIterRange().GetListExpr().GetElements()
	if len(elems) == 0 || info.Predicate == nil {
		return fmt.Errorf("%w: exists() over an empty list", ErrUnsupportedDialectFeature)
	}
	// No comprehension inside another is translated (conformance SPEC.md,
	// "OpenSearch", Comprehensions), though putting each element in place of
	// the variable would leave the inner one alone.
	if containsComprehension(info.Predicate) {
		return fmt.Errorf("%w: a comprehension inside another", ErrUnsupportedDialectFeature)
	}
	con.str.WriteString("(")
	for i, elem := range elems {
		if elem.GetConstExpr() == nil {
			return fmt.Errorf("%w: exists() over a list literal whose elements are not literals", ErrUnsupportedDialectFeature)
		}
		if i > 0 {
			con.str.WriteString(" OR ")
		}
		pred := substituteIdent(info.Predicate, info.IterVar, elem)
		paren := searchPositiveIsOr(pred) || callFunction(pred) == operators.LogicalAnd
		if paren {
			con.str.WriteString("(")
		}
		con.nextAtTop = top
		if err := con.visitCondition(pred); err != nil {
			return err
		}
		if paren {
			con.str.WriteString(")")
		}
	}
	con.str.WriteString(")")
	return nil
}

// substituteIdent returns a copy of expr with each reference to the variable
// name replaced by value. A comprehension inside it that binds the same name
// hides it.
func substituteIdent(expr *exprpb.Expr, name string, value *exprpb.Expr) *exprpb.Expr {
	out, _ := proto.Clone(expr).(*exprpb.Expr)
	var walk func(e *exprpb.Expr) *exprpb.Expr
	walk = func(e *exprpb.Expr) *exprpb.Expr {
		if e == nil {
			return nil
		}
		switch k := e.GetExprKind().(type) {
		case *exprpb.Expr_IdentExpr:
			if k.IdentExpr.GetName() == name {
				return value
			}
		case *exprpb.Expr_SelectExpr:
			k.SelectExpr.Operand = walk(k.SelectExpr.GetOperand())
		case *exprpb.Expr_CallExpr:
			k.CallExpr.Target = walk(k.CallExpr.GetTarget())
			for i, a := range k.CallExpr.GetArgs() {
				k.CallExpr.Args[i] = walk(a)
			}
		case *exprpb.Expr_ListExpr:
			for i, a := range k.ListExpr.GetElements() {
				k.ListExpr.Elements[i] = walk(a)
			}
		case *exprpb.Expr_StructExpr:
			for _, entry := range k.StructExpr.GetEntries() {
				if mk := entry.GetMapKey(); mk != nil {
					entry.KeyKind = &exprpb.Expr_CreateStruct_Entry_MapKey{MapKey: walk(mk)}
				}
				entry.Value = walk(entry.GetValue())
			}
		case *exprpb.Expr_ComprehensionExpr:
			c := k.ComprehensionExpr
			c.IterRange = walk(c.GetIterRange())
			if c.GetIterVar() == name || c.GetAccuVar() == name {
				return e
			}
			c.AccuInit = walk(c.GetAccuInit())
			c.LoopCondition = walk(c.GetLoopCondition())
			c.LoopStep = walk(c.GetLoopStep())
			c.Result = walk(c.GetResult())
		}
		return e
	}
	return walk(out)
}

// writeSearchExistsComparison writes exists() whose predicate is one
// comparison of the element, or a field of it, with a constant.
//
// Over a list of scalars, a multi-valued field, the comparison is written on
// the field, which matches a document if any value matches:
// string_list.exists(x, x == "good") is string_list = 'good'. The field is on
// the left: with the constant on the left the plugin runs a script, which
// sees one value only.
//
// Over a list of objects, a nested field, the field of the element is
// nested(list.field, list); the second argument names the nested field, which
// the plugin otherwise takes to be the parent of the field.
//
// A JSON value compared with a number is written in parentheses, as JSON
// numbers are on this dialect (WriteCastToNumeric).
func (con *converter) writeSearchExistsComparison(iterRange *exprpb.Expr, shape *searchExistsShape) error {
	writeList := func() error { return con.visit(iterRange) }
	jsonNumber := isNumberConstant(shape.constant) && (con.isJSONArrayField(iterRange) || con.isJSONListAccess(iterRange))
	if jsonNumber {
		con.str.WriteString("(")
	}
	if shape.path == nil {
		if err := writeList(); err != nil {
			return err
		}
	} else {
		con.str.WriteString("nested(")
		if err := writeList(); err != nil {
			return err
		}
		for _, field := range shape.path {
			if err := con.dialect.ValidateFieldName(field); err != nil {
				return fmt.Errorf("%w: %w", ErrInvalidFieldName, err)
			}
			con.str.WriteString(".")
			con.str.WriteString(field)
		}
		con.str.WriteString(", ")
		if err := writeList(); err != nil {
			return err
		}
		con.str.WriteString(")")
	}
	if jsonNumber {
		con.str.WriteString(")")
	}
	op, ok := standardSQLBinaryOperators[shape.op]
	if !ok {
		op, _ = operators.FindReverseBinaryOperator(shape.op)
	}
	con.str.WriteString(" ")
	con.str.WriteString(op)
	con.str.WriteString(" ")
	return con.visit(shape.constant)
}

// visitSearchNegatedComprehension rejects the negation of an exists(), whose
// must_not has no form that selects what CEL's negation does: over a list of
// objects it also selects a document with an element that lacks the field,
// over a literal list there is no single comparison, and over a list of
// scalars it selects a document with no values, whose list may be empty
// (exists() false), missing from the JSON document or a NULL column (CEL
// fails). An exists() that has no form at all fails with its own error.
func (con *converter) visitSearchNegatedComprehension(expr *exprpb.Expr) error {
	_, shape, err := con.searchExistsShapeOf(expr)
	if err != nil {
		return err
	}
	if shape.literalList || shape.path != nil {
		return errUnsupportedNegation("exists() over a list literal or a list of objects")
	}
	// Conformance SPEC.md, "Missing keys and JSON null" and "NULL list
	// columns".
	return errUnsupportedNegation("exists() over a list of scalars (a NULL or missing list cannot be told from an empty one)")
}

// isSQLDateTimeType reports whether typ is one of the SQL date and time types
// DATE, TIME and DATETIME, declared as an abstract or an object type.
func isSQLDateTimeType(typ *exprpb.Type) bool {
	name := typ.GetAbstractType().GetName()
	if name == "" {
		name = typ.GetMessageType()
	}
	return name == "DATE" || name == "TIME" || name == "DATETIME"
}

// isSQLIntervalType reports whether typ is the SQL INTERVAL type, declared as
// an abstract or an object type.
func isSQLIntervalType(typ *exprpb.Type) bool {
	return typ.GetAbstractType().GetName() == "INTERVAL" || typ.GetMessageType() == "INTERVAL"
}

// containsComprehension reports whether expr has a comprehension in it.
func containsComprehension(expr *exprpb.Expr) bool {
	switch kind := expr.GetExprKind().(type) {
	case *exprpb.Expr_ComprehensionExpr:
		return true
	case *exprpb.Expr_SelectExpr:
		return containsComprehension(kind.SelectExpr.GetOperand())
	case *exprpb.Expr_CallExpr:
		if t := kind.CallExpr.GetTarget(); t != nil && containsComprehension(t) {
			return true
		}
		for _, a := range kind.CallExpr.GetArgs() {
			if containsComprehension(a) {
				return true
			}
		}
	case *exprpb.Expr_ListExpr:
		for _, e := range kind.ListExpr.GetElements() {
			if containsComprehension(e) {
				return true
			}
		}
	case *exprpb.Expr_StructExpr:
		for _, e := range kind.StructExpr.GetEntries() {
			if containsComprehension(e.GetMapKey()) || containsComprehension(e.GetValue()) {
				return true
			}
		}
	}
	return false
}
