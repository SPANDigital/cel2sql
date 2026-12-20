package cel2sql

import (
	"cel.dev/cel-go/common/operators"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
)

// foldEmptyLists replaces, in expr, each membership test in an empty list
// literal and each all(), exists() or exists_one() over one by the boolean
// literal that is its value: x in [] and [].exists(...) are false whatever x
// and the predicate are, [].all(...) is true and [].exists_one(...) false. The
// literal is then written as any boolean literal is, FALSE or TRUE, and on a
// search-query dialect as a constant condition (conformance SPEC.md, "Empty
// lists").
//
// The forms used for a list that is not empty fail or mislead on an empty one:
// PostgreSQL cannot type an empty array (name = ANY(ARRAY[]) and
// UNNEST(ARRAY[]) fail with "cannot determine type of empty array"), MySQL's
// JSON_TABLE over JSON_ARRAY() meets a string column with another collation,
// and OpenSearch runs name IN () on its legacy engine, which selects every
// row.
//
// expr is the converter's own copy of the checked expression, and is changed
// in place. The literal keeps the id of the expression it replaces, whose
// type is bool.
func (con *converter) foldEmptyLists(expr *exprpb.Expr) *exprpb.Expr {
	if expr == nil {
		return nil
	}
	if value, ok := con.emptyListValue(expr); ok {
		return &exprpb.Expr{
			Id: expr.GetId(),
			ExprKind: &exprpb.Expr_ConstExpr{ConstExpr: &exprpb.Constant{
				ConstantKind: &exprpb.Constant_BoolValue{BoolValue: value},
			}},
		}
	}
	switch k := expr.GetExprKind().(type) {
	case *exprpb.Expr_SelectExpr:
		k.SelectExpr.Operand = con.foldEmptyLists(k.SelectExpr.GetOperand())
	case *exprpb.Expr_CallExpr:
		k.CallExpr.Target = con.foldEmptyLists(k.CallExpr.GetTarget())
		for i, arg := range k.CallExpr.GetArgs() {
			k.CallExpr.Args[i] = con.foldEmptyLists(arg)
		}
	case *exprpb.Expr_ListExpr:
		for i, elem := range k.ListExpr.GetElements() {
			k.ListExpr.Elements[i] = con.foldEmptyLists(elem)
		}
	case *exprpb.Expr_StructExpr:
		for _, entry := range k.StructExpr.GetEntries() {
			if key := entry.GetMapKey(); key != nil {
				entry.KeyKind = &exprpb.Expr_CreateStruct_Entry_MapKey{MapKey: con.foldEmptyLists(key)}
			}
			entry.Value = con.foldEmptyLists(entry.GetValue())
		}
	case *exprpb.Expr_ComprehensionExpr:
		c := k.ComprehensionExpr
		c.IterRange = con.foldEmptyLists(c.GetIterRange())
		c.AccuInit = con.foldEmptyLists(c.GetAccuInit())
		c.LoopCondition = con.foldEmptyLists(c.GetLoopCondition())
		c.LoopStep = con.foldEmptyLists(c.GetLoopStep())
		c.Result = con.foldEmptyLists(c.GetResult())
	}
	return expr
}

// emptyListValue reports whether expr is a membership test in an empty list
// literal, or an all(), exists() or exists_one() over one, and its value.
func (con *converter) emptyListValue(expr *exprpb.Expr) (value bool, ok bool) {
	if c := expr.GetCallExpr(); c != nil {
		args := c.GetArgs()
		if c.GetFunction() == operators.In && len(args) == 2 && isEmptyListLiteral(args[1]) {
			return false, true
		}
		return false, false
	}
	comprehension := expr.GetComprehensionExpr()
	if comprehension == nil || !isEmptyListLiteral(comprehension.GetIterRange()) {
		return false, false
	}
	info, err := con.identifyComprehension(expr)
	if err != nil {
		return false, false
	}
	switch info.Type {
	case ComprehensionAll:
		return true, true
	case ComprehensionExists, ComprehensionExistsOne:
		return false, true
	}
	return false, false
}

// isEmptyListLiteral reports whether expr is the list literal [].
func isEmptyListLiteral(expr *exprpb.Expr) bool {
	list := expr.GetListExpr()
	return list != nil && len(list.GetElements()) == 0
}
