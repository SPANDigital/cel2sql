package cel2sql

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"cel.dev/cel-go/common/operators"

	"github.com/spandigital/cel2sql/v4/dialect"

	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"
)

// Constants for PostgreSQL JSON functions
const (
	jsonArrayElements      = "json_array_elements"
	jsonbArrayElements     = "jsonb_array_elements"
	jsonArrayElementsText  = "json_array_elements_text"
	jsonbArrayElementsText = "jsonb_array_elements_text"
)

// shouldUseJSONPath determines if we should use JSON path operators for field access.
// This function checks if the operand represents a JSON/JSONB field using schema
// information or the WithJSONVariables option for flat JSONB variables.
func (con *converter) shouldUseJSONPath(operand *exprpb.Expr, _ string) bool {
	// Classified once, for the whole chain, by rewriteKeyChains.
	if con.jsonValues[operand.GetId()] {
		return true
	}
	// Check if the operand is a flat variable declared as JSONB via WithJSONVariables
	if identExpr := operand.GetIdentExpr(); identExpr != nil {
		if con.isJSONVariable(identExpr.GetName()) {
			return true
		}
	}

	// Check if the operand is a direct table.column access where column is JSON
	if selectExpr := operand.GetSelectExpr(); selectExpr != nil {
		// For obj.metadata, check if metadata is a JSON column in obj table
		if tableName, fieldName, ok := con.getTableAndFieldFromSelectChain(operand); ok {
			// Use schema information to determine if this field is JSON
			isJSON := con.isFieldJSON(tableName, fieldName)
			con.logger.LogAttrs(context.Background(), slog.LevelDebug,
				"JSON path detection",
				slog.String("table", tableName),
				slog.String("field", fieldName),
				slog.Bool("is_json", isJSON),
			)
			if isJSON {
				return true
			}
			// If the root identifier is a JSONB variable (WithJSONVariables),
			// the whole chain should use JSON operators.
			if con.isJSONVariable(tableName) {
				return true
			}
		}

		// Check if there's a JSON field somewhere in the operand chain
		if con.hasJSONFieldInChain(operand) {
			con.logger.Debug("JSON field detected in select chain")
			return true
		}
	}

	return false
}

// validateJSONKey validates a key of a JSON value (conformance SPEC.md,
// "Reserved words", JSON keys): with the dialect's dialect.JSONKeyValidator
// where it has one (OpenSearch, which writes a key bare as a segment of a
// path), and otherwise as a plain name that meets no list of reserved words
// and no limit on the length of a column, since the key is written as data
// inside a quoted string or path.
func (con *converter) validateJSONKey(name string) error {
	if v, ok := con.dialect.(dialect.JSONKeyValidator); ok {
		if err := v.ValidateJSONKey(name); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidFieldName, err)
		}
		return nil
	}
	return validateJSONKey(name)
}

// isJSONVariable checks if a variable name was declared as JSONB via WithJSONVariables.
func (con *converter) isJSONVariable(name string) bool {
	// An iteration variable hides a variable of the environment with its
	// name, a JSON variable too (conformance SPEC.md, "JSON lists", An
	// iteration variable with the name of a variable). One bound to JSON
	// documents behaves exactly like one declared through WithJSONVariables,
	// for as long as its body is written.
	if con.iterVars[name] {
		return con.jsonIterVars[name]
	}
	return con.jsonVars[name]
}

// isJSONListVariable reports whether expr is a variable of the environment
// declared through WithJSONVariables whose type is dyn, used as a list: a JSON
// column that holds a list, read as a list under a key is, with the column in
// place of the path (conformance SPEC.md, "JSON lists", A JSON list that is a
// variable).
func (con *converter) isJSONListVariable(expr *exprpb.Expr) bool {
	ident := expr.GetIdentExpr()
	if ident == nil || con.iterVars[ident.GetName()] || !con.jsonVars[ident.GetName()] {
		return false
	}
	return isDynType(con.getType(expr))
}

// hasJSONFieldInChain checks if there's a JSON field anywhere in the select expression chain
func (con *converter) hasJSONFieldInChain(expr *exprpb.Expr) bool {
	// Classified once, for the whole chain, by rewriteKeyChains.
	if expr.GetSelectExpr() != nil && con.jsonValues[expr.GetId()] {
		return true
	}
	// A list index step of a JSON value (converter.isJSONPathIndex) is
	// within a JSON chain, as in has(tree.rows[0].a).
	if con.isJSONPathIndex(expr) {
		return true
	}
	if selectExpr := expr.GetSelectExpr(); selectExpr != nil {
		operand := selectExpr.GetOperand()

		// Check if this is a table.field access where field is JSON
		if identExpr := operand.GetIdentExpr(); identExpr != nil {
			tableName := identExpr.GetName()
			field := selectExpr.GetField()
			if con.isFieldJSON(tableName, field) {
				return true
			}
			// Check if the root identifier was declared as a JSON variable
			// via WithJSONVariables (e.g., tags.corpus.section).
			if con.isJSONVariable(tableName) {
				return true
			}
		}

		// Recursively check the operand
		return con.hasJSONFieldInChain(operand)
	}

	return false
}

// isNestedJSONAccess checks if this is nested JSON field access like settings.permissions
func (con *converter) isNestedJSONAccess(expr *exprpb.Expr) bool {
	if selectExpr := expr.GetSelectExpr(); selectExpr != nil {
		// Check if there's a JSON field somewhere in the chain
		return con.hasJSONFieldInChain(selectExpr.GetOperand())
	}
	return false
}

// visitNestedJSONForArray handles nested JSON access for array operations
func (con *converter) visitNestedJSONForArray(expr *exprpb.Expr) error {
	if con.isJSONListVariable(expr) {
		return con.visit(expr)
	}
	// An element at a list index step is read as JSON through its path.
	if expr.GetSelectExpr() == nil && !con.isJSONPathIndex(expr) {
		return fmt.Errorf("%w: expected select expression for nested JSON access", ErrInvalidJSONPath)
	}

	// For array operations, we need to use -> throughout to preserve JSON type
	// Use a specialized builder that doesn't convert to text
	if pw, ok := con.dialect.(dialect.JSONPathAccessWriter); ok {
		writeBase, path, err := con.jsonArrayPathSteps(expr)
		if err != nil {
			return err
		}
		if len(path) == 0 {
			return writeBase()
		}
		return con.writeJSONPathAccess(pw, expr, writeBase, path, false)
	}
	if expr.GetSelectExpr() == nil {
		return fmt.Errorf("%w: a list index of a JSON value", ErrUnsupportedDialectFeature)
	}
	return con.buildJSONPathForArray(expr)
}

// jsonArrayPathSteps splits the access that buildJSONPathForArray writes into
// its base and the fields below it, for a dialect.JSONPathAccessWriter. It
// follows the same rules: table.jsonfield is the base itself, with no field
// below it.
func (con *converter) jsonArrayPathSteps(expr *exprpb.Expr) (func() error, []string, error) {
	if con.isJSONListVariable(expr) {
		return func() error { return con.visit(expr) }, nil, nil
	}
	// A list index step, as the operand of has(tree.rows[0].a) or of a
	// second index in tree.rows[0][0].a, is a segment of the same path.
	if con.isJSONPathIndex(expr) {
		return con.jsonIndexPathSteps(expr)
	}
	selectExpr := expr.GetSelectExpr()
	if selectExpr == nil {
		return nil, nil, fmt.Errorf("%w: expected select expression for JSON array path", ErrInvalidJSONPath)
	}
	operand := selectExpr.GetOperand()
	field := selectExpr.GetField()
	if con.isJSONPathIndex(operand) {
		writeBase, path, err := con.jsonIndexPathSteps(operand)
		if err != nil {
			return nil, nil, err
		}
		return writeBase, append(path, field), nil
	}
	if operand.GetSelectExpr() != nil && con.hasJSONFieldInChain(operand) {
		writeBase, path, err := con.jsonArrayPathSteps(operand)
		if err != nil {
			return nil, nil, err
		}
		return writeBase, append(path, field), nil
	}
	// A JSON variable (WithJSONVariables) is the JSON value itself, and its
	// field is the first step below it.
	if operandIdent := operand.GetIdentExpr(); operandIdent != nil && !con.isJSONVariable(operandIdent.GetName()) {
		tableName := operandIdent.GetName()
		return func() error {
			return con.writeTableColumn(tableName, field)
		}, nil, nil
	}
	return func() error { return con.visit(operand) }, []string{field}, nil
}

// writeTableColumn writes table.column, the base of a JSON access that the
// converter writes itself rather than through visitIdent and visitSelect, so
// it validates both names as they do: a checked AST with unsafe names and a
// matching schema would otherwise put them into the SQL unescaped.
func (con *converter) writeTableColumn(table, column string) error {
	for _, name := range []string{table, column} {
		if err := con.dialect.ValidateFieldName(name); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidFieldName, err)
		}
	}
	con.str.WriteString(table)
	con.str.WriteString(".")
	con.str.WriteString(column)
	return nil
}

// buildJSONPathForArray constructs a JSON path for array operations, using -> throughout
func (con *converter) buildJSONPathForArray(expr *exprpb.Expr) error {
	// A chain after a list index is one path, written only by a
	// dialect.JSONPathAccessWriter with a dialect.JSONListIndexWriter.
	if con.chainHasJSONPathIndex(expr) {
		return fmt.Errorf("%w: a key after a list index of a JSON value", ErrUnsupportedDialectFeature)
	}
	selectExpr := expr.GetSelectExpr()
	if selectExpr == nil {
		return fmt.Errorf("%w: expected select expression for JSON array path", ErrInvalidJSONPath)
	}

	operand := selectExpr.GetOperand()
	field := selectExpr.GetField()

	// Check if the operand is also a select expression (nested access)
	if operandSelect := operand.GetSelectExpr(); operandSelect != nil {
		// This is nested access - recursively build the path for the operand
		if con.hasJSONFieldInChain(operand) {
			// Add intermediate JSON path operator (always non-final for arrays)
			return con.dialect.WriteJSONFieldAccess(&con.str, func() error {
				return con.buildJSONPathForArray(operand)
			}, field, false)
		}
	}

	// Check if this is the base table.jsonfield access. A JSON variable
	// (WithJSONVariables) is the JSON value itself, and falls through.
	if operandIdent := operand.GetIdentExpr(); operandIdent != nil && !con.isJSONVariable(operandIdent.GetName()) {
		// This is table.jsonfield - use normal table.field syntax for the base
		return con.writeTableColumn(operandIdent.GetName(), field)
	}

	// For other cases, visit the operand and add JSON operator
	return con.dialect.WriteJSONFieldAccess(&con.str, func() error {
		return con.visit(operand)
	}, field, false)
}

// isJSONArrayField determines if the expression refers to a JSON/JSONB array field
func (con *converter) isJSONArrayField(expr *exprpb.Expr) bool {
	// Check if this is a field selection on a JSON field
	if selectExpr := expr.GetSelectExpr(); selectExpr != nil {
		// Get the operand (the table/object being accessed)
		operand := selectExpr.GetOperand()
		field := selectExpr.GetField()

		// Check if the operand is an identifier (table name)
		if identExpr := operand.GetIdentExpr(); identExpr != nil {
			tableName := identExpr.GetName()

			// Use schema information to check if this is an array field
			return con.isFieldArray(tableName, field) && con.isFieldJSON(tableName, field)
		}

		// For nested JSON access, we can't determine array status without schema
		// Return false - schema must be provided for JSON array detection
	}

	return false
}

// isJSONBField determines if the expression refers to a JSONB field (vs JSON field)
func (con *converter) isJSONBField(expr *exprpb.Expr) bool {
	// A variable declared through WithJSONVariables is itself a JSONB column;
	// an iteration variable over the elements of a json column is json.
	if identExpr := expr.GetIdentExpr(); identExpr != nil {
		name := identExpr.GetName()
		return con.isJSONVariable(name) && !con.plainJSONIterVars[name]
	}

	// Check if this is a field selection on a JSONB field
	if selectExpr := expr.GetSelectExpr(); selectExpr != nil {
		operand := selectExpr.GetOperand()
		field := selectExpr.GetField()

		// Check if the operand is an identifier (table name)
		if identExpr := operand.GetIdentExpr(); identExpr != nil {
			tableName := identExpr.GetName()
			// Use schema information to check if this is a JSONB field
			return con.isFieldJSONB(tableName, field)
		}

		// For nested access, check if the parent is JSONB using schema
		if nestedSelectExpr := operand.GetSelectExpr(); nestedSelectExpr != nil {
			if parentIdentExpr := nestedSelectExpr.GetOperand().GetIdentExpr(); parentIdentExpr != nil {
				tableName := parentIdentExpr.GetName()
				parentField := nestedSelectExpr.GetField()
				return con.isFieldJSONB(tableName, parentField)
			}
		}
	}
	return false
}

// getJSONArrayFunction returns the appropriate PostgreSQL function for JSON
// array operations. The schema's element type decides whether the elements are
// taken as text or as JSON; where the schema gives none, untypedAsText does:
// it is true when the elements are compared with a scalar, which says what
// they are (SPEC.md of the conformance suite, "JSON lists").
func (con *converter) getJSONArrayFunction(expr *exprpb.Expr, untypedAsText bool) string {
	// Determine if this is JSON or JSONB based on the field
	isJSONB := con.isJSONBField(expr)

	if selectExpr := expr.GetSelectExpr(); selectExpr != nil {
		field := selectExpr.GetField()
		operand := selectExpr.GetOperand()

		// Use schema information to determine element type
		if identExpr := operand.GetIdentExpr(); identExpr != nil {
			tableName := identExpr.GetName()
			elementType := con.getFieldElementType(tableName, field)

			if elementType != "" {
				// Determine if this is a simple type (text, numbers) or complex (json/jsonb)
				simpleTypes := map[string]bool{
					"text":    true,
					"varchar": true,
					"integer": true,
					"bigint":  true,
					"numeric": true,
					"decimal": true,
					"real":    true,
					"double":  true,
				}

				if simpleTypes[elementType] {
					// Simple types: use text extraction
					if isJSONB {
						return jsonbArrayElementsText
					}
					return jsonArrayElementsText
				}

				// Complex types (json, jsonb, composite): use object extraction
				if isJSONB {
					return jsonbArrayElements
				}
				return jsonArrayElements
			}
		}
	}

	if untypedAsText {
		if isJSONB {
			return jsonbArrayElementsText
		}
		return jsonArrayElementsText
	}
	// Default based on field type when schema not available
	if isJSONB {
		return jsonbArrayElements
	}
	return jsonArrayElements
}

// buildJSONPath constructs the full JSON path for nested field access
func (con *converter) buildJSONPath(expr *exprpb.Expr) error {
	con.logger.Debug("building JSON path for nested access")
	if con.chainReadsNothing(expr) {
		return con.writeJSONNothingRead()
	}
	if ok, err := con.writeJSONComputedRead(expr, dialect.JSONComputedIndexText); ok {
		return err
	}
	if pw, ok := con.dialect.(dialect.JSONPathAccessWriter); ok {
		writeBase, path, err := con.jsonPathSteps(expr)
		if err != nil {
			return err
		}
		if err := con.validateJSONPathKeys(expr, path); err != nil {
			return err
		}
		return con.writeJSONPathAccess(pw, expr, writeBase, path, true)
	}
	return con.buildJSONPathInternal(expr, true)
}

// writeJSONPathAccess writes the access of path below writeBase's value,
// the JSON value that expr reads, through dialect.JSONPathAccessTypedWriter
// where the dialect has it.
func (con *converter) writeJSONPathAccess(pw dialect.JSONPathAccessWriter, expr *exprpb.Expr, writeBase func() error, path []string, isFinal bool) error {
	if tw, ok := con.dialect.(dialect.JSONPathAccessTypedWriter); ok {
		return tw.WriteJSONPathAccessTyped(&con.str, !con.jsonRootIsPlainJSON(expr), writeBase, path, isFinal)
	}
	return pw.WriteJSONPathAccess(&con.str, writeBase, path, isFinal)
}

// jsonPathSteps splits the access that buildJSONPathInternal writes into its
// base and the one or more fields below it, for a
// dialect.JSONPathAccessWriter. It follows the same rules for where the JSON
// value starts.
func (con *converter) jsonPathSteps(expr *exprpb.Expr) (func() error, []string, error) {
	selectExpr := expr.GetSelectExpr()
	if selectExpr == nil {
		return nil, nil, fmt.Errorf("%w: expected select expression for JSON path", ErrInvalidJSONPath)
	}
	operand := selectExpr.GetOperand()
	field := selectExpr.GetField()
	if con.isJSONPathIndex(operand) {
		writeBase, path, err := con.jsonIndexPathSteps(operand)
		if err != nil {
			return nil, nil, err
		}
		return writeBase, append(path, field), nil
	}
	if operandSelect := operand.GetSelectExpr(); operandSelect != nil {
		if tableName, columnName, ok := con.getTableAndFieldFromSelectChain(operand); ok && !con.isJSONVariable(tableName) {
			return func() error {
				return con.writeTableColumn(tableName, columnName)
			}, []string{field}, nil
		}
		if con.shouldUseJSONPath(operandSelect.GetOperand(), operandSelect.GetField()) {
			writeBase, path, err := con.jsonPathSteps(operand)
			if err != nil {
				return nil, nil, err
			}
			return writeBase, append(path, field), nil
		}
	}
	return func() error { return con.visit(operand) }, []string{field}, nil
}

// buildJSONPathInternal is the internal implementation that tracks if this is the final field
func (con *converter) buildJSONPathInternal(expr *exprpb.Expr, isFinalField bool) error {
	// A chain after a list index is one path, written only by a
	// dialect.JSONPathAccessWriter with a dialect.JSONListIndexWriter.
	if con.chainHasJSONPathIndex(expr) {
		return fmt.Errorf("%w: a key after a list index of a JSON value", ErrUnsupportedDialectFeature)
	}
	selectExpr := expr.GetSelectExpr()
	if selectExpr == nil {
		return fmt.Errorf("%w: expected select expression for JSON path", ErrInvalidJSONPath)
	}

	operand := selectExpr.GetOperand()
	field := selectExpr.GetField()
	// Each key of the path, the inner ones too, which visitSelect does not
	// see (conformance SPEC.md, "Reserved words", JSON keys).
	if err := con.validateJSONKey(field); err != nil {
		return err
	}

	// Check if the operand is also a select expression (nested access)
	if operandSelect := operand.GetSelectExpr(); operandSelect != nil {
		// Check if this is a direct table.column access (e.g., obj.metadata)
		// If so, we should NOT apply JSON operators to this level.
		// Skip this shortcut when the root is a flat JSONB variable (WithJSONVariables);
		// those should produce JSON operators all the way down (tags->'corpus'->>'section').
		if tableName, columnName, ok := con.getTableAndFieldFromSelectChain(operand); ok && !con.isJSONVariable(tableName) {
			// This is table.column where column is JSON/JSONB
			// Render as table.column without JSON operators, then add JSON operator for the current field
			return con.dialect.WriteJSONFieldAccess(&con.str, func() error {
				return con.writeTableColumn(tableName, columnName)
			}, field, isFinalField)
		}

		// This is deeper nesting like table.jsonfield.subfield.finalfield
		// We need to determine if the operand is JSON-related
		if con.shouldUseJSONPath(operandSelect.GetOperand(), operandSelect.GetField()) {
			// Add appropriate JSON path operator based on whether this is the final field
			return con.dialect.WriteJSONFieldAccess(&con.str, func() error {
				// Recursively build the path for the operand (not final since we have more fields)
				return con.buildJSONPathInternal(operand, false)
			}, field, isFinalField)
		}
	}

	con.logger.LogAttrs(context.Background(), slog.LevelDebug,
		"JSON path operator selection",
		slog.String("field", field),
		slog.Bool("is_final", isFinalField),
	)

	// Visit the base operand (like table.jsonfield)
	return con.dialect.WriteJSONFieldAccess(&con.str, func() error {
		return con.visit(operand)
	}, field, isFinalField)
}

// isJSONFieldAccess reports whether expr is a field selection below a JSON
// value, which visitSelect writes with the dialect's JSON operators.
func (con *converter) isJSONFieldAccess(expr *exprpb.Expr) bool {
	sel := expr.GetSelectExpr()
	return sel != nil && !sel.GetTestOnly() && con.shouldUseJSONPath(sel.GetOperand(), sel.GetField())
}

// jsonTextAccessPath returns the fields below the JSON value that expr reads
// as text, and whether expr is such an access: a field selection that
// visitSelect writes with JSON operators, or an index of a JSON variable
// with a constant key (page["title"]), which visitCallMapIndex writes.
func (con *converter) jsonTextAccessPath(expr *exprpb.Expr) ([]string, bool) {
	if con.isJSONFieldAccess(expr) {
		// A read through a list index that reads nothing, or a computed
		// one, is a JSON value whose path is not a list of segments.
		if con.chainReadsNothing(expr) {
			return nil, true
		}
		if _, _, ok := con.jsonComputedChain(expr); ok {
			return nil, true
		}
		_, path, err := con.jsonPathSteps(expr)
		if err != nil {
			return nil, false
		}
		return path, true
	}
	c := expr.GetCallExpr()
	if c == nil || c.GetFunction() != operators.Index || len(c.GetArgs()) < 2 {
		return nil, false
	}
	m := c.GetArgs()[0]
	ident := m.GetIdentExpr()
	if ident == nil || !isMapType(con.getType(m)) || !con.isJSONVariable(ident.GetName()) {
		return nil, false
	}
	field, err := extractFieldName(c.GetArgs()[1])
	if err != nil || con.validateJSONKey(field) != nil {
		return nil, false
	}
	return []string{field}, true
}

// jsonAccessOperandNeedsParens reports whether expr is a JSON access that
// the dialect needs in parentheses as the operand of an operator, as
// dialect.JSONAccessOperandParenthesizer describes. The caller decides
// whether the operand's position needs them.
func (con *converter) jsonAccessOperandNeedsParens(expr *exprpb.Expr) bool {
	p, ok := con.dialect.(dialect.JSONAccessOperandParenthesizer)
	if !ok {
		return false
	}
	// NULL, and the read of a computed index, which the dialect writes in
	// the parentheses it needs, take none here.
	if con.chainReadsNothing(expr) {
		return false
	}
	if _, _, ok := con.jsonComputedChain(expr); ok {
		return false
	}
	path, isAccess := con.jsonTextAccessPath(expr)
	if !isAccess && con.isJSONListIndex(expr) {
		// The index is one more step of the path.
		_, listPath, err := con.jsonArrayPathSteps(expr.GetCallExpr().GetArgs()[0])
		if err != nil {
			return false
		}
		path = make([]string, 0, len(listPath)+1)
		path, isAccess = append(append(path, listPath...), ""), true
	}
	return isAccess && p.ParenthesizeJSONAccessOperand(path, true)
}

// isJSONNumberOperand reports whether expr, an operand of fun beside other
// (nil for a unary operator), is a JSON value that SQL must convert to a
// number: a JSON access that is compared or is an operand of arithmetic, whose
// own CEL type is a number or which meets a number. Its text is converted
// (SPEC.md of the conformance suite, "JSON numbers"); uncast, PostgreSQL reads
// x->>'k' + 1 as x->>('k' + 1) and has no = for integer and text.
func (con *converter) isJSONNumberOperand(fun string, expr, other *exprpb.Expr) bool {
	if !isNumericComparison(fun) && !isArithmeticOperator(fun) {
		return false
	}
	if _, ok := con.jsonTextAccessPath(expr); !ok && !con.isJSONListIndex(expr) && !con.jsonScalarElems[expr.GetId()] {
		return false
	}
	return isNumericType(con.getType(expr)) || (other != nil && isNumericType(con.getType(other)))
}

// writeJSONNumber writes the JSON access expr converted to a number, through
// dialect.NumericCastWriter where the dialect has it, else as (expr) followed
// by WriteCastToNumeric. As the operand of *, / or unary minus the result is
// parenthesized once more, since some dialects' conversion is (expr) + 0.
func (con *converter) writeJSONNumber(fun string, expr *exprpb.Expr) error {
	// A JSON uint is cast to an exact type wherever it is (conformance
	// SPEC.md, "JSON uints").
	if uw, ok := con.dialect.(dialect.JSONUintDialect); ok && con.isJSONUintAccess(expr) {
		return con.writeJSONUint(uw, expr)
	}
	if con.jsonIntCast && con.isJSONIntAccess(expr) {
		return con.writeJSONInt(fun, expr)
	}
	return con.writeJSONNumeric(fun, expr)
}

// writeJSONNumeric writes the numeric form of writeJSONNumber.
func (con *converter) writeJSONNumeric(fun string, expr *exprpb.Expr) error {
	outer := fun == operators.Multiply || fun == operators.Divide || fun == operators.Modulo || fun == operators.Negate
	if outer {
		con.str.WriteString("(")
	}
	writeExpr := func() error { return con.visit(expr) }
	if nw, ok := con.dialect.(dialect.NumericCastWriter); ok {
		if err := nw.WriteNumericCast(&con.str, writeExpr); err != nil {
			return err
		}
	} else {
		// An access the dialect writes in parentheses already, a chain on
		// DuckDB, takes none of its own: (nums_doc->'nums'->>0)::DOUBLE
		// (conformance SPEC.md, "JSON lists").
		written, err := con.capture(writeExpr)
		if err != nil {
			return err
		}
		if isParenthesized(written) {
			con.str.WriteString(written)
		} else {
			con.str.WriteString("(")
			con.str.WriteString(written)
			con.str.WriteString(")")
		}
		con.dialect.WriteCastToNumeric(&con.str)
	}
	if outer {
		con.str.WriteString(")")
	}
	return nil
}

// isParenthesized reports whether sql is one parenthesized group: it starts
// with ( and the matching ) is its last character, outside quoted strings.
func isParenthesized(sql string) bool {
	if !strings.HasPrefix(sql, "(") {
		return false
	}
	depth := 0
	quoted := false
	for i, r := range sql {
		switch {
		case r == '\'':
			quoted = !quoted
		case quoted:
		case r == '(':
			depth++
		case r == ')':
			depth--
			if depth == 0 {
				return i == len(sql)-1
			}
		}
	}
	return false
}

// jsonAccessRightOperandNeedsParens reports whether expr is a JSON access that
// the dialect needs in parentheses as the right operand of operator, as
// dialect.JSONAccessRightOperandParenthesizer describes.
func (con *converter) jsonAccessRightOperandNeedsParens(operator string, expr *exprpb.Expr) bool {
	p, ok := con.dialect.(dialect.JSONAccessRightOperandParenthesizer)
	if !ok {
		return false
	}
	_, isAccess := con.jsonTextAccessPath(expr)
	return (isAccess || con.isJSONListIndex(expr) || con.isJSONComputedIndex(expr)) && p.ParenthesizeJSONAccessRightOperand(operator)
}

// isJSONListIndex reports whether expr is a constant index into a list held
// in JSON that the dialect writes as a step of the JSON path, read as text
// (dialect.JSONListIndexWriter): doc->'labels'->>0. It is read as a field
// is, so a number is converted and the access is parenthesized as a field's
// is (conformance SPEC.md, "JSON lists").
func (con *converter) isJSONListIndex(expr *exprpb.Expr) bool {
	if _, ok := con.dialect.(dialect.JSONListIndexWriter); !ok {
		return false
	}
	c := expr.GetCallExpr()
	if c == nil || c.GetFunction() != operators.Index || len(c.GetArgs()) != 2 || c.GetArgs()[1].GetConstExpr() == nil {
		return false
	}
	l := c.GetArgs()[0]
	return !isMapType(con.getType(l)) && (con.isJSONListAccess(l) || con.isJSONArrayField(l))
}

// isJSONListAccess reports whether expr is a list held in a JSON value, such
// as doc.labels where doc is a map<string, list<string>> in one JSON column, or
// a value that may be one: a dyn reached through a JSON column, such as
// product.metadata.labels, which CEL lets a comprehension or IN use as a list.
func (con *converter) isJSONListAccess(expr *exprpb.Expr) bool {
	typ := con.getType(expr)
	return (isListType(typ) || isDynType(typ)) && (con.isJSONFieldAccess(expr) || con.isJSONListVariable(expr) || con.isJSONPathIndex(expr))
}

// jsonValueIsJSONB reports whether the JSON value below which expr reads is
// jsonb: a variable declared through WithJSONVariables, or a jsonb column.
func (con *converter) jsonValueIsJSONB(expr *exprpb.Expr) bool {
	for {
		// Checked at each step, as a list index step can stand right on the
		// variable: tree[0].labels.
		if ident := expr.GetIdentExpr(); ident != nil {
			return con.isJSONVariable(ident.GetName()) && !con.plainJSONIterVars[ident.GetName()]
		}
		if con.isJSONPathIndex(expr) {
			expr = expr.GetCallExpr().GetArgs()[0]
			continue
		}
		sel := expr.GetSelectExpr()
		if sel == nil {
			break
		}
		operand := sel.GetOperand()
		if ident := operand.GetIdentExpr(); ident != nil {
			name := ident.GetName()
			if con.isJSONVariable(name) {
				return !con.plainJSONIterVars[name]
			}
			return con.isFieldJSONB(name, sel.GetField())
		}
		expr = operand
	}
	return false
}

// jsonListElementsAreText reports whether the elements of expr, a list held
// in JSON (isJSONListAccess), are read as text: a list of strings, numbers or
// booleans. The elements of a dyn value are text unless objectUse says that
// the comprehension over them reads fields of them.
func (con *converter) jsonListElementsAreText(expr *exprpb.Expr, objectUse bool) bool {
	typ := con.getType(expr)
	if !isListType(typ) {
		return !objectUse
	}
	switch typ.GetListType().GetElemType().GetPrimitive() {
	case exprpb.Type_STRING, exprpb.Type_INT64, exprpb.Type_UINT64, exprpb.Type_DOUBLE, exprpb.Type_BOOL:
		return true
	}
	return false
}

// usesFieldsOf reports whether expr reads a field of the variable name, as
// name.f, has(name.f) or name["f"], or tests membership in it, v in name:
// whether name is used as an object or a collection, kept as JSON. It is
// conservative about shadowing: a nested comprehension that rebinds name still
// counts.
func usesFieldsOf(expr *exprpb.Expr, name string) bool {
	if expr == nil {
		return false
	}
	isName := func(e *exprpb.Expr) bool { return e.GetIdentExpr().GetName() == name }
	switch kind := expr.GetExprKind().(type) {
	case *exprpb.Expr_SelectExpr:
		return isName(kind.SelectExpr.GetOperand()) || usesFieldsOf(kind.SelectExpr.GetOperand(), name)
	case *exprpb.Expr_CallExpr:
		c := kind.CallExpr
		if c.GetFunction() == operators.Index && len(c.GetArgs()) == 2 && isName(c.GetArgs()[0]) &&
			c.GetArgs()[1].GetConstExpr().GetStringValue() != "" {
			return true
		}
		// v in name uses name as a collection, a list or a map, which only
		// the JSON value can be: its text cannot be tested for its type.
		if c.GetFunction() == operators.In && len(c.GetArgs()) == 2 && isName(c.GetArgs()[1]) {
			return true
		}
		if usesFieldsOf(c.GetTarget(), name) {
			return true
		}
		for _, a := range c.GetArgs() {
			if usesFieldsOf(a, name) {
				return true
			}
		}
	case *exprpb.Expr_ListExpr:
		for _, e := range kind.ListExpr.GetElements() {
			if usesFieldsOf(e, name) {
				return true
			}
		}
	case *exprpb.Expr_StructExpr:
		for _, e := range kind.StructExpr.GetEntries() {
			if usesFieldsOf(e.GetMapKey(), name) || usesFieldsOf(e.GetValue(), name) {
				return true
			}
		}
	case *exprpb.Expr_ComprehensionExpr:
		c := kind.ComprehensionExpr
		for _, e := range []*exprpb.Expr{c.GetIterRange(), c.GetAccuInit(), c.GetLoopCondition(), c.GetLoopStep(), c.GetResult()} {
			if usesFieldsOf(e, name) {
				return true
			}
		}
	}
	return false
}

// jsonRootIsPlainJSON reports whether the JSON value below which expr reads,
// or which expr is, is known to be PostgreSQL json rather than jsonb: a
// column whose schema says json and not jsonb, or an iteration variable over
// the elements of one. jsonb_extract_path, jsonb_array_length,
// jsonb_array_elements_text and the ? operator do not exist on json. Without
// that knowledge the value is taken to be jsonb, as variables declared through
// WithJSONVariables are.
func (con *converter) jsonRootIsPlainJSON(expr *exprpb.Expr) bool {
	for {
		if ident := expr.GetIdentExpr(); ident != nil {
			return con.plainJSONIterVars[ident.GetName()]
		}
		if con.isJSONPathIndex(expr) {
			expr = expr.GetCallExpr().GetArgs()[0]
			continue
		}
		sel := expr.GetSelectExpr()
		if sel == nil {
			return false
		}
		operand := sel.GetOperand()
		if ident := operand.GetIdentExpr(); ident != nil {
			name := ident.GetName()
			if con.isJSONVariable(name) {
				return con.plainJSONIterVars[name]
			}
			return con.isFieldPlainJSON(name, sel.GetField())
		}
		expr = operand
	}
}

// isFieldPlainJSON reports whether the schema declares tableName.fieldName a
// json column, or an array of json, and nothing about it says jsonb.
func (con *converter) isFieldPlainJSON(tableName, fieldName string) bool {
	tableSchema, ok := con.schemas[tableName]
	if !ok {
		return false
	}
	field, ok := tableSchema.FindField(fieldName)
	if !ok || field.IsJSONB || strings.EqualFold(field.Type, "jsonb") || strings.EqualFold(field.ElementType, "jsonb") {
		return false
	}
	return field.IsJSON || isJSONSQLType(field.Type) || isJSONSQLType(field.ElementType)
}

// writeJSONArrayLength writes the length of the JSON array that writeExpr
// writes and that expr is, through dialect.JSONTypeWriter where the dialect
// has it.
func (con *converter) writeJSONArrayLength(expr *exprpb.Expr, writeExpr func() error) error {
	if tw, ok := con.dialect.(dialect.JSONTypeWriter); ok {
		return tw.WriteJSONArrayLengthTyped(&con.str, !con.jsonRootIsPlainJSON(expr), writeExpr)
	}
	return con.dialect.WriteJSONArrayLength(&con.str, writeExpr)
}

// writeNestedJSONArrayMembership writes the test that the element writeElem
// writes, elem, is in the JSON array that writeArray writes and that array
// is, through dialect.JSONTypeWriter where the dialect has it, and through
// dialect.JSONOuterMembershipWriter where elem names a column of json_each
// (mayNameJSONEachColumn).
func (con *converter) writeNestedJSONArrayMembership(array, elem *exprpb.Expr, writeElem, writeArray func() error) error {
	if ow, ok := con.dialect.(dialect.JSONOuterMembershipWriter); ok && con.mayNameJSONEachColumn(elem) {
		return ow.WriteJSONOuterMembership(&con.str, writeElem, writeArray, false)
	}
	if tw, ok := con.dialect.(dialect.JSONTypeWriter); ok {
		return tw.WriteNestedJSONArrayMembershipTyped(&con.str, !con.jsonRootIsPlainJSON(array), writeElem, writeArray)
	}
	return con.dialect.WriteNestedJSONArrayMembership(&con.str, writeElem, writeArray)
}
