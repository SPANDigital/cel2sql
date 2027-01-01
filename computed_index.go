package cel2sql

import (
	"fmt"

	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// jsonComputedChain splits expr, a chain of field selections ending at, or
// being, a list index step whose index is not a constant
// (isJSONComputedIndex), into that step and the keys after it. It reports
// false where the chain holds no such step.
func (con *converter) jsonComputedChain(expr *exprpb.Expr) (*exprpb.Expr, []string, bool) {
	var rest []string
	for e := expr; e != nil; {
		if con.isJSONComputedIndex(e) {
			// The keys were gathered from the last one back.
			for i, j := 0, len(rest)-1; i < j; i, j = i+1, j-1 {
				rest[i], rest[j] = rest[j], rest[i]
			}
			return e, rest, true
		}
		sel := e.GetSelectExpr()
		if sel == nil {
			return nil, nil, false
		}
		rest = append(rest, sel.GetField())
		e = sel.GetOperand()
	}
	return nil, nil, false
}

// writeJSONComputedRead writes form of expr, a read through a computed index
// into a JSON list (jsonComputedChain), through
// dialect.JSONComputedIndexWriter (conformance SPEC.md, "Computed list
// indexes", An index into a JSON list). It reports false, and writes
// nothing, where expr holds no computed index step.
func (con *converter) writeJSONComputedRead(expr *exprpb.Expr, form dialect.JSONComputedIndexForm) (bool, error) {
	step, rest, ok := con.jsonComputedChain(expr)
	if !ok {
		return false, nil
	}
	cw, ok := con.dialect.(dialect.JSONComputedIndexWriter)
	if !ok || con.searchQuery() {
		return true, fmt.Errorf("%w: a computed index into a JSON list", ErrUnsupportedDialectFeature)
	}
	args := step.GetCallExpr().GetArgs()
	writeBase, list, err := con.jsonArrayPathSteps(args[0])
	if err != nil {
		return true, err
	}
	if err := con.validateJSONPathKeys(args[0], list); err != nil {
		return true, err
	}
	if err := con.validateJSONPathKeys(expr, rest); err != nil {
		return true, err
	}
	writeIndex, err := con.jsonComputedIndex(cw, args[1])
	if err != nil {
		return true, err
	}
	return true, cw.WriteJSONComputedIndexRead(&con.str, !con.jsonRootIsPlainJSON(args[0]), writeBase, list, writeIndex, rest, form)
}

// jsonComputedIndex returns the writer of K, the index of a computed step
// that is NULL wherever CEL fails on the index itself: for an int or a uint,
// the index bounded to 0..2147483647, and for a value read from JSON by keys
// (a dyn value, or an int of a map held in JSON), the JSON number checked for
// being integral and in that range. Any other index, a double, an element of
// a JSON list or a dyn value not read from JSON, fails.
func (con *converter) jsonComputedIndex(cw dialect.JSONComputedIndexWriter, index *exprpb.Expr) (func() error, error) {
	_, jsonRead := con.jsonTextAccessPath(index)
	switch con.getType(index).GetPrimitive() {
	case exprpb.Type_INT64, exprpb.Type_UINT64:
		// An int read from JSON, a key of a map<string, int> held in JSON,
		// is JSON text there (->> on PostgreSQL, a STRING on BigQuery), and
		// is read as a JSON number is, below.
		if !jsonRead && !con.isJSONListIndex(index) {
			return func() error {
				return cw.WriteJSONIntIndex(&con.str, func() error { return con.visit(index) })
			}, nil
		}
	default:
		if !isDynType(con.getType(index)) {
			jsonRead = false
		}
	}
	if !jsonRead {
		return nil, fmt.Errorf("%w: a computed index into a JSON list that is neither an int nor a JSON number", ErrUnsupportedDialectFeature)
	}
	writeBase, path, err := con.jsonValueSteps(index)
	if err != nil {
		return nil, err
	}
	if err := con.validateJSONPathKeys(index, path); err != nil {
		return nil, err
	}
	isJSONB := !con.jsonRootIsPlainJSON(index)
	return func() error {
		return cw.WriteJSONNumberIndex(&con.str, isJSONB, writeBase, path)
	}, nil
}

// writeJSONNothingRead writes NULL, a read through a list index that reads
// nothing (chainReadsNothing), on a dialect with JSON paths; a search-query
// dialect has no list index and fails (conformance SPEC.md, "JSON key
// chains", List indexes that read nothing).
func (con *converter) writeJSONNothingRead() error {
	if con.searchQuery() {
		return fmt.Errorf("%w: a list index of a JSON value", ErrUnsupportedDialectFeature)
	}
	con.str.WriteString("NULL")
	return nil
}

// writeJSONNothingNullTest writes the JSON null test of NULL, a read through
// a list index that reads nothing, keeping the form of the test:
// jsonb_typeof(NULL) = 'null' (dialect.JSONNullTestOfWriter).
func (con *converter) writeJSONNothingNullTest(value *exprpb.Expr, strict bool) error {
	isJSONB := !con.jsonRootIsPlainJSON(value)
	writeNull := func() error { return con.writeJSONNothingRead() }
	if strict {
		if vw, ok := con.dialect.(dialect.JSONValueNullTestOfWriter); ok {
			return vw.WriteJSONValueNullTestOf(&con.str, isJSONB, writeNull)
		}
		if _, ok := con.dialect.(dialect.JSONValueNullTestWriter); ok {
			return fmt.Errorf("%w: this use of a JSON value read through a list index that reads nothing", ErrUnsupportedDialectFeature)
		}
	}
	tw, ok := con.dialect.(dialect.JSONNullTestOfWriter)
	if !ok {
		return fmt.Errorf("%w: this use of a JSON value read through a list index that reads nothing", ErrUnsupportedDialectFeature)
	}
	return tw.WriteJSONNullTestOf(&con.str, isJSONB, writeNull)
}

// jsonEachColumns are the columns of the table json_each gives on SQLite and
// DuckDB, which a column the value sought names would be read as inside a
// subquery over json_each.
var jsonEachColumns = map[string]bool{
	"key": true, "value": true, "type": true, "atom": true, "id": true,
	"parent": true, "fullkey": true, "path": true, "json": true, "root": true,
	// SQLite's table-valued functions also have a rowid, by each of its
	// names.
	"rowid": true, "_rowid_": true, "oid": true,
}

// mayNameJSONEachColumn reports whether expr names, by an identifier written
// bare, a variable or an iteration variable whose SQL name (its column alias
// where it has one) is a column of json_each, ASCII case ignored: inside a
// subquery over json_each the name would read that column (converter uses
// dialect.JSONOuterMembershipWriter there). It decides by the identifiers
// of the expression, never by the SQL text.
func (con *converter) mayNameJSONEachColumn(expr *exprpb.Expr) bool {
	found := false
	stack := []*exprpb.Expr{expr}
	for len(stack) > 0 && !found {
		e := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch k := e.GetExprKind().(type) {
		case *exprpb.Expr_IdentExpr:
			name := k.IdentExpr.GetName()
			if alias, ok := con.columnAlias[name]; ok {
				name = alias
			}
			found = jsonEachColumns[asciiLower(name)]
		case *exprpb.Expr_SelectExpr:
			stack = append(stack, k.SelectExpr.GetOperand())
		case *exprpb.Expr_CallExpr:
			if t := k.CallExpr.GetTarget(); t != nil {
				stack = append(stack, t)
			}
			stack = append(stack, k.CallExpr.GetArgs()...)
		case *exprpb.Expr_ListExpr:
			stack = append(stack, k.ListExpr.GetElements()...)
		case *exprpb.Expr_StructExpr:
			for _, en := range k.StructExpr.GetEntries() {
				stack = append(stack, en.GetMapKey(), en.GetValue())
			}
		case *exprpb.Expr_ComprehensionExpr:
			c := k.ComprehensionExpr
			stack = append(stack, c.GetIterRange(), c.GetAccuInit(), c.GetLoopCondition(), c.GetLoopStep(), c.GetResult())
		}
	}
	return found
}
