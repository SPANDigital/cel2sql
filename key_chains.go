package cel2sql

import (
	"context"
	"fmt"
	"log/slog"

	"cel.dev/cel-go/common/operators"

	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
	"google.golang.org/protobuf/types/known/emptypb"
)

// Key chains (conformance SPEC.md, "JSON key chains"). A key of a JSON value
// may be read as a field (tree.a) or by index with a string literal
// (tree["a"]), and the two forms are the same step: any mix of them, such as
// tree["a"]["b"], tree.a["b"], tree["a"].b or product.metadata["specs"].color,
// is a key chain, and gives exactly the SQL of the field chain with the same
// keys, in every context.
//
// rewriteKeyChains makes that so before anything else reads the expression:
// it rewrites each string-literal index on a JSON value into the field
// selection of that name, keeping the node's id (and so its type), so that
// every later pass and the visitor see only the field chain and build it
// through the one path builder the field form uses.
//
// The same walk applies the depth limit to the steps of a chain (SPEC.md,
// "Limits", "Steps of a chain"): the path builders write a chain without
// visiting each step, so each field or index step would otherwise not count.
// Depth is counted in nodes, the root at 1 and each node one deeper than its
// parent, and a chain fails with ErrMaxDepthExceeded as soon as one of its
// nodes is deeper than the limit. A chain is collected once, iteratively, and
// classified once, so the walk is linear in its length.
//
// It also records, in jsonValues, every selection it found to be a JSON
// value (a JSON column and each step below one or below a JSON variable), so
// that the visitor's checks of whether an operand is JSON need not rescan the
// chain at each step.

// keyChainStep is one step of a chain, from the node nearest the root: a
// field selection, or an index whose key is a constant.
type keyChainStep struct {
	node *exprpb.Expr
	// operand is the expression the step applies to.
	operand *exprpb.Expr
}

// rewriteKeyChains rewrites the key chains of root in place (see above), and
// fails where a chain is deeper than the depth limit or a key read by index
// on a JSON value is not a plain name.
func (con *converter) rewriteKeyChains(root *exprpb.Expr) error {
	if con.jsonValues == nil {
		con.jsonValues = make(map[int64]bool)
	}
	w := keyChainWalker{con: con, bound: make(map[string]int)}
	return w.walk(root, 1)
}

type keyChainWalker struct {
	con *converter
	// bound counts, per name, the enclosing comprehensions that bind it: a
	// bound name hides a variable of the environment or a table.
	bound map[string]int
}

func (w *keyChainWalker) walk(expr *exprpb.Expr, depth int) error {
	if expr == nil {
		return nil
	}
	// The visitor checks the context only once it starts; this pass runs
	// before it, so a cancelled conversion stops here with the context's
	// error rather than walking on or failing for another reason.
	if err := w.con.checkContext(); err != nil {
		return err
	}
	switch k := expr.GetExprKind().(type) {
	case *exprpb.Expr_SelectExpr:
		return w.walkChain(expr, depth)
	case *exprpb.Expr_CallExpr:
		if isConstKeyIndex(expr) {
			return w.walkChain(expr, depth)
		}
		if err := w.walk(k.CallExpr.GetTarget(), depth+1); err != nil {
			return err
		}
		for _, arg := range k.CallExpr.GetArgs() {
			if err := w.walk(arg, depth+1); err != nil {
				return err
			}
		}
	case *exprpb.Expr_ListExpr:
		for _, elem := range k.ListExpr.GetElements() {
			if err := w.walk(elem, depth+1); err != nil {
				return err
			}
		}
	case *exprpb.Expr_StructExpr:
		for _, entry := range k.StructExpr.GetEntries() {
			if err := w.walk(entry.GetMapKey(), depth+1); err != nil {
				return err
			}
			if err := w.walk(entry.GetValue(), depth+1); err != nil {
				return err
			}
		}
	case *exprpb.Expr_ComprehensionExpr:
		c := k.ComprehensionExpr
		if err := w.walk(c.GetIterRange(), depth+1); err != nil {
			return err
		}
		if err := w.walk(c.GetAccuInit(), depth+1); err != nil {
			return err
		}
		names := []string{c.GetIterVar(), c.GetIterVar2(), c.GetAccuVar()}
		for _, n := range names {
			if n != "" {
				w.bound[n]++
			}
		}
		defer func() {
			for _, n := range names {
				if n != "" {
					w.bound[n]--
				}
			}
		}()
		for _, e := range []*exprpb.Expr{c.GetLoopCondition(), c.GetLoopStep(), c.GetResult()} {
			if err := w.walk(e, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// isConstKeyIndex reports whether expr is an index whose key is a constant:
// a step of a chain.
func isConstKeyIndex(expr *exprpb.Expr) bool {
	c := expr.GetCallExpr()
	return c != nil && c.GetFunction() == operators.Index && c.GetTarget() == nil &&
		len(c.GetArgs()) == 2 && c.GetArgs()[1].GetConstExpr() != nil
}

// walkChain handles the chain whose outermost step is top, at depth: it
// collects the steps down to the chain's root, failing as soon as a step is
// deeper than the limit, classifies the root once, rewrites the
// string-literal indexes below a JSON value, and walks the root.
func (w *keyChainWalker) walkChain(top *exprpb.Expr, depth int) error {
	con := w.con
	var steps []keyChainStep
	e := top
	for {
		var operand *exprpb.Expr
		switch {
		case e.GetSelectExpr() != nil:
			operand = e.GetSelectExpr().GetOperand()
		case isConstKeyIndex(e):
			operand = e.GetCallExpr().GetArgs()[0]
		}
		if operand == nil {
			break
		}
		// The operand of this step is one level deeper than the step.
		if depth+len(steps)+1 > con.maxDepth {
			return fmt.Errorf("%w: depth %d exceeds limit of %d", ErrMaxDepthExceeded, depth+len(steps)+1, con.maxDepth)
		}
		steps = append(steps, keyChainStep{node: e, operand: operand})
		e = operand
	}
	root := e
	rootDepth := depth + len(steps)

	// From the root up: whether the value each step applies to is JSON.
	json := false
	if ident := root.GetIdentExpr(); ident != nil && w.bound[ident.GetName()] == 0 && con.jsonVars[ident.GetName()] {
		json = true
	}
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if !json {
			// A JSON column of a table: the column is checked as a column
			// name elsewhere; only the keys below it are JSON keys.
			if sel := s.node.GetSelectExpr(); sel != nil && i == len(steps)-1 && !sel.GetTestOnly() {
				if ident := root.GetIdentExpr(); ident != nil && w.bound[ident.GetName()] == 0 &&
					w.isTableJSONColumn(root, ident.GetName(), sel.GetField()) {
					json = true
					con.jsonValues[s.node.GetId()] = true
				}
			}
			continue
		}
		if sel := s.node.GetSelectExpr(); sel != nil {
			if !sel.GetTestOnly() {
				con.jsonValues[s.node.GetId()] = true
			}
			continue
		}
		key := s.node.GetCallExpr().GetArgs()[1]
		if !isStringLiteral(key) {
			// A list index: the chain after it is left as it was.
			json = false
			continue
		}
		name := key.GetConstExpr().GetStringValue()
		if err := con.validateJSONKey(name); err != nil {
			return err
		}
		s.node.ExprKind = &exprpb.Expr_SelectExpr{SelectExpr: &exprpb.Expr_Select{Operand: s.operand, Field: name}}
		con.jsonValues[s.node.GetId()] = true
		w.selectType(s)
	}

	// The root, and the keys of indexes, which are constants.
	return w.walk(root, rootDepth)
}

// dynType is the type of a field of a dyn value.
var dynType = &exprpb.Type{TypeKind: &exprpb.Type_Dyn{Dyn: &emptypb.Empty{}}}

// selectType gives the step s, a field selection below a JSON value, the
// type of the field form: a field of a dyn value is dyn. The checker types
// an index of a dyn value from how its result is used (tree["a"]["b"] ==
// "x" makes tree["a"] a map of strings), which a field selection never is.
func (w *keyChainWalker) selectType(s keyChainStep) {
	if isDynType(w.con.getType(s.operand)) {
		w.con.typeMap[s.node.GetId()] = dynType
	}
}

// isTableJSONColumn reports whether root, an identifier named table, is a
// row of the schema of that name (its checked type is that object type) and
// column is a JSON column of it. A variable of another type that shares its
// name with a table, such as a CEL map, is not a row, and its index keeps
// its own form. The column is found through the schema's index.
func (w *keyChainWalker) isTableJSONColumn(root *exprpb.Expr, table, column string) bool {
	if w.con.getType(root).GetMessageType() != table {
		return false
	}
	s, ok := w.con.schemas[table]
	if !ok {
		return false
	}
	f, ok := s.FindField(column)
	if !ok {
		return false
	}
	w.con.logger.LogAttrs(context.Background(), slog.LevelDebug,
		"field type lookup",
		slog.String("table", table),
		slog.String("field", column),
		slog.Bool("is_json", f.IsJSON),
	)
	return f.IsJSON
}
