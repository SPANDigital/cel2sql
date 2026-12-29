package cel2sql

import (
	"fmt"
	"strings"

	"cel.dev/cel-go/common/operators"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// The NULL test T(l) of a list (conformance SPEC.md, "NULL lists in a
// concatenation"): a condition that is TRUE where the list l is not NULL in
// CEL, and NULL or FALSE where it is. CEL fails on a + b where either list is
// null, and on map() or filter() of a null list, but PostgreSQL's || takes a
// NULL array as an empty one, and the subquery of map() or filter() over a
// NULL list gives an empty list on most dialects.
//
//   - a literal list: none;
//   - a list column, a repeated field of a row-typed variable, a list read
//     from a JSON key, a split: <l> IS NOT NULL, l written as a comprehension
//     reads it; none for a list column where list columns are never NULL
//     (BigQuery);
//   - map() or filter() of r: T(r);
//   - a + b: T(a) AND T(b), leaving out an operand with none;
//   - c ? a : b: c IS NOT NULL when neither branch has a test, otherwise
//     CASE c WHEN TRUE THEN T(a) WHEN FALSE THEN T(b) END, with TRUE for a
//     branch that has none.
//
// The test is written once for each node of the list it reads, so it is
// linear in the size of the list's expression.

// hasListNullTest reports whether the list l has a NULL test.
func (con *converter) hasListNullTest(l *exprpb.Expr) bool {
	if has, ok := con.listNullTests[l.GetId()]; ok {
		return has
	}
	has := con.computeListNullTest(l)
	if con.listNullTests == nil {
		con.listNullTests = map[int64]bool{}
	}
	con.listNullTests[l.GetId()] = has
	return has
}

// computeListNullTest is hasListNullTest without its cache.
func (con *converter) computeListNullTest(l *exprpb.Expr) bool {
	if l.GetListExpr() != nil {
		return false
	}
	if c := l.GetComprehensionExpr(); c != nil {
		return con.hasListNullTest(c.GetIterRange())
	}
	if call := l.GetCallExpr(); call != nil {
		args := call.GetArgs()
		switch {
		case call.GetFunction() == operators.Add && len(args) == 2 && isListType(con.getType(l)):
			return con.hasListNullTest(args[0]) || con.hasListNullTest(args[1])
		case call.GetFunction() == operators.Conditional && len(args) == 3:
			return true
		case isSplitCall(l):
			return true
		}
		return false
	}
	switch {
	case con.isListColumn(l) || con.isNativeListField(l):
		return con.listColumnsMayBeNull()
	case con.isJSONArrayField(l), con.isJSONListAccess(l):
		return true
	}
	return false
}

// writeListNullTest writes T(l), for a list l that hasListNullTest.
func (con *converter) writeListNullTest(l *exprpb.Expr) error {
	if c := l.GetComprehensionExpr(); c != nil {
		return con.writeListNullTest(c.GetIterRange())
	}
	if call := l.GetCallExpr(); call != nil && !isSplitCall(l) {
		// The node is not visited here, so it counts toward the depth limit,
		// as visiting it would.
		con.depth++
		defer func() { con.depth-- }()
		if err := con.checkLimits(); err != nil {
			return err
		}
		args := call.GetArgs()
		if call.GetFunction() == operators.Add {
			return con.writeListNullTestAnd(args[0], args[1])
		}
		return con.writeConditionalListNullTest(args[0], args[1], args[2])
	}
	if con.isJSONListAccess(l) {
		return con.writeJSONListIsNotNull(l)
	}
	if err := con.visit(l); err != nil {
		return err
	}
	con.str.WriteString(" IS NOT NULL")
	return nil
}

// writeListNullTestAnd writes T(a) AND T(b), leaving out an operand that has
// no test. One of them has one.
func (con *converter) writeListNullTestAnd(a, b *exprpb.Expr) error {
	aTest, bTest := con.hasListNullTest(a), con.hasListNullTest(b)
	if aTest {
		if err := con.writeListNullTest(a); err != nil {
			return err
		}
	}
	if aTest && bTest {
		con.str.WriteString(" AND ")
	}
	if bTest {
		return con.writeListNullTest(b)
	}
	return nil
}

// writeConditionalListNullTest writes T(c ? a : b).
func (con *converter) writeConditionalListNullTest(c, a, b *exprpb.Expr) error {
	aTest, bTest := con.hasListNullTest(a), con.hasListNullTest(b)
	restoreCast, restoreOperand := con.enterJSONIntCast(false), con.enterIntDivisionOperand(false)
	defer restoreOperand()
	defer restoreCast()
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
		return con.writeListNullTest(branch)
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

// writeListNullGuarded writes what write writes in CASE WHEN T(l) THEN ...
// END where l has a NULL test, and as it is otherwise.
func (con *converter) writeListNullGuarded(l *exprpb.Expr, write func() error) error {
	if !con.hasListNullTest(l) {
		return write()
	}
	con.str.WriteString("CASE WHEN ")
	if err := con.writeListNullTest(l); err != nil {
		return err
	}
	con.str.WriteString(" THEN ")
	if err := write(); err != nil {
		return err
	}
	con.str.WriteString(" END")
	return nil
}

// markCoveredConcat records the concatenations that are direct operands of
// the concatenation expr, which a guard around expr covers, and expr itself.
// It returns the function that lifts the marks it added, once the guard is
// written.
func (con *converter) markCoveredConcat(expr *exprpb.Expr) func() {
	if con.coveredConcats == nil {
		con.coveredConcats = map[int64]bool{}
	}
	var added []int64
	var mark func(e *exprpb.Expr)
	mark = func(e *exprpb.Expr) {
		if !con.coveredConcats[e.GetId()] {
			con.coveredConcats[e.GetId()] = true
			added = append(added, e.GetId())
		}
		for _, arg := range e.GetCallExpr().GetArgs() {
			if c := arg.GetCallExpr(); c != nil && c.GetFunction() == operators.Add && isListType(con.getType(arg)) {
				mark(arg)
			}
		}
	}
	mark(expr)
	return func() {
		for _, id := range added {
			delete(con.coveredConcats, id)
		}
	}
}

// markBuiltConcatOperands records operand, an operand of a concatenation of
// lists, where it is a map() or filter() (or, for a conditional, each branch
// that is one), on a dialect that guards such an operand in place or makes
// its empty aggregate an empty list. visitComprehension writes it through
// writeBuiltConcatOperand.
func (con *converter) markBuiltConcatOperands(operand *exprpb.Expr) {
	_, emptyAggregate := con.dialect.(dialect.EmptyAggregateListDialect)
	if !emptyAggregate && !con.guardsBuiltListConcatOperand() {
		return
	}
	if c := operand.GetCallExpr(); c != nil && c.GetFunction() == operators.Conditional && len(c.GetArgs()) == 3 {
		con.markBuiltConcatOperands(c.GetArgs()[1])
		con.markBuiltConcatOperands(c.GetArgs()[2])
		return
	}
	if operand.GetComprehensionExpr() == nil {
		return
	}
	if info, err := con.identifyComprehension(operand); err != nil ||
		(info.Type != ComprehensionMap && info.Type != ComprehensionFilter) {
		return
	}
	if con.builtConcatOperands == nil {
		con.builtConcatOperands = map[int64]bool{}
	}
	con.builtConcatOperands[operand.GetId()] = true
}

// writeBuiltConcatOperand writes expr, a map() or filter() that
// markBuiltConcatOperands recorded: on MySQL its aggregate made empty where
// it keeps no element, COALESCE(..., JSON_ARRAY()), since JSON_ARRAYAGG over
// no rows is NULL (dialect.EmptyAggregateListDialect); and on MySQL and
// DuckDB in CASE WHEN T(r) THEN ... END, r the list it ranges over, since its
// subquery over a NULL list gives an empty list where CEL fails.
func (con *converter) writeBuiltConcatOperand(expr *exprpb.Expr) error {
	// visitComprehension has counted the comprehension; it is visited again
	// below, and counts once.
	con.comprehensionDepth--
	defer func() { con.comprehensionDepth++ }()
	write := func() error { return con.visit(expr) }
	if ew, ok := con.dialect.(dialect.EmptyAggregateListDialect); ok {
		inner := write
		write = func() error { return ew.WriteNonNullAggregateList(&con.str, inner) }
	}
	if !con.guardsBuiltListConcatOperand() {
		return write()
	}
	return con.writeListNullGuarded(expr, write)
}

// markJSONConcatOperands records the operands of a concatenation that are
// lists held in JSON, a repeated JSON column or a list read from a JSON key,
// while the concatenation is written, and returns the function that lifts
// the marks. visit writes such an operand through writeJSONConcatOperand.
func (con *converter) markJSONConcatOperands(operands ...*exprpb.Expr) func() {
	var added []int64
	for _, op := range operands {
		if !con.isJSONArrayField(op) && !con.isJSONListAccess(op) {
			continue
		}
		if con.jsonConcatOperands == nil {
			con.jsonConcatOperands = map[int64]bool{}
		}
		if !con.jsonConcatOperands[op.GetId()] {
			con.jsonConcatOperands[op.GetId()] = true
			added = append(added, op.GetId())
		}
	}
	return func() {
		for _, id := range added {
			delete(con.jsonConcatOperands, id)
		}
	}
}

// writeJSONConcatOperand writes expr, a list held in JSON that is an operand
// of a concatenation, read as JSON and made a native list where the dialect
// joins native lists: PostgreSQL has no jsonb || text[], so it is
// ARRAY(SELECT jsonb_array_elements_text(x)) || ... (conformance SPEC.md,
// "NULL lists in a concatenation"; Rust review of PR #278). MySQL joins JSON
// arrays, and keeps the JSON array. The mark is lifted while expr is written
// and put back after, as an operand may be written more than once.
func (con *converter) writeJSONConcatOperand(expr *exprpb.Expr) error {
	id := expr.GetId()
	delete(con.jsonConcatOperands, id)
	defer func() { con.jsonConcatOperands[id] = true }()
	isJSONB := con.isJSONBField(expr)
	writeJSON := func() error { return con.visitKind(expr) }
	if !con.isJSONArrayField(expr) {
		isJSONB = con.jsonValueIsJSONB(expr)
		writeJSON = func() error { return con.visitNestedJSONForArray(expr) }
	}
	if w, ok := con.dialect.(dialect.JSONListAsNativeListWriter); ok {
		// A list of numbers is a native array of its declared type
		// (dialect.TypedJSONListWriter). Otherwise the native list is a
		// list of text, which joins only a list of strings: text[] ||
		// integer[] fails on PostgreSQL, and so do arrays of STRING and
		// INT64 on BigQuery. A list whose element type is not declared has
		// no type for a native array (conformance SPEC.md, "JSON lists").
		elemType := con.jsonListElemType(expr)
		if isNumberTypeName(elemType) {
			if tw, ok := con.dialect.(dialect.TypedJSONListWriter); ok {
				return tw.WriteJSONListAsTypedList(&con.str, isJSONB, elemType, writeJSON)
			}
		}
		if elemType != "string" {
			return fmt.Errorf("%w: a concatenation with a list held in JSON whose elements are not strings on the %s dialect", ErrUnsupportedDialectFeature, con.dialect.Name())
		}
		return w.WriteJSONListAsNativeList(&con.str, isJSONB, writeJSON)
	}
	return writeJSON()
}

// guardsConcatMembership reports whether membership in list, below the top
// of the condition, is guarded by the list's NULL test: list is a
// concatenation that has one, on a dialect whose membership is not NULL for
// a NULL list (dialect.ListMembershipNullPropagator), such as DuckDB, whose
// x = ANY(NULL) is false, and BigQuery, whose IN UNNEST(NULL) is false.
func (con *converter) guardsConcatMembership(list *exprpb.Expr) bool {
	c := list.GetCallExpr()
	if c == nil || c.GetFunction() != operators.Add || !isListType(con.getType(list)) {
		return false
	}
	if p, ok := con.dialect.(dialect.ListMembershipNullPropagator); ok && p.ListMembershipPropagatesNull() {
		return false
	}
	return con.hasListNullTest(list)
}

// guardsListConcatenation reports whether a concatenation of lists is
// guarded by the NULL tests of its operands (dialect.ListConcatNullGuarder:
// PostgreSQL, whose || takes a NULL array as an empty one).
func (con *converter) guardsListConcatenation() bool {
	g, ok := con.dialect.(dialect.ListConcatNullGuarder)
	return ok && g.GuardsListConcatenation()
}

// guardsBuiltListConcatOperand reports whether a map() or filter() that is an
// operand of a concatenation, or a branch of a conditional that is one, is
// guarded in place by the NULL test of the list it ranges over
// (dialect.BuiltListConcatOperandGuarder: MySQL and DuckDB).
func (con *converter) guardsBuiltListConcatOperand() bool {
	g, ok := con.dialect.(dialect.BuiltListConcatOperandGuarder)
	return ok && g.GuardsBuiltListConcatOperand()
}

// jsonListElemType returns the declared element type of expr, a list held
// in JSON, as WriteTypeName names it: "string", "int" or "double" from its
// CEL type, or for a repeated JSON column whose CEL elements are dyn from
// the element type its schema gives; "" where neither declares one.
func (con *converter) jsonListElemType(expr *exprpb.Expr) string {
	if typ := con.getType(expr); isListType(typ) {
		switch typ.GetListType().GetElemType().GetPrimitive() {
		case exprpb.Type_STRING:
			return "string"
		case exprpb.Type_INT64:
			return typeNameInt
		case exprpb.Type_DOUBLE:
			return typeNameDouble
		}
	}
	if !con.isJSONArrayField(expr) {
		return ""
	}
	sel := expr.GetSelectExpr()
	switch strings.ToLower(con.getFieldElementType(sel.GetOperand().GetIdentExpr().GetName(), sel.GetField())) {
	case "text", "varchar", "character varying", "string":
		return "string"
	case "integer", typeNameInt, "bigint", "smallint":
		return typeNameInt
	case typeNameDouble, "double precision", "real", "float":
		return typeNameDouble
	}
	return ""
}

// The type names of WriteTypeName for the element types of JSON lists of
// numbers (jsonListElemType).
const (
	typeNameInt    = "int"
	typeNameDouble = "double"
)

// isNumberTypeName reports whether name, from jsonListElemType, is a number
// type.
func isNumberTypeName(name string) bool {
	return name == typeNameInt || name == typeNameDouble
}
