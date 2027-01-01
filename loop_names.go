package cel2sql

import (
	"strconv"

	"cel.dev/cel-go/common/operators"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"

	"github.com/spandigital/cel2sql/v4/dialect"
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
	id      int64 // the comprehension's expression id
	iterVar string
	level   int
	rename  bool
}

// renameFoldedLoopVars also records, in the same walk, the operands compared
// by == or != with an iteration variable (converter.elementComparisons), so
// that comprehensionFormOf can tell, looking at each comparison once, whether
// a predicate compares the element with a dyn value.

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
	// ref, nested deeper than level: those inside which ref is read, bound
	// outside them.
	mark := func(ref string, level int) {
		stack := open[asciiLower(ref)]
		for i := len(stack) - 1; i >= 0; i-- {
			c := &comps[stack[i]]
			if c.level <= level {
				break
			}
			// One whose iteration variable is ref itself is marked too: the
			// level check has left out a reference bound by it, so ref is
			// bound outside it (a column alias may equal it exactly).
			if !c.rename {
				c.rename = true
				found = true
			}
		}
	}
	// recordElementComparison records, for the comprehension whose
	// iteration variable an operand of == or != names, the other operand
	// (converter.elementComparisons).
	recordElementComparison := func(call *exprpb.Expr_Call) {
		if f := call.GetFunction(); (f != operators.Equals && f != operators.NotEquals) || len(call.GetArgs()) != 2 {
			return
		}
		args := call.GetArgs()
		for i, arg := range args {
			ident := arg.GetIdentExpr()
			if ident == nil {
				continue
			}
			s := scope[ident.GetName()]
			if len(s) == 0 || s[len(s)-1].accu {
				continue
			}
			if con.elementComparisons == nil {
				con.elementComparisons = map[int64][]*exprpb.Expr{}
			}
			id := comps[s[len(s)-1].comp].id
			con.elementComparisons[id] = append(con.elementComparisons[id], args[1-i])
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
			comps = append(comps, loopComp{id: e.GetId(), iterVar: c.GetIterVar(), level: level})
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
			if call := e.GetCallExpr(); call != nil {
				recordElementComparison(call)
			}
			forEachChild(e, collect)
		}
	}
	collect(root)
	if !found {
		return
	}

	// The generated names, in the order the comprehensions begin. last keeps
	// the last suffix given to each base name, ASCII-folded, so that many
	// siblings renamed alike take linear time; the names below it are taken.
	generated := map[string]bool{} // folded
	last := map[string]int{}       // folded base -> last suffix
	maxLen := con.maxGeneratedNameLength()
	names := make([]string, len(comps))
	for i, c := range comps {
		if !c.rename {
			continue
		}
		key := asciiLower(c.iterVar)
		for n := last[key] + 1; ; n++ {
			name := generatedLoopName(c.iterVar, n, maxLen)
			folded := asciiLower(name)
			if !iterNames[folded] && !generated[folded] && !con.isEnvironmentName(name) {
				names[i] = name
				generated[folded] = true
				if con.generatedLoopNames == nil {
					con.generatedLoopNames = map[string]bool{}
				}
				con.generatedLoopNames[name] = true
				last[key] = n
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

// loopVariableValidator returns the validation of a CEL loop variable's
// name: the dialect's ValidateLoopVariableName where it has one
// (dialect.LoopVariableNameValidator: MySQL's 256-character and BigQuery's
// 300-character alias limits, OpenSearch's none), and ValidateFieldName otherwise. PostgreSQL thus refuses a loop variable
// past 63 bytes, which it would truncate (conformance SPEC.md, "Identifier
// length").
func loopVariableValidator(d dialect.Dialect) func(string) error {
	if v, ok := d.(dialect.LoopVariableNameValidator); ok {
		return v.ValidateLoopVariableName
	}
	return d.ValidateFieldName
}

// maxGeneratedNameLength returns the dialect's limit on the length of a
// generated name, 0 for none (conformance SPEC.md, "JSON lists"): PostgreSQL
// 63 bytes, MySQL 256 characters (dialect.GeneratedNameLengthLimiter),
// BigQuery 300, and none on SQLite, DuckDB and Spark.
func (con *converter) maxGeneratedNameLength() int {
	if l, ok := con.dialect.(dialect.GeneratedNameLengthLimiter); ok {
		return l.MaxGeneratedNameLength()
	}
	return con.dialect.MaxIdentifierLength()
}

// generatedLoopName returns base_n, the base shortened where that is longer
// than maxLen bytes (no limit where maxLen is 0 or less), so that the suffix
// fits: an identifier past the dialect's limit is refused. A CEL identifier
// is ASCII, so the base is cut at a byte.
func generatedLoopName(base string, n, maxLen int) string {
	suffix := "_" + strconv.Itoa(n)
	if maxLen > 0 && len(base)+len(suffix) > maxLen {
		keep := maxLen - len(suffix)
		if keep < 1 {
			keep = 1
		}
		if keep < len(base) {
			base = base[:keep]
		}
	}
	return base + suffix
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
