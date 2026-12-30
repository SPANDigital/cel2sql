package cel2sql

import (
	"fmt"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
)

// astDepthFactor bounds the depth of the AST that Convert takes, before it
// converts it to protobuf form, at this many times the depth limit. The
// limit counts visits, and a node the converter visits once may stand on a
// few AST levels (a comprehension's step, accumulator and result); four
// times the limit admits every expression the visitor accepts.
const astDepthFactor = 4

// checkASTDepth fails with ErrMaxDepthExceeded where ast is deeper than
// astDepthFactor times maxDepth, and with ErrInvalidFieldName where an
// iteration variable's name fails validate (loopVariableValidator: the
// dialect's limit on an alias, not on a column name): every dialect writes it raw, as the alias of a source
// or the parameter of a lambda. cel-go's conversion of an AST to protobuf
// form (cel.AstToCheckedExpr), and the passes before the visitor, recurse
// once per level, so an AST built by hand, which the CEL parser's own depth
// limit never saw, could otherwise exhaust the stack before the visitor's
// depth check. The walk is iterative, and visits each node once.
func checkASTDepth(ast *cel.Ast, maxDepth int, validate func(string) error) error {
	if ast == nil || ast.NativeRep() == nil {
		return nil
	}
	limit := astDepthFactor * maxDepth
	type item struct {
		e     celast.Expr
		depth int
	}
	stack := []item{{ast.NativeRep().Expr(), 1}}
	for len(stack) > 0 {
		it := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if it.e == nil {
			continue
		}
		if it.depth > limit {
			return fmt.Errorf("%w: expression depth exceeds limit of %d", ErrMaxDepthExceeded, limit)
		}
		push := func(e celast.Expr) { stack = append(stack, item{e, it.depth + 1}) }
		switch it.e.Kind() {
		case celast.CallKind:
			c := it.e.AsCall()
			if c.IsMemberFunction() {
				push(c.Target())
			}
			for _, a := range c.Args() {
				push(a)
			}
		case celast.SelectKind:
			push(it.e.AsSelect().Operand())
		case celast.ListKind:
			for _, el := range it.e.AsList().Elements() {
				push(el)
			}
		case celast.MapKind:
			for _, en := range it.e.AsMap().Entries() {
				push(en.AsMapEntry().Key())
				push(en.AsMapEntry().Value())
			}
		case celast.StructKind:
			for _, f := range it.e.AsStruct().Fields() {
				push(f.AsStructField().Value())
			}
		case celast.ComprehensionKind:
			c := it.e.AsComprehension()
			for _, name := range []string{c.IterVar(), c.IterVar2()} {
				if name == "" {
					continue
				}
				if err := validate(name); err != nil {
					return fmt.Errorf("%w: iteration variable: %w", ErrInvalidFieldName, err)
				}
			}
			push(c.IterRange())
			push(c.AccuInit())
			push(c.LoopCondition())
			push(c.LoopStep())
			push(c.Result())
		}
	}
	return nil
}
