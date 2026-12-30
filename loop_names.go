package cel2sql

import (
	"strconv"

	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
)

// This file holds the rule of conformance SPEC.md, "JSON lists", Two names
// that differ only in case, both read.
//
// In ["x"].exists(Y, doc.labels.exists(y, y == Y)) CEL sees two variables,
// but PostgreSQL folds an unquoted name to lower case, and SQLite, DuckDB,
// Spark and BigQuery resolve aliases, columns or lambda parameters without
// regard to case: y = Y compares the element with itself. So the SQL name of
// an iteration variable that equals, ignoring ASCII case, a name referenced
// inside its comprehension (an outer iteration variable or a variable of the
// environment) is the first free generated name, y_1, y_2, ... A free name
// equals, ignoring case, no variable of the environment, no iteration
// variable of the expression and no name generated earlier, so it collides
// with nothing. The rule holds on every dialect.
//
// The renaming is done on the AST before conversion, which the converter
// owns (foldEmptyLists rewrites it too): the comprehension's iteration
// variable and every reference bound to it take the generated name.

// loopScope is one binding of a name by a comprehension around a node.
type loopScope struct {
	comp  int  // index into the comprehensions, in pre-order
	level int  // nesting level of the comprehension
	accu  bool // the accumulator variable, which is never renamed
}

// loopComp is a comprehension met by renameFoldedLoopVars.
type loopComp struct {
	iterVar string
	level   int
	rename  bool
}

// renameFoldedLoopVars renames, in root, each iteration variable that equals,
// ignoring ASCII case, a name referenced inside its comprehension and bound
// outside it, to the first free generated name. It walks the AST twice,
// visiting each node once per walk; a reference looks only at the open
// comprehensions whose iteration variable folds to its name. It needs
// freeNames (collectFreeNames), and stops below the depth limit, past which
// the conversion fails.
func (con *converter) renameFoldedLoopVars(root *exprpb.Expr) {
	var comps []loopComp
	iterNames := map[string]bool{} // folded
	scope := map[string][]loopScope{}
	open := map[string][]int{} // folded iteration variable -> open comprehensions
	found := false
	nesting := 0

	// mark marks the open comprehensions whose iteration variable folds to
	// ref, and is not ref, nested deeper than level: those inside which ref
	// is read, bound outside them.
	mark := func(ref string, level int) {
		stack := open[asciiLower(ref)]
		for i := len(stack) - 1; i >= 0; i-- {
			c := &comps[stack[i]]
			if c.level <= level {
				break
			}
			if c.iterVar != ref && !c.rename {
				c.rename = true
				found = true
			}
		}
	}
	depth := 0
	var collect func(e *exprpb.Expr)
	collect = func(e *exprpb.Expr) {
		if e == nil || depth > con.maxDepth {
			return
		}
		depth++
		defer func() { depth-- }()
		switch kind := e.GetExprKind().(type) {
		case *exprpb.Expr_IdentExpr:
			name := kind.IdentExpr.GetName()
			level := -1
			if s := scope[name]; len(s) > 0 {
				level = s[len(s)-1].level
			} else if target, ok := con.columnAlias[name]; ok {
				// A variable of the environment is written with its column
				// alias, the SQL name that may collide.
				mark(target, level)
			}
			mark(name, level)
		case *exprpb.Expr_ComprehensionExpr:
			c := kind.ComprehensionExpr
			collect(c.GetIterRange())
			collect(c.GetAccuInit())
			// The level is the number of comprehensions open around it.
			idx, level := len(comps), nesting
			comps = append(comps, loopComp{iterVar: c.GetIterVar(), level: level})
			folded := asciiLower(c.GetIterVar())
			iterNames[folded] = true
			scope[c.GetIterVar()] = append(scope[c.GetIterVar()], loopScope{comp: idx, level: level})
			scope[c.GetAccuVar()] = append(scope[c.GetAccuVar()], loopScope{comp: idx, level: level, accu: true})
			open[folded] = append(open[folded], idx)
			nesting++
			collect(c.GetLoopCondition())
			collect(c.GetLoopStep())
			collect(c.GetResult())
			nesting--
			open[folded] = open[folded][:len(open[folded])-1]
			scope[c.GetAccuVar()] = scope[c.GetAccuVar()][:len(scope[c.GetAccuVar()])-1]
			scope[c.GetIterVar()] = scope[c.GetIterVar()][:len(scope[c.GetIterVar()])-1]
		default:
			forEachChild(e, collect)
		}
	}
	collect(root)
	if !found {
		return
	}

	// The generated names, in the order the comprehensions begin.
	generated := map[string]bool{} // folded
	names := make([]string, len(comps))
	for i, c := range comps {
		if !c.rename {
			continue
		}
		for n := 1; ; n++ {
			name := c.iterVar + "_" + strconv.Itoa(n)
			folded := asciiLower(name)
			if !iterNames[folded] && !generated[folded] && !con.isEnvironmentName(name) {
				names[i] = name
				generated[folded] = true
				break
			}
		}
	}

	// The comprehensions are met in the same order as in collect.
	next := 0
	bound := map[string][]loopScope{}
	depth = 0
	var rename func(e *exprpb.Expr)
	rename = func(e *exprpb.Expr) {
		if e == nil || depth > con.maxDepth {
			return
		}
		depth++
		defer func() { depth-- }()
		switch kind := e.GetExprKind().(type) {
		case *exprpb.Expr_IdentExpr:
			if s := bound[kind.IdentExpr.GetName()]; len(s) > 0 {
				if b := s[len(s)-1]; !b.accu && names[b.comp] != "" {
					kind.IdentExpr.Name = names[b.comp]
				}
			}
		case *exprpb.Expr_ComprehensionExpr:
			c := kind.ComprehensionExpr
			rename(c.GetIterRange())
			rename(c.GetAccuInit())
			idx := next
			next++
			iterVar, accuVar := c.GetIterVar(), c.GetAccuVar()
			bound[iterVar] = append(bound[iterVar], loopScope{comp: idx})
			bound[accuVar] = append(bound[accuVar], loopScope{comp: idx, accu: true})
			rename(c.GetLoopCondition())
			rename(c.GetLoopStep())
			rename(c.GetResult())
			bound[accuVar] = bound[accuVar][:len(bound[accuVar])-1]
			bound[iterVar] = bound[iterVar][:len(bound[iterVar])-1]
			if names[idx] != "" {
				c.IterVar = names[idx]
			}
		default:
			forEachChild(e, rename)
		}
	}
	rename(root)
}

// forEachChild calls f on each direct child of e that is not a
// comprehension's part: the operand of a selection, the target and arguments
// of a call, the elements of a list and the keys and values of a struct or map.
func forEachChild(e *exprpb.Expr, f func(*exprpb.Expr)) {
	switch kind := e.GetExprKind().(type) {
	case *exprpb.Expr_SelectExpr:
		f(kind.SelectExpr.GetOperand())
	case *exprpb.Expr_CallExpr:
		if t := kind.CallExpr.GetTarget(); t != nil {
			f(t)
		}
		for _, a := range kind.CallExpr.GetArgs() {
			f(a)
		}
	case *exprpb.Expr_ListExpr:
		for _, el := range kind.ListExpr.GetElements() {
			f(el)
		}
	case *exprpb.Expr_StructExpr:
		for _, en := range kind.StructExpr.GetEntries() {
			if k := en.GetMapKey(); k != nil {
				f(k)
			}
			f(en.GetValue())
		}
	}
}
