# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

cel2sql converts CEL (Common Expression Language) expressions to SQL conditions. It supports seven SQL dialects: PostgreSQL (default), MySQL, SQLite, DuckDB, BigQuery, Apache Spark SQL, and OpenSearch SQL.

**Module**: `github.com/spandigital/cel2sql/v4`
**Go Version**: 1.26+
**Current Version**: v3.11.0

## Common Development Commands

### Build and Test
```bash
make build              # Build the project
make test               # Run tests with race detection and coverage
make test-coverage      # Generate HTML coverage report
make bench              # Run performance benchmarks
make bench-compare      # Run benchmarks and save for comparison
```

### Code Quality
```bash
make lint               # Run golangci-lint (required before commits)
make fmt                # Format code with go fmt and goimports
make vuln-check         # Run security vulnerability checks
make ci                 # Run all checks (fmt, lint, test, vuln-check)
```

### Dependencies
```bash
make deps               # Download and verify dependencies
make update-deps        # Update all dependencies
make install-tools      # Install development tools (golangci-lint, goimports, govulncheck)
```

### Run a single test
```bash
go test -v -run TestFunctionName ./...
```

## Core Architecture

### Main Components

1. **`cel2sql.go`** - Main conversion engine that transforms CEL AST to PostgreSQL SQL strings
   - Entry point: `Convert(ast *cel.Ast) (string, error)`
   - Uses visitor pattern to traverse CEL expression tree
   - Handles operators, functions, comprehensions, and type conversions

2. **`comprehensions.go`** - CEL comprehensions support (all, exists, exists_one, filter, map)
   - Converts to PostgreSQL UNNEST() patterns
   - Supports nested comprehensions
   - Works with both schema-based arrays and JSON arrays

3. **`json.go`** - JSON/JSONB field handling
   - Detects JSON columns and applies PostgreSQL path operators (->>, ?)
   - Supports nested JSON field access
   - Handles has() macro for JSON field existence checks

4. **`operators.go`** - Operator conversion logic
   - Maps CEL operators to PostgreSQL equivalents
   - Handles special cases (IS NULL, boolean comparisons, etc.)

5. **`timestamps.go`** - Timestamp and duration handling
   - Converts CEL timestamp operations to PostgreSQL TIMESTAMP operations
   - Handles INTERVAL conversions

5a. **`search_query.go`** - Rules for a dialect that implements `dialect.SearchQueryDialect` (OpenSearch, whose SQL plugin runs WHERE as a search query; conformance SPEC.md "OpenSearch")
   - `!` is pushed down to the leaves (`NOT` is a must_not query): De Morgan, inverse comparison operators, `x != a AND x != b` for a negated `in` (`NOT x = a AND NOT x = b` and `NOT x = v` for a column, whose `x = v` and `NOT x = v` are each other's negation; `!` of any `exists()` fails), `IS NULL`/`IS NOT NULL` swapped, `b = false`
   - Boolean literal comparisons are `x = true` / `NOT x = true`, never `IS TRUE`
   - A boolean literal that is a condition (whole condition, operand of AND/OR/NOT) is `1 = 0` / `1 = 1`: the plugin drops a bare `TRUE`/`FALSE`
   - Only `exists()` is translated, without a subquery: a comparison on a multi-valued field, an OR over a literal list, or `nested(list.field, list) op constant`
   - A conditional and the operands of a comparison or of arithmetic run as a script (`searchValueDepth`): an `exists()` over a list held in a field there is rejected

5b. **`empty_lists.go`** - Folds `x in []` and `all()`/`exists()`/`exists_one()` over `[]` to the boolean literal that is their value before conversion, and `map()`/`filter()` of `[]` to `[]` first (conformance SPEC.md "Empty lists"; PostgreSQL cannot type `ARRAY[]`). A folded `x in []` whose `x` is a JSON value is remembered in `foldedJSONValueIn`, since below the top it is `CASE WHEN x IS NOT NULL THEN FALSE END`. A field of an iteration variable in `[]` is not folded (`writeEmptyListMembership`), so that an `exists()` over objects still reads the field

5c. **`missing_keys.go`** - Conformance SPEC.md "Missing keys and JSON null". The converter tracks whether a condition is at the top (`nextAtTop`/`exprAtTop`, set like `nextIsWhole`: true for the WHERE and a comprehension subquery's WHERE, kept through AND/OR only). Below the top: membership in, and `exists()` over, a list read from a JSON key is guarded `CASE WHEN <list> IS NOT NULL THEN ... END` (membership is not guarded on a dialect implementing `dialect.JSONListMembershipNullPropagator`: MySQL, Spark); `exists()` over JSON objects whose predicate reads a field is `TRUE IN (SELECT p FROM ...)`; `==`/`in` of a dyn JSON value is `CASE WHEN <JSON null> THEN FALSE ELSE ... END` (`dialect.JSONNullTestWriter`). Inside that guard, membership is `COALESCE(<form>, FALSE)` on a dialect implementing `dialect.JSONListMembershipCoalescer` (PostgreSQL, BigQuery, Spark; Spark is then guarded too), since a list holding a null makes it NULL. `exists_one()` over a list of objects whose predicate reads a field is `(SELECT CASE WHEN COUNT(*) = COUNT(p) THEN COUNT(CASE WHEN p THEN 1 END) = 1 END FROM ...)` everywhere, and is guarded below the top as `exists()` is. Everywhere: `all()` over a JSON-key list is guarded, `all()` over objects is `FALSE NOT IN (SELECT p ...)`, and `!=` of a dyn JSON value is `CASE WHEN <JSON null> THEN TRUE ELSE ... END`. On MySQL (`dialect.AnyOfComparisonWriter`) an any-of outside the asserted shapes (FALSE NOT IN at the top, TRUE IN directly under a NOT that is itself at the top: `nextUnderNot`) and outside a guard is `(<form>) = TRUE`: MySQL's semijoin rewrite otherwise selects other rows

5e. **`null_columns.go`** - Conformance SPEC.md "NULL columns", "NULL list columns" and "Comparisons with true and false". A NULL column is CEL's null. `isNullableColumn`: a variable, a field of a row-typed variable that is not JSON, or the iteration variable of a comprehension over a list of scalars. `!=` of such a column and a literal, parameter or column is null-safe wherever it is, `==` below the top (on a `dialect.HigherOrderComprehensionWriter` dialect, Spark, an element, list-valued too, compared with any expression other than null or a boolean literal too: `isHigherOrderElementComparison`; where that expression has a failure test, `CASE WHEN F(e) THEN x <=> e END`, see `null_safe_elements.go`) (`dialect.NullSafeComparisonWriter`: `IS [NOT] DISTINCT FROM`, `<=>`, `IS [NOT]`; on OpenSearch `NOT x = v`, and `x IS NOT NULL AND x = v` in a conditional); `in` a literal list below the top is `CASE WHEN x IS NULL THEN FALSE ELSE ... END` unless `dialect.NullSafeArrayMembershipDialect` (MySQL). A list column (`isListColumn`, a list-typed variable; the guards below also cover a native repeated field of a row-typed variable, `isNativeListField`, and a repeated JSON field, guarded on BigQuery too and for membership unless `dialect.JSONListMembershipNullPropagator`: `guardsListColumn`): `size()` through `dialect.ListLengthWriter` (no COALESCE; Spark `array_size`), `size()` of `map()`/`filter()` `CASE WHEN T(range) THEN <length> END` wherever it is (`writeBuiltListGuarded`, the NULL test of null_lists.go), `size(a + b)` without COALESCE, `all()` guarded everywhere, `exists()`/`exists_one()` below the top (`comprehensionForm.columnGuard`), membership below the top unless `dialect.ListMembershipNullPropagator`; never on `dialect.NonNullListColumnsDialect` (BigQuery). A boolean expression that is not a column compared with a boolean literal is `(e) != TRUE` everywhere and `(e) = TRUE` below the top (`writeBoolLiteralComparison`)

5f. **`null_safe_elements.go`** - Conformance SPEC.md "Comprehensions on Spark", The other operand. On Spark an element compared null-safely with an operand `e` is `CASE WHEN F(e) THEN x <=> e END` (`NOT (x <=> e)` for `!=`), F(e) the failure test: none for a literal, parameter, variable, field of a row-typed variable or element (`hasFailureTest` looks at the node only); `c IS NOT NULL` for a conditional whose branches have none, else `CASE c WHEN TRUE THEN F(a) WHEN FALSE THEN F(b) END`; `e IS NOT NULL` otherwise. `e` is written twice, its parameters bound twice
5h. **`null_lists.go`** - Conformance SPEC.md "NULL lists in a concatenation". The NULL test `T(l)` of a list (`hasListNullTest`, cached by id; `writeListNullTest`): none for a literal; `l IS NOT NULL` for a column, a field, a JSON list or a split (none for a list column on BigQuery); `T(r)` for `map()`/`filter()` of `r`; `T(a) AND T(b)` for `a + b`; per branch for a conditional (`c IS NOT NULL` when no branch has one). PostgreSQL (`dialect.ListConcatNullGuarder`) writes `CASE WHEN T(a) AND T(b) THEN a || b END`, a concatenation directly inside a guarded one taking none (`coveredConcats`); MySQL and DuckDB (`dialect.BuiltListConcatOperandGuarder`) guard a `map()`/`filter()` operand of `+`, or a branch of a conditional that is one, in place (`builtConcatOperands`, written by `writeBuiltConcatOperand`, with MySQL's `COALESCE(..., JSON_ARRAY())`). `l + []` is folded to `l` in `empty_lists.go`. Lists of lists: PostgreSQL `size()` of a column is `COALESCE(ARRAY_LENGTH(x, 1), CARDINALITY(x))`; BigQuery refuses any list of lists (`dialect.NestedListsDialect`, `checkNestedList` in `visit`)
5i. **Suite v0.22.0 forms** - JSON uints are cast to an exact type wherever they are (`dialect.JSONUintDialect`, `writeJSONUint`; uint division `UintDivision`, refused on Spark; SQLite and OpenSearch refuse JSON uints; BigQuery `NUMERIC '...'` literals via `dialect.UintLiteralWriter`). Duration accessors are totals (`dialect.DurationAccessorWriter`; refused where durations are not values). A constant index into a JSON list is a path step (`dialect.JSONListIndexWriter`). A `NOT` operand of a comparison is parenthesised. Spark: `get(L, i)`, `from_utc_timestamp`, the `forall(..., (p) IS NOT NULL)` guard of a `filter()` whose predicate wrote a failure test (`writeHigherOrderFilter`, which writes the filter, then rewrites it guarded; `failureTests` counts tests), and `r IS NOT NULL` for a field of a row element (`rowElementOfField`)
5j. **Suite v0.23.0 forms** - The output length is checked once on the whole SQL (`visitRoot`, `checkOutputLength`, which counts captured text and the bytes of bound string parameters), not on entry to each visit. A `dyn` variable named to `WithJSONVariables` is a JSON list where used as one (`isJSONListVariable`): membership, an index and comprehensions read it with the column in place of the path. An index into a JSON list whose type says nothing of its elements (a dyn variable, a repeated JSON column) is a path step taken as the other side of its comparison says. JSON lists of ints and doubles are typed native arrays for membership and concatenation (`dialect.TypedJSONListWriter`, `jsonListElemType`); an untyped JSON list in a concatenation is refused where lists are native (MySQL `JSON_MERGE_PRESERVE`). An iteration variable hides a JSON variable of its name: `bindIterVar` keeps a stack per name (`outerBindings`) and `inOuterScope` writes a comprehension's range and guard in the scope around it; PostgreSQL names the column of a JSON array source where the alias has the name of an environment variable, `AS page(page)` (`dialect.JSONSourceColumnNamer`, `collectFreeNames`, depth-bounded). DuckDB duration accessors are `epoch_us(d) // N` (exact). Spark `filter()` whose predicate can fail is a single-pass `aggregate(...)` (`dialect.HigherOrderStrictFilterWriter`; list and predicate written once, so nesting grows linearly). MySQL reads a string-list index as text in a concatenation (`dialect.TextListIndexWriter`). PostgreSQL writes `'{}'` for an empty conditional branch (`dialect.EmptyListBranchWriter`) and parenthesises an index into a literal list of lists. OpenSearch refuses membership in a conditional of lists and a comprehension inside another. `checkASTDepth` (`ast_depth.go`) refuses, iteratively, an AST deeper than 4x the depth limit before `cel.AstToCheckedExpr`, whose conversion recurses. `dialect_fixes_v023_test.go` checks deep input, parsed and hand-built 20,000 levels deep, on a 2 MiB stack (`debug.SetMaxStack`; 4x what CI's `-race -coverprofile` build needs).
5k. **Suite v0.24.0 forms** - PostgreSQL names the column of a JSON array source, `AS x(x)`, also where the alias has the name of an enclosing iteration variable (`writeJSONArraySource` runs inside `inOuterScope`, so `iterVars` is the outer meaning) and of any variable named to `WithVariables` (the converter is not given the environment; the runner names every declared variable). A constant index into a JSON list whose element is dyn (`isDynJSONIndex`) is a dyn JSON value and gets the JSON-null test (`dialect.JSONIndexNullTestWriter`; `jsonb_typeof(slots->0) = 'null'`). `all()`, and `exists()`/`exists_one()` below the top, over `map()`/`filter()` of a list with a NULL test are guarded by that test (`comprehensionForm.builtGuard`, `writeListNullGuarded`). Spark strict `filter()` (`dialect.HigherOrderStrictFilterAccumulatorWriter`, preferred over the unchanged `HigherOrderStrictFilterWriter`, which keeps `__result__` and the cast start): the accumulator is `__result__` or the first free `__result_N__` (`strictFilterAccumulator`; `accumulatorNamesIn` caches by id the accumulator-like names an expression references, minus those its own comprehensions bind, so nesting stays linear), and the start is `slice(L, 1, 0)` where the element type is not known (`higherOrderElemTypeDeclared`: dyn lists, repeated JSON columns without `element_type`).
5l. **Suite v0.25.0 forms** - Two values that can be null (`canBeNull`: a dyn JSON value, `isDynJSONValue`, or a nullable column, `isNullableColumn`), one of them a dyn JSON value, compared by `==`/`!=` wherever they are, the top included: `CASE WHEN Na OR Nb THEN Na AND Nb ELSE a = b END` (`NOT (Na AND Nb)` and `!=` for `!=`; `writeTwoNullableComparison`). `Na` (`writeNullTest`) is `c IS NULL` for a column and the JSON-null test for a dyn value, which must be NULL for a missing key: Spark implements `dialect.JSONValueNullTestWriter` (`schema_of_variant(variant_get(...)) = 'VOID'`, as `is_variant_null()` is false for a missing key), the other dialects use their `JSONNullTestWriter`/`JSONIndexNullTestWriter` test. The ELSE uses the plain operators (`converter.plainComparison`, read and cleared by `writeCallBinary`), never `IS DISTINCT FROM`/`<=>`, so a Spark element beside a dyn value takes neither `<=>` nor a failure test. Beside an operand that may fail (`mayFail`: not a literal and not a value that can be null, e.g. `page.title` of a `map<K,V>` variable, arithmetic, a call, an index) the JSON-null branch is `CASE WHEN <JSON null> AND e IS NOT NULL THEN ...` (`writeJSONNullTestedBeside`; `e` written twice). The two-values form is written only where `writesTwoNullableForm`: the dialect implements `dialect.JSONValueNullTestWriter`, or answers true to `dialect.JSONNullTestNullForMissingOf` (asked with the dialect being converted to; the built-ins answer true only for their own concrete type, so a wrapper that embeds one does not inherit it) or, failing that, to `dialect.JSONNullTestNullForMissing` (all built-ins but OpenSearch), else the earlier constant form (a third-party test may be FALSE for a missing key). OpenSearch refuses both. PostgreSQL's `AS x(x)` collision check compares names ASCII case-insensitively (`asciiLower`; `isEnvironmentName` builds `foldedEnvNames` once, `setIterVarBinding` keeps `foldedIterVars` counts); without `WithVariables` only the expression's free names (and the SQL names of their column aliases; with `WithVariables`, those of declared variables too) and enclosing iteration variables are taken, never the names of `WithSchemas` nor unused `WithJSONVariables`. The Spark `filter()` accumulator choice (`strictFilterAccumulator`, `isAccumulatorLikeName`) compares names case-insensitively too, so `__RESULT__` takes `__result__`.
5m. **Suite v0.26.0 forms** - `loop_names.go`: an iteration variable that equals, ignoring ASCII case, a name read inside its comprehension and bound outside it (an outer iteration variable, a variable of the environment or its column alias) is renamed on the AST, before conversion, to the first free `name_N` (free: folds to no `isEnvironmentName` name, no iteration variable of the expression, no earlier generated name; the base is shortened to fit `MaxIdentifierLength()` with its suffix, `generatedLoopName`, and the last suffix of each folded base is kept so siblings stay linear), on every dialect (`renameFoldedLoopVars`, two walks, each node once per walk, depth-bounded; called after `collectFreeNames`). The same walk records, per comprehension id, the operands compared by `==`/`!=` with its iteration variable (`elementComparisons`); `comprehensionFormOf` makes `exists()` below the top, `all()` and `exists_one()` over a list of scalars an any-of (`TRUE IN`/`FALSE NOT IN`/the NULL-preserving count subquery, on Spark the `forall()` guard) where one of them is a dyn JSON value (`comparesElementWithDynValue`). The two-values form and the beside form count in `failureTests`, so a Spark `filter()` over them is the strict `aggregate()`. SQLite and Spark implement `dialect.JSONPathAccessWriter` (one path, `json_extract(x, '$.a.b')`, `get_json_object(x, '$.a.b')`; the SQLite null test is `json_type(x, '$.a.b')`): a nested read takes a JSON string's text as JSON. BigQuery indexes lists with `SAFE_OFFSET`. On a search-query dialect `==`/`!=` of two nullable columns fails (`writeCallBinary`).
5n. **Suite v0.27.0 forms** - `==` of two values whose NULL is CEL's null (`isTwoNullableColumns`: columns, row fields or elements, `isNullableColumn`) is null-safe at the top too (`writeCallBinary`, `writeNullSafeComparison`); a column against a literal or parameter keeps `=` there. On Spark, `predicateMayBeNull` (`higher_order.go`) decides `filter()` (strict `aggregate()`) and the `exists_one()` `forall()` guard: plain only for boolean literals, `==`/`!=` of literals, columns or elements, and `!`/`&&`/`||` of those. Generated loop names use `maxGeneratedNameLength` (`dialect.GeneratedNameLengthLimiter`, MySQL 256; else `MaxIdentifierLength()`, Spark 0), and `visitIdent` skips the field-name length check for them (`generatedLoopNames`).
5o. **Suite v0.28.0 forms** - A CEL loop variable's own name meets the dialect's limit on an alias, not on a column name (SPEC.md "Identifier length"): `loopVariableValidator` (`loop_names.go`) uses `dialect.LoopVariableNameValidator` where the dialect has it (MySQL 256, BigQuery 300) and `ValidateFieldName` otherwise (PostgreSQL 63, so a longer CEL name fails with `ErrInvalidFieldName`; none on SQLite, DuckDB, Spark). It is used by `checkASTDepth` (from `Convert`, `ConvertParameterized` and `AnalyzeQuery`) and by `visitIdent` for an iteration variable; field and column names keep `ValidateFieldName` (MySQL 64). The conformance runner passes an environment's `column_aliases` to `WithColumnAliases` (`aliased` environment).
5p. **Suite v0.29.0 forms** - A loop variable meets the name rules where it is bound (SPEC.md "Limits", "Identifier length"): `checkASTDepth` (`ast_depth.go`) runs `loopVariableValidator` on every comprehension's `IterVar`/`IterVar2` before any SQL is written, so the dialect's alias limit and its reserved words apply even when the body never reads the name and even when the dialect never writes it (OpenSearch's `(1 = 1 OR 1 = 1)` expansion of `exists()` over a literal list). The suite pins `user` (PostgreSQL, Spark) and the alias-limit edges PostgreSQL 63/64, MySQL 256/257, BigQuery 300/301. No code change was needed.
5q. **Suite v0.30.0 forms** - Reserved words (SPEC.md appendix "Reserved words"): each dialect's `reservedSQLKeywords` (`dialect/<name>/validation.go`) is the text of its list in SPEC.md, copied verbatim and read by `identsafe.Words`; a field name or loop variable on it fails with `ErrInvalidFieldName` (ASCII case ignored), and any other word must be accepted. `scripts/sync-conformance.sh` copies `SPEC.md` to `conformance/SPEC.md`, and `conformance/reserved_words_test.go` checks that every dialect's `ReservedKeywords()` equals its list (and the stated count), that `ValidateFieldName` refuses each listed word in any case, and accepts every word on another dialect's list that is not on its own. After a sync that changes the appendix, recopy the lists. Names come first over an empty list (SPEC.md "Empty lists"): `checkASTDepth` checks loop variables before `empty_lists.go` folds, so `[].exists(user, true)` fails on PostgreSQL and Spark; no change was needed. The runner builds the `keywords` environment as `default`.
5r. **Suite v0.31.0 forms** - JSON keys (SPEC.md "Reserved words", JSON keys): a key of a JSON value is data inside a quoted path, so `converter.validateJSONKey` (`json.go`) checks it only as a plain name (`validateJSONKey`, `utils.go`: non-empty, `[a-zA-Z_][a-zA-Z0-9_]*`), with no reserved word and no column limit, unless the dialect implements `dialect.JSONKeyValidator` (OpenSearch: `ValidateJSONKey` is its `validateFieldName`, since it writes a key bare). It applies to a field of a JSON operand in `visitSelect` (`shouldUseJSONPath`, has() included), each inner key of a path (`buildJSONPathInternal`, `buildJSONPath`'s `jsonPathSteps`, `visitNestedJSONHas`) and a map-index key of a JSON variable (`visitCallMapIndex`, `jsonTextAccessPath`); a map-index key written bare (`m.key`, not a JSON variable) takes `ValidateFieldName`. `extractFieldName` no longer validates. Column-name limits (SPEC.md "Limits", Column names): `ValidateFieldName` is PostgreSQL 63, MySQL 64, BigQuery 300, OpenSearch 50,000, none on SQLite/DuckDB/Spark, checked on the SQL name written: `visitIdent` validates a variable's column alias where it has one, not its CEL name. Loop variables keep the alias limits (5o); OpenSearch's `ValidateLoopVariableName` has no length limit. The runner builds the `long-names` environment as `default`.
5s. **Suite v0.32.0 forms** - Key chains (SPEC.md "JSON key chains"): `key_chains.go`'s `rewriteKeyChains` runs on the checked expression before `foldEmptyLists` and rewrites, in place, every string-literal index on a JSON value (a `WithJSONVariables` variable not hidden by a comprehension's name, or a schema JSON column `table.col`, and each step below them) into the field selection of that name, keeping the node id; where the operand is dyn it also sets the node's type to dyn, as the checker types a field of a dyn (it types `tree["a"]` from its use, e.g. a map of strings or bytes). Every later pass and the visitor then see only the field chain, so a key chain gives exactly the field chain's SQL in every context, through the one path builder. Keys read by index are checked with `converter.validateJSONKey` there (a non-plain key fails with `ErrInvalidFieldName` at any step). A non-negative constant list index that more steps follow is a step of the chain (v0.33.0, below); any other numeric index ends the JSON part of a chain. The same walk applies the depth limit to the steps of every Select/const-index chain (SPEC.md "Limits", Steps of a chain): AST depth, root 1, each child one deeper; a chain fails with `ErrMaxDepthExceeded` as soon as a node passes `maxDepth`, since the path builders write a chain without visiting each step. It collects a chain once (iteratively) and records its JSON selections in `converter.jsonValues`, which `shouldUseJSONPath` and `hasJSONFieldInChain` read first instead of rescanning the chain.
5t. **Suite v0.33.0 forms** (SPEC.md "JSON key chains"). *Loop elements*: `rewriteKeyChains` binds each comprehension's iteration variable with `bindIterVar`, as the visitor does, after walking the range, so a chain from an iteration variable over JSON objects (`isJSONVariable` via `jsonIterVars`) is rewritten like one from a JSON column; other bound names only hide. *After a list index*: the walk marks a list index step that more steps follow (`converter.jsonIndexSteps`, `isJSONPathIndex`; also in `jsonValues`, typed dyn) and keeps the chain JSON; `jsonPathSteps`, `jsonArrayPathSteps`, `jsonHasPathSteps`, `jsonRootIsPlainJSON` and `jsonValueIsJSONB` walk through it, and it becomes a `dialect.JSONPathIndex` segment (`"[0]"`) in the path handed to the dialect (`jsonIndexPathSteps`; unsupported without `dialect.JSONListIndexWriter`, i.e. OpenSearch). Every built-in dialect's path loops handle that segment (`dialect.WriteJSONPathString`, PostgreSQL/DuckDB `writeJSONStep`: `->0`; `jsonb_extract_path(..., '0', ...)`). Safety: `dialect.JSONPathIndexOf` accepts only the exact text `JSONPathIndex` writes, and an index step is always written from its number (`FormatUint`), never from the segment; the converter validates keys by AST (`validateJSONPathKeys` walks the chain beside the path), never by skipping segments that look like an index; a writer with no escape for a key (Spark's backquoted `from_json` names) refuses non-plain keys with `dialect.ErrInvalidJSONPathKey` (`IsJSONPathKey`). Constant list indexes go through `constListIndex` (int, uint, integral double; a uint above `MaxInt64` or a fraction is `ErrInvalidArguments`), never `GetInt64Value()`, which is 0 for a uint or double constant; `jsonIndexValue` keeps a chain's index as uint64. `json_path_safety_test.go` probes every dialect writer with injection keys. PostgreSQL and BigQuery implement `JSONPathAccessWriter` so a chain is written from one path (BigQuery nests `JSON_QUERY` per key unless the path holds an index, then one path). *`has()` where CEL fails*: `visitHasFunction` gets `top` from `visitSelect`; away from the top `writeJSONHasGuarded` writes `CASE WHEN <parent is an object> THEN <has form> END` through `dialect.JSONObjectTestWriter` (parent = column for one key), and `notOperandIsCase`/`isGuardedJSONHas` parenthesize it under `NOT`. Spark's `WriteJSONExtractPath` writes `map_contains_key(from_json(root, 'STRUCT<`a`: ...MAP<STRING, STRING>>').`a`, 'b')` (ARRAY/`get(…, i)` for an index) and takes no guard.
5u. **Suite v0.34.0 forms** (SPEC.md "JSON key chains", "JSON lists", "Computed list indexes", "`has()` on BigQuery and Spark"). *`has()` in an expression* is the guarded `CASE ... END` with no parentheses of its own (`CASE ... END IS FALSE`, `= ANY(...)`). *On a loop element* (`jsonLoopElementRoot`: the root of the chain is a JSON iteration variable) `writeJSONHasGuarded` first tests the element through `dialect.JSONLoopElementTestWriter`: SQLite `r.type = 'object'`, Spark refuses (its elements are `ARRAY<STRING>` text). *`in` over a dyn or map JSON value* (`jsonDynMembershipKind`, `writeJSONDynMembership` in `missing_keys.go`, hooked in `writeCallBinary` before the list-column guards) is a CASE on the JSON type through `dialect.JSONDynMembershipWriter` (array: elements; object: keys; else NULL), COALESCEd away from the top on PostgreSQL, BigQuery and Spark; Spark's map-key form is a call (`dialect.JSONMapKeyMembershipCall`), so `NOT` takes no parentheses of its own, and it refuses a path ending at a list index. *List index steps*: `rewriteKeyChains` marks every index into JSON, the outermost too, in `jsonIndexSteps`; a constant out of `0..2^31-1`, negative or a fraction goes in `jsonNothingSteps` (`isNothingIndexKey`) and a non-constant int/uint/double/dyn index in `jsonComputedSteps` (`isComputedListIndex`; its index expression is walked too). `jsonIndexPathSteps` never writes a segment for either. A read through a nothing step (`chainReadsNothing`) is `NULL`, its null test `dialect.JSONNullTestOfWriter`/`JSONValueNullTestOfWriter` of `NULL` (`computed_index.go`). A computed step is written by `dialect.JSONComputedIndexWriter` (`writeJSONComputedRead`, forms text, null test, has, guarded has), K from `WriteJSONIntIndex` (int/uint: bounded) or `WriteJSONNumberIndex` (a JSON number: type test, integral, bounded, cast); only plain keys may stand beside it (`dialect.CheckJSONComputedIndexPath`). *Trailing index guard*: PostgreSQL jsonb (`jsonbGuardedLists`, `writeJSONBGuarded`; `dialect.JSONListIndexTypedWriter`, `JSONPathAccessTypedWriter`) and MySQL (`writeElementGuarded`) read an index that is last, or followed by an index, only where its list is an array. Spark writes `from_json`'s `columnNameOfCorruptRecord` option where the first key is `_corrupt_record`. *Review fixes*: a value sought that names a column of `json_each` (`mayNameJSONEachColumn`, by identifiers and their column aliases) is written outside the subquery on SQLite and DuckDB (`dialect.JSONOuterMembershipWriter`, and `outerKey` of the dyn membership writers); a compound value sought is parenthesized; `v in r` counts as a use of `r` as JSON (`usesFieldsOf`), and on the loop element itself goes through `dialect.JSONLoopElementMembershipWriter` (SQLite `r.type`, Spark refuses); an int read from JSON as a computed index goes through `WriteJSONNumberIndex`; a computed-index `has()` on a loop element takes `WriteJSONLoopElementObjectTest` first. `key_chains_v034_test.go` holds the regression checks (index/field forms, keys shaped like steps, depth, cancellation, scopes, linear time).
5g. **`division.go`** - Conformance SPEC.md "Integer division" and "JSON numbers". `/` and `%` of two ints: `dialect.IntegerDivisionDialect` (MySQL `DIV`, DuckDB `//`, Spark `div`, BigQuery `DIV(a, b)`; others `/`), `dialect.ModuloOperatorDialect` (OpenSearch and SQLite `%`; others `MOD(a, b)`). A literal 0 divisor is `ErrInvalidArguments`; any other non-literal divisor `NULLIF(d, 0)`. `jsonIntCast` is set inside an operand of int `/`/`%` and the argument of `timestamp(n)` (`writeTimestampSeconds`) and cleared by any non-arithmetic call: a JSON int there is `CAST(x AS <int type>)` (a uint `<uint type>`; `writeJSONInt`; OpenSearch keeps the numeric form). Infix operands go through `visitOperand`, so a multi-term accessor is grouped. On `dialect.IntegerDivisionOperandCaster` (PostgreSQL accessors, numeric `EXTRACT`) `intDivisionOperand` is set inside the operands of int `/`, and such a call there is `CAST(... AS <int type>)` (`writeIntegerCastCall`). Both flags pass through a conditional to its branches, not its condition (`writeConditional`, `writeConditionalBranch`)
5d. **Conditionals** (`visitCallConditional` in `cel2sql.go`) - Conformance SPEC.md "Conditionals". `c ? a : b` is `CASE c WHEN TRUE THEN a WHEN FALSE THEN b END` on every dialect, so a NULL `c` (where CEL fails) gives NULL rather than the `ELSE`. `c` is a condition below the top and not whole: a dyn JSON `==` is JSON-null tested, DuckDB parenthesizes a JSON access in it, and MySQL compares an any-of with `TRUE`

6. **`pg/provider.go`** - PostgreSQL type provider for CEL type system
   - Maps PostgreSQL types to CEL types
   - Supports dynamic schema loading from live databases via `LoadTableSchema`
   - Handles composite types and arrays

7. **`mysql/provider.go`** - MySQL type provider
   - Maps MySQL types to CEL types
   - `LoadTableSchema` uses `information_schema.columns` with `table_schema = DATABASE()`
   - Accepts `*sql.DB` (caller owns connection)

8. **`sqlite/provider.go`** - SQLite type provider
   - Maps SQLite type affinity to CEL types
   - `LoadTableSchema` uses `PRAGMA table_info` with table name validation
   - Accepts `*sql.DB` (caller owns connection)

9. **`duckdb/provider.go`** - DuckDB type provider
   - Maps DuckDB types to CEL types, detects array types from `[]` suffix
   - `LoadTableSchema` uses `information_schema.columns`
   - Accepts `*sql.DB` (works with any DuckDB driver)

10. **`bigquery/provider.go`** - BigQuery type provider
    - Maps BigQuery types to CEL types
    - `LoadTableSchema` uses BigQuery client API (`Table.Metadata`)
    - Handles nested RECORD types recursively
    - Accepts `*bigquery.Client` + dataset ID

11. **`spark/provider.go`** - Apache Spark SQL type provider
    - Maps Spark types (incl. `array<T>` and `struct<...>`) to CEL types
    - `LoadTableSchema` uses `DESCRIBE TABLE` (table name validated against an identifier regex)
    - Accepts `*sql.DB` (caller owns connection); works with any database/sql driver such as gohive
    - Skips trailing partition-info rows from `DESCRIBE TABLE` output

12. **`opensearch/provider.go`** - OpenSearch type provider
    - Maps OpenSearch mapping types (keyword/text/ip → string, long/integer → int, date → timestamp, …) to CEL types
    - `object` fields become nested schemas addressed by dot path; `nested` fields become lists of nested schemas
    - `LoadTableSchema` uses `GET /<index>/_mapping` via `*opensearchapi.Client` (index name validated against OpenSearch naming rules)
    - Accepts `*opensearchapi.Client` (caller owns client); `parseMapping` is a pure function over the mapping JSON

13. **`sqltypes/types.go`** - Custom SQL type definitions for CEL (DATE, TIME, DATETIME, INTERVAL)

### Type System Integration

The library uses CEL's protobuf-based type system (`exprpb.Type`, `exprpb.Expr`). PostgreSQL types are mapped to CEL types through `pg.TypeProvider`:

**Text and String Types:**
- `text`, `varchar`, `char`, `character varying`, `character` → `decls.String`
- `xml` → `decls.String`
- `inet`, `cidr` → `decls.String` (network addresses)
- `macaddr`, `macaddr8` → `decls.String` (MAC addresses)
- `tsvector`, `tsquery` → `decls.String` (full-text search)

**Numeric Types:**
- `bigint`, `integer`, `int`, `int4`, `int8`, `smallint`, `int2` → `decls.Int`
- `double precision`, `real`, `float4`, `float8`, `numeric`, `decimal` → `decls.Double`
- `money` → `decls.Double`

**Boolean and Binary:**
- `boolean`, `bool` → `decls.Bool`
- `bytea` → `decls.Bytes`
- `uuid` → `decls.Bytes`

**Temporal Types:**
- `timestamp`, `timestamptz`, `timestamp with time zone`, `timestamp without time zone` → `decls.Timestamp`
- `date` → `sqltypes.Date`
- `time`, `timetz`, `time with time zone`, `time without time zone` → `sqltypes.Time`

**Structured Types:**
- `json`, `jsonb` → `decls.Dyn` (with automatic JSON path support)
- Arrays: Set `Repeated: true` in schema
- Multi-dimensional arrays: Set `Repeated: true` and `Dimensions: N` in schema
- Composite types: Use nested `Schema` fields

**Unsupported Types:**
Unknown PostgreSQL types (e.g., `point`, `polygon`, `box`, custom enums) will cause `FindStructFieldType()` to return `found=false`. This prevents silent type mismatches. Add explicit support for custom types or use composite type definitions.

### Multi-Dimensional Array Support

cel2sql supports PostgreSQL multi-dimensional arrays (1D, 2D, 3D, 4D+) with automatic dimension detection.

**Dimension Detection:**
- Automatically detects dimensions from PostgreSQL type strings via `detectArrayDimensions()`
- Supports bracket notation: `integer[]` (1D), `integer[][]` (2D), `integer[][][]` (3D)
- Supports underscore notation: `_int4` (1D), `_int4[]` (2D), `_int4[][]` (3D)
- Correctly combines both notations (e.g., `_int4[]` = 2D: 1 from underscore + 1 from bracket)

**Schema Definition:**
```go
schema := pg.NewSchema([]pg.FieldSchema{
    {Name: "tags", Type: "text", Repeated: true, Dimensions: 1},      // 1D: text[]
    {Name: "matrix", Type: "integer", Repeated: true, Dimensions: 2},  // 2D: integer[][]
    {Name: "cube", Type: "float", Repeated: true, Dimensions: 3},      // 3D: float[][][]
})
```

**SQL Generation:**
- `size()` function automatically uses correct dimension in `ARRAY_LENGTH(field, dimension)`
- Example: `size(matrix)` where `matrix integer[][]` → `COALESCE(ARRAY_LENGTH(matrix, 2), 0)`
- Dimension lookup uses CEL typeMap for accurate type resolution in `getArrayDimension()`
- `size()` of a `split()` goes through the optional `dialect.SplitLengthWriter` instead (no `COALESCE`, so NULL for a NULL string; `CARDINALITY` on PostgreSQL, `array_length` on DuckDB, `array_size` on Spark); BigQuery has no implementation and keeps `ARRAY_LENGTH` (conformance SPEC.md "Splitting a string")
- `split(d, n)` takes an integer-literal limit only (never bound; a non-literal limit is `ErrUnsupportedOperation`): n < 0 is `WriteSplit`, n = 0 and 1 are written by the converter as `CASE WHEN s IS NOT NULL THEN <empty list | [s]> END` (rejected where `WriteSplit` errors), and n >= 2 is `WriteSplitWithLimit`, a `CASE` that keeps the rest of the string in the last piece (Spark: `split(s, d, n)`). An index puts an operand whose SQL starts with `CASE ` in parentheses
- On a dialect that implements the optional `dialect.SplitDelimiterQuoter` (Spark, whose `split` reads a Java regex), a string-literal delimiter is written (or bound) quoted, `'\\.'`, and any other delimiter is `ErrUnsupportedDialectFeature` where the delimiter is written (no limit, or a limit of 2 or more)
- `timestamp(s)` of a string literal goes through the optional `dialect.TimestampLiteralWriter` (MySQL: `DATETIME(6)` for a fraction that is not all zeros; SQLite: `strftime('%Y-%m-%d %H:%M:%f', s)` for 1-3 digits, unsupported for 4-6; `dialect/internal/tsfrac` counts the digits); `timestamp(ts)` of a timestamp is `ts` alone on every dialect (in parentheses if it is an operator); `timestamp(n)` of an int goes through the optional `dialect.TimestampFromSecondsWriter` (PostgreSQL/DuckDB `to_timestamp(n)`, MySQL `TIMESTAMP '1970-01-01 00:00:00' + INTERVAL n SECOND`, OpenSearch `FROM_UNIXTIME(n)`, SQLite `datetime(n, 'unixepoch')`, BigQuery `TIMESTAMP_SECONDS(n)`; Spark keeps `CAST(n AS TIMESTAMP)`; in a SQLite timestamp comparison `TimestampOperand.UnixSeconds` gives `julianday(n, 'unixepoch', moves...)`) (conformance SPEC.md "Timestamps from numbers"); any other `timestamp(x)` is `WriteTimestampCast` (MySQL: `CAST(x AS DATETIME(6))`) (conformance SPEC.md "Timestamp literals")
- A comparison (`==`, `!=`, `<`, `<=`, `>`, `>=`) of two timestamps writes each operand through the optional `dialect.TimestampComparisonWriter` where a dialect implements it (SQLite: `julianday(x)`, a literal `julianday('...Z')` as written, `timestamp(x)` of any other non-timestamp value (a string column, a dyn JSON field) `julianday(x)`, `timestamp(ts)` of a timestamp the operand of `ts`, `x ± d` as `julianday(x, m1, m2, ...)`); `writeCallBinary` marks the operand ids and `visit` routes them; `writeTimestampComparisonOperand` steps through moves and identity casts `timestamp(ts)` top down, counting each step toward the depth limit (`checkLimits`), and writes what is left with `visitKind`, not `visit`, so no node is counted twice (conformance SPEC.md "Timestamp comparisons on SQLite"). Outside a comparison the `datetime()`/`strftime()` forms remain
- A duration under a second: PostgreSQL `INTERVAL '100 MILLISECOND'`, MySQL `INTERVAL 100000 MICROSECOND`, SQLite `'+0.1 seconds'`, OpenSearch `MICROSECOND`, DuckDB/BigQuery/Spark `INTERVAL 100 MILLISECOND` (conformance SPEC.md "Durations"). A duration that is not a whole number of microseconds is `ErrUnsupportedDialectFeature` everywhere, and on a dialect implementing the optional `dialect.DurationPrecisionDialect` one not a whole number of its unit (SQLite: milliseconds) (`callDuration`; SPEC.md "Durations finer than a dialect keeps"). On a dialect implementing the optional `dialect.DurationValuesDialect` with `DurationsAreValues() == false` (MySQL, SQLite, OpenSearch) a comparison of two durations, a duration in a list and timestamp − timestamp are `ErrUnsupportedDialectFeature` (`checkDurationValue`; SPEC.md "Durations outside timestamp arithmetic"); PostgreSQL/DuckDB/BigQuery/Spark compare intervals. A timestamp moved by a sum or difference of durations is moved by each in turn with its sign (`durationMoves`, `writeTimestampMoves`; nested `TIMESTAMP_SUB`/`DATE_SUB`, several `julianday()` modifiers); a move by a conditional duration goes through the optional `dialect.TimestampIntervalValueWriter` (BigQuery `ts + (CASE ...)`, MySQL refuses). Outside a comparison SQLite writes every move of a CEL timestamp as `strftime('%Y-%m-%d %H:%M:%f', x, m)`, nested one call per move (never `datetime(x, m)`); `sql-datetime` date/time/datetime keep `date()`/`time()`/`datetime()`
- A DATE/TIME/DATETIME/timestamp ± `interval(n, UNIT)` goes through the optional `dialect.IntervalArithmeticWriter` where a dialect implements it (SQLite: `date()`/`time()`/`datetime()` with the modifier, negated for `-`); search-query dialects (OpenSearch) use `DATE_ADD`/`DATE_SUB` through `WriteTimestampArithmetic` (conformance SPEC.md "Intervals")

**Backward Compatibility:**
- Arrays without schema information default to dimension 1
- Explicit `Dimensions: 0` defaults to dimension 1
- Existing code continues to work without changes

**Implementation Details:**
- `pg/provider.go`: Contains `detectArrayDimensions()` and dimension detection logic
- `cel2sql.go`: Contains `getArrayDimension()` that uses CEL typeMap for lookup
- `LoadTableSchema()`: Queries `udt_name` column to detect dimensions from database

### JSON/JSONB Support

CEL field access on JSON/JSONB columns automatically converts to PostgreSQL JSON path operations:
- `usr.preferences.theme` → `usr.preferences->>'theme'`
- `has(usr.preferences.theme)` → `usr.preferences ? 'theme'`
- Works with nested paths: `usr.profile.settings.key` → `usr.profile->'settings'->>'key'`

Detection happens in `shouldUseJSONPath()` and `visitSelect()` functions in `json.go`.

### CEL Comprehensions Support

Full support for CEL comprehensions converted to PostgreSQL UNNEST patterns:
- `list.all(x, x > 0)` → `NOT EXISTS (SELECT 1 FROM UNNEST(list) AS x WHERE NOT (x > 0))`
- `list.exists(x, condition)` → `EXISTS (SELECT 1 FROM UNNEST(list) AS x WHERE condition)`
- `list.filter(x, condition)` → `ARRAY(SELECT x FROM UNNEST(list) AS x WHERE condition)`
- `list.map(x, transform)` → `ARRAY(SELECT transform FROM UNNEST(list) AS x)`
- Supports nested comprehensions and both schema arrays and JSON arrays

Pattern recognition and conversion logic is in `comprehensions.go`.

On a dialect implementing the optional `dialect.HigherOrderComprehensionWriter` (Spark) the converter does not write subqueries: `higher_order.go` writes `exists(L, x -> p)`, `forall(L, x -> p)`, `filter()`, `transform()` (a map with a filter is `transform(filter(...))`) and `exists_one()` as `ListLengthWriter` of `filter()` `= 1`. `L` is the list as membership reads it (a JSON list through `WriteJSONArrayAsList`, `from_json(x, 'ARRAY<STRING>')`). exists()/forall() take no list guard and no any-of form; the predicate of exists() is at the top only where the exists() is, forall()'s never, filter()'s always. exists_one() takes no list guard (`array_size()` of `filter()` of a NULL array is NULL), and over objects whose predicate reads a field is `CASE WHEN forall(L, x -> (p) IS NOT NULL) THEN array_size(filter(L, x -> p)) = 1 END`. Every list length on Spark is `array_size(...)` (a column, a JSON list, a split, a built list; `size()` is -1 for a NULL array without ANSI mode). Every exists_one() takes parentheses under NOT (conformance SPEC.md "Comprehensions on Spark")

### Regex Pattern Matching (v2.8.0+)

Supports CEL `matches()` function with automatic RE2 to POSIX regex conversion:
- `field.matches(r"pattern")` → `field ~ 'pattern'`
- `field.matches(r"(?i)pattern")` → `field ~* 'pattern'` (case-insensitive, `(?i)` stripped from pattern)
- `field.matches(r"(?:abc)")` → `field ~ '(?:abc)'` (a pattern reaches the engine as written; conformance SPEC.md "Rewriting regular expressions")

**Automatic Conversions:**
- Case-insensitive flag `(?i)` → Uses `~*` operator, flag stripped from pattern
- Non-capturing groups `(?:...)` → passed unchanged on every dialect (PostgreSQL's ARE, MySQL's ICU, RE2 and Java read them)
- PostgreSQL only (`rewriteClassEscapes` in `dialect/postgres/regex.go`): `\d` → `[[:digit:]]`, `\w` → `[[:alnum:]_]`, `\s` → `[[:space:]]` and their negations, `\b` → `\y`, `\B` → `\Y` (zero-width); an escape, a bracket expression (`[\d-]`, `[]x]`, `[[:alpha:]]`) and `\Q...\E` are copied as they stand
- The `?` of `(?:` and `(?i)` is not a quantifier for the nested-quantifier check (`regexsafe`): `(?:ab)+` converts, `(?:a+)+` is refused

**Unsupported RE2 Features (will return errors):**
- Lookahead assertions: `(?=...)`, `(?!...)`
- Lookbehind assertions: `(?<=...)`, `(?<!...)`
- Named capture groups: `(?P<name>...)`
- Inline flags other than `(?i)`: `(?m)`, `(?s)`, `(?-i)`, etc.
- On MySQL, Spark and OpenSearch (`regexsafe.SetsNested`): a `[` inside a bracket expression (POSIX classes included) or `&&`, which ICU and Java read as a nested class and an intersection; `\[` is fine (conformance SPEC.md "Regular expression safety", rule 8)

These validations prevent PostgreSQL syntax errors and ensure predictable behavior.

## Code Quality Requirements

### Pre-commit Checklist
1. Run `make fmt` - Format code
2. Run `make lint` - Must pass without errors (golangci-lint)
3. Run `make test` - All tests must pass
4. Common lint fixes:
   - Use `errors.New()` instead of `fmt.Errorf()` for static error messages
   - Rename unused parameters to `_`
   - Add comments for exported constants and types
   - Include package comments for main packages

### Testing Guidelines
- Use the dialect-specific schema/provider for each dialect's tests
- Use `pg.NewTypeProvider()` for PostgreSQL, `mysql.NewTypeProvider()` for MySQL, `spark.NewTypeProvider()` for Spark, `opensearch.NewTypeProvider()` for OpenSearch, etc.
- Include tests for nested types, arrays, and JSON fields
- Verify SQL output matches the target dialect's syntax
- Use testcontainers for integration tests (PostgreSQL, MySQL, BigQuery)
- Use in-memory databases for SQLite integration tests (no Docker needed)
- DuckDB integration tests require CGO; use unit tests for type mapping validation
- OpenSearch integration test (`opensearch_integration_test.go`) runs generated SQL through `_plugins/_sql` on a testcontainers OpenSearch node; it skips when no container runtime is reachable
- Provider tests live in `{dialect}/provider_test.go`

### Performance Benchmarks

cel2sql includes comprehensive benchmarks to track performance and detect regressions. Benchmarks are automatically run as part of the CI/CD pipeline.

#### Running Benchmarks Locally

```bash
# Run all benchmarks
make bench

# Run benchmarks and save output for comparison
make bench-compare

# Run specific benchmark
go test -bench=BenchmarkConvertSimple -benchmem ./...

# Run benchmarks with custom duration
go test -bench=. -benchmem -benchtime=5s ./...
```

#### Benchmark Categories

The benchmark suite covers all major conversion features:

**Simple Operations** (`BenchmarkConvertSimple`)
- Field comparisons (equality, greater than, less than)
- String operations (equality checks)
- Boolean checks

**Operators** (`BenchmarkConvertOperators`)
- Logical operators (AND, OR)
- Arithmetic operators (+, -, *, /, %)
- String concatenation
- Complex nested expressions

**Comprehensions** (`BenchmarkConvertComprehensions`)
- `all()` - Universal quantification
- `exists()` - Existential quantification
- `exists_one()` - Unique existence
- `filter()` - Array filtering
- `map()` - Array transformation

**JSON/JSONB** (`BenchmarkConvertJSONPath`)
- Simple and nested JSON field access
- JSON field existence checks (`has()`)
- JSON field comparisons
- Complex JSON expressions

**Regex** (`BenchmarkConvertRegex`)
- Simple patterns
- Case-insensitive patterns
- Character classes (\\d, \\w, \\s)
- Word boundaries (\\b)

**Complex Expressions** (`BenchmarkConvertDeeplyNested`, `BenchmarkConvertLargeExpression`)
- Deeply nested AND/OR chains
- Nested parentheses
- Ternary operators
- Large expressions with many conditions

**Timestamps** (`BenchmarkConvertTimestamps`)
- Timestamp comparisons
- Date/time function calls
- DateTime operations

**String Operations** (`BenchmarkConvertStringOperations`)
- startsWith, endsWith, contains
- String concatenation
- Multiple string operations combined

**Query Analysis** (`BenchmarkAnalyzeQuery`)
- Index recommendation generation
- Pattern detection for optimization

**Options** (`BenchmarkConvertWithOptions`)
- Various conversion option combinations
- Schema usage overhead
- Max depth and output length limits

#### Benchmark Output

Benchmarks report:
- **Iterations**: Number of times the operation was executed
- **ns/op**: Nanoseconds per operation (lower is better)
- **B/op**: Bytes allocated per operation (lower is better)
- **allocs/op**: Number of allocations per operation (lower is better)

Example output:
```
BenchmarkConvertSimple/equality-12     1412060    848.7 ns/op    1593 B/op    25 allocs/op
BenchmarkConvertOperators/logical_and-12   943438    1255 ns/op    2154 B/op    36 allocs/op
```

#### CI/CD Integration

Benchmarks run automatically on every PR and push to main:
- Runs on Go 1.24.x
- Stores benchmark results in gh-pages branch for historical tracking
- Comments on PRs when performance changes >150%
- Generates visual charts at https://spandigital.github.io/cel2sql/dev/bench/
- Provides summary of all benchmark results

#### Comparing Benchmark Results

To compare benchmarks between two runs:

```bash
# Run benchmarks and save baseline
make bench-compare  # Saves to bench-new.txt

# Make changes to code

# Run benchmarks again and compare
mv bench-new.txt bench-old.txt
make bench-compare

# Install benchstat for detailed comparison (optional)
go install golang.org/x/perf/cmd/benchstat@latest
benchstat bench-old.txt bench-new.txt
```

#### When to Run Benchmarks

- Before and after performance optimizations
- When modifying core conversion logic
- When adding new features that may impact performance
- To validate that changes don't cause regressions

## Common Patterns

### Creating Type Providers (Pre-defined Schemas)

All dialects support pre-defined schemas via `NewTypeProvider`:

```go
// PostgreSQL
schema := pg.NewSchema([]pg.FieldSchema{
    {Name: "field_name", Type: "text", Repeated: false},
    {Name: "array_field", Type: "text", Repeated: true},
    {Name: "json_field", Type: "jsonb", Repeated: false},
    {Name: "composite_field", Type: "composite", Schema: []pg.FieldSchema{...}},
})
provider := pg.NewTypeProvider(map[string]pg.Schema{"TableName": schema})

// MySQL (same schema types, dialect-specific type names)
schema := mysql.NewSchema([]mysql.FieldSchema{
    {Name: "name", Type: "varchar"},
    {Name: "metadata", Type: "json", IsJSON: true},
})
provider := mysql.NewTypeProvider(map[string]mysql.Schema{"TableName": schema})

// SQLite, DuckDB, BigQuery follow the same pattern with their own type names

// Spark SQL (struct/array/map nesting via type names)
schema := spark.NewSchema([]spark.FieldSchema{
    {Name: "id", Type: "bigint"},
    {Name: "tags", Type: "string", Repeated: true, ElementType: "string"},
})
provider := spark.NewTypeProvider(map[string]spark.Schema{"TableName": schema})

// OpenSearch (object → nested Schema, nested → Repeated + Schema)
schema := opensearch.NewSchema([]opensearch.FieldSchema{
    {Name: "name", Type: "keyword"},
    {Name: "dims", Type: "object", Schema: []opensearch.FieldSchema{{Name: "width", Type: "double"}}},
    {Name: "variants", Type: "nested", Repeated: true, Schema: []opensearch.FieldSchema{{Name: "sku", Type: "keyword"}}},
})
provider := opensearch.NewTypeProvider(map[string]opensearch.Schema{"products": schema})
```

### Dynamic Schema Loading

All dialects support runtime schema introspection from live databases via `LoadTableSchema`:

```go
// PostgreSQL — accepts connection string, manages its own pool
provider, err := pg.NewTypeProviderWithConnection(ctx, connectionString)
if err != nil {
    return err
}
defer provider.Close()
err = provider.LoadTableSchema(ctx, "tableName")

// MySQL — accepts *sql.DB, caller owns connection
db, _ := sql.Open("mysql", "user:pass@tcp(host:3306)/db?parseTime=true")
provider, err := mysql.NewTypeProviderWithConnection(ctx, db)
err = provider.LoadTableSchema(ctx, "tableName")

// SQLite — accepts *sql.DB, uses PRAGMA table_info (validates table name)
db, _ := sql.Open("sqlite", "mydb.sqlite")
provider, err := sqlite.NewTypeProviderWithConnection(ctx, db)
err = provider.LoadTableSchema(ctx, "tableName")

// DuckDB — accepts *sql.DB, works with any DuckDB driver
db, _ := sql.Open("duckdb", "mydb.duckdb")
provider, err := duckdb.NewTypeProviderWithConnection(ctx, db)
err = provider.LoadTableSchema(ctx, "tableName")

// BigQuery — accepts *bigquery.Client + dataset ID
client, _ := bigquery.NewClient(ctx, "project-id")
provider, err := bqprovider.NewTypeProviderWithClient(ctx, client, "dataset_id")
err = provider.LoadTableSchema(ctx, "tableName")

// Spark SQL — accepts *sql.DB, uses DESCRIBE TABLE (validates table name)
// Works with any database/sql driver, e.g. github.com/beltran/gohive for Hive/Spark Thrift.
db, _ := sql.Open("hive", "user@host:10000/default")
provider, err := spark.NewTypeProviderWithConnection(ctx, db)
err = provider.LoadTableSchema(ctx, "catalog.schema.tablename")

// OpenSearch — accepts *opensearchapi.Client, uses GET /<index>/_mapping (validates index name)
client, _ := opensearchapi.NewClient(opensearchapi.Config{Client: opensearch.Config{Addresses: []string{"http://localhost:9200"}}})
provider, err := osprovider.NewTypeProviderWithClient(ctx, client)
err = provider.LoadTableSchema(ctx, "products")
```

**Key differences per dialect:**
- **PostgreSQL**: `NewTypeProviderWithConnection(ctx, connString)` — owns its pgxpool, `Close()` releases it
- **MySQL/SQLite/DuckDB/Spark**: `NewTypeProviderWithConnection(ctx, *sql.DB)` — caller owns DB, `Close()` is no-op
- **BigQuery**: `NewTypeProviderWithClient(ctx, *bigquery.Client, datasetID)` — caller owns client, `Close()` is no-op
- **OpenSearch**: `NewTypeProviderWithClient(ctx, *opensearchapi.Client)` — caller owns client, `Close()` is no-op; index name validated against OpenSearch naming rules
- **SQLite/Spark**: Table name validated via regex (Spark allows dots for `catalog.schema.table`) since `PRAGMA`/`DESCRIBE TABLE` don't accept parameterized queries

### CEL Environment Setup
```go
env, err := cel.NewEnv(
    cel.CustomTypeProvider(provider),
    cel.Variable("table", cel.ObjectType("TableName")),
)
```

### Converting CEL to SQL
```go
ast, issues := env.Compile(`table.field == "value" && table.age > 30`)
if issues != nil && issues.Err() != nil {
    return issues.Err()
}

sqlCondition, err := cel2sql.Convert(ast)
// Returns: table.field = 'value' AND table.age > 30
```

### Flat JSONB Variables with WithJSONVariables

Declare CEL variables that map to flat JSONB columns. Both `tags.color` and
`tags["color"]` produce JSONB text-extraction operators instead of plain dot notation.

```go
result, err := cel2sql.ConvertParameterized(ast,
    cel2sql.WithJSONVariables("tags", "metadata"))
// CEL: tags.color == "blue" && metadata.source == "api"
// SQL: tags->>'color' = $1 AND metadata->>'source' = $2
```

Without `WithJSONVariables`, JSONB detection still works through the existing
`table.jsonColumn.key` pattern when schemas are provided.

### Column Aliasing with WithColumnAliases

Map CEL variable names to different SQL column names — useful when DB columns
use prefixed names (`usr_name`) but expressions use clean names (`name`). Alias
values are validated through the dialect's field-name validator.

```go
result, err := cel2sql.ConvertParameterized(ast,
    cel2sql.WithColumnAliases(map[string]string{
        "name":   "usr_name",
        "active": "usr_active",
    }))
// CEL: name == "Alice" && active == true
// SQL: usr_name = $1 AND usr_active IS TRUE
```

Combines with `WithJSONVariables` so aliased JSONB columns produce correctly
prefixed operators (e.g., `tbl_tags->>'color'`).

### Embedding Parameterized CEL SQL with WithParamStartIndex

When embedding a CEL fragment inside a larger parameterized query, set the
first placeholder index so it doesn't collide with existing parameters. Values
less than 1 clamp to 1.

```go
// Caller already has $1..$4 in their outer query
result, err := cel2sql.ConvertParameterized(ast,
    cel2sql.WithParamStartIndex(5))
// CEL: name == "Alice" && age > 30
// SQL: name = $5 AND age > $6
// Caller appends result.Parameters to their args at positions 5, 6
```

### Query Analysis and Index Recommendations

cel2sql can analyze CEL expressions and recommend **dialect-specific** database indexes to optimize performance.

#### Architecture

Index analysis uses the **IndexAdvisor** interface (`dialect/index_advisor.go`):
- **Pattern detection** stays centralized in `analysis.go` (walks the CEL AST once)
- **DDL generation** is delegated to per-dialect `IndexAdvisor` implementations
- Each built-in dialect implements `IndexAdvisor` on its `*Dialect` struct
- Use `dialect.GetIndexAdvisor(d)` to type-assert a dialect to `IndexAdvisor`
- Unsupported patterns return `nil` (silently skipped)

**PatternTypes** detected: `PatternComparison`, `PatternJSONAccess`, `PatternRegexMatch`, `PatternArrayMembership`, `PatternArrayComprehension`, `PatternJSONArrayComprehension`.

#### Using AnalyzeQuery

```go
ast, issues := env.Compile(`person.age > 18 && person.metadata.verified == true`)
if issues != nil && issues.Err() != nil {
    return issues.Err()
}

// PostgreSQL (default)
sql, recommendations, err := cel2sql.AnalyzeQuery(ast,
    cel2sql.WithSchemas(schemas))

// Or with a specific dialect
sql, recommendations, err := cel2sql.AnalyzeQuery(ast,
    cel2sql.WithSchemas(schemas),
    cel2sql.WithDialect(mysql.New()))
if err != nil {
    return err
}

for _, rec := range recommendations {
    fmt.Printf("Column: %s, Type: %s\n", rec.Column, rec.IndexType)
    fmt.Printf("Reason: %s\n", rec.Reason)
    fmt.Printf("Execute: %s\n\n", rec.Expression)
}
```

#### Per-Dialect Index Types

| Pattern | PostgreSQL | MySQL | SQLite | DuckDB | BigQuery |
|---------|-----------|-------|--------|--------|----------|
| Comparison | BTREE | BTREE | BTREE | ART | CLUSTERING |
| JSON access | GIN | BTREE (functional) | _(nil)_ | ART | SEARCH_INDEX |
| Regex match | GIN + pg_trgm | FULLTEXT | _(nil)_ | _(nil)_ | _(nil)_ |
| Array membership | GIN | _(nil)_ | _(nil)_ | ART | _(nil)_ |
| Array comprehension | GIN | _(nil)_ | _(nil)_ | ART | _(nil)_ |
| JSON array comprehension | GIN | BTREE (functional) | _(nil)_ | ART | SEARCH_INDEX |

**Per-dialect DDL examples:**
- **PostgreSQL**: `CREATE INDEX idx_col_gin ON table_name USING GIN (col);`
- **MySQL**: `CREATE INDEX idx_col_btree ON table_name (col);` / `CREATE FULLTEXT INDEX ...`
- **SQLite**: `CREATE INDEX idx_col ON table_name (col);`
- **DuckDB**: `CREATE INDEX idx_col ON table_name (col);` (ART by default)
- **BigQuery**: `ALTER TABLE t SET OPTIONS (clustering_columns=['col']);` / `CREATE SEARCH INDEX ...`

#### IndexRecommendation Structure

```go
type IndexRecommendation struct {
    Column     string  // Full column name (e.g., "person.metadata")
    IndexType  string  // Dialect-specific: "BTREE", "GIN", "ART", "CLUSTERING", "SEARCH_INDEX", etc.
    Expression string  // Complete DDL statement for the target dialect
    Reason     string  // Explanation of why this index is recommended
}
```

#### Implementation Files

- `dialect/index_advisor.go` — `IndexAdvisor` interface, `PatternType`, `IndexPattern`, `GetIndexAdvisor()` helper
- `dialect/postgres/index_advisor.go` — PostgreSQL: BTREE, GIN, GIN+pg_trgm
- `dialect/mysql/index_advisor.go` — MySQL: BTREE, FULLTEXT
- `dialect/sqlite/index_advisor.go` — SQLite: BTREE only
- `dialect/duckdb/index_advisor.go` — DuckDB: ART
- `dialect/bigquery/index_advisor.go` — BigQuery: CLUSTERING, SEARCH_INDEX

#### When to Use

- **Development**: Discover which indexes your queries need
- **Performance tuning**: Identify missing indexes causing slow queries
- **Production monitoring**: Analyze user-generated filter expressions

See `examples/index_analysis/` for a complete working example with all 5 dialects.

### Logging and Observability

cel2sql supports structured logging using Go's standard `log/slog` package (Go 1.21+).

Logging is optional and has **zero overhead** when not enabled (uses `slog.DiscardHandler` by default).

#### Enable Logging

```go
import "log/slog"

// JSON handler for production/machine parsing
logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
    Level: slog.LevelDebug,
}))

// Text handler for development/debugging
logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

sql, err := cel2sql.Convert(ast,
    cel2sql.WithSchemas(schemas),
    cel2sql.WithLogger(logger))
```

#### What Gets Logged

- **JSON path detection decisions** - Table, field, operator selection (->>, ?)
- **Comprehension type identification** - all, exists, exists_one, filter, map
- **Schema lookups** - Hits/misses, field type detection
- **Performance metrics** - Conversion duration
- **Regex pattern transformations** - RE2 to POSIX conversion
- **Operator mapping decisions** - CEL to SQL operator conversion
- **Error contexts** - Full details when conversions fail

#### Log Levels

- **Debug**: Detailed conversion steps, operator mappings, schema lookups
- **Error**: Conversion failures with full context

#### Example Usage

```go
// Without logger - zero overhead (default)
sql, err := cel2sql.Convert(ast)

// With logging - detailed observability
logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
    Level: slog.LevelDebug,
}))

sql, err := cel2sql.Convert(ast,
    cel2sql.WithSchemas(schemas),
    cel2sql.WithContext(ctx),
    cel2sql.WithLogger(logger))
```

See `examples/logging/` for a complete working example with both JSON and text handlers.

### Context Support (v2.10.0)

cel2sql supports context propagation for cancellation, timeouts, and observability integration.

Context support is **optional** and uses the functional options pattern.

#### Enable Context

```go
import "context"

// With timeout
ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()

sql, err := cel2sql.Convert(ast,
    cel2sql.WithContext(ctx),
    cel2sql.WithSchemas(schemas))

// With cancellation
ctx, cancel := context.WithCancel(context.Background())
defer cancel()

sql, err := cel2sql.Convert(ast,
    cel2sql.WithContext(ctx))
```

#### When Context Is Checked

Context cancellation is checked at key recursion points:
- **visit()** - Main traversal entry point
- **visitCall()** - Every function call
- **visitComprehension()** - Before processing comprehensions
- Individual comprehension handlers

#### Error Handling

If context is cancelled or times out during conversion:
```go
sql, err := cel2sql.Convert(ast, cel2sql.WithContext(ctx))
if err != nil {
    if errors.Is(err, context.Canceled) {
        // Conversion was cancelled
    } else if errors.Is(err, context.DeadlineExceeded) {
        // Conversion timed out
    }
}
```

#### Benefits

- **Cancellation**: Stop long-running conversions
- **Timeouts**: Protect against complex expressions
- **Observability**: Integrate with distributed tracing
- **Resource Cleanup**: Automatic cleanup on cancellation

#### Example Usage

```go
// Without context (default) - backward compatible
sql, err := cel2sql.Convert(ast)

// With context and other options
ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()

logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

sql, err := cel2sql.Convert(ast,
    cel2sql.WithContext(ctx),
    cel2sql.WithSchemas(schemas),
    cel2sql.WithLogger(logger))
```

See `examples/context/` for a complete working example with timeouts and cancellation.

### Security Features (v2.10.0)

cel2sql includes comprehensive security protections against common attack vectors.

#### Field Name Validation

All field names are validated to prevent SQL injection:

**Validation Rules:**
- Maximum length: the dialect's limit on a column name (PostgreSQL 63, MySQL 64, BigQuery 300, OpenSearch 50,000, none on SQLite/DuckDB/Spark; loop variables: the alias limit)
- JSON keys: plain-name format only, no reserved words or length limit (`validateJSONKey`), except on OpenSearch (`dialect.JSONKeyValidator`)
- Format: Must start with letter/underscore, contain only alphanumeric + underscore
- Reserved keywords: the dialect's list from the conformance SPEC.md appendix "Reserved words" (`dialect/<name>/validation.go`)
- Empty strings: Not allowed

**Protection Against:**
```go
// ❌ These will be rejected:
field'; DROP TABLE users--
SELECT * FROM sensitive
user OR 1=1
```

**Validation happens at:**
- `visitSelect()` - Field names in select expressions
- `visitIdent()` - Identifier names to prevent reserved keywords

#### JSON Field Escaping

Single quotes in JSON field names are automatically escaped:

**Automatic Escaping:**
```go
// CEL with quote in field name
usr.preferences.user'name == "test"

// Generated SQL (quotes escaped)
usr.preferences->>'user''name' = 'test'
```

**Protection Against:**
- SQL injection via malicious JSON field names
- Field names like: `user' OR '1'='1`

**Escaping applied in:**
- `visitSelect()` - JSON path operators (->>)
- `visitHasFunction()` - JSON existence operators (?)
- `visitNestedJSONHas()` - jsonb_extract_path() (on a json column, col->'a'->'b' IS NOT NULL)
- `buildJSONPath*()` - All JSON path construction

#### ReDoS Protection

Comprehensive validation prevents Regular Expression Denial of Service attacks:

**Pattern Validation:**
- **Length limit**: 500 characters maximum
- **Nested quantifiers**: Detects patterns like `(a+)+`, `(a*)*`
- **Capture group limit**: Maximum 20 groups
- **Quantified alternation**: Blocks patterns like `(a|a)*b`
- **Nesting depth limit**: Maximum 10 levels

**Examples:**
```go
// ✅ Safe patterns (allowed)
field.matches(r"[a-z]+@[a-z]+\.[a-z]+")
field.matches(r"(?i)^user_\d+$")

// ❌ Dangerous patterns (rejected)
field.matches(r"(a+)+b")           // Nested quantifiers
field.matches(r"(a|a)*b")          // Quantified alternation
field.matches(r"(((((((((((a"))    // Excessive nesting
```

**Protection Against:**
- Catastrophic backtracking (CWE-1333)
- CPU exhaustion from complex patterns
- Service disruption from malicious regex

#### Resource Exhaustion Protection

cel2sql includes multiple layers of protection against resource exhaustion attacks (CWE-400):

**Recursion Depth Limits:**
- **Default limit**: 100 levels of expression nesting
- **Configurable**: Use `WithMaxDepth()` to adjust
- **Protection**: Prevents stack overflow from deeply nested expressions (CWE-674)

**SQL Output Length Limits:**
- **Default limit**: 50,000 characters of generated SQL
- **Configurable**: Use `WithMaxOutputLength()` to adjust
- **Protection**: Prevents memory exhaustion from extremely large SQL queries

**Comprehension Depth Limits:**
- **Fixed limit**: 3 levels of nested comprehensions
- **Protection**: Prevents resource exhaustion from deeply nested UNNEST/subquery operations

**Byte Array Length Limits:**
- **Fixed limit**: 10,000 bytes maximum
- **Applies to**: Non-parameterized mode (hex encoding)
- **Protection**: Prevents memory exhaustion from large hex-encoded SQL strings (each byte → ~4 chars)
- **Note**: Parameterized mode bypasses this limit (bytes passed directly to database driver)

**Examples:**
```go
// Use default limits (recommended)
sql, err := cel2sql.Convert(ast)

// Custom recursion depth limit
sql, err := cel2sql.Convert(ast,
    cel2sql.WithMaxDepth(150))

// Custom SQL output length limit
sql, err := cel2sql.Convert(ast,
    cel2sql.WithMaxOutputLength(100000))

// Combine multiple limits
sql, err := cel2sql.Convert(ast,
    cel2sql.WithMaxDepth(75),
    cel2sql.WithMaxOutputLength(25000),
    cel2sql.WithContext(ctx))
```

**Protection Against:**
- Stack overflow from deeply nested expressions
- Memory exhaustion from extremely large SQL output
- CPU/memory exhaustion from deeply nested comprehensions
- Memory exhaustion from large hex-encoded byte arrays
- DoS attacks via resource consumption

#### Context Timeouts

Use context timeouts as defense-in-depth:

```go
// Protect against complex expressions
ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()

sql, err := cel2sql.Convert(ast,
    cel2sql.WithContext(ctx),
    cel2sql.WithSchemas(schemas))
```

#### Security Best Practices

1. **Always validate user input** before passing to CEL
2. **Use context timeouts** for user-provided expressions
3. **Enable logging** to monitor conversion patterns
4. **Keep schemas minimal** - only expose necessary fields
5. **Use prepared statements** when executing generated SQL
6. **Test edge cases** with your specific field names

For detailed security information, see the security documentation.

## Important Notes

### Migration Context
This project was originally BigQuery-only, migrated to PostgreSQL in v2.0, and expanded to multi-dialect in v3.0:
- v2.0: All `cloud.google.com/go/bigquery` dependencies removed, `bq/` package removed
- v3.0: Multi-dialect support added (PostgreSQL, MySQL, SQLite, DuckDB, BigQuery)
- Each dialect has its own type provider with `LoadTableSchema` support
- BigQuery dependency re-added for BigQuery dialect support

### Things to Avoid
- Do NOT remove protobuf dependencies (required by CEL)
- Do NOT use direct SQL string concatenation (use proper escaping)
- Do NOT ignore context cancellation in database operations
- Do NOT use `PRAGMA` with user-controlled table names without validation (SQLite)
- Do NOT assume a specific dialect — use the dialect interface for dialect-specific behavior
- Do NOT emit a value-position subquery (filter/map/exists_one) without checking `SupportsSubqueryExpressions()`
- Do NOT write `NOT`, `IS TRUE`, `LIKE` or a comprehension subquery for OpenSearch: the dialect implements `dialect.SearchQueryDialect`, and the converter follows `search_query.go` (the plugin's legacy engine is the only one that runs those forms, and `NOT` selects missing fields)

### When Adding Features
1. Consider all supported SQL dialects, not just PostgreSQL
2. Add comprehensive tests with realistic schemas for each affected dialect
3. Update type mappings in the appropriate `{dialect}/provider.go` if needed
4. Document new CEL operators/functions in README.md
5. Ensure backward compatibility
6. Run `make ci` before committing

## Project Structure
```
cel2sql/
├── cel2sql.go              # Main conversion engine
├── analysis.go             # Query analysis and index recommendations (multi-dialect)
├── comprehensions.go       # CEL comprehensions support
├── json.go                 # JSON/JSONB handling
├── operators.go            # Operator conversion
├── timestamps.go           # Timestamp/duration handling
├── search_query.go         # Negation push-down and exists() shapes for search-query dialects (OpenSearch)
├── empty_lists.go          # Folding of empty list literals
├── missing_keys.go         # Missing JSON keys and JSON null: top-of-condition guards and null tests
├── utils.go                # Utility functions
├── schema/                 # Dialect-agnostic schema types
│   └── schema.go           # FieldSchema, Schema with O(1) lookup
├── pg/                     # PostgreSQL type provider
│   └── provider.go         # LoadTableSchema via information_schema + pgxpool
├── mysql/                  # MySQL type provider
│   └── provider.go         # LoadTableSchema via information_schema + *sql.DB
├── sqlite/                 # SQLite type provider
│   └── provider.go         # LoadTableSchema via PRAGMA table_info + *sql.DB
├── duckdb/                 # DuckDB type provider
│   └── provider.go         # LoadTableSchema via information_schema + *sql.DB
├── bigquery/               # BigQuery type provider
│   └── provider.go         # LoadTableSchema via BigQuery client API
├── spark/                  # Apache Spark SQL type provider
│   └── provider.go         # LoadTableSchema via DESCRIBE TABLE + *sql.DB
├── opensearch/             # OpenSearch type provider
│   └── provider.go         # LoadTableSchema via GET /<index>/_mapping + *opensearchapi.Client
├── dialect/                # Dialect interface and implementations
│   ├── dialect.go          # Core Dialect interface (~51 methods)
│   ├── index_advisor.go    # IndexAdvisor interface, PatternType, IndexPattern
│   ├── postgres/           # PostgreSQL dialect + IndexAdvisor (BTREE, GIN, GIN+trgm)
│   ├── mysql/              # MySQL dialect + IndexAdvisor (BTREE, FULLTEXT)
│   ├── sqlite/             # SQLite dialect + IndexAdvisor (BTREE only)
│   ├── duckdb/             # DuckDB dialect + IndexAdvisor (ART)
│   ├── bigquery/           # BigQuery dialect + IndexAdvisor (CLUSTERING, SEARCH_INDEX)
│   ├── spark/              # Spark SQL dialect (no IndexAdvisor in v1)
│   └── opensearch/         # OpenSearch SQL dialect (no IndexAdvisor; no arrays/subquery expressions)
├── sqltypes/               # Custom SQL types for CEL
│   └── types.go
├── testcases/              # Shared test cases the conformance suite does not cover
├── testutil/               # Multi-dialect test runner + env factories
└── examples/               # Usage examples
    ├── basic/
    ├── comprehensions/
    ├── index_analysis/     # Multi-dialect index recommendation demo
    └── load_table_schema/
```

Each example should be in its own subdirectory with `main.go` and `README.md`, runnable via `go run main.go`.
