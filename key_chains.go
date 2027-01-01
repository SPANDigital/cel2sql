package cel2sql

import (
	"fmt"
	"math"

	"cel.dev/cel-go/common/operators"

	"github.com/spandigital/cel2sql/v4/dialect"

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
	if con.jsonIndexSteps == nil {
		con.jsonIndexSteps = make(map[int64]bool)
	}
	if con.jsonNothingSteps == nil {
		con.jsonNothingSteps = make(map[int64]bool)
	}
	if con.jsonComputedSteps == nil {
		con.jsonComputedSteps = make(map[int64]bool)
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
		if isConstKeyIndex(expr) || w.isComputedListIndex(expr) {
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
		// The iteration variable is bound as the visitor binds it
		// (bindIterVar), from the range just walked: over a JSON list of
		// objects it is a JSON value, and a chain from it is a key chain
		// (SPEC.md, "JSON key chains", Chains on loop elements). The other
		// names a comprehension binds only hide what they name.
		if iv := c.GetIterVar(); iv != "" {
			defer w.con.bindIterVar(iv, c)()
		}
		names := []string{c.GetIterVar2(), c.GetAccuVar()}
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
		case isConstKeyIndex(e), w.isComputedListIndex(e):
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
	// A variable of the environment declared JSON, or an iteration variable
	// bound to JSON values (isJSONVariable tells them apart).
	if ident := root.GetIdentExpr(); ident != nil && w.bound[ident.GetName()] == 0 && con.isJSONVariable(ident.GetName()) {
		json = true
	}
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if !json {
			// A JSON column of a table: the column is checked as a column
			// name elsewhere; only the keys below it are JSON keys.
			if sel := s.node.GetSelectExpr(); sel != nil && i == len(steps)-1 && !sel.GetTestOnly() {
				if ident := root.GetIdentExpr(); ident != nil && w.bound[ident.GetName()] == 0 &&
					!con.iterVars[ident.GetName()] && w.isTableJSONColumn(root, ident.GetName(), sel.GetField()) {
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
			// A list index is a step of the one JSON path, and the keys
			// after it continue it (SPEC.md, "JSON key chains", A chain
			// after a list index): a constant index, one that reads
			// nothing ("List indexes that read nothing"), and a computed
			// one ("Computed list indexes", An index into a JSON list).
			// The steps are told apart by their node, never by text.
			switch {
			case key.GetConstExpr() == nil:
				con.jsonComputedSteps[s.node.GetId()] = true
			case isListIndexKey(key):
			case isNothingIndexKey(key):
				con.jsonNothingSteps[s.node.GetId()] = true
			default:
				json = false
				continue
			}
			con.jsonIndexSteps[s.node.GetId()] = true
			con.jsonValues[s.node.GetId()] = true
			// An element of a dyn list is dyn, as for a field; the
			// checker types tree["rows"][0] from its use.
			w.selectType(s)
			continue
		}
		name := key.GetConstExpr().GetStringValue()
		// Only the plain-name rule is checked here: the dialect's own rules
		// for a key (OpenSearch's reserved words) are the field visitor's,
		// which then sees this step as a field, so both spellings meet
		// them alike.
		if err := validateJSONKey(name); err != nil {
			return err
		}
		s.node.ExprKind = &exprpb.Expr_SelectExpr{SelectExpr: &exprpb.Expr_Select{Operand: s.operand, Field: name}}
		con.jsonValues[s.node.GetId()] = true
		w.selectType(s)
	}

	// The index of a computed step is an expression of its own, one level
	// below the step.
	for i, s := range steps {
		if isConstKeyIndex(s.node) {
			continue
		}
		if sel := s.node.GetSelectExpr(); sel != nil {
			continue
		}
		if err := w.walk(s.node.GetCallExpr().GetArgs()[1], depth+i+1); err != nil {
			return err
		}
	}
	// The root, and the keys of indexes, which are constants.
	return w.walk(root, rootDepth)
}

// isComputedListIndex reports whether expr is an index whose key is not a
// constant and whose type may be a list index (an int, a uint, or a dyn or
// double, as an index into a dyn list may be): a step of a chain, which is a
// JSON path step where the list is JSON. A string key reads a map.
func (w *keyChainWalker) isComputedListIndex(expr *exprpb.Expr) bool {
	c := expr.GetCallExpr()
	if c == nil || c.GetFunction() != operators.Index || c.GetTarget() != nil || len(c.GetArgs()) != 2 || c.GetArgs()[1].GetConstExpr() != nil {
		return false
	}
	if isMapType(w.con.getType(c.GetArgs()[0])) {
		return false
	}
	switch t := w.con.getType(c.GetArgs()[1]); t.GetPrimitive() {
	case exprpb.Type_INT64, exprpb.Type_UINT64, exprpb.Type_DOUBLE:
		return true
	default:
		return isDynType(t)
	}
}

// dynType is the type of a field of a dyn value.
var dynType = &exprpb.Type{TypeKind: &exprpb.Type_Dyn{Dyn: &emptypb.Empty{}}}

// selectType gives the step s, a field selection or list index step below a
// JSON value, the type of the field form: a field of a dyn value is dyn. The checker types
// an index of a dyn value from how its result is used (tree["a"]["b"] ==
// "x" makes tree["a"] a map of strings), which a field selection never is.
func (w *keyChainWalker) selectType(s keyChainStep) {
	if isDynType(w.con.getType(s.operand)) {
		w.con.typeMap[s.node.GetId()] = dynType
	}
}

// isTableJSONColumn reports whether root, an identifier named table, is a
// row (its checked type is an object type, not a CEL map) and column is a
// JSON column of the schema the field form finds for it (isFieldJSON, keyed
// by the variable's name). A CEL map that shares its name with a table is
// not a row, and its index keeps its own form.
func (w *keyChainWalker) isTableJSONColumn(root *exprpb.Expr, table, column string) bool {
	if w.con.getType(root).GetMessageType() == "" {
		return false
	}
	return w.con.isFieldJSON(table, column)
}

// isJSONPathIndex reports whether expr is a list index step of a key chain
// (rewriteKeyChains): an index into a JSON list, kept as JSON, whose
// following keys continue the one path (SPEC.md, "JSON key chains", A chain
// after a list index). Its index is a constant that reads an element, one
// that reads nothing (isJSONNothingIndex) or an expression
// (isJSONComputedIndex).
func (con *converter) isJSONPathIndex(expr *exprpb.Expr) bool {
	c := expr.GetCallExpr()
	return c != nil && c.GetFunction() == operators.Index && len(c.GetArgs()) == 2 && con.jsonIndexSteps[expr.GetId()]
}

// chainHasJSONPathIndex reports whether a step of the chain expr, a run of
// field selections and list index steps, is a list index step.
func (con *converter) chainHasJSONPathIndex(expr *exprpb.Expr) bool {
	for e := expr; e != nil; {
		if con.isJSONPathIndex(e) {
			return true
		}
		sel := e.GetSelectExpr()
		if sel == nil {
			return false
		}
		e = sel.GetOperand()
	}
	return false
}

// jsonIndexPathSteps splits expr, a list index step (isJSONPathIndex), into
// the JSON value its path starts from and the path's segments, the index
// last (dialect.JSONPathIndex). A dialect without dialect.JSONListIndexWriter
// has no list index in a JSON path, and fails.
func (con *converter) jsonIndexPathSteps(expr *exprpb.Expr) (func() error, []string, error) {
	if _, ok := con.dialect.(dialect.JSONListIndexWriter); !ok {
		return nil, nil, fmt.Errorf("%w: a key after a list index of a JSON value", ErrUnsupportedDialectFeature)
	}
	// A step that reads nothing, or whose index is computed, has no
	// segment: the reads that take one write it themselves
	// (chainReadsNothing, jsonComputedPathSteps), and any other fails.
	if con.isJSONNothingIndex(expr) || con.isJSONComputedIndex(expr) {
		return nil, nil, fmt.Errorf("%w: this use of a JSON value read through a list index that is not a constant in range", ErrUnsupportedDialectFeature)
	}
	args := expr.GetCallExpr().GetArgs()
	writeBase, path, err := con.jsonArrayPathSteps(args[0])
	if err != nil {
		return nil, nil, err
	}
	return writeBase, append(path, dialect.JSONPathIndex(jsonIndexValue(args[1]))), nil
}

// validateJSONPathKeys validates each key of path, the JSON path that expr,
// a chain of field selections and list index steps, reads, as a JSON key. It
// tells a key from a list index step by the expression the segment comes
// from, never by its text: path ends with the steps of expr, the last segment
// for expr itself, and a segment that matches no list index step of the
// chain is a key, whatever it holds.
func (con *converter) validateJSONPathKeys(expr *exprpb.Expr, path []string) error {
	e := expr
	for i := len(path) - 1; i >= 0; i-- {
		if e != nil && con.isJSONPathIndex(e) {
			if n, ok := dialect.JSONPathIndexOf(path[i]); !ok || n != jsonIndexValue(e.GetCallExpr().GetArgs()[1]) {
				return fmt.Errorf("%w: list index step %q of a JSON path", ErrInvalidJSONPath, path[i])
			}
			e = e.GetCallExpr().GetArgs()[0]
			continue
		}
		if err := con.validateJSONKey(path[i]); err != nil {
			return err
		}
		if e != nil {
			e = e.GetSelectExpr().GetOperand()
		}
	}
	return nil
}

// jsonIndexValue is the value of a constant list index that isListIndexKey
// accepts: an int, a uint or an integral double from 0 to maxJSONListIndex.
// It is kept as a uint64, so no index is converted to a narrower or signed
// type and none can wrap around.
func jsonIndexValue(key *exprpb.Expr) uint64 {
	switch k := key.GetConstExpr().GetConstantKind().(type) {
	case *exprpb.Constant_Uint64Value:
		if k.Uint64Value <= maxJSONListIndex {
			return k.Uint64Value
		}
	case *exprpb.Constant_Int64Value:
		if k.Int64Value >= 0 && k.Int64Value <= maxJSONListIndex {
			return uint64(k.Int64Value)
		}
	case *exprpb.Constant_DoubleValue:
		// isListIndexKey accepts only an integral value in [0, 2^31).
		if d := k.DoubleValue; d >= 0 && d <= maxJSONListIndex && d == math.Trunc(d) {
			return uint64(d)
		}
	}
	return 0
}

// constListIndex is the value of the constant index of a list, c: an int, a
// uint or a double with an integral value, as CEL accepts each (any other
// constant is read as before). A uint or a
// double above the int range is refused as the int math.MaxInt64 is, and a
// double that is not integral as a fraction, so no index is converted to a
// wrong one: without this, GetInt64Value of a uint or double constant is 0,
// and tree.rows[1u] read element 0.
func constListIndex(c *exprpb.Constant) (int64, error) {
	switch k := c.GetConstantKind().(type) {
	case *exprpb.Constant_Int64Value:
		return k.Int64Value, nil
	case *exprpb.Constant_Uint64Value:
		if k.Uint64Value > math.MaxInt64 {
			return 0, fmt.Errorf("%w: array index overflow, list index %du does not fit an int", ErrInvalidArguments, k.Uint64Value)
		}
		return int64(k.Uint64Value), nil
	case *exprpb.Constant_DoubleValue:
		d := k.DoubleValue
		if d != math.Trunc(d) || math.IsInf(d, 0) || math.IsNaN(d) {
			return 0, fmt.Errorf("%w: list index %v is not an integer", ErrInvalidArguments, d)
		}
		if d < math.MinInt64 || d >= math.MaxInt64 {
			return 0, fmt.Errorf("%w: array index overflow, list index %v does not fit an int", ErrInvalidArguments, d)
		}
		return int64(d), nil
	}
	// Any other constant, such as the string key of a CEL map that shares
	// its name with a table, keeps the output it had (index 0).
	return c.GetInt64Value(), nil
}

// maxJSONListIndex is the largest list index a JSON path reads: PostgreSQL's
// -> of jsonb takes an int4, and jsonb -> bigint does not exist (conformance
// SPEC.md, "JSON key chains", List indexes that read nothing). No list
// reaches it.
const maxJSONListIndex = math.MaxInt32

// isListIndexKey reports whether key is a constant list index that can be a
// step of a JSON path: an int, a uint or a double with an integral value
// (tree.rows[1.0].a), as CEL accepts, from 0 to maxJSONListIndex.
func isListIndexKey(key *exprpb.Expr) bool {
	switch k := key.GetConstExpr().GetConstantKind().(type) {
	case *exprpb.Constant_Int64Value:
		return k.Int64Value >= 0 && k.Int64Value <= maxJSONListIndex
	case *exprpb.Constant_Uint64Value:
		return k.Uint64Value <= maxJSONListIndex
	case *exprpb.Constant_DoubleValue:
		d := k.DoubleValue
		return d >= 0 && d <= maxJSONListIndex && d == math.Trunc(d)
	}
	return false
}

// isNothingIndexKey reports whether key is a constant list index that CEL
// accepts in the checker and fails on every list: an int, a uint or a double
// that is negative, a fraction, or past maxJSONListIndex. A read through it
// is written NULL (conformance SPEC.md, "JSON key chains", List indexes that
// read nothing).
func isNothingIndexKey(key *exprpb.Expr) bool {
	switch key.GetConstExpr().GetConstantKind().(type) {
	case *exprpb.Constant_Int64Value, *exprpb.Constant_Uint64Value, *exprpb.Constant_DoubleValue:
		return !isListIndexKey(key)
	}
	return false
}

// isJSONNothingIndex reports whether expr is a list index step of a key
// chain that reads nothing (isNothingIndexKey).
func (con *converter) isJSONNothingIndex(expr *exprpb.Expr) bool {
	return con.jsonNothingSteps[expr.GetId()] && con.isJSONPathIndex(expr)
}

// isJSONComputedIndex reports whether expr is a list index step of a key
// chain whose index is not a constant.
func (con *converter) isJSONComputedIndex(expr *exprpb.Expr) bool {
	return con.jsonComputedSteps[expr.GetId()] && con.jsonIndexSteps[expr.GetId()]
}

// chainReadsNothing reports whether a step of the chain expr, a run of field
// selections and list index steps, is a list index that reads nothing: every
// read of expr is then NULL.
func (con *converter) chainReadsNothing(expr *exprpb.Expr) bool {
	for e := expr; e != nil; {
		if con.isJSONNothingIndex(e) {
			return true
		}
		switch {
		case e.GetSelectExpr() != nil:
			e = e.GetSelectExpr().GetOperand()
		case con.isJSONPathIndex(e):
			e = e.GetCallExpr().GetArgs()[0]
		default:
			return false
		}
	}
	return false
}
