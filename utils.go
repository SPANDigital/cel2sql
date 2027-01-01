package cel2sql

import (
	"fmt"
	"regexp"
	"strings"

	"cel.dev/cel-go/common/operators"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
)

// Type checking utilities

// isMapType checks if a type is a map type
func isMapType(typ *exprpb.Type) bool {
	_, ok := typ.TypeKind.(*exprpb.Type_MapType_)
	return ok
}

// isDynType checks if a type is dyn, as a value read from a JSON column is.
func isDynType(typ *exprpb.Type) bool {
	_, ok := typ.GetTypeKind().(*exprpb.Type_Dyn)
	return ok
}

// isListType checks if a type is a list/array type
func isListType(typ *exprpb.Type) bool {
	_, ok := typ.TypeKind.(*exprpb.Type_ListType_)
	return ok
}

// Expression type checking utilities

// isNullLiteral checks if an expression is a NULL literal
func isNullLiteral(node *exprpb.Expr) bool {
	_, isConst := node.ExprKind.(*exprpb.Expr_ConstExpr)
	if !isConst {
		return false
	}
	_, isNull := node.GetConstExpr().ConstantKind.(*exprpb.Constant_NullValue)
	return isNull
}

// isBoolLiteral checks if an expression is a boolean literal
func isBoolLiteral(node *exprpb.Expr) bool {
	_, isConst := node.ExprKind.(*exprpb.Expr_ConstExpr)
	if !isConst {
		return false
	}
	_, isBool := node.GetConstExpr().ConstantKind.(*exprpb.Constant_BoolValue)
	return isBool
}

// isStringLiteral checks if an expression is a string literal
func isStringLiteral(node *exprpb.Expr) bool {
	_, isConst := node.ExprKind.(*exprpb.Expr_ConstExpr)
	if !isConst {
		return false
	}
	_, isString := node.GetConstExpr().ConstantKind.(*exprpb.Constant_StringValue)
	return isString
}

// isFieldAccessExpression checks if an expression is a field access (like trigram.cell[0].value)
func isFieldAccessExpression(expr *exprpb.Expr) bool {
	switch expr.GetExprKind().(type) {
	case *exprpb.Expr_SelectExpr:
		return true
	case *exprpb.Expr_CallExpr:
		// Check if it's an array index access
		call := expr.GetCallExpr()
		if call.GetFunction() == operators.Index {
			return true
		}
	}
	return false
}

// JSON key validation and extraction

// jsonKeyRegexp is the form of a JSON key that the converter writes: a plain
// name, so that it can be written inside a quoted path without escaping.
var jsonKeyRegexp = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// validateJSONKey validates a key of a JSON value (conformance SPEC.md,
// "Reserved words", JSON keys) on a dialect that writes keys as data inside
// a quoted string or path: it must be a plain name, and no reserved word and
// no limit on the length of a column applies to it. A dialect that writes a
// key bare implements dialect.JSONKeyValidator instead
// (converter.validateJSONKey).
func validateJSONKey(name string) error {
	if len(name) == 0 {
		return fmt.Errorf("%w: JSON key cannot be empty", ErrInvalidFieldName)
	}
	if !jsonKeyRegexp.MatchString(name) {
		return fmt.Errorf("%w: JSON key \"%s\" must start with a letter or underscore and contain only alphanumeric characters and underscores", ErrInvalidFieldName, name)
	}
	return nil
}

// extractFieldName extracts the key of a map index from a string literal
// expression. The caller validates it, as a JSON key or as a field name
// depending on how it is written.
func extractFieldName(node *exprpb.Expr) (string, error) {
	if !isStringLiteral(node) {
		return "", fmt.Errorf("%w: expected string literal for field name, got %T", ErrInvalidFieldName, node.ExprKind)
	}
	return node.GetConstExpr().GetStringValue(), nil
}

// Numeric comparison utilities

// isNumericComparison checks if an operator is a numeric comparison
func isNumericComparison(op string) bool {
	return op == operators.Greater || op == operators.GreaterEquals ||
		op == operators.Less || op == operators.LessEquals ||
		op == operators.Equals || op == operators.NotEquals
}

// isNumericType checks if a type represents a numeric value
func isNumericType(typ *exprpb.Type) bool {
	if typ == nil {
		return false
	}
	primitive := typ.GetPrimitive()
	return primitive == exprpb.Type_INT64 ||
		primitive == exprpb.Type_UINT64 ||
		primitive == exprpb.Type_DOUBLE
}

// String pattern utilities

// escapeLikePattern escapes the characters that are special inside a LIKE
// pattern: % (any sequence), _ (any single character) and \ (the escape).
//
// It returns the pattern's value, not SQL text. Quoting it as a string literal
// is the dialect's job (WriteStringLiteral), because the rules for quotes and
// backslashes inside a literal differ between databases.
func escapeLikePattern(pattern string) string {
	// Escape backslashes first, then % and _
	escaped := strings.ReplaceAll(pattern, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `%`, `\%`)
	escaped = strings.ReplaceAll(escaped, `_`, `\_`)
	return escaped
}
