package cel2sql

import (
	"cel.dev/cel-go/common/operators"
	"fmt"
	"slices"
	"strings"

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
		// strict: the predicate reads a field of an element of a list of
		// JSON objects, or can be NULL where CEL fails.
		strict := usesFieldsOf(info.Predicate, info.IterVar) && con.iterRangeYieldsJSON(iterRange, true) ||
			con.predicateMayBeNull(info.Predicate)
		if sw, ok := con.dialect.(dialect.HigherOrderStrictFilterWriter); ok {
			if elemTypeKnown {
				return true, con.writeHigherOrderStrictFilter(hw, sw, comprehension, info, elemType, writeList, condition(info.Predicate, true), strict)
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
			strict)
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
	// Counted only where the predicate is not NULL on any element, where it
	// reads a field of a JSON object or can otherwise be NULL where CEL fails
	// (predicateMayBeNull): filter() drops an element on which it is NULL.
	if form.anyOf || con.predicateMayBeNull(info.Predicate) {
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
// chosen: filter(L, x -> p) where p cannot be NULL where CEL fails, and the
// dialect's strict filter where p has a failure test, reads a field of an
// element of a list of JSON objects, or otherwise can be NULL where CEL fails
// (strict, predicateMayBeNull), since filter() drops an element on which p is
// NULL, where CEL fails (conformance SPEC.md, "Comprehensions on Spark").
func (con *converter) writeHigherOrderStrictFilter(hw dialect.HigherOrderComprehensionWriter, sw dialect.HigherOrderStrictFilterWriter,
	comprehension *exprpb.Expr_Comprehension, info *ComprehensionInfo, elemType string, writeList, writePredicate func() error, strict bool) error {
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
	if !strict && con.failureTests == before {
		return hw.WriteHigherOrderFunction(&con.str, dialect.HigherOrderFilter, writeString(list), info.IterVar, writeString(predicate))
	}
	aw, ok := sw.(dialect.HigherOrderStrictFilterAccumulatorWriter)
	if !ok {
		return sw.WriteHigherOrderStrictFilter(&con.str, writeString(list), elemType, info.IterVar, writeString(predicate))
	}
	accumulator, err := con.strictFilterAccumulator(comprehension.GetIterRange(), info)
	if err != nil {
		return err
	}
	if !con.higherOrderElemTypeDeclared(comprehension.GetIterRange()) {
		elemType = ""
	}
	return aw.WriteHigherOrderStrictFilterAccumulator(&con.str, writeString(list), elemType, info.IterVar, accumulator, writeString(predicate))
}

// strictFilterAccumulator names the accumulator of a strict filter()
// (dialect.HigherOrderStrictFilterWriter): __result__, or the first of
// __result_1__, __result_2__, ... that is not taken. A name is taken if it is
// the iteration variable, an identifier the SQL of the list or the predicate
// references (a variable, the SQL name of a column alias, a field), or the
// parameter of a lambda around this one (an iteration variable in scope). A
// name that a comprehension inside the list or the predicate binds for itself
// is not taken: filter(filter(...)) keeps __result__ at both levels
// (conformance SPEC.md, "Comprehensions on Spark").
func (con *converter) strictFilterAccumulator(iterRange *exprpb.Expr, info *ComprehensionInfo) (string, error) {
	// Spark resolves lambda parameters and columns without regard to case,
	// so names are compared ASCII case-insensitively (conformance SPEC.md,
	// "Comprehensions on Spark").
	taken := map[string]bool{asciiLower(info.IterVar): true}
	for name := range con.iterVars {
		taken[asciiLower(name)] = true
	}
	for _, e := range []*exprpb.Expr{iterRange, info.Predicate} {
		names, err := con.accumulatorNamesIn(e)
		if err != nil {
			return "", err
		}
		for _, name := range names {
			taken[asciiLower(name)] = true
		}
	}
	name := "__result__"
	for i := 1; taken[name]; i++ {
		name = fmt.Sprintf("__result_%d__", i)
	}
	return name, nil
}

// isAccumulatorLikeName reports whether name has the form of the accumulator
// of a strict filter(), __result__ or __result_<n>__, ASCII letters compared
// without regard to case, which are the only names strictFilterAccumulator
// needs to know are taken.
func isAccumulatorLikeName(name string) bool {
	rest, ok := strings.CutPrefix(asciiLower(name), "__result")
	if !ok {
		return false
	}
	rest, ok = strings.CutSuffix(rest, "__")
	if !ok {
		return false
	}
	if rest == "" {
		return true
	}
	digits, ok := strings.CutPrefix(rest, "_")
	if !ok || digits == "" {
		return false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// accumulatorRef is an accumulator-like name (isAccumulatorLikeName) that the
// SQL of an expression references: sql, the name written, and bind, the CEL
// identifier that writes it, which a comprehension binding that identifier
// hides. bind is the name itself for a plain identifier, the identifier for
// a column alias (WithColumnAliases), and empty for a field, which no CEL
// binding hides.
type accumulatorRef struct {
	bind, sql string
}

// accumulatorNamesIn returns the accumulator-like names that the SQL of e
// references and that no comprehension inside e hides: free identifiers, the
// SQL names of column aliases of free identifiers, and fields. Bindings are
// resolved on the CEL identifier before its alias is taken, so a
// comprehension that binds __result__ hides an identifier __result__ but not
// the alias __result__ of a free identifier name. It is worked out once per
// node (converter.accumulatorNames), so nested filters stay linear, and fails
// past the depth limit as visiting e would.
func (con *converter) accumulatorNamesIn(e *exprpb.Expr) ([]string, error) {
	refs, err := con.accumulatorRefsIn(e)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, r := range refs {
		if !slices.Contains(names, r.sql) {
			names = append(names, r.sql)
		}
	}
	return names, nil
}

// accumulatorRefsIn is accumulatorNamesIn before the names are taken.
func (con *converter) accumulatorRefsIn(e *exprpb.Expr) ([]accumulatorRef, error) {
	if e == nil {
		return nil, nil
	}
	if refs, ok := con.accumulatorNames[e.GetId()]; ok {
		return refs, nil
	}
	con.depth++
	defer func() { con.depth-- }()
	if err := con.checkLimits(); err != nil {
		return nil, err
	}
	var refs []accumulatorRef
	add := func(r accumulatorRef) {
		if isAccumulatorLikeName(r.sql) && !slices.Contains(refs, r) {
			refs = append(refs, r)
		}
	}
	addAll := func(children ...*exprpb.Expr) error {
		for _, c := range children {
			sub, err := con.accumulatorRefsIn(c)
			if err != nil {
				return err
			}
			for _, r := range sub {
				add(r)
			}
		}
		return nil
	}
	var err error
	switch kind := e.GetExprKind().(type) {
	case *exprpb.Expr_IdentExpr:
		name := kind.IdentExpr.GetName()
		add(accumulatorRef{bind: name, sql: name})
		if alias, ok := con.columnAlias[name]; ok {
			add(accumulatorRef{bind: name, sql: alias})
		}
	case *exprpb.Expr_SelectExpr:
		add(accumulatorRef{sql: kind.SelectExpr.GetField()})
		err = addAll(kind.SelectExpr.GetOperand())
	case *exprpb.Expr_CallExpr:
		if t := kind.CallExpr.GetTarget(); t != nil {
			err = addAll(t)
		}
		if err == nil {
			err = addAll(kind.CallExpr.GetArgs()...)
		}
	case *exprpb.Expr_ListExpr:
		err = addAll(kind.ListExpr.GetElements()...)
	case *exprpb.Expr_StructExpr:
		// Map keys and values, and the values of a message's fields.
		for _, en := range kind.StructExpr.GetEntries() {
			if err = addAll(en.GetMapKey(), en.GetValue()); err != nil {
				break
			}
		}
	case *exprpb.Expr_ComprehensionExpr:
		c := kind.ComprehensionExpr
		// The range and the initial value are read outside the
		// comprehension; the other parts see its own variables, which hide
		// an identifier of their name, not a field or the alias of another
		// identifier.
		if err = addAll(c.GetIterRange(), c.GetAccuInit()); err != nil {
			break
		}
		for _, part := range []*exprpb.Expr{c.GetLoopCondition(), c.GetLoopStep(), c.GetResult()} {
			sub, subErr := con.accumulatorRefsIn(part)
			if subErr != nil {
				err = subErr
				break
			}
			for _, r := range sub {
				if r.bind == "" || (r.bind != c.GetIterVar() && r.bind != c.GetIterVar2() && r.bind != c.GetAccuVar()) {
					add(r)
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if con.accumulatorNames == nil {
		con.accumulatorNames = map[int64][]accumulatorRef{}
	}
	con.accumulatorNames[e.GetId()] = refs
	return refs, nil
}

// higherOrderElemTypeDeclared reports whether the type of an element of
// iterRange is known: a list whose CEL type names a scalar element, or a
// repeated JSON column whose schema declares an element type. It is not for
// a dyn list, a dyn value under a JSON column, or a repeated JSON column
// without an element type (conformance SPEC.md, "Comprehensions on Spark").
func (con *converter) higherOrderElemTypeDeclared(iterRange *exprpb.Expr) bool {
	if !con.isJSONArrayField(iterRange) && !con.isJSONListAccess(iterRange) {
		return true
	}
	if typ := con.getType(iterRange); isListType(typ) && typ.GetListType().GetElemType().GetPrimitive() != exprpb.Type_PRIMITIVE_TYPE_UNSPECIFIED {
		return true
	}
	if !con.isJSONArrayField(iterRange) {
		return false
	}
	sel := iterRange.GetSelectExpr()
	ident := sel.GetOperand().GetIdentExpr()
	return ident != nil && con.getFieldElementType(ident.GetName(), sel.GetField()) != ""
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
// So where p has a failure test (null_safe_elements.go), reads a field of an
// element of a list of JSON objects, or otherwise can be NULL where CEL fails
// (strict, predicateMayBeNull), the filter is
// taken only where p is not NULL on any element, as exists_one() is:
// CASE WHEN forall(L, x -> (p) IS NOT NULL) THEN filter(L, x -> p) END, which
// writeForall writes the forall() of (conformance SPEC.md, "Comprehensions on
// Spark", filter() whose predicate can fail). p is written twice, and its
// parameters bound twice. Whether p has a failure test is known once it is
// written: the filter is written first, and again inside the CASE when it
// has one. predicateTests counts the failure tests written in the predicate
// itself, not in the list it filters.
func (con *converter) writeHigherOrderFilter(writeFilter func() error, predicateTests *int, writeForall func() error, strict bool) error {
	start, params, paramCount := con.str.Len(), len(con.parameters), con.paramCount
	if err := writeFilter(); err != nil {
		return err
	}
	if !strict && *predicateTests == 0 {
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

// predicateMayBeNull reports whether the predicate p of a higher-order
// filter() or exists_one() can be NULL where CEL fails, so that the plain
// filter(), which drops an element on which p is NULL, could select a row
// where CEL fails (conformance SPEC.md, "Comprehensions on Spark", A
// predicate that can be NULL where CEL fails). p cannot be NULL there only
// where it is built of
//
//   - a boolean literal;
//   - == or != whose operands are each a literal (null included), which a
//     parameterized conversion binds, a column (a variable, or a field of a
//     row-typed variable) or an element (an iteration variable);
//   - !, && and || of these.
//
// Everything else can: a bare boolean column (CEL fails on a null
// predicate), an ordering comparison, an operand that may fail, and every
// JSON-null form. The rule depends on the form, not the data. The AST's depth
// has been checked (checkASTDepth), and each node is looked at once.
func (con *converter) predicateMayBeNull(p *exprpb.Expr) bool {
	return !con.predicateCannotBeNull(p)
}

func (con *converter) predicateCannotBeNull(p *exprpb.Expr) bool {
	if c := p.GetConstExpr(); c != nil {
		return isBoolLiteral(p)
	}
	call := p.GetCallExpr()
	if call == nil || call.GetTarget() != nil {
		return false
	}
	args := call.GetArgs()
	switch call.GetFunction() {
	case operators.LogicalNot:
		return len(args) == 1 && con.predicateCannotBeNull(args[0])
	case operators.LogicalAnd, operators.LogicalOr:
		for _, a := range args {
			if !con.predicateCannotBeNull(a) {
				return false
			}
		}
		return len(args) > 0
	case operators.Equals, operators.NotEquals:
		return len(args) == 2 && con.isPlainComparisonOperand(args[0]) && con.isPlainComparisonOperand(args[1])
	}
	return false
}

// isPlainComparisonOperand reports whether e, an operand of == or != in a
// predicate, is a literal, a column or an element (predicateMayBeNull).
func (con *converter) isPlainComparisonOperand(e *exprpb.Expr) bool {
	if e.GetConstExpr() != nil {
		return true
	}
	if ident := e.GetIdentExpr(); ident != nil && con.iterVars[ident.GetName()] {
		return true
	}
	return con.isNullableColumn(e)
}
