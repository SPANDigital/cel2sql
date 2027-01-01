// Package cel2sql converts CEL (Common Expression Language) expressions to SQL conditions.
// It supports multiple SQL dialects through the dialect interface, with PostgreSQL as the default.
package cel2sql

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/overloads"
	exprpb "google.golang.org/genproto/googleapis/api/expr/v1alpha1"

	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/schema"
)

// Implementations based on `google/cel-go`'s unparser
// https://cel.dev/cel-go/blob/master/parser/unparser.go

// Resource limit constants.
const (
	// defaultMaxRecursionDepth is the default maximum recursion depth for visit()
	// to prevent stack overflow from deeply nested expressions (CWE-674: Uncontrolled Recursion).
	defaultMaxRecursionDepth = 100

	// maxComprehensionDepth is the maximum nesting depth for CEL comprehensions
	// to prevent resource exhaustion from deeply nested UNNEST/subquery operations (CWE-400).
	maxComprehensionDepth = 3

	// maxByteArrayLength is the maximum allowed length for byte arrays in non-parameterized mode
	// to prevent memory exhaustion from large hex-encoded SQL strings (CWE-400).
	// Each byte expands to ~4 characters in hex format (e.g., \xDE).
	// 10,000 bytes → ~40KB SQL output.
	maxByteArrayLength = 10000

	// defaultMaxSQLOutputLength is the default maximum length of generated SQL output
	// to prevent resource exhaustion from extremely large SQL queries (CWE-400).
	defaultMaxSQLOutputLength = 50000
)

// ConvertOption is a functional option for configuring the Convert function.
type ConvertOption func(*convertOptions)

// convertOptions holds configuration options for the Convert function.
type convertOptions struct {
	schemas          map[string]schema.Schema
	jsonVars         map[string]bool   // Variable names that are JSONB columns
	envVars          map[string]bool   // Names of the variables of the CEL environment
	columnAlias      map[string]string // CEL variable name → SQL column name
	ctx              context.Context
	logger           *slog.Logger
	maxDepth         int              // Maximum recursion depth (0 = use default)
	maxOutputLen     int              // Maximum SQL output length (0 = use default)
	dialect          dialect.Dialect  // SQL dialect (nil = PostgreSQL default)
	paramStartIndex  int              // First placeholder index for ConvertParameterized (1 = $1; 0 means default 1)
	placeholderStyle PlaceholderStyle // How ConvertParameterized renders placeholders
}

// WithDialect sets the SQL dialect for conversion.
// If not provided, PostgreSQL is used as the default dialect.
//
// Example:
//
//	import "github.com/spandigital/cel2sql/v4/dialect/mysql"
//
//	sql, err := cel2sql.Convert(ast, cel2sql.WithDialect(mysql.New()))
func WithDialect(d dialect.Dialect) ConvertOption {
	return func(o *convertOptions) {
		o.dialect = d
	}
}

// WithSchemas provides schema information for proper JSON/JSONB field handling.
// This option is required for correct SQL generation when using JSON/JSONB fields.
//
// Example:
//
//	schemas := provider.GetSchemas()
//	sql, err := cel2sql.Convert(ast, cel2sql.WithSchemas(schemas))
func WithSchemas(schemas map[string]schema.Schema) ConvertOption {
	return func(o *convertOptions) {
		o.schemas = schemas
	}
}

// WithJSONVariables declares CEL variable names that correspond to JSONB columns.
// When a variable is marked as JSONB, field access via dot notation (context.host)
// and bracket notation (context["host"]) will produce PostgreSQL JSONB operators
// (e.g., context->>'host') instead of plain dot notation (context.host).
//
// Example:
//
//	result, err := cel2sql.ConvertParameterized(ast,
//	    cel2sql.WithJSONVariables("context"))
//	// CEL: context.host == "web-1"
//	// SQL: context->>'host' = $1
func WithJSONVariables(vars ...string) ConvertOption {
	return func(o *convertOptions) {
		if o.jsonVars == nil {
			o.jsonVars = make(map[string]bool, len(vars))
		}
		for _, v := range vars {
			o.jsonVars[v] = true
		}
	}
}

// WithVariables names the variables of the CEL environment the expression
// was checked in. The converter is not given the environment, and a
// variable the expression does not name is otherwise unknown to it.
//
// On PostgreSQL the alias of a comprehension over a JSON array names its
// column, AS x(x), when the iteration variable has the name of a variable of
// the environment: AS x alone names only the row, and x in the predicate
// would find the column x of the table (conformance SPEC.md, "JSON lists").
// Name every variable here so that this holds for a variable the expression
// does not use elsewhere too. The names of a cel.Env are those of its
// Variables(). Names are compared without regard to ASCII case, as
// PostgreSQL folds an unquoted name to lower case. Without this option only
// the names the expression itself uses, and its iteration variables, are
// known; the schemas given to WithSchemas and the names given to
// WithJSONVariables are not read for names
// (conformance SPEC.md, "Environments", Variable names).
//
// Example:
//
//	sql, err := cel2sql.Convert(ast, cel2sql.WithVariables("name", "age", "doc"))
//	// CEL: doc.labels.exists(age, age == "x")
//	// SQL: EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS age(age) WHERE age = 'x')
func WithVariables(names ...string) ConvertOption {
	return func(o *convertOptions) {
		if o.envVars == nil {
			o.envVars = make(map[string]bool, len(names))
		}
		for _, n := range names {
			o.envVars[n] = true
		}
	}
}

// WithColumnAliases maps CEL variable names to SQL column names.
// When a CEL identifier matches a key in the alias map, the SQL output
// uses the mapped column name instead. This is useful when the database
// column names differ from the user-facing CEL variable names (e.g.,
// prefixed column names in views or tables).
//
// Example:
//
//	result, err := cel2sql.ConvertParameterized(ast,
//	    cel2sql.WithColumnAliases(map[string]string{
//	        "name":   "usr_name",
//	        "active": "usr_active",
//	    }))
//	// CEL: name == "Alice"
//	// SQL: usr_name = $1
func WithColumnAliases(aliases map[string]string) ConvertOption {
	return func(o *convertOptions) {
		o.columnAlias = aliases
	}
}

// WithContext provides a context for cancellation and timeout support.
// If not provided, operations will run without cancellation checks.
// This allows long-running conversions to be cancelled and enables timeout protection.
//
// Example with timeout:
//
//	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
//	defer cancel()
//	sql, err := cel2sql.Convert(ast, cel2sql.WithContext(ctx))
//
// Example with cancellation:
//
//	ctx, cancel := context.WithCancel(context.Background())
//	defer cancel()
//	sql, err := cel2sql.Convert(ast, cel2sql.WithContext(ctx), cel2sql.WithSchemas(schemas))
func WithContext(ctx context.Context) ConvertOption {
	return func(o *convertOptions) {
		o.ctx = ctx
	}
}

// WithLogger provides a logger for observability and debugging.
// If not provided, logging is disabled with zero overhead using slog.DiscardHandler.
//
// The logger enables visibility into:
//   - JSON path detection decisions (table, field, operator selection)
//   - Comprehension type identification (all, exists, filter, map)
//   - Schema lookups (hits/misses, field types)
//   - Performance metrics (conversion duration)
//   - Regex pattern transformations (RE2 to POSIX)
//   - Operator mapping decisions
//   - Error contexts with full details
//
// Example with JSON output:
//
//	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))
//	sql, err := cel2sql.Convert(ast, cel2sql.WithLogger(logger))
//
// Example with text output:
//
//	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
//	sql, err := cel2sql.Convert(ast, cel2sql.WithSchemas(schemas), cel2sql.WithLogger(logger))
func WithLogger(logger *slog.Logger) ConvertOption {
	return func(o *convertOptions) {
		o.logger = logger
	}
}

// WithMaxDepth sets the maximum recursion depth for expression traversal.
// If not provided, defaultMaxRecursionDepth (100) is used.
// This protects against stack overflow from deeply nested expressions (CWE-674).
//
// Example with custom depth:
//
//	sql, err := cel2sql.Convert(ast, cel2sql.WithMaxDepth(150))
//
// Example with multiple options:
//
//	sql, err := cel2sql.Convert(ast,
//	    cel2sql.WithMaxDepth(50),
//	    cel2sql.WithContext(ctx),
//	    cel2sql.WithSchemas(schemas))
func WithMaxDepth(maxDepth int) ConvertOption {
	return func(o *convertOptions) {
		o.maxDepth = maxDepth
	}
}

// WithMaxOutputLength sets the maximum length of generated SQL output.
// If not provided, defaultMaxSQLOutputLength (50000) is used.
// This protects against resource exhaustion from extremely large SQL queries (CWE-400).
//
// Example with custom output length limit:
//
//	sql, err := cel2sql.Convert(ast, cel2sql.WithMaxOutputLength(100000))
//
// Example with multiple options:
//
//	sql, err := cel2sql.Convert(ast,
//	    cel2sql.WithMaxOutputLength(25000),
//	    cel2sql.WithMaxDepth(50),
//	    cel2sql.WithContext(ctx))
func WithMaxOutputLength(maxLength int) ConvertOption {
	return func(o *convertOptions) {
		o.maxOutputLen = maxLength
	}
}

// WithParamStartIndex sets the first placeholder index for ConvertParameterized.
// Use this when embedding the CEL fragment into a larger parameterized query so
// placeholders don't clash with existing parameters. Default is 1 ($1, $2, ...).
// Values less than 1 are clamped to 1.
//
// Example: WithParamStartIndex(5) produces $5, $6, ...; the caller appends
// result.Parameters to their args at the corresponding positions.
func WithParamStartIndex(index int) ConvertOption {
	return func(o *convertOptions) {
		o.paramStartIndex = index
	}
}

// PlaceholderStyle selects how ConvertParameterized renders bind placeholders.
type PlaceholderStyle int

const (
	// PlaceholderDialect uses the dialect's native placeholder syntax: $1 for
	// PostgreSQL and DuckDB, @p1 for BigQuery, ? for MySQL, SQLite and Spark.
	// This is the default.
	PlaceholderDialect PlaceholderStyle = iota

	// PlaceholderQuestion emits ? for every parameter regardless of dialect,
	// leaving the numbering to the caller.
	//
	// Use it with a driver or query builder that rebinds placeholders itself —
	// GORM, sqlx.Rebind, squirrel. Those number placeholders from their own
	// running count across the whole statement, so they cannot bind a fragment
	// that arrives already numbered, and they have no way to renumber one.
	//
	// Rewriting $1..$n to ? after the fact is not a safe substitute: a pattern
	// passed to matches() is inlined as a string literal, so a CEL expression
	// like matches('a$1b') puts a literal $1 in the SQL that such a rewrite
	// would corrupt. Only the converter knows which $1 is a placeholder.
	PlaceholderQuestion
)

// WithPlaceholderStyle sets how ConvertParameterized renders bind placeholders.
// It has no effect on Convert, which inlines literals rather than binding them.
//
// The style is orthogonal to the dialect: it changes only the placeholder
// syntax, never the SQL around it. For MySQL, SQLite and Spark — whose native
// placeholder is already ? — PlaceholderQuestion produces identical output.
//
// WithParamStartIndex has no visible effect under PlaceholderQuestion, since
// there is no index to offset. The two options serve opposite situations:
// WithParamStartIndex for splicing into a query you number yourself,
// PlaceholderQuestion for handing the numbering to a driver.
//
// Example:
//
//	result, err := cel2sql.ConvertParameterized(ast,
//	    cel2sql.WithPlaceholderStyle(cel2sql.PlaceholderQuestion))
//	// result.SQL: "name = ? AND age > ?"
//	db.Where(result.SQL, result.Parameters...)
func WithPlaceholderStyle(style PlaceholderStyle) ConvertOption {
	return func(o *convertOptions) {
		o.placeholderStyle = style
	}
}

// Result represents the output of a CEL to SQL conversion with parameterized queries.
// It contains the SQL string with placeholders ($1, $2, etc.) and the corresponding parameter values.
type Result struct {
	SQL        string // The generated SQL WHERE clause with placeholders
	Parameters []any  // Parameter values in order ($1, $2, etc.)
}

// Convert converts a CEL AST to a SQL WHERE clause condition.
// By default, PostgreSQL SQL is generated. Use WithDialect to select a different dialect.
//
// Example without options (PostgreSQL):
//
//	sql, err := cel2sql.Convert(ast)
//
// Example with schema information for JSON/JSONB support:
//
//	sql, err := cel2sql.Convert(ast, cel2sql.WithSchemas(schemas))
//
// Example with a different dialect:
//
//	sql, err := cel2sql.Convert(ast, cel2sql.WithDialect(mysql.New()))
func Convert(ast *cel.Ast, opts ...ConvertOption) (string, error) {
	start := time.Now()

	options := &convertOptions{
		logger:       slog.New(slog.DiscardHandler), // Default: no-op logger with zero overhead
		maxDepth:     defaultMaxRecursionDepth,      // Default: 100 recursion depth limit
		maxOutputLen: defaultMaxSQLOutputLength,     // Default: 50000 character output limit
	}
	for _, opt := range opts {
		opt(options)
	}

	// Default to PostgreSQL dialect if none specified
	if options.dialect == nil {
		options.dialect = postgres.New()
	}

	options.logger.Debug("starting CEL to SQL conversion")

	if err := checkASTDepth(ast, options.maxDepth, loopVariableValidator(options.dialect)); err != nil {
		return "", err
	}
	checkedExpr, err := cel.AstToCheckedExpr(ast)
	if err != nil {
		options.logger.Error("AST to CheckedExpr conversion failed", slog.Any("error", err))
		return "", err
	}

	un := &converter{
		typeMap:      checkedExpr.TypeMap,
		schemas:      options.schemas,
		jsonVars:     options.jsonVars,
		envVars:      options.envVars,
		columnAlias:  options.columnAlias,
		ctx:          options.ctx,
		logger:       options.logger,
		dialect:      options.dialect,
		maxDepth:     options.maxDepth,
		maxOutputLen: options.maxOutputLen,
	}

	if err := un.rewriteKeyChains(checkedExpr.Expr); err != nil {
		options.logger.Error("conversion failed", slog.Any("error", err))
		return "", err
	}
	root := un.foldEmptyLists(checkedExpr.Expr)
	un.collectFreeNames(root)
	un.renameFoldedLoopVars(root)
	un.nextAtTop = true
	if err := un.visitRoot(root); err != nil {
		options.logger.Error("conversion failed", slog.Any("error", err))
		return "", err
	}

	result := un.str.String()
	duration := time.Since(start)

	options.logger.LogAttrs(context.Background(), slog.LevelDebug,
		"conversion completed",
		slog.String("sql", result),
		slog.String("dialect", string(options.dialect.Name())),
		slog.Duration("duration", duration),
	)

	return result, nil
}

// ConvertParameterized converts a CEL AST to a parameterized SQL WHERE clause.
// Returns both the SQL string with placeholders and the parameter values.
// By default uses PostgreSQL ($1, $2). Use WithDialect for other placeholder styles.
//
// Constants that are parameterized:
//   - String literals: 'John' → $1
//   - Numeric literals: 42, 3.14 → $1, $2
//   - Byte literals: b"data" → $1
//
// Constants kept inline (for query plan optimization):
//   - TRUE, FALSE (boolean constants)
//   - NULL
//
// Example:
//
//	result, err := cel2sql.ConvertParameterized(ast,
//	    cel2sql.WithSchemas(schemas),
//	    cel2sql.WithContext(ctx))
//	// result.SQL: "user.age = $1 AND user.name = $2"
//	// result.Parameters: []interface{}{18, "John"}
//
//	// Execute with database/sql
//	rows, err := db.Query("SELECT * FROM users WHERE "+result.SQL, result.Parameters...)
func ConvertParameterized(ast *cel.Ast, opts ...ConvertOption) (*Result, error) {
	start := time.Now()

	options := &convertOptions{
		logger:       slog.New(slog.DiscardHandler), // Default: no-op logger with zero overhead
		maxDepth:     defaultMaxRecursionDepth,      // Default: 100 recursion depth limit
		maxOutputLen: defaultMaxSQLOutputLength,     // Default: 50000 character output limit
	}
	for _, opt := range opts {
		opt(options)
	}

	// Default to PostgreSQL dialect if none specified
	if options.dialect == nil {
		options.dialect = postgres.New()
	}

	options.logger.Debug("starting parameterized CEL to SQL conversion")

	if err := checkASTDepth(ast, options.maxDepth, loopVariableValidator(options.dialect)); err != nil {
		return nil, err
	}

	checkedExpr, err := cel.AstToCheckedExpr(ast)
	if err != nil {
		options.logger.Error("AST to CheckedExpr conversion failed", slog.Any("error", err))
		return nil, err
	}

	paramStart := options.paramStartIndex
	if paramStart < 1 {
		paramStart = 1
	}
	un := &converter{
		typeMap:          checkedExpr.TypeMap,
		schemas:          options.schemas,
		jsonVars:         options.jsonVars,
		envVars:          options.envVars,
		columnAlias:      options.columnAlias,
		ctx:              options.ctx,
		logger:           options.logger,
		dialect:          options.dialect,
		maxDepth:         options.maxDepth,
		maxOutputLen:     options.maxOutputLen,
		parameterize:     true,           // Enable parameterization
		paramCount:       paramStart - 1, // First placeholder will be paramStart after first increment
		placeholderStyle: options.placeholderStyle,
	}

	if err := un.rewriteKeyChains(checkedExpr.Expr); err != nil {
		options.logger.Error("conversion failed", slog.Any("error", err))
		return nil, err
	}
	root := un.foldEmptyLists(checkedExpr.Expr)
	un.collectFreeNames(root)
	un.renameFoldedLoopVars(root)
	un.nextAtTop = true
	if err := un.visitRoot(root); err != nil {
		options.logger.Error("conversion failed", slog.Any("error", err))
		return nil, err
	}

	sql := un.str.String()

	if err := checkQuestionPlaceholders(options.placeholderStyle, sql, len(un.parameters)); err != nil {
		options.logger.Error("parameterized conversion produced ambiguous placeholders", slog.Any("error", err))
		return nil, err
	}

	duration := time.Since(start)

	options.logger.LogAttrs(context.Background(), slog.LevelDebug,
		"parameterized conversion completed",
		slog.String("sql", sql),
		slog.Int("param_count", len(un.parameters)),
		slog.Duration("duration", duration),
	)

	return &Result{
		SQL:        sql,
		Parameters: un.parameters,
	}, nil
}

// checkQuestionPlaceholders verifies that every ? in the generated SQL is a bind
// placeholder.
//
// PostgreSQL's jsonb existence operator is itself a ?, so an expression like
// has(payload.field) against a JSONB column emits a ? that is an operator rather
// than a placeholder. Consumers of PlaceholderQuestion scan for ? without parsing
// SQL, so they would bind a value to that operator and shift every parameter
// after it — wrong rows, no error. Fail here instead.
//
// Only PostgreSQL is affected; every other dialect writes JSON existence as a
// function call.
func checkQuestionPlaceholders(style PlaceholderStyle, sql string, paramCount int) error {
	if style != PlaceholderQuestion {
		return nil
	}
	found := strings.Count(sql, "?")
	if found == paramCount {
		return nil
	}
	return &ConversionError{
		UserMessage: "cannot use PlaceholderQuestion with this expression: the generated SQL " +
			"contains a ? that is an operator rather than a bind placeholder",
		InternalDetails: fmt.Sprintf(
			"generated SQL contains %d '?' but %d parameters; a dialect operator spelled '?' "+
				"(PostgreSQL jsonb existence) collides with question-mark placeholders. "+
				"Use PlaceholderDialect, or avoid has() on a JSONB column.",
			found, paramCount),
		WrappedErr: ErrUnsupportedDialectFeature,
	}
}

type converter struct {
	str              strings.Builder
	typeMap          map[int64]*exprpb.Type
	schemas          map[string]schema.Schema
	jsonVars         map[string]bool   // Variable names that are JSONB columns
	envVars          map[string]bool   // Names of the variables of the CEL environment (WithVariables)
	columnAlias      map[string]string // CEL variable name → SQL column name
	ctx              context.Context
	logger           *slog.Logger
	dialect          dialect.Dialect
	placeholderStyle PlaceholderStyle
	depth            int // Current recursion depth
	maxDepth         int // Maximum allowed recursion depth
	maxOutputLen     int // Maximum allowed SQL output length
	// boundLen is the length of the string and bytes values bound as
	// parameters. It counts toward the output length limit, so that a long
	// literal fails ConvertParameterized as it fails Convert (conformance
	// SPEC.md, "Limits").
	boundLen int
	// plainComparison makes the next writeCallBinary write == and != with
	// the plain operators, never null-safe: it is the ELSE of
	// writeTwoNullableComparison, where no operand is null.
	plainComparison bool
	// textOperands marks, by expression id, the operands whose type is dyn
	// that are beside a string, as an operand of a concatenation or of a
	// comparison, and so are read as text.
	textOperands map[int64]bool
	// jsonScalarElems holds the ids of the JSON loop elements, kept as
	// JSON, that are operands read as the text of their scalar
	// (dialect.JSONScalarTextWriter).
	jsonScalarElems map[int64]bool
	// freeNames are the variables of the environment the expression names
	// (collectFreeNames).
	freeNames map[string]bool
	// foldedEnvNames holds, by their ASCII lower case, the names
	// isEnvironmentName knows; it is built on first use.
	foldedEnvNames map[string]bool
	// foldedIterVars counts the names bound in iterVars by their ASCII lower
	// case (setIterVarBinding).
	foldedIterVars map[string]int
	// elementComparisons holds, by the id of a comprehension, the operands
	// compared by == or != with its iteration variable (recorded by
	// renameFoldedLoopVars).
	elementComparisons map[int64][]*exprpb.Expr
	// generatedLoopNames holds the names renameFoldedLoopVars gave
	// iteration variables: a validated name and a suffix, bounded by the
	// dialect's limit on a generated name (an alias), not on a field name.
	generatedLoopNames map[string]bool
	// outerBindings holds, for each iteration variable name, what it meant
	// before each comprehension around the one being written bound it
	// (inOuterScope).
	outerBindings map[string][]iterVarBinding
	// capturedLen is the length of the SQL set aside while capture writes
	// into a fresh builder, so that the output length limit still counts it.
	capturedLen        int
	comprehensionDepth int // Current comprehension nesting depth
	// iterVars are the comprehension iteration variables in scope. A
	// reference to one is written by the dialect, which knows whether its own
	// source bound the alias to a value or to a row.
	iterVars map[string]bool
	// jsonIterVars marks those iteration variables whose range yields JSON
	// values rather than rows or scalars, so field access on them extracts
	// from the document instead of naming a composite field.
	jsonIterVars map[string]bool
	// jsonValues marks the selections that rewriteKeyChains found to be a
	// JSON value: a JSON column, or a step below one or below a JSON
	// variable (key_chains.go).
	jsonValues map[int64]bool
	// jsonIndexSteps holds the list index steps of key chains, set by
	// rewriteKeyChains (isJSONPathIndex): a constant index into a JSON list,
	// and the two kinds below.
	jsonIndexSteps map[int64]bool
	// jsonNothingSteps holds the list index steps of jsonIndexSteps whose
	// constant reads nothing (isNothingIndexKey): every read through one is
	// NULL (conformance SPEC.md, "JSON key chains", List indexes that read
	// nothing).
	jsonNothingSteps map[int64]bool
	// jsonComputedSteps holds the list index steps of jsonIndexSteps whose
	// index is not a constant (conformance SPEC.md, "Computed list indexes",
	// An index into a JSON list).
	jsonComputedSteps map[int64]bool
	// plainJSONIterVars marks those of jsonIterVars whose values are
	// PostgreSQL json rather than jsonb, such as the elements of a json
	// column, on which the jsonb functions and the ? operator do not exist.
	plainJSONIterVars map[string]bool
	// objectIterVars marks the iteration variables whose comprehension reads
	// fields of them. Where the schema does not say what the elements of a
	// JSON array are, that says they are objects, taken as JSON; otherwise
	// they are taken as text.
	objectIterVars map[string]bool
	// nextIsWhole is set just before visiting an expression that is the
	// whole of a condition or of a parenthesized group, so that nothing in
	// the same SQL expression stands to its left or right. visit moves it to
	// exprIsWhole, which the visit method of that expression reads before it
	// visits anything else. See dialect.JSONAccessOperandParenthesizer.
	nextIsWhole bool
	exprIsWhole bool
	// nextAtTop is set just before visiting a condition that is at the top:
	// nothing but AND and OR stands between it and the top of the WHERE
	// clause, or of the WHERE of a comprehension's subquery. visit moves it
	// to exprAtTop, which the visit method of that condition reads before it
	// visits anything else. At the top FALSE and NULL select the same rows,
	// so a condition keeps its plain form there; elsewhere it must be TRUE,
	// FALSE and NULL exactly where CEL gives true, false and an error
	// (conformance SPEC.md, "Missing keys and JSON null").
	nextAtTop bool
	exprAtTop bool
	// nextUnderNot is set just before visiting the operand of a NOT that is
	// at the top of the condition, and moved to exprUnderNot as nextAtTop is.
	// On MySQL TRUE IN (...) is written bare only there
	// (dialect.AnyOfComparisonWriter).
	nextUnderNot bool
	exprUnderNot bool
	// searchValueDepth counts the expressions being written, on a
	// search-query dialect, whose value is taken rather than run as a query:
	// a conditional, and an operand of a comparison or of arithmetic. The
	// plugin runs them as a script, in which an exists() over a list held in
	// a field has no value (conformance SPEC.md, "Conditionals").
	searchValueDepth int
	// jsonIntCast is set while an operand of / or % between ints, or the
	// argument of timestamp() of an int, is written: a JSON int in it is
	// cast to the dialect's integer type (division.go).
	jsonIntCast bool
	// intDivisionOperand is set while an operand of / between ints is
	// written on a dialect whose timestamp accessors are numeric: an
	// accessor in it is cast to the dialect's integer type (division.go).
	intDivisionOperand bool
	// intModuloOperand is set, with intDivisionOperand, while an operand of
	// % that is not inside an operand of / is written: only a duration
	// accessor is cast there (division.go).
	intModuloOperand bool
	// inListColumnGuard is set while writeCallBinary writes a membership in
	// a list column inside the guard it has written for it.
	inListColumnGuard bool
	// coveredConcats holds, by id, the concatenations of lists whose NULL
	// test a guard around them already makes, which take no guard of their
	// own (dialect.ListConcatNullGuarder; null_lists.go).
	coveredConcats map[int64]bool
	// builtConcatOperands holds, by id, the map() and filter() calls that
	// are operands of a concatenation of lists, or branches of a conditional
	// that is one, on a dialect that guards them in place or makes their
	// empty aggregate an empty list (null_lists.go).
	builtConcatOperands map[int64]bool
	// jsonConcatOperands holds, by id, the lists held in JSON that are
	// operands of the concatenation being written (null_lists.go).
	jsonConcatOperands map[int64]bool
	// listNullTests caches hasListNullTest by expression id.
	listNullTests map[int64]bool
	// accumulatorNames caches, by expression id, the accumulator-like names
	// an expression references (accumulatorRefsIn).
	accumulatorNames map[int64][]accumulatorRef
	// failureTests counts the failure tests written (null_safe_elements.go),
	// and the JSON-null forms that are NULL where a key is missing (the
	// two-values form and the form beside an operand that may fail,
	// missing_keys.go), so that a Spark filter() can tell whether its
	// predicate can fail.
	failureTests int
	// foldIterVars counts, by name, the iteration variables of the
	// comprehensions foldEmptyLists is inside.
	foldIterVars map[string]int
	// foldedJSONValueIn holds, by the id of the literal that foldEmptyLists
	// put in its place, the element of each membership in an empty list
	// whose element is a JSON value that may be missing. The literal is
	// false at the top; elsewhere it is NULL where the value is missing.
	foldedJSONValueIn map[int64]*exprpb.Expr
	// timestampComparisonOperands holds, by id, the operands of the
	// comparisons of two timestamps being written on a dialect that
	// implements dialect.TimestampComparisonWriter. visit writes such an
	// operand through it.
	timestampComparisonOperands map[int64]bool
	parameterize                bool  // Enable parameterized output
	parameters                  []any // Collected parameters for parameterized queries
	paramCount                  int   // Parameter counter for placeholders
}

// checkContext checks if the context has been cancelled or expired.
// Returns nil if no context was provided or if the context is still active.
// Returns an error if the context has been cancelled or its deadline has exceeded.
func (con *converter) checkContext() error {
	if con.ctx == nil {
		return nil
	}
	if err := con.ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrContextCanceled, err)
	}
	return nil
}

func (con *converter) visit(expr *exprpb.Expr) error {
	// Track recursion depth
	con.depth++
	defer func() { con.depth-- }()
	if err := con.checkLimits(); err != nil {
		return err
	}

	con.exprIsWhole = con.nextIsWhole
	con.nextIsWhole = false
	con.exprAtTop = con.nextAtTop
	con.nextAtTop = false
	con.exprUnderNot = con.nextUnderNot
	con.nextUnderNot = false

	if con.timestampComparisonOperands[expr.GetId()] {
		return con.writeTimestampComparisonOperand(expr)
	}
	if err := con.checkNestedList(expr); err != nil {
		return err
	}
	if con.jsonConcatOperands[expr.GetId()] {
		return con.writeJSONConcatOperand(expr)
	}
	return con.visitKind(expr)
}

// checkNestedList fails, on a dialect without lists of lists
// (dialect.NestedListsDialect: BigQuery), for an expression whose value is a
// list of lists (conformance SPEC.md, "Lists of lists").
func (con *converter) checkNestedList(expr *exprpb.Expr) error {
	d, ok := con.dialect.(dialect.NestedListsDialect)
	if !ok || d.SupportsNestedLists() {
		return nil
	}
	if typ := con.getType(expr); isListType(typ) && isListType(typ.GetListType().GetElemType()) {
		return fmt.Errorf("%w: a list of lists on the %s dialect", ErrUnsupportedDialectFeature, con.dialect.Name())
	}
	return nil
}

// visitRoot writes the whole condition, then checks the length of the SQL
// actually written: checkLimits runs on entry to each visit, before the node
// is written, so the last term (a long final literal) would otherwise escape
// the output length limit (conformance SPEC.md, "Limits").
func (con *converter) visitRoot(root *exprpb.Expr) error {
	if err := con.visitCondition(root); err != nil {
		return err
	}
	return con.checkOutputLength()
}

// checkOutputLength fails when the SQL written so far, with the values bound
// as parameters, is longer than the output length limit.
func (con *converter) checkOutputLength() error {
	if n := con.str.Len() + con.capturedLen + con.boundLen; n > con.maxOutputLen {
		return fmt.Errorf("%w: %d bytes exceeds limit of %d", ErrMaxOutputLengthExceeded, n, con.maxOutputLen)
	}
	return nil
}

// capture runs write against an empty builder and returns what it wrote,
// leaving the SQL written so far as it was. A part captured once can be
// placed in a form chosen after it is written, without writing it again:
// rewriting a nested part at each level would take time exponential in the
// depth of the nesting.
func (con *converter) capture(write func() error) (string, error) {
	saved := con.str
	savedLen := con.capturedLen
	con.capturedLen += saved.Len()
	con.str = strings.Builder{}
	err := write()
	written := con.str.String()
	// The saved builder returns to the address it was written at.
	con.str = saved
	con.capturedLen = savedLen
	return written, err
}

// checkLimits applies the guards of visit at the current depth: the depth
// limit, cancellation of the context and the output length limit.
func (con *converter) checkLimits() error {
	// Check depth limit before context check (fail fast)
	// Allow depths up to and including maxDepth
	if con.depth > con.maxDepth {
		return fmt.Errorf("%w: depth %d exceeds limit of %d", ErrMaxDepthExceeded, con.depth, con.maxDepth)
	}

	// Check for context cancellation at the main recursion entry point
	if err := con.checkContext(); err != nil {
		return err
	}

	// Check SQL output length limit to prevent resource exhaustion (CWE-400)
	return con.checkOutputLength()
}

// visitKind writes expr, which visit has entered (counted toward the depth
// limit and checked), by its kind.
func (con *converter) visitKind(expr *exprpb.Expr) error {
	switch expr.ExprKind.(type) {
	case *exprpb.Expr_CallExpr:
		return con.visitCall(expr)
	// Comprehensions are supported (all, exists, exists_one, filter, map).
	case *exprpb.Expr_ComprehensionExpr:
		return con.visitComprehension(expr)
	case *exprpb.Expr_ConstExpr:
		return con.visitConst(expr)
	case *exprpb.Expr_IdentExpr:
		return con.visitIdent(expr)
	case *exprpb.Expr_ListExpr:
		return con.visitList(expr)
	case *exprpb.Expr_SelectExpr:
		return con.visitSelect(expr)
	case *exprpb.Expr_StructExpr:
		return con.visitStruct(expr)
	}
	return newConversionErrorf(errMsgUnsupportedExpression, "expr type: %T, id: %d", expr.ExprKind, expr.Id)
}

// isJSONSQLType reports whether a declared SQL type is a JSON document type.
// Schemas loaded by a provider set IsJSON explicitly, but hand-built ones often
// only carry the type name.
func isJSONSQLType(sqlType string) bool {
	return strings.EqualFold(sqlType, "json") || strings.EqualFold(sqlType, "jsonb")
}

// isFieldJSON checks if a field in a table is a JSON/JSONB type using schema information
func (con *converter) isFieldJSON(tableName, fieldName string) bool {
	if con.schemas == nil {
		con.logger.Debug("no schemas provided for JSON detection")
		return false
	}

	schema, ok := con.schemas[tableName]
	if !ok {
		con.logger.Debug("schema not found for table", slog.String("table", tableName))
		return false
	}

	if field, found := schema.FindField(fieldName); found {
		con.logger.LogAttrs(context.Background(), slog.LevelDebug,
			"field type lookup",
			slog.String("table", tableName),
			slog.String("field", fieldName),
			slog.Bool("is_json", field.IsJSON),
		)
		return field.IsJSON
	}

	con.logger.Debug("field not found in schema",
		slog.String("table", tableName),
		slog.String("field", fieldName))
	return false
}

// getTableAndFieldFromSelectChain extracts the table name and field name from a select expression chain
// For obj.metadata, it returns ("obj", "metadata")
func (con *converter) getTableAndFieldFromSelectChain(expr *exprpb.Expr) (string, string, bool) {
	selectExpr := expr.GetSelectExpr()
	if selectExpr == nil {
		return "", "", false
	}

	fieldName := selectExpr.GetField()
	operand := selectExpr.GetOperand()

	// Check if the operand is an identifier (table name)
	if identExpr := operand.GetIdentExpr(); identExpr != nil {
		tableName := identExpr.GetName()
		return tableName, fieldName, true
	}

	return "", "", false
}

// isFieldJSONB checks if a field in a table is specifically JSONB (vs JSON) using schema information
func (con *converter) isFieldJSONB(tableName, fieldName string) bool {
	if con.schemas == nil {
		return false
	}

	schema, ok := con.schemas[tableName]
	if !ok {
		return false
	}

	for _, field := range schema.Fields() {
		if field.Name == fieldName {
			return field.IsJSONB
		}
	}

	return false
}

// isFieldArray checks if a field in a table is an array using schema information
func (con *converter) isFieldArray(tableName, fieldName string) bool {
	if con.schemas == nil {
		return false
	}

	schema, ok := con.schemas[tableName]
	if !ok {
		return false
	}

	for _, field := range schema.Fields() {
		if field.Name == fieldName {
			return field.Repeated
		}
	}

	return false
}

// getFieldElementType returns the element type of an array field using schema information
func (con *converter) getFieldElementType(tableName, fieldName string) string {
	if con.schemas == nil {
		return ""
	}

	schema, ok := con.schemas[tableName]
	if !ok {
		return ""
	}

	for _, field := range schema.Fields() {
		if field.Name == fieldName && field.Repeated {
			return field.ElementType
		}
	}

	return ""
}

// getArrayDimension returns the number of array dimensions for a field expression.
// Returns 1 if no schema information is available (backward compatible default).
// For multi-dimensional arrays, returns the detected dimension count (2 for int[][], 3 for int[][][], etc.)
func (con *converter) getArrayDimension(expr *exprpb.Expr) int {
	// Default to 1D arrays if we can't determine from schema
	if con.schemas == nil {
		return 1
	}

	// Try to extract field name from the select expression
	selectExpr := expr.GetSelectExpr()
	if selectExpr == nil {
		return 1
	}

	fieldName := selectExpr.GetField()
	operand := selectExpr.GetOperand()

	// Get the type of the operand from the type map
	operandType := con.typeMap[operand.GetId()]
	if operandType == nil {
		return 1
	}

	// Extract the type name (e.g., "TestTable" from the object type)
	typeName := operandType.GetMessageType()
	if typeName == "" {
		return 1
	}

	// Look up the schema by type name
	schema, ok := con.schemas[typeName]
	if !ok {
		return 1
	}

	// Find the field in the schema
	field, found := schema.FindField(fieldName)
	if !found || !field.Repeated {
		return 1
	}

	// If dimensions is explicitly set and > 0, use it
	if field.Dimensions > 0 {
		return field.Dimensions
	}

	// Otherwise default to 1
	return 1
}

func (con *converter) visitCall(expr *exprpb.Expr) error {
	// Check for context cancellation before processing function calls
	if err := con.checkContext(); err != nil {
		return err
	}

	c := expr.GetCallExpr()
	fun := c.GetFunction()
	// A JSON int is cast only through the arithmetic that forms an operand
	// of integer division or the argument of timestamp() (division.go).
	// The branches of a conditional keep them; its condition does not
	// (writeConditional).
	if con.intDivisionOperand && con.castsIntDivisionOperand(expr) {
		defer con.enterJSONIntCast(false)()
		return con.writeIntegerCastCall(expr)
	}
	if con.jsonIntCast && !isArithmeticOperator(fun) && fun != operators.Conditional {
		defer con.enterJSONIntCast(false)()
	}
	if con.intDivisionOperand && !isArithmeticOperator(fun) && fun != operators.Conditional {
		defer con.enterIntDivisionOperand(false)()
	}
	if (fun == operators.Divide || fun == operators.Modulo) && con.isIntDivision(expr) {
		return con.writeIntDivision(expr)
	}
	switch fun {
	// ternary operator
	case operators.Conditional:
		return con.visitCallConditional(expr)
	// index operator
	case operators.Index:
		return con.visitCallIndex(expr)
	// unary operators
	case operators.LogicalNot, operators.Negate:
		return con.visitCallUnary(expr)
	// binary operators
	case operators.Add,
		operators.Divide,
		operators.Equals,
		operators.Greater,
		operators.GreaterEquals,
		operators.In,
		operators.Less,
		operators.LessEquals,
		operators.LogicalAnd,
		operators.LogicalOr,
		operators.Multiply,
		operators.NotEquals,
		operators.OldIn,
		operators.Subtract:
		return con.visitCallBinary(expr)
	// standard function calls.
	default:
		return con.visitCallFunc(expr)
	}
}

func (con *converter) visitCallBinary(expr *exprpb.Expr) error {
	// Read before any operand is visited, which overwrites them.
	whole := con.exprIsWhole
	top := con.exprAtTop
	if value, ok := con.jsonNullTestOperand(expr); ok {
		fun := expr.GetCallExpr().GetFunction()
		// The other operand of == or !=, which is not null.
		var other *exprpb.Expr
		if fun == operators.Equals || fun == operators.NotEquals {
			args := expr.GetCallExpr().GetArgs()
			other = args[0]
			if other == value {
				other = args[1]
			}
			if con.canBeNull(other) {
				if con.writesTwoNullableForm() {
					return con.writeTwoNullableComparison(expr, top)
				}
				// A dialect whose JSON-null test may be FALSE for a
				// missing key keeps the form from before.
				other = nil
			} else if !con.mayFail(other) {
				other = nil
			}
		}
		then, test := "", false
		switch {
		case fun == operators.NotEquals:
			then, test = "TRUE", true
		case !top:
			then, test = "FALSE", true
		}
		if test {
			return con.writeJSONNullTestedBeside(value, other, then, func() error {
				return con.writeCallBinary(expr, false, top)
			})
		}
	}
	return con.writeCallBinary(expr, whole, top)
}

// writeCallBinary writes a binary operator. whole says whether it is the
// whole of a condition or of a parenthesized group, and top whether it is at
// the top of the condition (converter.nextAtTop).
func (con *converter) writeCallBinary(expr *exprpb.Expr, whole, top bool) error {
	// Read before any operand is visited.
	plain := con.plainComparison
	con.plainComparison = false
	c := expr.GetCallExpr()
	fun := c.GetFunction()
	args := c.GetArgs()
	lhs := args[0]
	// add parens if the current operator is lower precedence than the lhs expr operator.
	lhsParen := isComplexOperatorWithRespectTo(fun, lhs)
	rhs := args[1]
	// add parens if the current operator is lower precedence than the rhs expr operator,
	// or the same precedence and the operator is left recursive.
	rhsParen := isComplexOperatorWithRespectTo(fun, rhs)
	lhsType := con.getType(lhs)
	rhsType := con.getType(rhs)
	intervalArithmetic := (fun == operators.Add || fun == operators.Subtract) &&
		isIntervalArithmetic(fun, lhsType, rhsType)
	if intervalArithmetic {
		if w, ok := con.dialect.(dialect.IntervalArithmeticWriter); ok {
			return con.writeIntervalArithmetic(w, fun, lhs, rhs, lhsType)
		}
		if w, ok := con.dialect.(dialect.TimeIntervalArithmeticWriter); ok && intervalOperandType(lhsType, rhsType) == "TIME" {
			return con.writeIntervalArithmetic(timeIntervalArithmetic{w}, fun, lhs, rhs, lhsType)
		}
	}
	if (isTimestampRelatedType(lhsType) && isDurationRelatedType(rhsType)) ||
		(isTimestampRelatedType(rhsType) && isDurationRelatedType(lhsType)) {
		return con.callTimestampOperation(fun, lhs, rhs)
	}
	if err := con.checkDurationValue(fun, lhsType, rhsType); err != nil {
		return err
	}
	con.markTimestampComparisonOperands(fun, lhs, rhs, lhsType, rhsType)
	searchQuery := con.searchQuery()
	// On a search-query dialect two columns compared by == or != have no
	// form, wherever the comparison is: NOT a = b selects a document with
	// neither field, where CEL's null != null is false, and a = b misses it,
	// where null == null is true (conformance SPEC.md, "NULL columns").
	if searchQuery && (fun == operators.Equals || fun == operators.NotEquals) &&
		con.isNullableColumn(lhs) && con.isNullableColumn(rhs) {
		return fmt.Errorf("%w: %s of two columns on a search-query dialect (a missing field on either side cannot be told from a value)",
			ErrUnsupportedDialectFeature, fun)
	}
	// An operand of AND or OR is at the top where the operator is.
	logical := fun == operators.LogicalAnd || fun == operators.LogicalOr
	if searchQuery && !logical {
		// The operands of a comparison or of arithmetic are values.
		con.searchValueDepth++
		defer func() { con.searchValueDepth-- }()
	}
	if searchQuery {
		// A search-query dialect has no + or - between a date and an
		// interval; they are written as a timestamp and a duration are.
		if intervalArithmetic {
			return con.callTimestampOperation(fun, lhs, rhs)
		}
		lhsParen = lhsParen || con.searchOperandNeedsParens(fun, lhs)
		rhsParen = rhsParen || con.searchOperandNeedsParens(fun, rhs)
	}
	if !rhsParen && isLeftRecursive(fun) {
		rhsParen = isSamePrecedence(fun, rhs)
	}
	// An exists_one() written as a bare comparison, <count> = 1, takes
	// parentheses as the operand of a comparison or of arithmetic:
	// active = array_size(filter(...)) = 1 would compare a boolean with an
	// integer, or not parse.
	if !logical {
		lhsParen = lhsParen || con.existsOneIsBareComparison(lhs)
		rhsParen = rhsParen || con.existsOneIsBareComparison(rhs)
	}
	// A negation that is an operand of a comparison is in parentheses:
	// active = NOT adult is a syntax error on MySQL and Spark, and on
	// OpenSearch active = adult = false compares the wrong things
	// (conformance SPEC.md, "Negation as an operand").
	if isNumericComparison(fun) {
		lhsParen = lhsParen || isLogicalNot(lhs)
		rhsParen = rhsParen || isLogicalNot(rhs)
	}

	// A JSON value used as a number, compared or in arithmetic, is extracted
	// as text and converted to a number (SPEC "JSON numbers"); the conversion
	// brings its own parentheses.
	if isNumericComparison(fun) || isArithmeticOperator(fun) {
		con.markJSONScalarElem(lhs)
		con.markJSONScalarElem(rhs)
	}
	lhsNumber := con.isJSONNumberOperand(fun, lhs, rhs)
	rhsNumber := con.isJSONNumberOperand(fun, rhs, lhs)

	// On a dialect that needs it (DuckDB before 2.0), a JSON access that is
	// an operand is written in parentheses, unless nothing can stand to its
	// left: it is the left operand of a comparison that is a whole condition
	// or the whole of a parenthesized group. The element of IN is always
	// parenthesized, since a dialect may write it after other text
	// (EXISTS (... WHERE value = elem)); the list of IN is a function
	// argument on every dialect, and is left alone.
	// (isNumericComparison is true for every comparison operator.)
	if !lhsParen && !lhsNumber && con.jsonAccessOperandNeedsParens(lhs) &&
		(!whole || !isNumericComparison(fun)) {
		lhsParen = true
	}
	if !rhsParen && !rhsNumber && fun != operators.In && con.jsonAccessOperandNeedsParens(rhs) {
		rhsParen = true
	}

	// Handle string concatenation via dialect before writing LHS.
	// This allows MySQL to use CONCAT() instead of ||.
	// One string operand is enough: CEL's + takes a string only with another
	// string, so the other is a string too, though it may be typed dyn, as a
	// JSON value is.
	if fun == operators.Add &&
		(lhsType.GetPrimitive() == exprpb.Type_STRING || rhsType.GetPrimitive() == exprpb.Type_STRING ||
			isStringLiteral(lhs) || isStringLiteral(rhs)) {
		// On PostgreSQL || and ->> group left to right at one precedence, so
		// a JSON access on the right is parenthesized.
		if !rhsParen && con.jsonAccessRightOperandNeedsParens("||", rhs) {
			rhsParen = true
		}
		// An operand typed dyn beside a string is a string.
		con.markTextOperand(lhs)
		con.markTextOperand(rhs)
		return con.dialect.WriteStringConcat(&con.str,
			func() error { return con.visitMaybeNested(lhs, lhsParen) },
			func() error { return con.visitMaybeNested(rhs, rhsParen) },
		)
	}

	// A dyn JSON variable joined with a list is a list.
	if fun == operators.Add && (isListType(lhsType) || isListType(rhsType)) &&
		(isListType(lhsType) || con.isJSONListVariable(lhs)) && (isListType(rhsType) || con.isJSONListVariable(rhs)) {
		// A concatenation is NULL where a list is, as CEL fails there: on
		// PostgreSQL, whose || takes a NULL array as an empty one, it is
		// CASE WHEN T(a) AND T(b) THEN a || b END (conformance SPEC.md,
		// "NULL lists in a concatenation").
		if con.guardsListConcatenation() {
			covered := con.coveredConcats[expr.GetId()]
			if !covered && con.hasListNullTest(expr) {
				// The marks last while this guard is written: the same
				// node may be written again elsewhere, as
				// WriteNestedListLength writes its operand twice, and
				// needs its guard there.
				defer con.markCoveredConcat(expr)()
				return con.writeListNullGuarded(expr, func() error {
					return con.writeCallBinary(expr, whole, top)
				})
			}
		}
		con.markBuiltConcatOperands(lhs)
		con.markBuiltConcatOperands(rhs)
		// A list held in JSON is made a native list before it is joined
		// with another (dialect.JSONListAsNativeListWriter).
		defer con.markJSONConcatOperands(lhs, rhs)()
		// List concatenation, on a dialect that does not join lists with
		// ||. The operands are function arguments, so they need no
		// parentheses.
		if lw, ok := con.dialect.(dialect.ListConcatWriter); ok {
			return lw.WriteListConcat(&con.str,
				func() error { return con.visit(lhs) },
				func() error { return con.visit(rhs) },
			)
		}
	}

	// Handle array membership (IN operator) via dialect before writing LHS.
	// This allows each dialect to own the complete boolean predicate, using a
	// fundamentally different pattern (e.g., SQLite's
	// "EXISTS (SELECT 1 FROM json_each(array) WHERE value = elem)") instead of
	// the caller emitting "elem = ANY(array)".
	if fun == operators.In && isEmptyListLiteral(rhs) {
		return con.writeEmptyListMembership(lhs, top)
	}
	// On a search-query dialect a conditional runs as a script, which reads
	// only the first value of a list field, so membership in a conditional
	// of lists has no form (conformance SPEC.md, "Limits"). The list is
	// written first, and thrown away, so that one nested past the limits
	// fails as such.
	if fun == operators.In && searchQuery && callFunction(rhs) == operators.Conditional {
		if _, err := con.capture(func() error { return con.visit(rhs) }); err != nil {
			return err
		}
		return fmt.Errorf("%w: membership in a conditional of lists on the %s dialect", ErrUnsupportedDialectFeature, con.dialect.Name())
	}
	// Membership in a dyn JSON value, or in a map held in JSON, is a CASE on
	// the value's JSON type (SPEC.md, "JSON lists", Membership in a dyn
	// value).
	if fun == operators.In {
		if kind := con.jsonDynMembershipKind(rhs); kind != jsonMembershipNone {
			return con.writeJSONDynMembership(kind, lhs, rhs, lhsParen, top)
		}
	}
	// Below the top of the condition, membership in a list column that may
	// be NULL is guarded where the dialect's membership is false for a NULL
	// list (SPEC.md, "NULL list columns").
	if fun == operators.In && !top && !searchQuery && !con.inListColumnGuard && con.guardsListColumn(rhs, true) {
		return con.writeListColumnGuarded(rhs, func() error {
			con.inListColumnGuard = true
			defer func() { con.inListColumnGuard = false }()
			return con.writeCallBinary(expr, whole, top)
		})
	}
	// So is membership in a concatenation, by its NULL test: DuckDB's
	// x = ANY(NULL) is false where CEL fails (conformance SPEC.md, "NULL
	// lists in a concatenation").
	if fun == operators.In && !top && !searchQuery && !con.inListColumnGuard && con.guardsConcatMembership(rhs) {
		return con.writeListNullGuarded(rhs, func() error {
			con.inListColumnGuard = true
			defer func() { con.inListColumnGuard = false }()
			return con.writeCallBinary(expr, whole, top)
		})
	}
	con.inListColumnGuard = false
	if fun == operators.In && (isListType(rhsType) || isFieldAccessExpression(rhs) || con.isJSONListVariable(rhs)) {
		// JSON array membership: the dialect emits both the element and array.
		if isFieldAccessExpression(rhs) && con.isJSONArrayField(rhs) {
			writeElem := func() error { return con.visitMaybeNested(lhs, lhsParen) }
			if con.isNestedJSONAccess(rhs) {
				return con.writeNestedJSONArrayMembership(rhs, lhs, writeElem,
					func() error { return con.visitNestedJSONForArray(rhs) })
			}
			writeArray := func() error { return con.visitMaybeNested(rhs, rhsParen) }
			// A value sought that names a column of json_each is evaluated
			// outside the subquery that reads the array.
			if ow, ok := con.dialect.(dialect.JSONOuterMembershipWriter); ok && con.mayNameJSONEachColumn(lhs) {
				return ow.WriteJSONOuterMembership(&con.str, writeElem, writeArray, false)
			}
			// The value sought says what the elements are compared as, where
			// the schema does not.
			jsonFunc := con.getJSONArrayFunction(rhs, lhsType.GetPrimitive() == exprpb.Type_STRING)
			return con.dialect.WriteJSONArrayMembership(&con.str, jsonFunc, writeElem, writeArray)
		}
		// A list-typed field of a JSON value, such as doc.labels where doc
		// is a map<string, list<string>> held in one JSON column, or a dyn
		// one such as product.metadata.labels: the list is a JSON array, so
		// it is read as JSON (doc->'labels'), not as text, and its elements
		// are expanded as for a JSON array column.
		if con.isJSONListAccess(rhs) {
			return con.writeJSONListMembership(lhs, rhs, lhsParen, top)
		}
		// Non-JSON list membership.
		if isListType(rhsType) {
			writeElem := func() error { return con.visitMaybeNested(lhs, lhsParen) }
			// A JSON number sought in a list of numbers is converted, as
			// one compared with a number is (SPEC.md, "JSON numbers").
			if con.isJSONNumberInList(lhs, rhsType) {
				writeElem = func() error { return con.writeJSONNumber(fun, lhs) }
			}
			// A JSON value is NULL where the document lacks the key, and
			// its membership must be NULL there too (SPEC.md, "A JSON
			// value in a list").
			if mw, ok := con.dialect.(dialect.JSONValueMembershipWriter); ok {
				if _, isJSONValue := con.jsonTextAccessPath(lhs); isJSONValue {
					return mw.WriteJSONValueMembership(&con.str, writeElem,
						func() error { return con.visitMaybeNested(rhs, rhsParen) },
					)
				}
			}
			writeMembership := func() error {
				return con.dialect.WriteArrayMembership(&con.str, writeElem,
					func() error { return con.visitMaybeNested(rhs, rhsParen) },
				)
			}
			// A NULL column is CEL's null, which is in no list, where its
			// membership is NULL; below the top that matters (SPEC.md,
			// "NULL columns").
			if !top && !searchQuery && rhs.GetListExpr() != nil && con.isNullableColumn(lhs) {
				return con.writeNullSafeMembership(lhs, writeMembership)
			}
			return writeMembership()
		}
	}

	if fun == operators.Equals || fun == operators.NotEquals {
		// A boolean expression that is not a column, compared with true or
		// false (SPEC.md, "Comparisons with true and false").
		if done, err := con.writeBoolLiteralComparison(fun, lhs, rhs, top); done || err != nil {
			return err
		}
		// A column compared with a literal, a parameter or a column: !=
		// wherever it is, == below the top, and == of two columns or
		// elements wherever it is (CEL's null == null is true) are
		// null-safe (SPEC.md, "NULL columns").
		// Not in the ELSE of writeTwoNullableComparison, where no operand
		// is null.
		if !plain && (fun == operators.NotEquals || !top || searchQuery || con.isTwoNullableColumns(lhs, rhs)) &&
			con.isNullSafeComparison(lhs, rhs) {
			if done, err := con.writeNullSafeComparison(fun, lhs, rhs, lhsParen, rhsParen); done || err != nil {
				return err
			}
		}
	}

	// On a search-query dialect IS TRUE and IS FALSE run on the legacy engine
	// only: x IS TRUE is x = true, and x IS NOT TRUE is NOT x = true, the
	// must_not query, which like IS NOT TRUE selects a NULL x.
	searchBool := searchQuery && isBoolLiteral(rhs) && (fun == operators.Equals || fun == operators.NotEquals)
	if searchBool && fun == operators.NotEquals {
		con.str.WriteString("NOT ")
	}

	if lhsNumber {
		if err := con.writeJSONNumber(fun, lhs); err != nil {
			return err
		}
	} else if err := con.visitLogicalOperand(fun, lhs, lhsParen, logical && top); err != nil {
		return err
	}
	var operator string
	if searchBool {
		operator = "="
	} else if fun == operators.Add && (lhsType.GetPrimitive() == exprpb.Type_STRING && rhsType.GetPrimitive() == exprpb.Type_STRING) {
		operator = "||"
	} else if fun == operators.Add && (rhsType.GetPrimitive() == exprpb.Type_BYTES && lhsType.GetPrimitive() == exprpb.Type_BYTES) {
		operator = "||"
	} else if fun == operators.Add && (isListType(lhsType) && isListType(rhsType)) {
		operator = "||"
	} else if fun == operators.Add && (isStringLiteral(lhs) || isStringLiteral(rhs)) {
		// If either operand is a string literal, assume string concatenation
		operator = "||"
	} else if fun == operators.Equals && (isNullLiteral(rhs) || isBoolLiteral(rhs)) {
		operator = "IS"
	} else if fun == operators.NotEquals && (isNullLiteral(rhs) || isBoolLiteral(rhs)) {
		operator = "IS NOT"
	} else if fun == operators.In && isListType(rhsType) {
		operator = "="
	} else if fun == operators.In && isFieldAccessExpression(rhs) {
		// In PostgreSQL, field access expressions in IN clauses are likely array membership tests
		// For both JSON arrays and regular arrays, we use the same operator
		operator = "="
	} else if fun == operators.In {
		operator = "IN"
	} else if op, found := standardSQLBinaryOperators[fun]; found {
		operator = op
	} else if op, found := operators.FindReverseBinaryOperator(fun); found {
		operator = op
	} else {
		return newConversionErrorf(errMsgInvalidOperator, "binary operator: %s", fun)
	}

	con.logger.LogAttrs(context.Background(), slog.LevelDebug,
		"binary operator conversion",
		slog.String("cel_op", fun),
		slog.String("sql_op", operator),
	)

	con.str.WriteString(" ")
	con.str.WriteString(operator)
	con.str.WriteString(" ")
	// Remaining membership case: field access on a non-JSON, non-list-typed
	// column (e.g. a Dyn-typed array column) wraps the RHS in ANY().
	// JSON arrays and list literals are handled by the dialect before the LHS
	// is written.
	if fun == operators.In && isFieldAccessExpression(rhs) {
		con.str.WriteString("ANY(")
	}
	if searchBool {
		con.str.WriteString(strconv.FormatBool(rhs.GetConstExpr().GetBoolValue()))
	} else if rhsNumber {
		if err := con.writeJSONNumber(fun, rhs); err != nil {
			return err
		}
	} else if err := con.visitLogicalOperand(fun, rhs, rhsParen, logical && top); err != nil {
		return err
	}
	if fun == operators.In && isFieldAccessExpression(rhs) {
		con.str.WriteString(")")
	}
	return nil
}

// visitCallConditional writes c ? a : b as CASE c WHEN TRUE THEN a WHEN FALSE
// THEN b END. CEL fails where c fails or is null, and the simple CASE is NULL
// there, where CASE WHEN c THEN a ELSE b END would take the ELSE. c is written
// once, as a condition below the top: neither at the top nor the whole of a
// condition (conformance SPEC.md, "Conditionals").
func (con *converter) visitCallConditional(expr *exprpb.Expr) error {
	return con.writeConditional(expr, con.writeConditionalBranch)
}

// writeConditional writes c ? a : b as visitCallConditional does, with
// writeBranch writing each branch, given the other.
func (con *converter) writeConditional(expr *exprpb.Expr, writeBranch func(branch, other *exprpb.Expr) error) error {
	c := expr.GetCallExpr()
	args := c.GetArgs()
	if con.searchQuery() {
		con.searchValueDepth++
		defer func() { con.searchValueDepth-- }()
	}
	con.str.WriteString("CASE ")
	restoreCast, restoreOperand := con.enterJSONIntCast(false), con.enterIntDivisionOperand(false)
	err := con.visitPredicate(args[0])
	restoreOperand()
	restoreCast()
	if err != nil {
		return err
	}
	con.str.WriteString(" WHEN TRUE THEN ")
	if err := writeBranch(args[1], args[2]); err != nil {
		return err
	}
	con.str.WriteString(" WHEN FALSE THEN ")
	if err := writeBranch(args[2], args[1]); err != nil {
		return err
	}
	con.str.WriteString(" END")
	return nil
}

// writeConditionalBranch writes branch, one branch of a conditional whose
// other branch is other. On a dialect whose CASE branches must have one type
// (dialect.UniformCaseTypesDialect) an integer literal is an INTEGER and an
// int column or arithmetic on one a LONG, so an integer literal next to a
// branch that is not one is cast to the dialect's int type:
// CAST(100 AS LONG) on OpenSearch (conformance SPEC.md, "Conditionals",
// Branch types on OpenSearch).
func (con *converter) writeConditionalBranch(branch, other *exprpb.Expr) error {
	// A JSON int that is a branch of a conditional in an operand of integer
	// division or in timestamp() is cast as the conditional would be.
	if con.jsonIntCast && con.isJSONIntAccess(branch) {
		return con.writeJSONInt(operators.Conditional, branch)
	}
	if u, ok := con.dialect.(dialect.UniformCaseTypesDialect); ok && u.UniformCaseTypes() &&
		isIntLiteral(branch) && !isIntLiteral(other) {
		con.str.WriteString("CAST(")
		if err := con.visit(branch); err != nil {
			return err
		}
		con.str.WriteString(" AS ")
		con.dialect.WriteTypeName(&con.str, "int")
		con.str.WriteString(")")
		return nil
	}
	// An empty list takes its type from the other branch, where the
	// dialect's empty list has none.
	if ew, ok := con.dialect.(dialect.EmptyListBranchWriter); ok && isEmptyListLiteral(branch) && !isEmptyListLiteral(other) {
		ew.WriteEmptyListBranch(&con.str)
		return nil
	}
	return con.visit(branch)
}

// isIntLiteral reports whether expr is an int or uint literal.
func isIntLiteral(expr *exprpb.Expr) bool {
	switch expr.GetConstExpr().GetConstantKind().(type) {
	case *exprpb.Constant_Int64Value, *exprpb.Constant_Uint64Value:
		return true
	}
	return false
}

func (con *converter) callContains(target *exprpb.Expr, args []*exprpb.Expr) error {
	// Check if the target is a JSON/JSONB field
	if target != nil && con.isJSONArrayField(target) {
		// For JSON/JSONB arrays, use the ? operator
		if err := con.visit(target); err != nil {
			return err
		}
		con.str.WriteString(" ? ")
		if len(args) > 0 {
			if err := con.visit(args[0]); err != nil {
				return err
			}
		}
		return nil
	}

	// For regular strings, use dialect-specific contains
	return con.dialect.WriteContains(&con.str,
		func() error {
			if target != nil {
				nested := isBinaryOrTernaryOperator(target)
				return con.visitMaybeNested(target, nested)
			}
			return nil
		},
		func() error {
			for i, arg := range args {
				if err := con.visit(arg); err != nil {
					return err
				}
				if i < len(args)-1 {
					con.str.WriteString(", ")
				}
			}
			return nil
		},
	)
}

func (con *converter) callStartsWith(target *exprpb.Expr, args []*exprpb.Expr) error {
	// Read before anything is visited: whether this LIKE comparison is a
	// whole condition. visitCallFunc visits nothing before calling here.
	whole := con.exprIsWhole

	// CEL startsWith function: string.startsWith(prefix)
	// Convert to PostgreSQL: string LIKE 'prefix%'
	// or for more robust handling: LEFT(string, LENGTH(prefix)) = prefix

	if target == nil || len(args) == 0 {
		return fmt.Errorf("%w: startsWith function requires both string and prefix arguments", ErrInvalidArguments)
	}
	if aw, ok := con.dialect.(dialect.StringAffixWriter); ok {
		return aw.WriteStartsWith(&con.str, con.affixOperand(target), con.affixOperand(args[0]))
	}

	// Visit the string expression. A JSON access is the left operand of
	// LIKE, so it is parenthesized as for a comparison
	// (dialect.JSONAccessOperandParenthesizer).
	nested := isBinaryOrTernaryOperator(target) || (!whole && con.jsonAccessOperandNeedsParens(target))
	if err := con.visitMaybeNested(target, nested); err != nil {
		return err
	}

	con.str.WriteString(" LIKE ")

	// Visit the prefix argument and append '%' for LIKE pattern
	// If it's a constant string, we can append % directly
	if constExpr := args[0].GetConstExpr(); constExpr != nil && constExpr.GetStringValue() != "" {
		prefix := constExpr.GetStringValue()
		// Reject patterns containing null bytes
		if strings.Contains(prefix, "\x00") {
			return fmt.Errorf("%w: LIKE patterns cannot contain null bytes", ErrInvalidArguments)
		}
		// Escape special LIKE characters: %, _, \
		con.dialect.WriteStringLiteral(&con.str, escapeLikePattern(prefix)+"%")
		con.dialect.WriteLikeEscape(&con.str)
	} else {
		// For non-literal patterns, escape special characters at runtime and concatenate with %
		if err := con.writeLikePatternConcat(
			func() error { return con.writeEscapedLikePattern(args[0]) },
			func() error { con.dialect.WriteStringLiteral(&con.str, "%"); return nil },
		); err != nil {
			return err
		}
		con.dialect.WriteLikeEscape(&con.str)
	}

	return nil
}

// affixOperand returns the writer of an argument of
// dialect.StringAffixWriter: a function argument, so it needs no parentheses.
// A string literal is written as a literal, as the LIKE pattern of the other
// dialects is, not as a bound parameter.
func (con *converter) affixOperand(expr *exprpb.Expr) func() error {
	return func() error {
		if c := expr.GetConstExpr(); c != nil {
			if v, ok := c.GetConstantKind().(*exprpb.Constant_StringValue); ok {
				if strings.Contains(v.StringValue, "\x00") {
					return fmt.Errorf("%w: string patterns cannot contain null bytes", ErrInvalidArguments)
				}
				con.dialect.WriteStringLiteral(&con.str, v.StringValue)
				return nil
			}
		}
		return con.visit(expr)
	}
}

// writeEscapedLikePattern writes the value of expr with the characters that
// are special in a LIKE pattern escaped at run time.
func (con *converter) writeEscapedLikePattern(expr *exprpb.Expr) error {
	con.str.WriteString("REPLACE(REPLACE(REPLACE(")
	if err := con.visit(expr); err != nil {
		return err
	}
	con.writeLikeEscapeReplacements()
	return nil
}

// writeLikePatternConcat joins two parts of a LIKE pattern built at run time:
// with dialect.LikePatternConcatWriter where the dialect has it, || otherwise.
func (con *converter) writeLikePatternConcat(writeLHS, writeRHS func() error) error {
	if cw, ok := con.dialect.(dialect.LikePatternConcatWriter); ok {
		return cw.WriteLikePatternConcat(&con.str, writeLHS, writeRHS)
	}
	if err := writeLHS(); err != nil {
		return err
	}
	con.str.WriteString(" || ")
	return writeRHS()
}

// writeLikeEscapeReplacements closes the three nested REPLACE calls that escape
// a LIKE pattern built at run time: backslash first, then % and _. Each
// argument goes through the dialect's string-literal writer, because a
// backslash inside a literal means different things on different databases.
func (con *converter) writeLikeEscapeReplacements() {
	for _, pair := range [][2]string{{`\`, `\\`}, {"%", `\%`}, {"_", `\_`}} {
		con.str.WriteString(", ")
		con.dialect.WriteStringLiteral(&con.str, pair[0])
		con.str.WriteString(", ")
		con.dialect.WriteStringLiteral(&con.str, pair[1])
		con.str.WriteString(")")
	}
}

func (con *converter) callEndsWith(target *exprpb.Expr, args []*exprpb.Expr) error {
	// Read before anything is visited: whether this LIKE comparison is a
	// whole condition. visitCallFunc visits nothing before calling here.
	whole := con.exprIsWhole

	// CEL endsWith function: string.endsWith(suffix)
	// Convert to SQL: string LIKE '%suffix'

	if target == nil || len(args) == 0 {
		return fmt.Errorf("%w: endsWith function requires both string and suffix arguments", ErrInvalidArguments)
	}
	if aw, ok := con.dialect.(dialect.StringAffixWriter); ok {
		return aw.WriteEndsWith(&con.str, con.affixOperand(target), con.affixOperand(args[0]))
	}

	// Visit the string expression. A JSON access is the left operand of
	// LIKE, so it is parenthesized as for a comparison
	// (dialect.JSONAccessOperandParenthesizer).
	nested := isBinaryOrTernaryOperator(target) || (!whole && con.jsonAccessOperandNeedsParens(target))
	if err := con.visitMaybeNested(target, nested); err != nil {
		return err
	}

	con.str.WriteString(" LIKE ")

	// Visit the suffix argument and prepend '%' for LIKE pattern
	// If it's a constant string, we can prepend % directly
	if constExpr := args[0].GetConstExpr(); constExpr != nil && constExpr.GetStringValue() != "" {
		suffix := constExpr.GetStringValue()
		// Reject patterns containing null bytes
		if strings.Contains(suffix, "\x00") {
			return fmt.Errorf("%w: LIKE patterns cannot contain null bytes", ErrInvalidArguments)
		}
		// Escape special LIKE characters: %, _, \
		con.dialect.WriteStringLiteral(&con.str, "%"+escapeLikePattern(suffix))
		con.dialect.WriteLikeEscape(&con.str)
	} else {
		// For non-literal patterns, escape special characters at runtime and concatenate with %
		if err := con.writeLikePatternConcat(
			func() error { con.dialect.WriteStringLiteral(&con.str, "%"); return nil },
			func() error { return con.writeEscapedLikePattern(args[0]) },
		); err != nil {
			return err
		}
		con.dialect.WriteLikeEscape(&con.str)
	}

	return nil
}

func (con *converter) callCasting(function string, _ *exprpb.Expr, args []*exprpb.Expr) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: type conversion requires an argument", ErrInvalidArguments)
	}
	arg := args[0]
	if function == overloads.TypeConvertInt && isTimestampType(con.getType(arg)) {
		return con.dialect.WriteEpochExtract(&con.str, func() error {
			return con.visit(arg)
		})
	}
	// A boolean source is converted by the dialect: PostgreSQL has no cast from
	// boolean to bigint, and a dialect without a boolean type casts TRUE to the
	// string '1'. The checked type decides, so a boolean column or expression is
	// handled like the literal.
	if con.getType(arg).GetPrimitive() == exprpb.Type_BOOL {
		writeArg := func() error { return con.visit(arg) }
		switch function {
		case overloads.TypeConvertInt:
			return con.dialect.WriteBoolToInt(&con.str, writeArg)
		case overloads.TypeConvertString:
			// Only a literal is known not to be NULL. For anything else the
			// dialect needs the negation too, to tell false from NULL.
			var writeNot func() error
			if !isBoolLiteral(arg) {
				writeNot = func() error {
					con.str.WriteString("NOT ")
					_, isIdent := arg.GetExprKind().(*exprpb.Expr_IdentExpr)
					return con.visitMaybeNested(arg, !isIdent && !con.isBooleanField(arg))
				}
			}
			return con.dialect.WriteBoolToString(&con.str, writeArg, writeNot)
		}
	}
	con.str.WriteString("CAST(")
	if err := con.visit(arg); err != nil {
		return err
	}
	con.str.WriteString(" AS ")
	// Map CEL type conversion function to dialect-specific type name
	var celTypeName string
	switch function {
	case overloads.TypeConvertBool:
		celTypeName = "bool"
	case overloads.TypeConvertBytes:
		celTypeName = "bytes"
	case overloads.TypeConvertDouble:
		celTypeName = "double"
	case overloads.TypeConvertInt:
		celTypeName = "int"
	case overloads.TypeConvertString:
		celTypeName = "string"
	case overloads.TypeConvertUint:
		celTypeName = "uint"
	}
	con.dialect.WriteTypeName(&con.str, celTypeName)
	con.str.WriteString(")")
	return nil
}

// callMatches handles CEL matches() function with regex conversion
func (con *converter) callMatches(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL matches function: string.matches(pattern) or matches(string, pattern)

	// Check if the dialect supports regex
	if !con.dialect.SupportsRegex() {
		return fmt.Errorf("%w: regex matching is not supported by %s dialect", ErrUnsupportedDialectFeature, con.dialect.Name())
	}

	// Get the string to match against
	var stringExpr *exprpb.Expr
	var patternExpr *exprpb.Expr

	if target != nil {
		// Method call: string.matches(pattern)
		stringExpr = target
		if len(args) > 0 {
			patternExpr = args[0]
		}
	} else if len(args) >= 2 {
		// Function call: matches(string, pattern)
		stringExpr = args[0]
		patternExpr = args[1]
	}

	if stringExpr == nil || patternExpr == nil {
		return fmt.Errorf("%w: matches function requires both string and pattern arguments", ErrInvalidArguments)
	}

	// Visit the pattern expression and convert if it's a string literal
	if constExpr := patternExpr.GetConstExpr(); constExpr != nil && constExpr.GetStringValue() != "" {
		re2Pattern := constExpr.GetStringValue()
		// Reject patterns containing null bytes
		if strings.Contains(re2Pattern, "\x00") {
			return fmt.Errorf("%w: regex patterns cannot contain null bytes", ErrInvalidRegexPattern)
		}

		// Convert RE2 to dialect-native format with security validation
		convertedPattern, caseInsensitive, err := con.dialect.ConvertRegex(re2Pattern)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidRegexPattern, err)
		}

		con.logger.LogAttrs(context.Background(), slog.LevelDebug,
			"regex pattern conversion",
			slog.String("original_pattern", re2Pattern),
			slog.String("converted_pattern", convertedPattern),
			slog.Bool("case_insensitive", caseInsensitive),
			slog.String("dialect", string(con.dialect.Name())),
		)

		// Use dialect-specific regex match writing
		return con.dialect.WriteRegexMatch(&con.str, func() error {
			return con.visit(stringExpr)
		}, convertedPattern, caseInsensitive)
	}
	// A pattern that is not a literal, such as a column, cannot be converted
	// or checked: it is passed to the engine unchanged, with the operator or
	// function the dialect uses for a literal pattern.
	writeTarget := func() error {
		return con.visitMaybeNested(stringExpr, isBinaryOrTernaryOperator(stringExpr))
	}
	writePattern := func() error {
		return con.visitMaybeNested(patternExpr, isBinaryOrTernaryOperator(patternExpr))
	}
	if mw, ok := con.dialect.(dialect.RegexMatchExprWriter); ok {
		return mw.WriteRegexMatchExpr(&con.str, writeTarget, writePattern)
	}
	if err := writeTarget(); err != nil {
		return err
	}
	con.str.WriteString(" ~ ")
	return con.visitMaybeNested(patternExpr,
		isBinaryOrTernaryOperator(patternExpr) || con.jsonAccessRightOperandNeedsParens("~", patternExpr))
}

// callLowerASCII handles CEL lowerAscii() string function
func (con *converter) callLowerASCII(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL lowerAscii function: string.lowerAscii()
	// Convert to PostgreSQL: LOWER(string)

	var stringExpr *exprpb.Expr
	switch {
	case target != nil:
		// Method call: string.lowerAscii()
		stringExpr = target
	case len(args) > 0:
		// Function call: lowerAscii(string)
		stringExpr = args[0]
	default:
		return fmt.Errorf("%w: lowerAscii() requires a string argument", ErrInvalidArguments)
	}

	con.str.WriteString("LOWER(")
	nested := isBinaryOrTernaryOperator(stringExpr)
	if err := con.visitMaybeNested(stringExpr, nested); err != nil {
		return err
	}
	con.str.WriteString(")")
	return nil
}

// callUpperASCII handles CEL upperAscii() string function
func (con *converter) callUpperASCII(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL upperAscii function: string.upperAscii()
	// Convert to PostgreSQL: UPPER(string)

	var stringExpr *exprpb.Expr
	switch {
	case target != nil:
		// Method call: string.upperAscii()
		stringExpr = target
	case len(args) > 0:
		// Function call: upperAscii(string)
		stringExpr = args[0]
	default:
		return fmt.Errorf("%w: upperAscii() requires a string argument", ErrInvalidArguments)
	}

	con.str.WriteString("UPPER(")
	nested := isBinaryOrTernaryOperator(stringExpr)
	if err := con.visitMaybeNested(stringExpr, nested); err != nil {
		return err
	}
	con.str.WriteString(")")
	return nil
}

// callTrim handles CEL trim() string function
func (con *converter) callTrim(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL trim function: string.trim()
	// Convert to PostgreSQL: TRIM(string)

	var stringExpr *exprpb.Expr
	switch {
	case target != nil:
		// Method call: string.trim()
		stringExpr = target
	case len(args) > 0:
		// Function call: trim(string)
		stringExpr = args[0]
	default:
		return fmt.Errorf("%w: trim() requires a string argument", ErrInvalidArguments)
	}

	con.str.WriteString("TRIM(")
	nested := isBinaryOrTernaryOperator(stringExpr)
	if err := con.visitMaybeNested(stringExpr, nested); err != nil {
		return err
	}
	con.str.WriteString(")")
	return nil
}

// callCharAt handles CEL charAt() string function
func (con *converter) callCharAt(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL charAt function: string.charAt(index)
	// Convert to PostgreSQL: SUBSTRING(string, index+1, 1)
	// Note: CEL is 0-indexed, PostgreSQL SUBSTRING is 1-indexed

	var stringExpr *exprpb.Expr
	var indexExpr *exprpb.Expr

	if target != nil {
		// Method call: string.charAt(index)
		stringExpr = target
		if len(args) > 0 {
			indexExpr = args[0]
		}
	} else if len(args) >= 2 {
		// Function call: charAt(string, index)
		stringExpr = args[0]
		indexExpr = args[1]
	}

	if stringExpr == nil || indexExpr == nil {
		return fmt.Errorf("%w: charAt() requires both string and index arguments", ErrInvalidArguments)
	}

	con.str.WriteString("SUBSTRING(")
	nested := isBinaryOrTernaryOperator(stringExpr)
	if err := con.visitMaybeNested(stringExpr, nested); err != nil {
		return err
	}
	con.str.WriteString(", ")

	// Convert 0-indexed to 1-indexed
	// If index is a constant, we can add 1 at compile time
	if constExpr := indexExpr.GetConstExpr(); constExpr != nil {
		idx := constExpr.GetInt64Value()
		con.str.WriteString(strconv.FormatInt(idx+1, 10))
	} else {
		// For dynamic index, add 1 at runtime
		if err := con.writeSubstringBound(indexExpr, false); err != nil {
			return err
		}
		con.str.WriteString(" + 1")
	}

	con.str.WriteString(", 1)")
	return nil
}

// callIndexOf handles CEL indexOf() string function.
//
// indexOf(sub, offset) searches SUBSTRING(s, offset + 1) and adds the offset
// back to a match; a literal offset is folded into the position. An offset
// at or past the end gives -1, and a literal negative offset fails conversion
// with ErrInvalidArguments (SPEC.md of the conformance suite, "indexOf with an
// offset").
func (con *converter) callIndexOf(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL indexOf function: string.indexOf(substring) or string.indexOf(substring, offset)
	// Convert to PostgreSQL: POSITION(substring IN string) - 1 (to convert to 0-indexed)
	// Note: PostgreSQL POSITION is 1-indexed and returns 0 for not found, CEL returns -1 for not found

	var stringExpr *exprpb.Expr
	var substringExpr *exprpb.Expr
	var offsetExpr *exprpb.Expr

	if target != nil {
		// Method call: string.indexOf(substring [, offset])
		stringExpr = target
		if len(args) > 0 {
			substringExpr = args[0]
		}
		if len(args) > 1 {
			offsetExpr = args[1]
		}
	} else if len(args) >= 2 {
		// Function call: indexOf(string, substring [, offset])
		stringExpr = args[0]
		substringExpr = args[1]
		if len(args) > 2 {
			offsetExpr = args[2]
		}
	}

	if stringExpr == nil || substringExpr == nil {
		return fmt.Errorf("%w: indexOf() requires both string and substring arguments", ErrInvalidArguments)
	}
	// A negative offset is an error in CEL, so a literal one fails conversion;
	// one that is not a literal cannot be checked here.
	if offsetExpr != nil {
		if offset, ok := intLiteral(offsetExpr); ok && offset < 0 {
			return fmt.Errorf("%w: indexOf() offset must not be negative, got %d", ErrInvalidArguments, offset)
		}
	}

	writeString := func() error {
		return con.visitMaybeNested(stringExpr, isBinaryOrTernaryOperator(stringExpr))
	}
	writeSub := func() error { return con.visit(substringExpr) }
	// The string searched: from the offset on, when there is one.
	writeHaystack := writeString
	if offsetExpr != nil {
		writeHaystack = func() error {
			con.str.WriteString("SUBSTRING(")
			if err := writeString(); err != nil {
				return err
			}
			con.str.WriteString(", ")
			// Convert the 0-based offset to a 1-based position; a literal
			// offset is folded into the position.
			if offset, ok := intLiteral(offsetExpr); ok {
				con.str.WriteString(strconv.FormatInt(offset+1, 10))
			} else {
				if err := con.writeSubstringBound(offsetExpr, false); err != nil {
					return err
				}
				con.str.WriteString(" + 1")
			}
			con.str.WriteString(")")
			return nil
		}
	}

	// Position is 1-based and 0 when absent; CEL counts from 0 and gives -1.
	con.str.WriteString("CASE WHEN ")
	if err := con.writeStringPosition(writeHaystack, writeSub); err != nil {
		return err
	}
	con.str.WriteString(" > 0 THEN ")
	if err := con.writeStringPosition(writeHaystack, writeSub); err != nil {
		return err
	}
	if offsetExpr != nil {
		con.str.WriteString(" + ")
		// Where a CASE has one result type, the offset has the type of the
		// position it is added to (dialect.UniformCaseTypesDialect).
		if ut, ok := con.dialect.(dialect.UniformCaseTypesDialect); ok && ut.UniformCaseTypes() {
			if err := con.writeSubstringBound(offsetExpr, false); err != nil {
				return err
			}
		} else if err := con.visit(offsetExpr); err != nil {
			return err
		}
	}
	con.str.WriteString(" - 1 ELSE -1 END")
	return nil
}

// writeStringPosition writes the 1-based position of the needle in the
// haystack, 0 when absent: POSITION(needle IN haystack), or the dialect's own
// form (dialect.StringPositionWriter).
func (con *converter) writeStringPosition(writeHaystack, writeNeedle func() error) error {
	if pw, ok := con.dialect.(dialect.StringPositionWriter); ok {
		return pw.WriteStringPosition(&con.str, writeHaystack, writeNeedle)
	}
	con.str.WriteString("POSITION(")
	if err := writeNeedle(); err != nil {
		return err
	}
	con.str.WriteString(" IN ")
	if err := writeHaystack(); err != nil {
		return err
	}
	con.str.WriteString(")")
	return nil
}

// writeStringReverse writes the string writeExpr writes, reversed:
// REVERSE(expr), or the dialect's own form (dialect.StringReverseWriter),
// which may be an error where the dialect has none.
func (con *converter) writeStringReverse(writeExpr func() error) error {
	if rw, ok := con.dialect.(dialect.StringReverseWriter); ok {
		return rw.WriteStringReverse(&con.str, writeExpr)
	}
	con.str.WriteString("REVERSE(")
	if err := writeExpr(); err != nil {
		return err
	}
	con.str.WriteString(")")
	return nil
}

// callLastIndexOf handles CEL lastIndexOf() string function.
//
// Without an offset the string and the substring are reversed, and the
// position of one in the other is counted back from the end:
//
//	CASE WHEN POSITION(REVERSE(sub) IN REVERSE(s)) > 0
//	  THEN LENGTH(s) - POSITION(REVERSE(sub) IN REVERSE(s)) - LENGTH(sub) + 1
//	  ELSE -1 END
//
// lastIndexOf(sub, offset) is the last match that starts at or before offset,
// so the same form searches the prefix of s that ends where a match starting
// at offset would end, SUBSTRING(s, 1, offset + LENGTH(sub)), after testing
// that the offset is inside the string: an offset at or beyond the end gives
// -1 (SPEC.md of the conformance suite, "lastIndexOf with an offset"). A
// negative offset is an error in CEL, so a literal one fails conversion; one
// that is not a literal cannot be checked here.
func (con *converter) callLastIndexOf(target *exprpb.Expr, args []*exprpb.Expr) error {
	var stringExpr *exprpb.Expr
	var substringExpr *exprpb.Expr
	var offsetExpr *exprpb.Expr

	if target != nil {
		// Method call: string.lastIndexOf(substring [, offset])
		stringExpr = target
		if len(args) > 0 {
			substringExpr = args[0]
		}
		if len(args) > 1 {
			offsetExpr = args[1]
		}
	} else if len(args) >= 2 {
		// Function call: lastIndexOf(string, substring [, offset])
		stringExpr = args[0]
		substringExpr = args[1]
		if len(args) > 2 {
			offsetExpr = args[2]
		}
	}

	if stringExpr == nil || substringExpr == nil {
		return fmt.Errorf("%w: lastIndexOf() requires both string and substring arguments", ErrInvalidArguments)
	}
	if offsetExpr != nil {
		if offset, ok := intLiteral(offsetExpr); ok && offset < 0 {
			return fmt.Errorf("%w: lastIndexOf() offset must not be negative, got %d", ErrInvalidArguments, offset)
		}
	}

	writeString := func() error {
		return con.visitMaybeNested(stringExpr, isBinaryOrTernaryOperator(stringExpr))
	}
	writeSubLength := func() error {
		return con.dialect.WriteStringLength(&con.str, func() error { return con.visit(substringExpr) })
	}
	// The string searched: the prefix that ends where a match starting at the
	// offset would end, when there is an offset.
	writeHaystack := writeString
	if offsetExpr != nil {
		writeHaystack = func() error {
			con.str.WriteString("SUBSTRING(")
			if err := writeString(); err != nil {
				return err
			}
			con.str.WriteString(", 1, ")
			if err := con.writeSubstringBound(offsetExpr, false); err != nil {
				return err
			}
			con.str.WriteString(" + ")
			if err := writeSubLength(); err != nil {
				return err
			}
			con.str.WriteString(")")
			return nil
		}
	}
	writeRevHaystack := func() error { return con.writeStringReverse(writeHaystack) }
	writeRevSub := func() error {
		return con.writeStringReverse(func() error { return con.visit(substringExpr) })
	}

	// Return -1 if not found, otherwise calculate position
	con.str.WriteString("CASE WHEN ")
	if offsetExpr != nil {
		if err := con.dialect.WriteStringLength(&con.str, writeString); err != nil {
			return err
		}
		con.str.WriteString(" > ")
		if v, ok := intLiteral(offsetExpr); ok {
			con.str.WriteString(strconv.FormatInt(v, 10))
		} else if err := con.visitMaybeNested(offsetExpr, isBinaryOrTernaryOperator(offsetExpr)); err != nil {
			return err
		}
		con.str.WriteString(" AND ")
	}
	if err := con.writeStringPosition(writeRevHaystack, writeRevSub); err != nil {
		return err
	}
	con.str.WriteString(" > 0 THEN ")
	if err := con.dialect.WriteStringLength(&con.str, writeHaystack); err != nil {
		return err
	}
	con.str.WriteString(" - ")
	if err := con.writeStringPosition(writeRevHaystack, writeRevSub); err != nil {
		return err
	}
	con.str.WriteString(" - ")
	if err := writeSubLength(); err != nil {
		return err
	}
	con.str.WriteString(" + 1 ELSE -1 END")

	return nil
}

// callSubstring handles CEL substring() string function
func (con *converter) callSubstring(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL substring function: string.substring(start) or string.substring(start, end)
	// Convert to PostgreSQL: SUBSTRING(string, start+1 [, end-start])
	// Note: CEL is 0-indexed and end is exclusive, PostgreSQL SUBSTRING is 1-indexed

	var stringExpr *exprpb.Expr
	var startExpr *exprpb.Expr
	var endExpr *exprpb.Expr

	if target != nil {
		// Method call: string.substring(start [, end])
		stringExpr = target
		if len(args) > 0 {
			startExpr = args[0]
		}
		if len(args) > 1 {
			endExpr = args[1]
		}
	} else if len(args) >= 2 {
		// Function call: substring(string, start [, end])
		stringExpr = args[0]
		startExpr = args[1]
		if len(args) > 2 {
			endExpr = args[2]
		}
	}

	if stringExpr == nil || startExpr == nil {
		return fmt.Errorf("%w: substring() requires string and start arguments", ErrInvalidArguments)
	}

	con.str.WriteString("SUBSTRING(")
	nested := isBinaryOrTernaryOperator(stringExpr)
	if err := con.visitMaybeNested(stringExpr, nested); err != nil {
		return err
	}
	con.str.WriteString(", ")

	// Convert 0-indexed start to 1-indexed. A literal start is folded; any
	// other bound is written through writeSubstringBound (SPEC.md of the
	// conformance suite, "SUBSTRING arguments").
	startConst, startIsConst := intLiteral(startExpr)
	if startIsConst {
		con.str.WriteString(strconv.FormatInt(startConst+1, 10))
	} else {
		if err := con.writeSubstringBound(startExpr, false); err != nil {
			return err
		}
		con.str.WriteString(" + 1")
	}

	// If end is provided, the length is end - start.
	if endExpr != nil {
		con.str.WriteString(", ")
		endConst, endIsConst := intLiteral(endExpr)
		switch {
		case startIsConst && endIsConst:
			// Both literals: the length is computed here.
			con.str.WriteString(strconv.FormatInt(max(endConst-startConst, 0), 10))
		case startIsConst:
			// A literal start is subtracted as a number.
			if err := con.writeSubstringBound(endExpr, false); err != nil {
				return err
			}
			con.str.WriteString(" - ")
			con.str.WriteString(strconv.FormatInt(startConst, 10))
		default:
			// A start that is not a literal is subtracted whole: in
			// parentheses, or in the dialect's own form, which keeps it in one
			// piece.
			if err := con.writeSubstringBound(endExpr, false); err != nil {
				return err
			}
			con.str.WriteString(" - ")
			if err := con.writeSubstringBound(startExpr, true); err != nil {
				return err
			}
		}
	}

	con.str.WriteString(")")
	return nil
}

// intLiteral returns the value of expr when it is an int literal.
func intLiteral(expr *exprpb.Expr) (int64, bool) {
	c := expr.GetConstExpr()
	if c == nil {
		return 0, false
	}
	v, ok := c.GetConstantKind().(*exprpb.Constant_Int64Value)
	if !ok {
		return 0, false
	}
	return v.Int64Value, true
}

// writeSubstringBound writes expr, an integer that is a position or length
// term of SUBSTRING. An int literal is written as a number, never as a bound
// parameter. Anything else goes through dialect.SubstringBoundWriter where the
// dialect has it (CAST(expr AS INTEGER) on PostgreSQL, whose SUBSTRING does
// not take bigint), and is otherwise written as it stands, in parentheses when
// parenthesize is true.
func (con *converter) writeSubstringBound(expr *exprpb.Expr, parenthesize bool) error {
	if v, ok := intLiteral(expr); ok {
		con.str.WriteString(strconv.FormatInt(v, 10))
		return nil
	}
	writeExpr := func() error { return con.visit(expr) }
	if bw, ok := con.dialect.(dialect.SubstringBoundWriter); ok {
		return bw.WriteSubstringBound(&con.str, writeExpr)
	}
	return con.visitMaybeNested(expr, parenthesize)
}

// callReplace handles CEL replace() string function
func (con *converter) callReplace(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL replace function: string.replace(old, new) or string.replace(old, new, limit)
	// Convert to PostgreSQL: REPLACE(string, old, new)
	// Note: PostgreSQL REPLACE replaces all occurrences, limit parameter not supported

	var stringExpr *exprpb.Expr
	var oldExpr *exprpb.Expr
	var newExpr *exprpb.Expr
	var limitExpr *exprpb.Expr

	if target != nil {
		// Method call: string.replace(old, new [, limit])
		stringExpr = target
		if len(args) > 0 {
			oldExpr = args[0]
		}
		if len(args) > 1 {
			newExpr = args[1]
		}
		if len(args) > 2 {
			limitExpr = args[2]
		}
	} else if len(args) >= 3 {
		// Function call: replace(string, old, new [, limit])
		stringExpr = args[0]
		oldExpr = args[1]
		newExpr = args[2]
		if len(args) > 3 {
			limitExpr = args[3]
		}
	}

	if stringExpr == nil || oldExpr == nil || newExpr == nil {
		return fmt.Errorf("%w: replace() requires string, old, and new arguments", ErrInvalidArguments)
	}

	// Check if limit is provided and is not -1 (replace all)
	if limitExpr != nil {
		if constExpr := limitExpr.GetConstExpr(); constExpr != nil {
			limit := constExpr.GetInt64Value()
			if limit != -1 {
				return fmt.Errorf("%w: replace() with limit != -1 is not supported in SQL conversion (PostgreSQL REPLACE replaces all occurrences)", ErrUnsupportedOperation)
			}
		} else {
			// Dynamic limit - we can't determine if it's -1 at compile time
			return fmt.Errorf("%w: replace() with dynamic limit is not supported in SQL conversion", ErrUnsupportedOperation)
		}
	}

	con.str.WriteString("REPLACE(")
	nested := isBinaryOrTernaryOperator(stringExpr)
	if err := con.visitMaybeNested(stringExpr, nested); err != nil {
		return err
	}
	con.str.WriteString(", ")
	if err := con.visit(oldExpr); err != nil {
		return err
	}
	con.str.WriteString(", ")
	if err := con.visit(newExpr); err != nil {
		return err
	}
	con.str.WriteString(")")
	return nil
}

// callReverse handles CEL reverse() string function
func (con *converter) callReverse(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL reverse function: string.reverse()
	// Convert to PostgreSQL: REVERSE(string)

	var stringExpr *exprpb.Expr
	switch {
	case target != nil:
		// Method call: string.reverse()
		stringExpr = target
	case len(args) > 0:
		// Function call: reverse(string)
		stringExpr = args[0]
	default:
		return fmt.Errorf("%w: reverse() requires a string argument", ErrInvalidArguments)
	}

	return con.writeStringReverse(func() error {
		return con.visitMaybeNested(stringExpr, isBinaryOrTernaryOperator(stringExpr))
	})
}

// callSplit handles CEL split() string function
func (con *converter) callSplit(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL split function: string.split(delimiter) or string.split(delimiter, limit)
	// Without a limit, or with a negative one: the dialect's WriteSplit
	// (regexp_split_to_array(string, '***=' || delimiter) on PostgreSQL).
	//   limit = 0: CASE WHEN string IS NOT NULL THEN <empty list> END
	//   limit = 1: CASE WHEN string IS NOT NULL THEN <list of string> END
	//   limit >= 2: the dialect's WriteSplitWithLimit

	var stringExpr *exprpb.Expr
	var delimiterExpr *exprpb.Expr
	var limitExpr *exprpb.Expr

	if target != nil {
		// Method call: string.split(delimiter [, limit])
		stringExpr = target
		if len(args) > 0 {
			delimiterExpr = args[0]
		}
		if len(args) > 1 {
			limitExpr = args[1]
		}
	} else if len(args) >= 2 {
		// Function call: split(string, delimiter [, limit])
		stringExpr = args[0]
		delimiterExpr = args[1]
		if len(args) > 2 {
			limitExpr = args[2]
		}
	}

	if stringExpr == nil || delimiterExpr == nil {
		return fmt.Errorf("%w: split() requires string and delimiter arguments", ErrInvalidArguments)
	}

	// Validate delimiter for security (check for null bytes)
	if constExpr := delimiterExpr.GetConstExpr(); constExpr != nil {
		if strVal := constExpr.GetStringValue(); strings.ContainsRune(strVal, '\x00') {
			return fmt.Errorf("%w: split() delimiter cannot contain null bytes", ErrInvalidArguments)
		}
	}

	// The limit decides the form, so it must be an integer literal, written
	// into the SQL as a number and never bound (conformance SPEC.md,
	// "Splitting a string"). A limit known only at run time cannot choose
	// between the forms.
	var limit int64 = -1 // no limit
	if limitExpr != nil {
		constExpr := limitExpr.GetConstExpr()
		if constExpr == nil {
			return fmt.Errorf("%w: split() with a limit that is not an integer literal is not supported in SQL conversion", ErrUnsupportedOperation)
		}
		limit = constExpr.GetInt64Value()
	}

	writeStr := func() error {
		nested := isBinaryOrTernaryOperator(stringExpr)
		return con.visitMaybeNested(stringExpr, nested)
	}
	writeDelim := func() error {
		return con.visit(delimiterExpr)
	}
	// A dialect whose split reads the delimiter as a regular expression
	// (Spark) gets a literal delimiter quoted, and cannot take one that is not
	// a literal (conformance SPEC.md, "Splitting a string").
	if q, ok := con.dialect.(dialect.SplitDelimiterQuoter); ok && (limit < 0 || limit >= 2) {
		constExpr := delimiterExpr.GetConstExpr()
		if constExpr == nil || constExpr.GetConstantKind() == nil {
			return fmt.Errorf("%w: split() with a delimiter that is not a string literal", dialect.ErrUnsupportedFeature)
		}
		if _, isString := constExpr.GetConstantKind().(*exprpb.Constant_StringValue); !isString {
			return fmt.Errorf("%w: split() with a delimiter that is not a string literal", dialect.ErrUnsupportedFeature)
		}
		quoted := q.QuoteSplitDelimiter(constExpr.GetStringValue())
		writeDelim = func() error {
			con.writeStringValue(quoted)
			return nil
		}
	}

	switch {
	case limit < 0:
		// Every negative limit is no limit (cel-go ext strings, Split).
		return con.dialect.WriteSplit(&con.str, writeStr, writeDelim)
	case limit >= 2:
		return con.dialect.WriteSplitWithLimit(&con.str, writeStr, writeDelim, limit)
	}

	// A limit of 0 is the empty list and 1 the string as the only element.
	// Neither splits, but a dialect that has no split has no list to give
	// either, so it rejects them as it rejects any split.
	if err := con.dialect.WriteSplit(&strings.Builder{}, func() error { return nil }, func() error { return nil }); err != nil {
		return err
	}
	// CEL fails on null.split(d, n), so the list is NULL where the string is:
	// a bare empty or one-element list has a length on every row.
	con.str.WriteString("CASE WHEN ")
	if err := writeStr(); err != nil {
		return err
	}
	con.str.WriteString(" IS NOT NULL THEN ")
	if limit == 0 {
		con.dialect.WriteEmptyTypedArray(&con.str, "text")
	} else {
		con.dialect.WriteArrayLiteralOpen(&con.str)
		if err := writeStr(); err != nil {
			return err
		}
		con.dialect.WriteArrayLiteralClose(&con.str)
	}
	con.str.WriteString(" END")
	return nil
}

// callJoin handles CEL join() function
func (con *converter) callJoin(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL join function: array.join() or array.join(delimiter)
	// Convert to PostgreSQL: ARRAY_TO_STRING(array, delimiter, '')
	// Default delimiter is empty string if not provided

	var arrayExpr *exprpb.Expr
	var delimiterExpr *exprpb.Expr

	if target != nil {
		// Method call: array.join([delimiter])
		arrayExpr = target
		if len(args) > 0 {
			delimiterExpr = args[0]
		}
	} else if len(args) >= 1 {
		// Function call: join(array [, delimiter])
		arrayExpr = args[0]
		if len(args) > 1 {
			delimiterExpr = args[1]
		}
	}

	if arrayExpr == nil {
		return fmt.Errorf("%w: join() requires an array argument", ErrInvalidArguments)
	}

	// Validate delimiter for security (check for null bytes)
	if delimiterExpr != nil {
		if constExpr := delimiterExpr.GetConstExpr(); constExpr != nil {
			if strVal := constExpr.GetStringValue(); strings.ContainsRune(strVal, '\x00') {
				return fmt.Errorf("%w: join() delimiter cannot contain null bytes", ErrInvalidArguments)
			}
		}
	}

	// Generate SQL using dialect-specific join
	writeArray := func() error {
		nested := isBinaryOrTernaryOperator(arrayExpr)
		return con.visitMaybeNested(arrayExpr, nested)
	}
	var writeDelim func() error
	if delimiterExpr != nil {
		writeDelim = func() error {
			return con.visit(delimiterExpr)
		}
	}
	return con.dialect.WriteJoin(&con.str, writeArray, writeDelim)
}

// callFormat handles CEL format() function
func (con *converter) callFormat(target *exprpb.Expr, args []*exprpb.Expr) error {
	// CEL format function: format_string.format(args_list)
	// Convert to PostgreSQL: FORMAT(format_string, arg1, arg2, ...)
	// Supports: %s (string), %d (decimal/integer), %f (float)
	// Unsupported: %b (binary), %x (hex), etc.

	var formatExpr *exprpb.Expr
	var argsExpr *exprpb.Expr

	if target != nil {
		// Method call: format_string.format(args)
		formatExpr = target
		if len(args) > 0 {
			argsExpr = args[0]
		}
	} else if len(args) >= 2 {
		// Function call: format(format_string, args)
		formatExpr = args[0]
		argsExpr = args[1]
	}

	if formatExpr == nil || argsExpr == nil {
		return fmt.Errorf("%w: format() requires format string and arguments list", ErrInvalidArguments)
	}

	// Format string must be a constant
	constFormat := formatExpr.GetConstExpr()
	if constFormat == nil {
		return fmt.Errorf("%w: format() requires a constant format string", ErrUnsupportedOperation)
	}

	formatString := constFormat.GetStringValue()

	// Security: Check format string length limit (1000 chars)
	if len(formatString) > 1000 {
		return fmt.Errorf("%w: format() format string exceeds maximum length of 1000 characters", ErrInvalidArguments)
	}

	// Parse format string to extract specifiers and validate
	specifiers, err := parseFormatString(formatString)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidArguments, err)
	}

	// Arguments must be a constant list
	listExpr := argsExpr.GetListExpr()
	if listExpr == nil {
		return fmt.Errorf("%w: format() requires a constant list of arguments", ErrUnsupportedOperation)
	}

	argElements := listExpr.GetElements()

	// Validate argument count matches specifier count
	if len(argElements) != len(specifiers) {
		return fmt.Errorf("%w: format() argument count mismatch - format string has %d placeholders but got %d arguments", ErrInvalidArguments, len(specifiers), len(argElements))
	}

	// A search-query dialect (OpenSearch) has no FORMAT, nor any function
	// that applies %d or %f.
	if con.searchQuery() {
		return fmt.Errorf("%w: format() has no form on the %s dialect", ErrUnsupportedDialectFeature, con.dialect.Name())
	}

	// Convert CEL format specifiers to PostgreSQL format specifiers
	pgFormatString := convertFormatString(formatString, specifiers)

	// Generate SQL: FORMAT(format_string, arg1, arg2, ...)
	con.str.WriteString("FORMAT(")
	con.dialect.WriteStringLiteral(&con.str, pgFormatString)

	// Add each argument
	for _, argExpr := range argElements {
		con.str.WriteString(", ")
		if err := con.visit(argExpr); err != nil {
			return err
		}
	}

	con.str.WriteString(")")
	return nil
}

// parseFormatString extracts format specifiers from a CEL format string
// Returns list of specifiers (%s, %d, %f) and validates them
func parseFormatString(format string) ([]string, error) {
	var specifiers []string
	i := 0
	for i < len(format) {
		if format[i] == '%' {
			if i+1 >= len(format) {
				return nil, fmt.Errorf("%w: incomplete format specifier at end of string", ErrInvalidArguments)
			}

			nextChar := format[i+1]
			switch nextChar {
			case 's', 'd', 'f':
				// Supported specifiers
				specifiers = append(specifiers, "%"+string(nextChar))
				i += 2
			case '%':
				// Escaped percent sign %%
				i += 2
			case 'b', 'x', 'X', 'o', 'e', 'E', 'g', 'G':
				// Unsupported specifiers
				return nil, fmt.Errorf("unsupported format specifier %%%c - only %%s, %%d, and %%f are supported", nextChar)
			default:
				return nil, fmt.Errorf("invalid format specifier %%%c", nextChar)
			}
		} else {
			i++
		}
	}
	return specifiers, nil
}

// convertFormatString converts CEL format string to PostgreSQL FORMAT syntax
// PostgreSQL uses %s for all types, but we keep %d and %f for type hinting
func convertFormatString(format string, _ []string) string {
	// PostgreSQL FORMAT() uses %s for strings, %I for identifiers, %L for literals
	// For our purposes, we convert all to %s and let PostgreSQL handle type conversion
	result := format
	result = strings.ReplaceAll(result, "%d", "%s")
	result = strings.ReplaceAll(result, "%f", "%s")
	// %s stays as %s
	return result
}

// callQuote handles CEL quote() function - returns error (not in ext.Strings())
func (con *converter) callQuote(_ *exprpb.Expr, _ []*exprpb.Expr) error {
	// Note: quote() is not actually part of CEL's ext.Strings() standard extension
	// It may be part of CEL spec but is not commonly implemented
	return fmt.Errorf("%w: quote() is not part of CEL ext.Strings() standard extension", ErrUnsupportedOperation)
}

func (con *converter) visitCallFunc(expr *exprpb.Expr) error {
	c := expr.GetCallExpr()
	fun := c.GetFunction()
	target := c.GetTarget()
	args := c.GetArgs()
	switch fun {
	case overloads.Contains:
		return con.callContains(target, args)
	case overloads.StartsWith:
		return con.callStartsWith(target, args)
	case overloads.EndsWith:
		return con.callEndsWith(target, args)
	case overloads.Matches:
		return con.callMatches(target, args)
	case overloads.TypeConvertDuration:
		return con.callDuration(target, args)
	case "interval":
		return con.callInterval(target, args)
	case "timestamp":
		return con.callTimestampFromString(target, args)
	case "time":
		if target == nil && len(args) == 1 && intervalValueType(con.getType(expr)) == "TIME" {
			return con.callTimeFromString(args[0])
		}
	case overloads.TimeGetFullYear,
		overloads.TimeGetMonth,
		overloads.TimeGetDate,
		overloads.TimeGetHours,
		overloads.TimeGetMinutes,
		overloads.TimeGetSeconds,
		overloads.TimeGetMilliseconds,
		overloads.TimeGetDayOfYear,
		overloads.TimeGetDayOfMonth,
		overloads.TimeGetDayOfWeek:
		return con.callExtractFromTimestamp(fun, target, args)
	case overloads.TypeConvertBool,
		overloads.TypeConvertBytes,
		overloads.TypeConvertDouble,
		overloads.TypeConvertInt,
		overloads.TypeConvertString,
		overloads.TypeConvertUint:
		return con.callCasting(fun, target, args)
	// CEL string extension functions
	case "lowerAscii":
		return con.callLowerASCII(target, args)
	case "upperAscii":
		return con.callUpperASCII(target, args)
	case "trim":
		return con.callTrim(target, args)
	case "charAt":
		return con.callCharAt(target, args)
	case "indexOf":
		return con.callIndexOf(target, args)
	case "lastIndexOf":
		return con.callLastIndexOf(target, args)
	case "substring":
		return con.callSubstring(target, args)
	case "replace":
		return con.callReplace(target, args)
	case "reverse":
		return con.callReverse(target, args)
	// Unsupported string extension functions (return errors)
	case "split":
		return con.callSplit(target, args)
	case "join":
		return con.callJoin(target, args)
	case "format":
		return con.callFormat(target, args)
	case "quote":
		return con.callQuote(target, args)
	}
	sqlFun, ok := standardSQLFunctions[fun]
	if !ok {
		if fun == overloads.Size {
			// Handle both method calls (target != nil) and function calls (len(args) > 0)
			var argExpr *exprpb.Expr
			switch {
			case target != nil:
				// Method call: t.size()
				argExpr = target
			case len(args) > 0:
				// Function call: size(t) - though this is rare for size()
				argExpr = args[0]
			default:
				return fmt.Errorf("%w: size() requires a target or argument", ErrInvalidArguments)
			}

			argType := con.getType(argExpr)
			switch {
			case argType.GetPrimitive() == exprpb.Type_STRING:
				// size() of a string counts characters; the dialect knows which
				// function does that.
				return con.dialect.WriteStringLength(&con.str, func() error {
					return con.visitMaybeNested(argExpr, isBinaryOrTernaryOperator(argExpr))
				})
			case argType.GetPrimitive() == exprpb.Type_BYTES:
				// size() of a bytes value counts bytes, chosen by the checked
				// type. A bytes literal here has nothing else to give it a
				// type, so it is written as a binary value by itself.
				writeArg := func() error {
					if lit := argExpr.GetConstExpr(); lit != nil {
						if _, ok := lit.GetConstantKind().(*exprpb.Constant_BytesValue); ok {
							return con.writeBytesConstant(lit.GetBytesValue(), true)
						}
					}
					return con.visitMaybeNested(argExpr, isBinaryOrTernaryOperator(argExpr))
				}
				if lw, ok := con.dialect.(dialect.BytesLengthWriter); ok {
					return lw.WriteBytesLength(&con.str, writeArg)
				}
				// LENGTH counts bytes for a binary value on the other dialects.
				con.str.WriteString("LENGTH(")
				if err := writeArg(); err != nil {
					return err
				}
				con.str.WriteString(")")
				return nil
			case isListType(argType):
				return con.writeListSize(argExpr)
			case argType.GetDyn() != nil && (con.isJSONFieldAccess(argExpr) || con.isJSONPathIndex(argExpr)):
				// A dyn value under a JSON column is taken to be a list, as
				// membership and comprehensions over it take it: its size is
				// the length of the JSON array, read as JSON (conformance
				// SPEC.md, "JSON lists", size()).
				return con.writeJSONArrayLength(argExpr, func() error {
					return con.visitNestedJSONForArray(argExpr)
				})
			default:
				return newConversionErrorf(errMsgUnsupportedType, "size() argument type: %s", argType.String())
			}
		} else {
			sqlFun = strings.ToUpper(fun)
		}
	}
	con.str.WriteString(sqlFun)
	con.str.WriteString("(")
	if target != nil {
		nested := isBinaryOrTernaryOperator(target)
		err := con.visitMaybeNested(target, nested)
		if err != nil {
			return err
		}
		con.str.WriteString(", ")
	}
	for i, arg := range args {
		err := con.visit(arg)
		if err != nil {
			return err
		}
		if i < len(args)-1 {
			con.str.WriteString(", ")
		}
	}
	con.str.WriteString(")")
	return nil
}

func (con *converter) visitCallIndex(expr *exprpb.Expr) error {
	args := expr.GetCallExpr().GetArgs()
	if len(args) == 0 {
		return fmt.Errorf("%w: index operator requires at least one argument", ErrInvalidArguments)
	}
	if isMapType(con.getType(args[0])) {
		return con.visitCallMapIndex(expr)
	}
	return con.visitCallListIndex(expr)
}

func (con *converter) visitCallMapIndex(expr *exprpb.Expr) error {
	c := expr.GetCallExpr()
	args := c.GetArgs()
	if len(args) < 2 {
		return fmt.Errorf("%w: map index operator requires map and key arguments", ErrInvalidArguments)
	}
	m := args[0]
	fieldName, err := extractFieldName(args[1])
	if err != nil {
		return err
	}
	if identExpr := m.GetIdentExpr(); identExpr != nil && con.isJSONVariable(identExpr.GetName()) {
		if err := con.validateJSONKey(fieldName); err != nil {
			return err
		}
		return con.dialect.WriteJSONFieldAccess(&con.str, func() error { return con.visit(m) }, fieldName, true)
	}
	// Written bare below, as the name of a field.
	if err := con.dialect.ValidateFieldName(fieldName); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidFieldName, err)
	}
	nested := isBinaryOrTernaryOperator(m)
	if err := con.visitMaybeNested(m, nested); err != nil {
		return err
	}
	con.str.WriteString(".")
	con.str.WriteString(fieldName)
	return nil
}

func (con *converter) visitCallListIndex(expr *exprpb.Expr) error {
	c := expr.GetCallExpr()
	args := c.GetArgs()
	if len(args) < 2 {
		return fmt.Errorf("%w: list index operator requires list and index arguments", ErrInvalidArguments)
	}
	l := args[0]
	index := args[1]

	// An index into a JSON list that reads nothing, or below one, is NULL;
	// a computed one is a step of the path (conformance SPEC.md, "JSON key
	// chains", List indexes that read nothing; "Computed list indexes", An
	// index into a JSON list).
	if con.chainReadsNothing(expr) {
		return con.writeJSONNothingRead()
	}
	if ok, err := con.writeJSONComputedRead(expr, dialect.JSONComputedIndexText); ok {
		return err
	}

	// Check for constant index
	if constExpr := index.GetConstExpr(); constExpr != nil {
		idx, err := constListIndex(constExpr)
		if err != nil {
			return err
		}
		if idx == math.MaxInt64 {
			return fmt.Errorf("%w: array index overflow, cannot convert math.MaxInt64 to 1-based indexing", ErrInvalidArguments)
		}
		if idx < 0 {
			return fmt.Errorf("%w: negative array index %d is not supported", ErrInvalidArguments, idx)
		}
		// An index into a list held in JSON is a step of the JSON path, read
		// as text (conformance SPEC.md, "JSON lists").
		if iw, ok := con.dialect.(dialect.JSONListIndexWriter); ok && (con.isJSONListAccess(l) || con.isJSONArrayField(l)) {
			writeBase, path, err := con.jsonArrayPathSteps(l)
			if err != nil {
				return err
			}
			if tw, typed := con.dialect.(dialect.JSONListIndexTypedWriter); typed {
				return tw.WriteJSONListIndexTyped(&con.str, !con.jsonRootIsPlainJSON(l), writeBase, path, idx)
			}
			return iw.WriteJSONListIndex(&con.str, writeBase, path, idx)
		}
		writeList := func() error { return con.writeListIndexOperand(l) }
		if tw, ok := con.dialect.(dialect.TextListIndexWriter); ok && con.indexIsText(expr) {
			return tw.WriteTextListIndexConst(&con.str, writeList, idx, con.isListColumnOperand(l))
		}
		return con.dialect.WriteListIndexConst(&con.str, writeList, idx)
	}

	// Dynamic index
	writeList := func() error { return con.writeListIndexOperand(l) }
	writeIndex := func() error { return con.visit(index) }
	if tw, ok := con.dialect.(dialect.TextListIndexWriter); ok && con.indexIsText(expr) {
		return tw.WriteTextListIndex(&con.str, writeList, writeIndex)
	}
	return con.dialect.WriteListIndex(&con.str, writeList, writeIndex)
}

// markJSONScalarElem marks expr, a JSON loop element kept as JSON that is the
// operand of a comparison or of arithmetic, as read as the text of its
// scalar (dialect.JSONScalarTextWriter).
func (con *converter) markJSONScalarElem(expr *exprpb.Expr) {
	ident := expr.GetIdentExpr()
	if ident == nil || !con.iterVars[ident.GetName()] || !con.jsonIterVars[ident.GetName()] || !con.objectIterVars[ident.GetName()] {
		return
	}
	if _, ok := con.dialect.(dialect.JSONScalarTextWriter); !ok {
		return
	}
	if con.jsonScalarElems == nil {
		con.jsonScalarElems = map[int64]bool{}
	}
	con.jsonScalarElems[expr.GetId()] = true
}

// markTextOperand marks expr, an operand of a concatenation of strings, as
// read as text where its type is dyn (converter.textOperands).
func (con *converter) markTextOperand(expr *exprpb.Expr) {
	if !isDynType(con.getType(expr)) {
		return
	}
	if con.textOperands == nil {
		con.textOperands = map[int64]bool{}
	}
	con.textOperands[expr.GetId()] = true
}

// indexIsText reports whether the list index expr gives a string: an element
// of a list of strings, or an element whose type is dyn that is beside a
// string (converter.textOperands), as dialect.TextListIndexWriter reads it.
func (con *converter) indexIsText(expr *exprpb.Expr) bool {
	return con.getType(expr).GetPrimitive() == exprpb.Type_STRING ||
		(isDynType(con.getType(expr)) && con.textOperands[expr.GetId()])
}

// isListColumnOperand reports whether l, a list being indexed, is a column:
// a variable or a field of a row-typed variable that is not an iteration
// variable or a JSON value.
func (con *converter) isListColumnOperand(l *exprpb.Expr) bool {
	if ident := l.GetIdentExpr(); ident != nil {
		return !con.iterVars[ident.GetName()] && !con.isJSONVariable(ident.GetName())
	}
	sel := l.GetSelectExpr()
	if sel == nil || sel.GetTestOnly() {
		return false
	}
	ident := sel.GetOperand().GetIdentExpr()
	return ident != nil && !con.iterVars[ident.GetName()] && !con.shouldUseJSONPath(sel.GetOperand(), sel.GetField())
}

// listIndexOperandNeedsParens reports whether the list being indexed is written
// in parentheses. An operator expression always is. On a dialect that
// implements dialect.ListIndexOperandParenthesizer, anything other than a
// variable or a field is too, such as a list literal or a function call:
// PostgreSQL rejects ARRAY[1, 2, 3][1] and accepts (ARRAY[1, 2, 3])[1].
// writeListIndexOperand writes the list an index applies to. An operand whose
// SQL is a CASE expression, such as a split with a limit, is put in
// parentheses: (CASE ... END)[2], as the index would otherwise follow END.
func (con *converter) writeListIndexOperand(l *exprpb.Expr) error {
	if con.listIndexOperandNeedsParens(l) {
		return con.visitMaybeNested(l, true)
	}
	start := con.str.Len()
	if err := con.visit(l); err != nil {
		return err
	}
	all := con.str.String()
	if written := all[start:]; strings.HasPrefix(written, "CASE ") {
		con.str.Reset()
		con.str.WriteString(all[:start])
		con.str.WriteString("(")
		con.str.WriteString(written)
		con.str.WriteString(")")
	}
	return nil
}

func (con *converter) listIndexOperandNeedsParens(l *exprpb.Expr) bool {
	if isBinaryOrTernaryOperator(l) {
		return true
	}
	p, ok := con.dialect.(dialect.ListIndexOperandParenthesizer)
	if !ok || !p.ParenthesizeListIndexOperand() {
		return false
	}
	switch l.GetExprKind().(type) {
	case *exprpb.Expr_IdentExpr, *exprpb.Expr_SelectExpr:
		return false
	}
	// An index into a native list ends in its own subscript, which takes
	// another: (ARRAY[ARRAY['a']])[1][1]. ((...)[1])[1] is NULL on
	// PostgreSQL, whose (...)[1] of a 2-D array is NULL (conformance SPEC.md,
	// "Addition and concatenation").
	if c := l.GetCallExpr(); c != nil && c.GetFunction() == operators.Index && len(c.GetArgs()) == 2 &&
		!isMapType(con.getType(c.GetArgs()[0])) && !con.isJSONListAccess(c.GetArgs()[0]) {
		return false
	}
	return true
}

func (con *converter) visitCallUnary(expr *exprpb.Expr) error {
	// Read before the operand is visited, which overwrites it.
	top := con.exprAtTop
	c := expr.GetCallExpr()
	fun := c.GetFunction()
	args := c.GetArgs()
	if len(args) == 0 {
		return fmt.Errorf("%w: unary operator requires an argument", ErrInvalidArguments)
	}
	var operator string
	if op, found := standardSQLUnaryOperators[fun]; found {
		operator = op
	} else if op, found := operators.FindReverse(fun); found {
		operator = op
	} else {
		return newConversionErrorf(errMsgInvalidOperator, "unary operator: %s", fun)
	}
	nested := isComplexOperator(args[0])
	if fun == operators.LogicalNot && !con.searchQuery() && con.notOperandIsCase(args[0]) {
		nested = true
	}
	// Membership in a map held in JSON that the dialect writes as a function
	// call takes none (dialect.JSONMapKeyMembershipCall).
	if fun == operators.LogicalNot && con.isJSONMapKeyMembershipCall(args[0]) {
		nested = false
	}
	if con.searchQuery() {
		switch {
		case fun == operators.LogicalNot:
			// NOT is a must_not query; the negation is pushed down instead.
			return con.visitSearchNegation(args[0])
		case fun == operators.Negate && args[0].GetConstExpr() == nil:
			// Unary minus of anything but a number literal does not parse.
			operator = "0 - "
			nested = nested || isNonLiteralNegation(args[0])
		}
	}
	con.str.WriteString(operator)
	if fun == operators.Negate && con.isJSONNumberOperand(fun, args[0], nil) {
		return con.writeJSONNumber(fun, args[0])
	}
	// Only the operand of a NOT at the top counts as under NOT: below the
	// top, NOT NOT (TRUE IN (...)) is FALSE IN to MySQL's optimizer, which
	// selects nothing.
	con.nextUnderNot = fun == operators.LogicalNot && top
	err := con.visitOperand(fun, args[0], nested)
	con.nextUnderNot = false
	return err
}

func (con *converter) visitComprehension(expr *exprpb.Expr) error {
	// Read before anything is visited, which overwrites them.
	top := con.exprAtTop
	underNot := con.exprUnderNot

	// Track comprehension nesting depth to prevent resource exhaustion (CWE-400)
	con.comprehensionDepth++
	defer func() { con.comprehensionDepth-- }()

	// Check comprehension depth limit before context check (fail fast)
	if con.comprehensionDepth > maxComprehensionDepth {
		return fmt.Errorf("%w: depth %d exceeds limit of %d",
			ErrMaxComprehensionDepthExceeded, con.comprehensionDepth, maxComprehensionDepth)
	}

	// Check for context cancellation before processing comprehensions (potentially expensive)
	if err := con.checkContext(); err != nil {
		return err
	}

	if con.searchQuery() {
		return con.visitSearchComprehension(expr, top)
	}

	if con.builtConcatOperands[expr.GetId()] {
		delete(con.builtConcatOperands, expr.GetId())
		return con.writeBuiltConcatOperand(expr)
	}

	info, err := con.identifyComprehension(expr)
	if err != nil {
		return fmt.Errorf("%w: failed to identify comprehension: %w", ErrInvalidComprehension, err)
	}

	if hw, ok := con.higherOrderWriter(); ok {
		if handled, err := con.visitHigherOrderComprehension(hw, expr, info, top); handled {
			return err
		}
	}

	switch info.Type {
	case ComprehensionAll:
		return con.visitAllComprehension(expr, info, top)
	case ComprehensionExists:
		return con.visitExistsComprehension(expr, info, top, underNot)
	case ComprehensionExistsOne:
		return con.visitExistsOneComprehension(expr, info, top)
	case ComprehensionMap:
		return con.visitMapComprehension(expr, info)
	case ComprehensionFilter:
		return con.visitFilterComprehension(expr, info)
	case ComprehensionTransformList:
		return con.visitTransformListComprehension(expr, info)
	case ComprehensionTransformMap:
		return con.visitTransformMapComprehension(expr, info)
	case ComprehensionTransformMapEntry:
		return con.visitTransformMapEntryComprehension(expr, info)
	default:
		return newConversionErrorf(errMsgUnsupportedComprehension, "comprehension type: %s", info.Type.String())
	}
}

// Comprehension visit functions - Phase 1 placeholder implementations

func (con *converter) visitAllComprehension(expr *exprpb.Expr, info *ComprehensionInfo, top bool) error {
	comprehension := expr.GetComprehensionExpr()
	if comprehension == nil {
		return newConversionError(errMsgUnsupportedComprehension, "expression is not a comprehension (ALL)")
	}

	// Every reference to the iteration variable is written by the dialect,
	// which knows whether its own comprehension source binds the alias to a
	// value or to a row. Bound before anything is written, because a filter
	// and a map name the variable in their projection, ahead of the FROM.
	//
	// Restored afterwards, since comprehensions nest and an inner one may
	// reuse a name.
	//
	// The form is worked out before the name is bound: the range is read in
	// the scope outside the comprehension.
	form := con.comprehensionFormOf(expr, info, top)
	defer con.bindIterVar(info.IterVar, comprehension)()

	iterRange := comprehension.GetIterRange()

	// Over a list read from a JSON key, NOT EXISTS over the no rows of a
	// missing list is true, and all() is guarded wherever it is. Over a list
	// of objects whose predicate reads a field, NOT EXISTS (... WHERE NOT (p))
	// counts an element that lacks the field as true, and all() is
	// FALSE NOT IN (SELECT p ...) (conformance SPEC.md, "Missing keys and
	// JSON null").
	return con.writeComprehensionGuarded(iterRange, info.IterVar, form, func() error {
		if form.anyOf {
			// At the top, FALSE NOT IN runs as written on every engine.
			compare := !top && !form.guarded()
			if err := con.writeComprehensionAnyOf("FALSE NOT IN", iterRange, info, compare); err != nil {
				return wrapConversionError(err, "visiting ALL comprehension")
			}
			return nil
		}
		return con.dialect.WriteComprehensionNotExists(&con.str, func() error {
			if err := con.writeComprehensionSource(iterRange, info.IterVar); err != nil {
				return wrapConversionError(err, "visiting iter range in ALL comprehension")
			}

			if info.Predicate != nil {
				con.str.WriteString(" WHERE NOT (")
				if err := con.visitCondition(info.Predicate); err != nil {
					return wrapConversionError(err, "visiting predicate in ALL comprehension")
				}
				con.str.WriteString(")")
			}
			return nil
		})
	})
}

func (con *converter) visitExistsComprehension(expr *exprpb.Expr, info *ComprehensionInfo, top, underNot bool) error {
	comprehension := expr.GetComprehensionExpr()
	if comprehension == nil {
		return newConversionError(errMsgUnsupportedComprehension, "expression is not a comprehension (EXISTS)")
	}

	// Every reference to the iteration variable is written by the dialect,
	// which knows whether its own comprehension source binds the alias to a
	// value or to a row. Bound before anything is written, because a filter
	// and a map name the variable in their projection, ahead of the FROM.
	//
	// Restored afterwards, since comprehensions nest and an inner one may
	// reuse a name.
	//
	// The form is worked out before the name is bound: the range is read in
	// the scope outside the comprehension.
	form := con.comprehensionFormOf(expr, info, top)
	defer con.bindIterVar(info.IterVar, comprehension)()

	iterRange := comprehension.GetIterRange()

	// Below the top of the condition, exists() over a list read from a JSON
	// key is guarded, since EXISTS over the no rows of a missing list is
	// false; and over a list of objects whose predicate reads a field it is
	// TRUE IN (SELECT p ...), which is NULL where no element is true and one
	// lacks the field (conformance SPEC.md, "Missing keys and JSON null").
	return con.writeComprehensionGuarded(iterRange, info.IterVar, form, func() error {
		if form.anyOf {
			// Directly under NOT, TRUE IN runs as written on every engine.
			compare := !underNot && !form.guarded()
			if err := con.writeComprehensionAnyOf("TRUE IN", iterRange, info, compare); err != nil {
				return wrapConversionError(err, "visiting EXISTS comprehension")
			}
			return nil
		}
		return con.dialect.WriteComprehensionExists(&con.str, func() error {
			if err := con.writeComprehensionSource(iterRange, info.IterVar); err != nil {
				return wrapConversionError(err, "visiting iter range in EXISTS comprehension")
			}

			if info.Predicate != nil {
				con.str.WriteString(" WHERE ")
				// The WHERE of the subquery is a top of its own.
				con.nextAtTop = true
				if err := con.visitCondition(info.Predicate); err != nil {
					return wrapConversionError(err, "visiting predicate in EXISTS comprehension")
				}
			}
			return nil
		})
	})
}

func (con *converter) visitExistsOneComprehension(expr *exprpb.Expr, info *ComprehensionInfo, top bool) error {
	if !con.dialect.SupportsSubqueryExpressions() {
		return fmt.Errorf("%w: exists_one comprehension requires a subquery expression, which the %s dialect does not support", ErrUnsupportedDialectFeature, con.dialect.Name())
	}
	comprehension := expr.GetComprehensionExpr()
	if comprehension == nil {
		return newConversionError(errMsgUnsupportedComprehension, "expression is not a comprehension (EXISTS_ONE)")
	}

	// The form is worked out before the name is bound: the range is read in
	// the scope outside the comprehension.
	form := con.comprehensionFormOf(expr, info, top)

	// Every reference to the iteration variable is written by the dialect,
	// which knows whether its own comprehension source binds the alias to a
	// value or to a row. Bound before anything is written, because a filter
	// and a map name the variable in their projection, ahead of the FROM.
	//
	// Restored afterwards, since comprehensions nest and an inner one may
	// reuse a name.
	defer con.bindIterVar(info.IterVar, comprehension)()

	iterRange := comprehension.GetIterRange()

	// Below the top of the condition, exists_one() over a list read from a
	// JSON key or over a list column is guarded, as exists() is. Over a list
	// of objects whose predicate reads a field it is
	// (SELECT CASE WHEN COUNT(*) = COUNT(p) THEN COUNT(CASE WHEN p THEN 1 END)
	// = 1 END FROM ...) wherever it is: CEL fails if p fails on any element,
	// even where it is true of one other, and COUNT(*) ... WHERE p passes over
	// it (conformance SPEC.md, "Missing keys and JSON null").
	return con.writeComprehensionGuarded(iterRange, info.IterVar, form, func() error {
		if form.anyOf && info.Predicate != nil {
			return con.writeExistsOneAnyOf(iterRange, info)
		}
		con.str.WriteString("(SELECT COUNT(*) FROM ")
		if err := con.writeComprehensionSource(iterRange, info.IterVar); err != nil {
			return wrapConversionError(err, "visiting iter range in EXISTS_ONE comprehension")
		}

		if info.Predicate != nil {
			con.str.WriteString(" WHERE ")
			con.nextAtTop = true
			if err := con.visitCondition(info.Predicate); err != nil {
				return wrapConversionError(err, "visiting predicate in EXISTS_ONE comprehension")
			}
		}

		con.str.WriteString(") = 1")
		return nil
	})
}

// writeExistsOneAnyOf writes exists_one() over a list of objects whose
// predicate p reads a field of the element:
// (SELECT CASE WHEN COUNT(*) = COUNT(p) THEN COUNT(CASE WHEN p THEN 1 END) = 1
// END FROM <elements>). It is NULL unless p is not NULL on every element, and
// false over no elements. p is a value, below the top of the condition, and
// is written twice, its parameters bound twice.
func (con *converter) writeExistsOneAnyOf(iterRange *exprpb.Expr, info *ComprehensionInfo) error {
	con.str.WriteString("(SELECT CASE WHEN COUNT(*) = COUNT(")
	if err := con.visitCondition(info.Predicate); err != nil {
		return wrapConversionError(err, "visiting predicate in EXISTS_ONE comprehension")
	}
	con.str.WriteString(") THEN COUNT(CASE WHEN ")
	if err := con.visitCondition(info.Predicate); err != nil {
		return wrapConversionError(err, "visiting predicate in EXISTS_ONE comprehension")
	}
	con.str.WriteString(" THEN 1 END) = 1 END FROM ")
	if err := con.writeComprehensionSource(iterRange, info.IterVar); err != nil {
		return wrapConversionError(err, "visiting iter range in EXISTS_ONE comprehension")
	}
	con.str.WriteString(")")
	return nil
}

func (con *converter) visitMapComprehension(expr *exprpb.Expr, info *ComprehensionInfo) error {
	if !con.dialect.SupportsSubqueryExpressions() {
		return fmt.Errorf("%w: map comprehension requires a subquery expression, which the %s dialect does not support", ErrUnsupportedDialectFeature, con.dialect.Name())
	}
	comprehension := expr.GetComprehensionExpr()
	if comprehension == nil {
		return newConversionError(errMsgUnsupportedComprehension, "expression is not a comprehension (MAP)")
	}

	// Every reference to the iteration variable is written by the dialect,
	// which knows whether its own comprehension source binds the alias to a
	// value or to a row. Bound before anything is written, because a filter
	// and a map name the variable in their projection, ahead of the FROM.
	//
	// Restored afterwards, since comprehensions nest and an inner one may
	// reuse a name.
	defer con.bindIterVar(info.IterVar, comprehension)()

	iterRange := comprehension.GetIterRange()

	con.dialect.WriteArraySubqueryOpen(&con.str)
	if info.Transform != nil {
		if err := con.visit(info.Transform); err != nil {
			return wrapConversionError(err, "visiting transform in MAP comprehension")
		}
	} else {
		con.str.WriteString(info.IterVar)
	}
	con.dialect.WriteArraySubqueryExprClose(&con.str)
	con.str.WriteString(" FROM ")
	if err := con.writeComprehensionSource(iterRange, info.IterVar); err != nil {
		return wrapConversionError(err, "visiting iter range in MAP comprehension")
	}

	if info.Filter != nil {
		con.str.WriteString(" WHERE ")
		con.nextAtTop = true
		if err := con.visitCondition(info.Filter); err != nil {
			return wrapConversionError(err, "visiting filter in MAP comprehension")
		}
	}

	con.str.WriteString(")")
	return nil
}

func (con *converter) visitFilterComprehension(expr *exprpb.Expr, info *ComprehensionInfo) error {
	if !con.dialect.SupportsSubqueryExpressions() {
		return fmt.Errorf("%w: filter comprehension requires a subquery expression, which the %s dialect does not support", ErrUnsupportedDialectFeature, con.dialect.Name())
	}
	comprehension := expr.GetComprehensionExpr()
	if comprehension == nil {
		return newConversionError(errMsgUnsupportedComprehension, "expression is not a comprehension (FILTER)")
	}

	// Every reference to the iteration variable is written by the dialect,
	// which knows whether its own comprehension source binds the alias to a
	// value or to a row. Bound before anything is written, because a filter
	// and a map name the variable in their projection, ahead of the FROM.
	//
	// Restored afterwards, since comprehensions nest and an inner one may
	// reuse a name.
	defer con.bindIterVar(info.IterVar, comprehension)()

	iterRange := comprehension.GetIterRange()

	con.dialect.WriteArraySubqueryOpen(&con.str)
	// The projection names the iteration variable, so it goes through the
	// dialect for the same reason a reference in the predicate does.
	if err := con.dialect.WriteIterVarRef(&con.str, info.IterVar); err != nil {
		return wrapConversionError(err, "writing the iteration variable in FILTER comprehension")
	}
	con.dialect.WriteArraySubqueryExprClose(&con.str)
	con.str.WriteString(" FROM ")
	if err := con.writeComprehensionSource(iterRange, info.IterVar); err != nil {
		return wrapConversionError(err, "visiting iter range in FILTER comprehension")
	}

	if info.Predicate != nil {
		con.str.WriteString(" WHERE ")
		con.nextAtTop = true
		if err := con.visitCondition(info.Predicate); err != nil {
			return wrapConversionError(err, "visiting predicate in FILTER comprehension")
		}
	}

	con.str.WriteString(")")
	return nil
}

func (con *converter) visitTransformListComprehension(expr *exprpb.Expr, info *ComprehensionInfo) error {
	if !con.dialect.SupportsSubqueryExpressions() {
		return fmt.Errorf("%w: transformList comprehension requires a subquery expression, which the %s dialect does not support", ErrUnsupportedDialectFeature, con.dialect.Name())
	}
	comprehension := expr.GetComprehensionExpr()
	if comprehension == nil {
		return newConversionError(errMsgUnsupportedComprehension, "expression is not a comprehension (TRANSFORM_LIST)")
	}

	con.dialect.WriteArraySubqueryOpen(&con.str)
	if info.Transform != nil {
		if err := con.visit(info.Transform); err != nil {
			return wrapConversionError(err, "visiting transform in TRANSFORM_LIST comprehension")
		}
	} else {
		con.str.WriteString(info.IterVar)
	}
	con.dialect.WriteArraySubqueryExprClose(&con.str)
	con.str.WriteString(" FROM ")
	if err := con.writeComprehensionSource(comprehension.GetIterRange(), info.IterVar); err != nil {
		return wrapConversionError(err, "visiting iter range in TRANSFORM_LIST comprehension")
	}

	if info.Filter != nil {
		con.str.WriteString(" WHERE ")
		con.nextAtTop = true
		if err := con.visitCondition(info.Filter); err != nil {
			return wrapConversionError(err, "visiting filter in TRANSFORM_LIST comprehension")
		}
	}

	con.str.WriteString(")")
	return nil
}

func (con *converter) visitTransformMapComprehension(_ *exprpb.Expr, _ *ComprehensionInfo) error {
	// Generate SQL for TRANSFORM_MAP comprehension: work with map entries
	// This is complex for PostgreSQL - maps are typically represented as JSON or composite types
	// For now, return an error indicating this needs special handling
	return fmt.Errorf("%w: TRANSFORM_MAP comprehension requires map/JSON support (not yet implemented)", ErrInvalidComprehension)
}

func (con *converter) visitTransformMapEntryComprehension(_ *exprpb.Expr, _ *ComprehensionInfo) error {
	// Generate SQL for TRANSFORM_MAP_ENTRY comprehension: work with map key-value pairs
	// This is complex for PostgreSQL - maps are typically represented as JSON or composite types
	// For now, return an error indicating this needs special handling
	return fmt.Errorf("%w: TRANSFORM_MAP_ENTRY comprehension requires map/JSON support (not yet implemented)", ErrInvalidComprehension)
}

// writeParamPlaceholder emits one bind placeholder and advances the counter.
// Under PlaceholderQuestion the index is still tracked, so the placeholder count
// stays in step with len(parameters) even though it is not rendered.
func (con *converter) writeParamPlaceholder() {
	con.paramCount++
	if con.placeholderStyle == PlaceholderQuestion {
		con.str.WriteByte('?')
		return
	}
	con.dialect.WriteParamPlaceholder(&con.str, con.paramCount)
}

// writeStringValue writes a string value as a literal, or as a bind
// placeholder with the value bound when the conversion is parameterized.
func (con *converter) writeStringValue(str string) {
	if con.parameterize {
		con.writeParamPlaceholder()
		con.parameters = append(con.parameters, str)
		con.boundLen += len(str)
	} else {
		con.dialect.WriteStringLiteral(&con.str, str)
	}
}

func (con *converter) visitConst(expr *exprpb.Expr) error {
	c := expr.GetConstExpr()
	switch c.ConstantKind.(type) {
	case *exprpb.Constant_BoolValue:
		// elem in [], elem a JSON value that may be missing, is false at the
		// top of the condition and NULL below it where elem is missing.
		if elem, ok := con.foldedJSONValueIn[expr.GetId()]; ok && !con.exprAtTop && !con.searchQuery() {
			return con.writeFoldedJSONValueIn(elem)
		}
		// Always inline TRUE/FALSE for PostgreSQL query plan efficiency
		if c.GetBoolValue() {
			con.str.WriteString("TRUE")
		} else {
			con.str.WriteString("FALSE")
		}
	case *exprpb.Constant_NullValue:
		// Always inline NULL for PostgreSQL query plan efficiency
		con.str.WriteString("NULL")
	case *exprpb.Constant_Int64Value:
		if con.parameterize {
			con.writeParamPlaceholder()
			con.parameters = append(con.parameters, c.GetInt64Value())
		} else {
			i := strconv.FormatInt(c.GetInt64Value(), 10)
			con.str.WriteString(i)
		}
	case *exprpb.Constant_Uint64Value:
		if con.parameterize {
			con.writeParamPlaceholder()
			con.parameters = append(con.parameters, c.GetUint64Value())
		} else {
			if lw, ok := con.dialect.(dialect.UintLiteralWriter); ok {
				lw.WriteUintLiteral(&con.str, c.GetUint64Value())
				return nil
			}
			ui := strconv.FormatUint(c.GetUint64Value(), 10)
			con.str.WriteString(ui)
		}
	case *exprpb.Constant_DoubleValue:
		if con.parameterize {
			con.writeParamPlaceholder()
			con.parameters = append(con.parameters, c.GetDoubleValue())
		} else {
			con.str.WriteString(formatDoubleLiteral(c.GetDoubleValue()))
		}
	case *exprpb.Constant_StringValue:
		str := c.GetStringValue()
		// Reject strings containing null bytes
		if strings.Contains(str, "\x00") {
			return fmt.Errorf("%w: string literals cannot contain null bytes", ErrInvalidArguments)
		}

		con.writeStringValue(str)
	case *exprpb.Constant_BytesValue:
		return con.writeBytesConstant(c.GetBytesValue(), false)
	default:
		return newConversionErrorf(errMsgUnsupportedExpression, "constant type: %T", c.ConstantKind)
	}
	return nil
}

// formatDoubleLiteral writes a CEL double as an SQL numeric literal, the same
// text on every dialect, as the conformance suite's SPEC.md ("Double
// literals") fixes it:
//
//   - the digits are the shortest that read back as the same double;
//   - zero, and a magnitude of at least 1e-4 and less than 1e15, is written
//     with a point and at least one digit after it (2.0, -0.0, 0.0001,
//     1000000.0, 999999999999999.0);
//   - any other value is written with an exponent: a lower-case "e", no "+"
//     and no leading zeros (1e15, -1.5e16, 9.999e-5, 5e-324).
//
// Never a bare integer: written as one, 7.0 / 4.0 would be integer division
// on PostgreSQL and SQLite, and 100000.0 * 100000.0 would overflow a 32-bit
// integer on PostgreSQL and DuckDB. The exponent from 1e15 up and below 1e-4
// makes the literal a DOUBLE where a literal with a point is a DECIMAL (MySQL,
// DuckDB, Spark), so products of such literals neither overflow nor lose
// digits there.
//
// CEL has no literal for NaN or an infinity, so the parser never produces
// one; a hand-built or optimised AST that carries one gets strconv's NaN,
// +Inf or -Inf, as before, which no dialect reads as a number.
func formatDoubleLiteral(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return strconv.FormatFloat(v, 'g', -1, 64)
	}
	if a := math.Abs(v); a == 0 || (a >= 1e-4 && a < 1e15) {
		s := strconv.FormatFloat(v, 'f', -1, 64)
		if !strings.Contains(s, ".") {
			s += ".0"
		}
		return s
	}
	// 'e' gives d[.ddd]e±XX; drop the "+" and the exponent's leading zeros.
	mantissa, exp, _ := strings.Cut(strconv.FormatFloat(v, 'e', -1, 64), "e")
	sign := ""
	if exp[0] == '-' {
		sign = "-"
	}
	return mantissa + "e" + sign + strings.TrimLeft(exp[1:], "0")
}

// writeBytesConstant writes a bytes constant: a bound parameter in
// parameterized mode, and otherwise a literal. typed asks for a value that is
// binary by itself, for a place where nothing else gives it a type (the
// operand of size()); it uses the dialect's dialect.TypedBytesLiteralWriter or
// dialect.TypedBytesParamWriter when it has one. Elsewhere, as in a comparison
// with a bytes column, the plain literal or placeholder takes its type from
// the other operand.
func (con *converter) writeBytesConstant(b []byte, typed bool) error {
	if con.parameterize {
		if pw, ok := con.dialect.(dialect.TypedBytesParamWriter); ok && typed {
			pw.WriteTypedBytesParam(&con.str, con.writeParamPlaceholder)
		} else {
			con.writeParamPlaceholder()
		}
		con.parameters = append(con.parameters, b)
		con.boundLen += len(b)
		return nil
	}
	// Validate byte array length to prevent resource exhaustion (CWE-400)
	if len(b) > maxByteArrayLength {
		return fmt.Errorf("%w: %d bytes exceeds limit of %d bytes", ErrInvalidByteArrayLength, len(b), maxByteArrayLength)
	}
	if typed {
		if tw, ok := con.dialect.(dialect.TypedBytesLiteralWriter); ok {
			return tw.WriteTypedBytesLiteral(&con.str, b)
		}
	}
	return con.dialect.WriteBytesLiteral(&con.str, b)
}

func (con *converter) visitIdent(expr *exprpb.Expr) error {
	identName := expr.GetIdentExpr().GetName()

	// Validate identifier name for security (prevent SQL injection). A
	// generated loop name is a validated name and a suffix, whose length
	// is bounded by the dialect's limit on an alias instead (loop_names.go).
	// A loop variable meets the dialect's limit on an alias, not on a
	// column name (conformance SPEC.md, "Identifier length").
	switch {
	case con.generatedLoopNames[identName] && con.iterVars[identName]:
	case con.iterVars[identName]:
		if err := loopVariableValidator(con.dialect)(identName); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidFieldName, err)
		}
	default:
		// The name written is the column alias where there is one, and
		// the limits apply to it, not to the CEL name (conformance
		// SPEC.md, "Limits", Column names); it is validated below.
		if _, aliased := con.columnAlias[identName]; !aliased {
			if err := con.dialect.ValidateFieldName(identName); err != nil {
				return fmt.Errorf("%w: %w", ErrInvalidFieldName, err)
			}
		}
	}

	// An iteration variable is the dialect's to write: its alias may name a
	// row rather than a value, depending on what the source bound it to.
	if con.iterVars[identName] {
		if sw, ok := con.dialect.(dialect.JSONScalarTextWriter); ok && con.jsonScalarElems[expr.GetId()] {
			return sw.WriteJSONScalarText(&con.str, func() error { return con.dialect.WriteIterVarRef(&con.str, identName) })
		}
		return con.dialect.WriteIterVarRef(&con.str, identName)
	}

	// Apply column alias if configured
	sqlName := identName
	if alias, ok := con.columnAlias[identName]; ok {
		if err := con.dialect.ValidateFieldName(alias); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidFieldName, err)
		}
		sqlName = alias
	}

	con.str.WriteString(sqlName)
	return nil
}

func (con *converter) visitList(expr *exprpb.Expr) error {
	l := expr.GetListExpr()
	elems := l.GetElements()
	con.dialect.WriteArrayLiteralOpen(&con.str)
	for i, elem := range elems {
		err := con.visit(elem)
		if err != nil {
			return err
		}
		if i < len(elems)-1 {
			con.str.WriteString(", ")
		}
	}
	con.dialect.WriteArrayLiteralClose(&con.str)
	return nil
}

func (con *converter) visitSelect(expr *exprpb.Expr) error {
	sel := expr.GetSelectExpr()
	top := con.exprAtTop

	// Validate field name for security (prevent SQL injection). A key of a
	// JSON value, the field of a JSON operand (has() included), is not a
	// field name: it is data inside a quoted path, and no reserved word or
	// limit on a column applies to it (conformance SPEC.md, "Reserved
	// words", JSON keys).
	fieldName := sel.GetField()
	jsonKey := con.shouldUseJSONPath(sel.GetOperand(), fieldName)
	if jsonKey {
		if err := con.validateJSONKey(fieldName); err != nil {
			return err
		}
	} else if err := con.dialect.ValidateFieldName(fieldName); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidFieldName, err)
	}

	// Handle the case when the select expression was generated by the has() macro.
	if sel.GetTestOnly() {
		return con.visitHasFunction(expr, top)
	}

	// Check if we should use JSON path operators
	// We need to determine if the operand is a JSON/JSONB field
	if jsonKey {
		// Use the specialized JSON path builder for nested access
		return con.buildJSONPath(expr)
	}

	nested := !sel.GetTestOnly() && isBinaryOrTernaryOperator(sel.GetOperand())

	// Regular field selection
	if err := con.visitMaybeNested(sel.GetOperand(), nested); err != nil {
		return err
	}
	con.str.WriteString(".")
	con.str.WriteString(fieldName)

	return nil
}

// visitHasFunction handles the has() macro for field existence checks. top
// says whether the has() is at the top of the condition (converter.nextAtTop).
func (con *converter) visitHasFunction(expr *exprpb.Expr, top bool) error {
	sel := expr.GetSelectExpr()
	operand := sel.GetOperand()
	field := sel.GetField()

	// Check if this is a direct JSON field access (e.g., table.json_column.key)
	if con.isDirectJSONFieldAccess(operand, field) {
		isJSONB := con.isJSONBField(operand)
		writeBase := func() error {
			return con.visitMaybeNested(operand, isBinaryOrTernaryOperator(operand))
		}
		writeHas := func() error {
			return con.dialect.WriteJSONExistence(&con.str, isJSONB, field, writeBase)
		}
		return con.writeJSONHasGuarded(top, isJSONB, con.jsonLoopElementRoot(expr), writeBase, nil, writeHas, writeHas)
	}

	// Check if this is a nested JSON path (e.g., table.json_column.key.subkey)
	if con.hasJSONFieldInChain(expr) {
		return con.visitNestedJSONHas(expr, top)
	}

	// For regular struct fields, check if the field is not null
	err := con.visitMaybeNested(operand, isBinaryOrTernaryOperator(operand))
	if err != nil {
		return err
	}
	con.str.WriteString(".")
	con.str.WriteString(field)
	con.str.WriteString(" IS NOT NULL")

	return nil
}

// isDirectJSONFieldAccess reports whether operand is a JSON column being accessed
// directly, as in table.json_column.key.
//
// When the operand is a field of a JSON variable or of an iteration variable
// bound to JSON documents, as i.sku in has(i.sku.code), it is a path inside the
// JSON value, not a column, and has() is written for the whole path
// (visitNestedJSONHas).
func (con *converter) isDirectJSONFieldAccess(operand *exprpb.Expr, _ string) bool {
	if tableName, fieldName, ok := con.getTableAndFieldFromSelectChain(operand); ok {
		return con.isFieldJSON(tableName, fieldName)
	}
	if identExpr := operand.GetIdentExpr(); identExpr != nil {
		return con.isJSONVariable(identExpr.GetName())
	}
	return false
}

// visitNestedJSONHas handles has() for deeply nested JSON paths
func (con *converter) visitNestedJSONHas(expr *exprpb.Expr, top bool) error {
	form := dialect.JSONComputedIndexHas
	if !top {
		form = dialect.JSONComputedIndexHasGuarded
	}
	if _, _, computed := con.jsonComputedChain(expr); computed {
		// On a loop element the element is tested first, as
		// writeJSONHasGuarded tests it: SQLite's r.type, Spark's refusal.
		lw, tested := con.dialect.(dialect.JSONLoopElementTestWriter)
		alias := con.jsonLoopElementRoot(expr)
		if !tested || alias == "" {
			_, err := con.writeJSONComputedRead(expr, form)
			return err
		}
		con.str.WriteString("CASE WHEN ")
		if err := lw.WriteJSONLoopElementObjectTest(&con.str, alias); err != nil {
			return err
		}
		con.str.WriteString(" THEN ")
		if _, err := con.writeJSONComputedRead(expr, form); err != nil {
			return err
		}
		con.str.WriteString(" END")
		return nil
	}
	writeRoot, pathSegments, err := con.jsonHasPathSteps(expr)
	if err != nil {
		return err
	}
	isJSONB := !con.jsonRootIsPlainJSON(expr)
	writeHas := func() error {
		if tw, ok := con.dialect.(dialect.JSONTypeWriter); ok {
			return tw.WriteJSONExtractPathTyped(&con.str, isJSONB, pathSegments, writeRoot)
		}
		return con.dialect.WriteJSONExtractPath(&con.str, pathSegments, writeRoot)
	}
	writeInGuard := writeHas
	if gw, ok := con.dialect.(dialect.JSONObjectGuardedExistenceWriter); ok {
		writeInGuard = func() error {
			return gw.WriteJSONExtractPathInObjectGuard(&con.str, isJSONB, pathSegments, writeRoot)
		}
	}
	return con.writeJSONHasGuarded(top, isJSONB, con.jsonLoopElementRoot(expr), writeRoot, pathSegments[:len(pathSegments)-1], writeHas, writeInGuard)
}

// jsonHasPathSteps splits expr, the field selection of a has() of a path
// below a JSON value, into the JSON value at the root of the path and the
// path's segments, the tested key last. A list index step in the path
// (converter.isJSONPathIndex) is a segment (dialect.JSONPathIndex).
func (con *converter) jsonHasPathSteps(expr *exprpb.Expr) (func() error, []string, error) {
	if con.chainHasJSONPathIndex(expr) {
		sel := expr.GetSelectExpr()
		writeBase, path, err := con.jsonArrayPathSteps(sel.GetOperand())
		if err != nil {
			return nil, nil, err
		}
		path = append(path, sel.GetField())
		if err := con.validateJSONPathKeys(expr, path); err != nil {
			return nil, nil, err
		}
		return writeBase, path, nil
	}
	// Get the root JSON column and remaining path segments
	rootColumn, pathSegments := con.getJSONRootAndPath(expr)
	for _, key := range pathSegments {
		if err := con.validateJSONKey(key); err != nil {
			return nil, nil, err
		}
	}
	if len(pathSegments) == 0 {
		return nil, nil, fmt.Errorf("%w: has() without a key", ErrInvalidJSONPath)
	}
	return func() error { return con.visitJSONColumnReference(rootColumn) }, pathSegments, nil
}

// writeJSONHasGuarded writes the has() form that writeHas writes. Away from
// the top of the condition it is guarded by the test that its parent, the
// JSON value at parentPath below the value writeBase writes, is an object:
// CASE WHEN <parent is an object> THEN <has() form> END, NULL where the parent
// is missing, is not an object or the column is NULL, where CEL's has() fails
// (conformance SPEC.md, "JSON key chains", has() where CEL fails). At the top
// FALSE and NULL select the same rows, and the form stands alone; so it does
// on a dialect without dialect.JSONObjectTestWriter.
//
// writeInGuard writes the form inside the guard, where a dialect whose form
// guards itself (dialect.JSONObjectGuardedExistenceWriter) leaves its guard
// to the object test.
//
// loopAlias names the iteration variable at the root of the path where that
// is an element of a comprehension over a JSON list (jsonLoopElementRoot). On
// a dialect.JSONLoopElementTestWriter the test that the element is an object
// comes first, at the top too, and away from the top joins the test of the
// parent, or is the guard for one key (conformance SPEC.md, "JSON key
// chains", has() on a loop element).
func (con *converter) writeJSONHasGuarded(top, isJSONB bool, loopAlias string, writeBase func() error, parentPath []string, writeHas, writeInGuard func() error) error {
	ow, ok := con.dialect.(dialect.JSONObjectTestWriter)
	if lw, isLoop := con.dialect.(dialect.JSONLoopElementTestWriter); isLoop && loopAlias != "" {
		var test strings.Builder
		if err := lw.WriteJSONLoopElementObjectTest(&test, loopAlias); err != nil {
			return err
		}
		con.str.WriteString("CASE WHEN ")
		con.str.WriteString(test.String())
		if top || !ok {
			con.str.WriteString(" THEN ")
			if err := writeHas(); err != nil {
				return err
			}
			con.str.WriteString(" END")
			return nil
		}
		if len(parentPath) > 0 {
			con.str.WriteString(" AND ")
			if err := ow.WriteJSONObjectTest(&con.str, isJSONB, writeBase, parentPath); err != nil {
				return err
			}
		}
		con.str.WriteString(" THEN ")
		if err := writeInGuard(); err != nil {
			return err
		}
		con.str.WriteString(" END")
		return nil
	}
	if top || !ok {
		return writeHas()
	}
	con.str.WriteString("CASE WHEN ")
	if err := ow.WriteJSONObjectTest(&con.str, isJSONB, writeBase, parentPath); err != nil {
		return err
	}
	con.str.WriteString(" THEN ")
	if err := writeInGuard(); err != nil {
		return err
	}
	con.str.WriteString(" END")
	return nil
}

// jsonLoopElementRoot returns the name of the iteration variable at the root
// of expr, a has() of a chain of keys and list indexes, where it ranges over
// the elements of a JSON list (converter.jsonIterVars); "" otherwise. The
// walk is iterative and bounded by the chain, which rewriteKeyChains has
// checked against the depth limit.
func (con *converter) jsonLoopElementRoot(expr *exprpb.Expr) string {
	for e := expr; e != nil; {
		if sel := e.GetSelectExpr(); sel != nil {
			e = sel.GetOperand()
			continue
		}
		if call := e.GetCallExpr(); call != nil && call.GetFunction() == operators.Index && len(call.GetArgs()) == 2 {
			e = call.GetArgs()[0]
			continue
		}
		if ident := e.GetIdentExpr(); ident != nil {
			name := ident.GetName()
			if con.iterVars[name] && con.jsonIterVars[name] {
				return name
			}
		}
		return ""
	}
	return ""
}

// visitJSONColumnReference visits a JSON column reference without adding JSON access operators
// This is used for jsonb_extract_path where we need the column reference as-is
func (con *converter) visitJSONColumnReference(expr *exprpb.Expr) error {
	if selectExpr := expr.GetSelectExpr(); selectExpr != nil {
		operand := selectExpr.GetOperand()
		field := selectExpr.GetField()
		if err := con.dialect.ValidateFieldName(field); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidFieldName, err)
		}

		// Visit the operand (table name)
		if err := con.visit(operand); err != nil {
			return err
		}

		// Add the field name with a simple dot notation
		con.str.WriteString(".")
		con.str.WriteString(field)
		return nil
	}

	// If it's not a SelectExpr, just visit it normally
	return con.visit(expr)
}

// getJSONRootAndPath extracts the root JSON column and path segments for a JSON expression
func (con *converter) getJSONRootAndPath(expr *exprpb.Expr) (*exprpb.Expr, []string) {
	var pathSegments []string
	current := expr

	// Walk up the chain to collect path segments until we reach a JSON column
	for {
		if sel := current.GetSelectExpr(); sel != nil {
			fieldName := sel.GetField()
			operand := sel.GetOperand()

			// A JSON variable, or an iteration variable bound to JSON
			// documents, is the JSON value itself, and its field is the
			// first step of the path.
			if ident := operand.GetIdentExpr(); ident != nil &&
				!con.isFieldJSON(ident.GetName(), fieldName) && con.isJSONVariable(ident.GetName()) {
				return operand, append([]string{fieldName}, pathSegments...)
			}
			// Check if this field is a JSON column
			if con.isJSONColumn(operand, fieldName) {
				// We've found the JSON column boundary
				// Create the JSON column expression (table.json_column)
				jsonColumnExpr := &exprpb.Expr{
					ExprKind: &exprpb.Expr_SelectExpr{
						SelectExpr: &exprpb.Expr_Select{
							Operand: operand,
							Field:   fieldName,
						},
					},
				}
				return jsonColumnExpr, pathSegments
			}
			// This field is part of the path, continue up the chain
			pathSegments = append([]string{fieldName}, pathSegments...)
			current = operand
		} else {
			break
		}
	}

	// If we didn't find a clear JSON column boundary, return what we have
	return current, pathSegments
}

// isJSONColumn reports whether operand.field names a JSON column, marking the
// boundary between the SQL column and the JSON path within it.
//
// Requiring operand to be an identifier is what keeps the boundary correct for
// deep paths: in documents.content.metadata.corpus, "metadata" is a path segment
// rather than a column because its operand is a select, not a table.
func (con *converter) isJSONColumn(operand *exprpb.Expr, field string) bool {
	if identExpr := operand.GetIdentExpr(); identExpr != nil {
		tableName := identExpr.GetName()
		return con.isFieldJSON(tableName, field) || con.isJSONVariable(tableName)
	}
	return false
}

func (con *converter) visitStruct(expr *exprpb.Expr) error {
	s := expr.GetStructExpr()
	// If the message name is non-empty, then this should be treated as message construction.
	if s.GetMessageName() != "" {
		return con.visitStructMsg(expr)
	}
	// Otherwise, build a map.
	return con.visitStructMap(expr)
}

func (con *converter) visitStructMsg(expr *exprpb.Expr) error {
	m := expr.GetStructExpr()
	entries := m.GetEntries()
	con.str.WriteString(m.GetMessageName())
	con.str.WriteString("{")
	for i, entry := range entries {
		f := entry.GetFieldKey()
		con.str.WriteString(f)
		con.str.WriteString(": ")
		v := entry.GetValue()
		err := con.visit(v)
		if err != nil {
			return err
		}
		if i < len(entries)-1 {
			con.str.WriteString(", ")
		}
	}
	con.str.WriteString("}")
	return nil
}

func (con *converter) visitStructMap(expr *exprpb.Expr) error {
	m := expr.GetStructExpr()
	entries := m.GetEntries()
	con.dialect.WriteStructOpen(&con.str)
	for i, entry := range entries {
		v := entry.GetValue()
		if err := con.visit(v); err != nil {
			return err
		}
		if i < len(entries)-1 {
			con.str.WriteString(", ")
		}
	}
	con.dialect.WriteStructClose(&con.str)
	return nil
}

// writeComprehensionSource writes the source expression for a comprehension
// (UNNEST or JSON function) and the alias that binds the iteration variable.
//
// An UNNEST source's alias goes through dialect.UnnestAliasWriter when the
// dialect has one: DuckDB before 2.0 binds UNNEST(list) AS x to a struct, not
// to the element. A JSON array source is always " AS <alias>", because its
// rows have more than one column.
//
// A list held in a JSON value (doc.labels) is a JSON array source too, on a
// dialect with native arrays: there UNNEST of the extracted text fails. On a
// dialect without them a list is JSON text already, and WriteUnnest takes it,
// unless its elements are read as JSON, such as objects whose fields the
// comprehension reads: WriteUnnest reads them as text.
//
// The list that a map or filter builds is written through
// dialect.ListSubquerySourceWriter where the dialect has it.
func (con *converter) writeComprehensionSource(iterRange *exprpb.Expr, iterVar string) error {
	objectUse := con.objectIterVars[iterVar]
	// The range, a list-building comprehension (MySQL) included, is read in
	// the scope around the comprehension.
	return con.inOuterScope(iterVar, func(func(func() error) error) error {
		if lw, ok := con.dialect.(dialect.ListSubquerySourceWriter); ok {
			handled, err := con.writeListSubquerySource(lw, iterRange)
			if err != nil {
				return err
			}
			if handled {
				con.str.WriteString(" AS ")
				con.str.WriteString(iterVar)
				return nil
			}
		}
		return con.writeComprehensionRange(iterRange, iterVar, objectUse)
	})
}

// writeComprehensionRange writes the source of writeComprehensionSource that
// is not a list-building comprehension, iterRange read in the scope around
// the comprehension. objectUse says whether the comprehension reads fields of
// the iteration variable.
func (con *converter) writeComprehensionRange(iterRange *exprpb.Expr, iterVar string, objectUse bool) error {
	if con.isJSONArrayField(iterRange) {
		jsonFunc := con.getJSONArrayFunction(iterRange, !objectUse)
		// Determine if we need text extraction or object extraction
		asText := strings.HasSuffix(jsonFunc, "_text")
		return con.writeJSONArraySource(con.isJSONBField(iterRange), asText,
			func() error { return con.visit(iterRange) }, iterVar)
	}
	if con.isJSONListAccess(iterRange) {
		asText := con.jsonListElementsAreText(iterRange, objectUse)
		if con.dialect.SupportsNativeArrays() {
			return con.writeJSONArraySource(con.jsonValueIsJSONB(iterRange), asText,
				func() error { return con.visitNestedJSONForArray(iterRange) }, iterVar)
		}
		if !asText {
			// The list is JSON text already, but WriteUnnest reads its
			// elements as text, and on MySQL a TEXT column of JSON_TABLE is
			// NULL for an object.
			return con.writeJSONArraySource(con.jsonValueIsJSONB(iterRange), false,
				func() error { return con.visit(iterRange) }, iterVar)
		}
	}
	if err := con.dialect.WriteUnnest(&con.str, func() error {
		return con.visit(iterRange)
	}); err != nil {
		return err
	}
	if aw, ok := con.dialect.(dialect.UnnestAliasWriter); ok {
		aw.WriteUnnestAlias(&con.str, iterVar)
		return nil
	}
	con.str.WriteString(" AS ")
	con.str.WriteString(iterVar)
	return nil
}

// writeJSONArraySource writes a comprehension source over the JSON array that
// writeArray writes, and its alias: through dialect.JSONArraySourceWriter
// where the dialect has it, else WriteJSONArrayElements and " AS <alias>".
func (con *converter) writeJSONArraySource(isJSONB, asText bool, writeArray func() error, iterVar string) error {
	if sw, ok := con.dialect.(dialect.JSONArraySourceWriter); ok {
		return sw.WriteJSONArraySource(&con.str, asText, writeArray, iterVar)
	}
	if err := con.dialect.WriteJSONArrayElements(&con.str, isJSONB, asText, writeArray); err != nil {
		return err
	}
	con.str.WriteString(" AS ")
	con.str.WriteString(iterVar)
	// The range is written in the scope around the comprehension
	// (inOuterScope), so iterVars says whether an enclosing comprehension
	// binds the name: an outer element is a name the alias collides with too.
	// Names are compared without regard to ASCII case: PostgreSQL folds an
	// unquoted name to lower case (conformance SPEC.md, "JSON lists").
	if n, ok := con.dialect.(dialect.JSONSourceColumnNamer); ok && n.NamesJSONSourceColumn() &&
		(con.isEnvironmentName(iterVar) || con.foldedIterVars[asciiLower(iterVar)] > 0) {
		con.str.WriteString("(")
		con.str.WriteString(iterVar)
		con.str.WriteString(")")
	}
	return nil
}

// isEnvironmentName reports whether name is known to be a name an outer
// reference may be written with, ASCII letters compared without regard to
// case (PostgreSQL folds an unquoted name to lower case): a variable of the
// environment (WithVariables) and, where those are named, a JSON variable
// (WithJSONVariables); or a variable the expression names outside any
// comprehension that binds it, or the SQL name it is written with
// (WithColumnAliases). The converter is not
// given the environment, so where the caller names no variables only the
// expression's own names are known, never every field of the schemas
// (conformance SPEC.md, "Environments", Variable names).
func (con *converter) isEnvironmentName(name string) bool {
	if con.foldedEnvNames == nil {
		con.foldedEnvNames = map[string]bool{}
		names := []map[string]bool{con.envVars, con.freeNames}
		// The JSON variables count where the caller names the variables;
		// without that, only those the expression uses (freeNames).
		if len(con.envVars) > 0 {
			names = append(names, con.jsonVars)
		}
		for _, names := range names {
			for n := range names {
				con.foldedEnvNames[asciiLower(n)] = true
			}
		}
		// A column alias of a variable the expression names, or of one
		// named to WithVariables, is the SQL name that variable is written
		// with, a column of the table.
		for n, target := range con.columnAlias {
			if con.freeNames[n] || con.envVars[n] {
				con.foldedEnvNames[asciiLower(target)] = true
			}
		}
	}
	return con.foldedEnvNames[asciiLower(name)]
}

// asciiLower returns s with the ASCII letters A to Z made lower case, and
// every other byte as it is.
func asciiLower(s string) string {
	i := strings.IndexFunc(s, func(r rune) bool { return 'A' <= r && r <= 'Z' })
	if i < 0 {
		return s
	}
	b := []byte(s)
	for ; i < len(b); i++ {
		if 'A' <= b[i] && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

// collectFreeNames records in converter.freeNames every identifier of expr
// that is not an iteration or accumulator variable of a comprehension around
// it: the variables of the environment the expression names. It visits each
// node once.
func (con *converter) collectFreeNames(root *exprpb.Expr) {
	con.freeNames = map[string]bool{}
	bound := map[string]int{}
	depth := 0
	var walk func(e *exprpb.Expr)
	walk = func(e *exprpb.Expr) {
		// Past the depth limit the conversion fails, and nothing below
		// matters.
		if depth > con.maxDepth {
			return
		}
		depth++
		defer func() { depth-- }()
		switch kind := e.GetExprKind().(type) {
		case *exprpb.Expr_IdentExpr:
			if bound[kind.IdentExpr.GetName()] == 0 {
				con.freeNames[kind.IdentExpr.GetName()] = true
			}
		case *exprpb.Expr_SelectExpr:
			walk(kind.SelectExpr.GetOperand())
		case *exprpb.Expr_CallExpr:
			if t := kind.CallExpr.GetTarget(); t != nil {
				walk(t)
			}
			for _, a := range kind.CallExpr.GetArgs() {
				walk(a)
			}
		case *exprpb.Expr_ListExpr:
			for _, el := range kind.ListExpr.GetElements() {
				walk(el)
			}
		case *exprpb.Expr_StructExpr:
			for _, en := range kind.StructExpr.GetEntries() {
				if k := en.GetMapKey(); k != nil {
					walk(k)
				}
				walk(en.GetValue())
			}
		case *exprpb.Expr_ComprehensionExpr:
			c := kind.ComprehensionExpr
			walk(c.GetIterRange())
			walk(c.GetAccuInit())
			bound[c.GetIterVar()]++
			bound[c.GetAccuVar()]++
			walk(c.GetLoopCondition())
			walk(c.GetLoopStep())
			walk(c.GetResult())
			bound[c.GetIterVar()]--
			bound[c.GetAccuVar()]--
		}
	}
	walk(root)
}

// writeListSubquerySource writes the list that the map or filter
// comprehension iterRange builds as the rows of a subquery, through
// dialect.ListSubquerySourceWriter. It reports false, having written nothing,
// when iterRange is not such a comprehension.
func (con *converter) writeListSubquerySource(lw dialect.ListSubquerySourceWriter, iterRange *exprpb.Expr) (bool, error) {
	comprehension := iterRange.GetComprehensionExpr()
	if comprehension == nil {
		return false, nil
	}
	info, err := con.identifyComprehension(iterRange)
	if err != nil || (info.Type != ComprehensionMap && info.Type != ComprehensionFilter) {
		return false, nil //nolint:nilerr // not a list-building comprehension: the caller writes it as before
	}
	// The inner comprehension counts toward the nesting limit as it would as
	// an array subquery (visitComprehension).
	con.comprehensionDepth++
	defer func() { con.comprehensionDepth-- }()
	if con.comprehensionDepth > maxComprehensionDepth {
		return false, fmt.Errorf("%w: depth %d exceeds limit of %d",
			ErrMaxComprehensionDepthExceeded, con.comprehensionDepth, maxComprehensionDepth)
	}
	defer con.bindIterVar(info.IterVar, comprehension)()

	condition := info.Filter
	if info.Type == ComprehensionFilter {
		condition = info.Predicate
	}
	return true, lw.WriteListSubquerySource(&con.str,
		func() error {
			if info.Type == ComprehensionMap && info.Transform != nil {
				return con.visit(info.Transform)
			}
			return con.dialect.WriteIterVarRef(&con.str, info.IterVar)
		},
		func() error {
			if err := con.writeComprehensionSource(comprehension.GetIterRange(), info.IterVar); err != nil {
				return err
			}
			if condition != nil {
				con.str.WriteString(" WHERE ")
				con.nextAtTop = true
				return con.visitCondition(condition)
			}
			return nil
		})
}

// bindIterVar records how a comprehension's iteration variable was bound by
// unnesting its range, for as long as its predicate is being written.
//
// Scoped rather than accumulated: comprehensions nest, and an inner one may
// reuse a name the outer one bound differently. The returned function restores
// whatever the name meant before.
func (con *converter) bindIterVar(name string, comprehension *exprpb.Expr_Comprehension) func() {
	iterRange := comprehension.GetIterRange()
	// Whether the comprehension reads fields of the variable: where the
	// schema does not say, that decides whether the elements of a JSON array
	// are objects or text.
	objectUse := usesFieldsOf(comprehension.GetLoopStep(), name)
	// Both are worked out before the name is bound: the range is read in the
	// scope outside the comprehension.
	yieldsJSON := con.iterRangeYieldsJSON(iterRange, objectUse)
	plainJSON := yieldsJSON && con.jsonRootIsPlainJSON(iterRange)
	if con.iterVars == nil {
		con.iterVars = map[string]bool{}
	}
	if con.jsonIterVars == nil {
		con.jsonIterVars = map[string]bool{}
	}
	if con.plainJSONIterVars == nil {
		con.plainJSONIterVars = map[string]bool{}
	}
	if con.objectIterVars == nil {
		con.objectIterVars = map[string]bool{}
	}
	if con.outerBindings == nil {
		con.outerBindings = map[string][]iterVarBinding{}
	}
	prev := con.iterVarBindingOf(name)
	con.outerBindings[name] = append(con.outerBindings[name], prev)
	con.setIterVarBinding(name, iterVarBinding{bound: true, json: yieldsJSON, plain: plainJSON, object: objectUse})
	return func() {
		stack := con.outerBindings[name]
		con.outerBindings[name] = stack[:len(stack)-1]
		con.setIterVarBinding(name, prev)
	}
}

// iterVarBinding is what a name means as an iteration variable: whether it
// is one, and how its comprehension bound it (converter.iterVars,
// jsonIterVars, plainJSONIterVars and objectIterVars).
type iterVarBinding struct {
	bound, json, plain, object bool
}

// iterVarBindingOf returns what name means as an iteration variable now.
func (con *converter) iterVarBindingOf(name string) iterVarBinding {
	return iterVarBinding{
		bound:  con.iterVars[name],
		json:   con.jsonIterVars[name],
		plain:  con.plainJSONIterVars[name],
		object: con.objectIterVars[name],
	}
}

// setIterVarBinding makes name mean b as an iteration variable.
func (con *converter) setIterVarBinding(name string, b iterVarBinding) {
	set := func(m map[string]bool, v bool) {
		if b.bound {
			m[name] = v
		} else {
			delete(m, name)
		}
	}
	// foldedIterVars counts the bound names by their ASCII lower case.
	if was := con.iterVars[name]; was != b.bound {
		if con.foldedIterVars == nil {
			con.foldedIterVars = map[string]int{}
		}
		if b.bound {
			con.foldedIterVars[asciiLower(name)]++
		} else {
			con.foldedIterVars[asciiLower(name)]--
		}
	}
	set(con.iterVars, true)
	set(con.jsonIterVars, b.json)
	set(con.plainJSONIterVars, b.plain)
	set(con.objectIterVars, b.object)
}

// inOuterScope runs write with name meaning what it means outside the
// innermost comprehension that binds it: the range of a comprehension, and
// its guard, are read in the scope around it, as in CEL
// (["x"].exists(page, doc.labels.exists(doc, doc == page)) reads the JSON
// column doc's labels; conformance SPEC.md, "JSON lists"). write may call
// inner to write a part, the comprehension's own body, with name bound again.
func (con *converter) inOuterScope(name string, write func(inner func(func() error) error) error) error {
	stack := con.outerBindings[name]
	if len(stack) == 0 {
		return write(func(f func() error) error { return f() })
	}
	bound := con.iterVarBindingOf(name)
	enter := func(s []iterVarBinding, b iterVarBinding) func() {
		savedStack, saved := con.outerBindings[name], con.iterVarBindingOf(name)
		con.outerBindings[name] = s
		con.setIterVarBinding(name, b)
		return func() {
			con.outerBindings[name] = savedStack
			con.setIterVarBinding(name, saved)
		}
	}
	defer enter(stack[:len(stack)-1], stack[len(stack)-1])()
	return write(func(f func() error) error {
		defer enter(stack, bound)()
		return f()
	})
}

// iterRangeYieldsJSON reports whether unnesting this range binds the iteration
// variable to a JSON value. A jsonb array yields documents, so field access on
// the variable must extract from them; an array of a composite type yields rows,
// where the same access names a real column. objectUse says whether the
// comprehension reads fields of the variable, which decides it for a JSON
// array whose elements the schema does not describe.
func (con *converter) iterRangeYieldsJSON(iterRange *exprpb.Expr, objectUse bool) bool {
	if iterRange == nil {
		return false
	}
	if identExpr := iterRange.GetIdentExpr(); identExpr != nil {
		return con.isJSONVariable(identExpr.GetName())
	}
	if tableName, fieldName, ok := con.getTableAndFieldFromSelectChain(iterRange); ok {
		return con.isJSONVariable(tableName) || con.fieldYieldsJSONElements(tableName, fieldName, objectUse)
	}
	// A list held deeper in a JSON value, such as product.metadata.labels:
	// its elements are JSON when they are not read as text.
	if con.isJSONListAccess(iterRange) {
		return !con.jsonListElementsAreText(iterRange, objectUse)
	}
	return false
}

// fieldYieldsJSONElements reports whether iterating this field produces JSON
// documents. The element type decides it: a jsonb[] column unnests to jsonb
// values, while an array of a composite type unnests to rows. A JSON column
// whose element type is not given yields JSON values where the comprehension
// reads fields of them (objectUse), and text otherwise.
func (con *converter) fieldYieldsJSONElements(tableName, fieldName string, objectUse bool) bool {
	if con.schemas == nil {
		return false
	}
	tableSchema, ok := con.schemas[tableName]
	if !ok {
		return false
	}
	field, ok := tableSchema.FindField(fieldName)
	if !ok {
		return false
	}
	if field.ElementType != "" {
		return isJSONSQLType(field.ElementType)
	}
	return (field.IsJSON || isJSONSQLType(field.Type)) && objectUse
}

// visitCondition visits a predicate that is a whole condition: the whole
// WHERE condition, a CASE WHEN condition or a comprehension's WHERE clause,
// or the whole of a parenthesized group. Nothing in the same SQL expression
// stands to its left or right.
func (con *converter) visitCondition(expr *exprpb.Expr) error {
	con.nextIsWhole = true
	return con.visitPredicate(expr)
}

// visitPredicate visits an expression that is used as a boolean predicate:
// the whole condition, an operand of AND/OR/NOT, a CASE WHEN condition or a
// comprehension's predicate. A bare boolean column is handed to the dialect,
// which may have to spell it out as a comparison. On a search-query dialect a
// boolean literal is a constant condition (writeSearchConstantCondition).
func (con *converter) visitPredicate(expr *exprpb.Expr) error {
	if isBoolLiteral(expr) && con.searchQuery() {
		con.nextIsWhole = false
		con.nextAtTop = false
		con.writeSearchConstantCondition(expr.GetConstExpr().GetBoolValue())
		return nil
	}
	if !con.isBooleanField(expr) {
		return con.visit(expr)
	}
	return con.dialect.WriteBooleanFieldPredicate(&con.str, func() error {
		return con.visit(expr)
	})
}

// visitOperand visits one operand of an operator, as a predicate when the
// operator is a logical one.
func (con *converter) visitOperand(fun string, expr *exprpb.Expr, nested bool) error {
	if fun != operators.LogicalAnd && fun != operators.LogicalOr && fun != operators.LogicalNot {
		if !nested && isArithmeticOperator(fun) && isTimestampAccessor(expr) {
			return con.visitAccessorOperand(expr)
		}
		return con.visitMaybeNested(expr, nested)
	}
	if nested {
		con.str.WriteString("(")
		if err := con.visitCondition(expr); err != nil {
			return err
		}
		con.str.WriteString(")")
		return nil
	}
	return con.visitPredicate(expr)
}

// visitLogicalOperand visits an operand of fun as visitOperand does, at the
// top of the condition when atTop is set (converter.nextAtTop).
func (con *converter) visitLogicalOperand(fun string, expr *exprpb.Expr, nested, atTop bool) error {
	con.nextAtTop = atTop
	err := con.visitOperand(fun, expr, nested)
	con.nextAtTop = false
	return err
}

// isBooleanField reports whether expr is a boolean-typed column reference: an
// identifier or a field selection (but not a has() test).
func (con *converter) isBooleanField(expr *exprpb.Expr) bool {
	switch e := expr.GetExprKind().(type) {
	case *exprpb.Expr_IdentExpr:
	case *exprpb.Expr_SelectExpr:
		if e.SelectExpr.GetTestOnly() {
			return false
		}
	default:
		return false
	}
	return con.getType(expr).GetPrimitive() == exprpb.Type_BOOL
}

func (con *converter) visitMaybeNested(expr *exprpb.Expr, nested bool) error {
	if nested {
		con.str.WriteString("(")
		con.nextIsWhole = true
	}
	err := con.visit(expr)
	if err != nil {
		return err
	}
	if nested {
		con.str.WriteString(")")
	}
	return nil
}

func (con *converter) getType(node *exprpb.Expr) *exprpb.Type {
	return con.typeMap[node.GetId()]
}

// isLeftRecursive indicates whether the parser resolves the call in a left-recursive manner as
// this can have an effect of how parentheses affect the order of operations in the AST.
func isLeftRecursive(op string) bool {
	return op != operators.LogicalAnd && op != operators.LogicalOr
}

// isSamePrecedence indicates whether the precedence of the input operator is the same as the
// precedence of the (possible) operation represented in the input Expr.
//
// If the expr is not a Call, the result is false.
func isSamePrecedence(op string, expr *exprpb.Expr) bool {
	if expr.GetCallExpr() == nil {
		return false
	}
	c := expr.GetCallExpr()
	other := c.GetFunction()
	return operators.Precedence(op) == operators.Precedence(other)
}

// isLowerPrecedence indicates whether the precedence of the input operator is lower precedence
// than the (possible) operation represented in the input Expr.
//
// If the expr is not a Call, the result is false.
func isLowerPrecedence(op string, expr *exprpb.Expr) bool {
	if expr.GetCallExpr() == nil {
		return false
	}
	c := expr.GetCallExpr()
	other := c.GetFunction()
	return operators.Precedence(op) < operators.Precedence(other)
}

// Indicates whether the expr is a complex operator, i.e., a call expression
// with 2 or more arguments.
func isComplexOperator(expr *exprpb.Expr) bool {
	if expr.GetCallExpr() != nil && len(expr.GetCallExpr().GetArgs()) >= 2 {
		return true
	}
	return false
}

// Indicates whether it is a complex operation compared to another.
// expr is *not* considered complex if it is not a call expression or has
// less than two arguments, or if it has a higher precedence than op.
func isComplexOperatorWithRespectTo(op string, expr *exprpb.Expr) bool {
	if expr.GetCallExpr() == nil || len(expr.GetCallExpr().GetArgs()) < 2 {
		return false
	}
	return isLowerPrecedence(op, expr)
}

// isLogicalNot reports whether expr is CEL's !.
func isLogicalNot(expr *exprpb.Expr) bool {
	return expr.GetCallExpr().GetFunction() == operators.LogicalNot
}

// Indicate whether this is a binary or ternary operator.
func isBinaryOrTernaryOperator(expr *exprpb.Expr) bool {
	if expr.GetCallExpr() == nil || len(expr.GetCallExpr().GetArgs()) < 2 {
		return false
	}
	_, isBinaryOp := operators.FindReverseBinaryOperator(expr.GetCallExpr().GetFunction())
	return isBinaryOp || isSamePrecedence(operators.Conditional, expr)
}

// isSplitCall reports whether expr is a call of the strings extension's
// split(), which the converter writes as the split of a string into an array.
func isSplitCall(expr *exprpb.Expr) bool {
	return expr.GetCallExpr().GetFunction() == "split"
}

// writeListSize writes size() of argExpr, a list.
func (con *converter) writeListSize(argExpr *exprpb.Expr) error {
	// size() of a conditional is the conditional of the sizes of its
	// branches, CASE c WHEN TRUE THEN size(a) WHEN FALSE THEN size(b) END:
	// NULL where c is NULL, as CEL fails there, and each branch takes the
	// length of its own kind of list. A length of the whole CASE would count
	// every element of a nested list (CARDINALITY on PostgreSQL), or be NULL
	// for an empty filter() or map() that an aggregate builds (JSON_ARRAYAGG
	// on MySQL), where the length of that list by itself is 0.
	if argExpr.GetCallExpr().GetFunction() == operators.Conditional && len(argExpr.GetCallExpr().GetArgs()) == 3 {
		// The conditional is not visited, so it counts toward the depth limit
		// here, one level for each conditional, as visiting it would.
		con.depth++
		defer func() { con.depth-- }()
		if err := con.checkLimits(); err != nil {
			return err
		}
		return con.writeConditional(argExpr, func(branch, _ *exprpb.Expr) error {
			return con.writeListSize(branch)
		})
	}
	// size([]) is 0. PostgreSQL rejects ARRAY[] ("cannot determine type of
	// empty array"), even in a branch of a conditional that is not taken, so
	// the empty list is not written. It counts toward the depth limit as
	// visiting it would.
	if list := argExpr.GetListExpr(); list != nil && len(list.GetElements()) == 0 {
		con.depth++
		defer func() { con.depth-- }()
		if err := con.checkLimits(); err != nil {
			return err
		}
		con.str.WriteString("0")
		return nil
	}
	// Check if this is a JSON array field
	if con.isJSONArrayField(argExpr) {
		// For JSON arrays, use dialect-specific JSON array length
		return con.writeJSONArrayLength(argExpr, func() error {
			return con.visit(argExpr)
		})
	}
	// A list held in a JSON value (doc.labels for a
	// map<string, list<string>>) is a JSON array, read as JSON.
	if con.isJSONFieldAccess(argExpr) {
		return con.writeJSONArrayLength(argExpr, func() error {
			return con.visitNestedJSONForArray(argExpr)
		})
	}
	// The length of a split is NULL for a NULL string, as CEL fails on
	// null.split(...) (conformance SPEC.md, "Splitting a string").
	if sw, ok := con.dialect.(dialect.SplitLengthWriter); ok && isSplitCall(argExpr) {
		return sw.WriteSplitLength(&con.str, func() error {
			return con.visit(argExpr)
		})
	}
	// For native arrays, use dialect-specific array length
	dimension := con.getArrayDimension(argExpr)
	// The length of a list column is NULL for a NULL column, as CEL fails on
	// size(null) (conformance SPEC.md, "NULL list columns"). So is the length
	// of a list that a higher-order function builds (conformance SPEC.md,
	// "Comprehensions on Spark").
	_, higherOrder := con.higherOrderWriter()
	higherOrder = higherOrder && argExpr.GetComprehensionExpr() != nil
	// A list of lists counts its outer elements: PostgreSQL's CARDINALITY
	// counts every scalar of a two-dimensional array (conformance SPEC.md,
	// "Lists of lists"). size() of map() keeps its form, which counts the
	// first dimension already.
	if nw, ok := con.dialect.(dialect.NestedListLengthWriter); ok && argExpr.GetComprehensionExpr() == nil &&
		(con.isListColumn(argExpr) || con.isNativeListField(argExpr)) &&
		isListType(con.getType(argExpr).GetListType().GetElemType()) {
		return nw.WriteNestedListLength(&con.str, func() error { return con.visit(argExpr) })
	}
	if lw, ok := con.dialect.(dialect.ListLengthWriter); ok && (higherOrder || dimension == 1 && (con.isListColumn(argExpr) || con.isNativeListField(argExpr))) {
		return lw.WriteListLength(&con.str, func() error {
			return con.visit(argExpr)
		})
	}
	// The length of a concatenation of lists is NULL where a list is, as
	// CEL fails there: it takes no COALESCE, and the concatenation is a
	// function argument (conformance SPEC.md, "NULL list columns", size() of
	// a computed list).
	if call := argExpr.GetCallExpr(); call != nil && call.GetFunction() == operators.Add && dimension == 1 {
		writeList := func() error { return con.visit(argExpr) }
		// A list of lists counts its outer elements: PostgreSQL's
		// CARDINALITY counts every scalar.
		if nw, ok := con.dialect.(dialect.NestedListLengthWriter); ok && isListType(con.getType(argExpr).GetListType().GetElemType()) {
			return nw.WriteNestedListLength(&con.str, writeList)
		}
		if lw, ok := con.dialect.(dialect.ListLengthWriter); ok {
			return lw.WriteListLength(&con.str, writeList)
		}
		if !con.listColumnsMayBeNull() {
			return con.dialect.WriteArrayLength(&con.str, dimension, writeList)
		}
	}
	// The subquery of map() or filter() over a NULL list gives an empty
	// list, whose length is 0, where CEL fails: the length is guarded by the
	// list it ranges over at the bottom, wherever it is (conformance SPEC.md,
	// "NULL list columns").
	writeLength := func() error {
		return con.dialect.WriteArrayLength(&con.str, dimension, func() error {
			nested := isBinaryOrTernaryOperator(argExpr)
			return con.visitMaybeNested(argExpr, nested)
		})
	}
	return con.writeBuiltListGuarded(argExpr, writeLength)
}

// writeBuiltListGuarded writes what write writes, guarded by the NULL test
// of list, a map() or filter() nested in others or not, which is the NULL
// test of the list it ranges over at the bottom: the subquery over a NULL
// list gives an empty list where CEL fails (conformance SPEC.md, "NULL list
// columns" and "NULL lists in a concatenation"). That list may be a column,
// a field, a list read from JSON, a split, a conditional or a concatenation.
// For a list that is not a comprehension it writes what write writes.
func (con *converter) writeBuiltListGuarded(list *exprpb.Expr, write func() error) error {
	if list.GetComprehensionExpr() == nil {
		return write()
	}
	return con.writeListNullGuarded(list, write)
}
