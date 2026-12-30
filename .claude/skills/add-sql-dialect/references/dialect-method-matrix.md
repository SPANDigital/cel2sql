# Dialect Method Matrix

## Contents

- Literals
- Operators
- Type casting
- Arrays
- JSON
- Timestamps
- String functions
- Comprehensions
- Validation + capabilities
- How to use this matrix

## How to use this matrix

When implementing a new dialect, scan each row to find which existing dialect's form your target engine matches, then copy that implementation. The full method list (~47 methods) lives in `dialect/dialect.go`; only the most-divergent ones are tabled here.

## Literals

| Method | PostgreSQL | DuckDB | MySQL | SQLite | BigQuery | Spark | OpenSearch |
|---|---|---|---|---|---|---|---|
| `WriteStringLiteral` | `'v'` (`''` esc) | `'v'` (`''` esc) | `'v'` (`''` esc) | `'v'` (`''` esc) | `'v'` (`\'` esc) | `'v'` (`''` esc) | `'v'` (`''` esc) |
| `WriteBytesLiteral` | `'\xHH…'` | `'\xhh…'` | `X'HH…'` | `X'HH…'` | `b"\OOO…"` (octal) | `X'HH…'` | unsupported |
| `WriteParamPlaceholder` | `$1, $2` | `$1, $2` | `?, ?` | `?, ?` | `@p1, @p2` | `?, ?` | `?, ?` |

## Operators

| Method | PostgreSQL | DuckDB | MySQL | SQLite | BigQuery | Spark | OpenSearch |
|---|---|---|---|---|---|---|---|
| `WriteStringConcat` | `lhs \|\| rhs` | `lhs \|\| rhs` | `CONCAT(lhs, rhs)` | `lhs \|\| rhs` | `lhs \|\| rhs` | `concat(lhs, rhs)` | `CONCAT(lhs, rhs)` |
| `WriteRegexMatch` | `t ~ 'p'` / `~* 'p'` | `regexp_matches(t, 'p')` / `regexp_matches(t, 'p', 'i')` | `t REGEXP 'p'` / `REGEXP_LIKE(t, 'p', 'i')` | unsupported | `REGEXP_CONTAINS(t, 'p')`, `(?i)` kept in `p` | `t RLIKE 'p'`, `(?i)` kept in `p` | `(t REGEXP 'p') = 1` |
| `WriteLikeEscape` | `ESCAPE E'\\\\'` | `ESCAPE '\\\\'` | `ESCAPE '\\\\'` | `ESCAPE '\\'` | (no-op; default backslash) | `ESCAPE '\\\\'` | (no-op; no ESCAPE in grammar) |
| `WriteArrayMembership` | `e = ANY(a)` | `e = ANY(a)` | `JSON_OVERLAPS(JSON_ARRAY(e), a)` | `e IN (SELECT value FROM json_each(a))` | `e IN UNNEST(a)` | `array_contains(a, e)` | `e IN (v1, v2, …)` — literal lists only, else unsupported |

## Type casting

| Method | PostgreSQL | DuckDB | MySQL | SQLite | BigQuery | Spark | OpenSearch |
|---|---|---|---|---|---|---|---|
| `WriteCastToNumeric` | `::numeric` | `::DOUBLE` | ` + 0` | ` + 0` | `::FLOAT64` (unused: `NumericCastWriter`) | ` + 0` | (no-op; object sub-fields are typed) |
| `WriteTypeName` (int) | `BIGINT` | `BIGINT` | `SIGNED` | `INTEGER` | `INT64` | `BIGINT` |
| `WriteTypeName` (string) | `TEXT` | `VARCHAR` | `CHAR` | `TEXT` | `STRING` | `STRING` |
| `WriteTypeName` (bool) | `BOOLEAN` | `BOOLEAN` | `UNSIGNED` | `INTEGER` | `BOOL` | `BOOLEAN` |
| `WriteTypeName` (bytes) | `BYTEA` | `BLOB` | `BINARY` | `BLOB` | `BYTES` | `BINARY` |
| `WriteTimestampCast` | `CAST(e AS TIMESTAMP WITH TIME ZONE)` | `CAST(e AS TIMESTAMPTZ)` | `CAST(e AS DATETIME)` | `datetime(e)` | `CAST(e AS TIMESTAMP)` | `CAST(e AS TIMESTAMP)` | `CAST(e AS TIMESTAMP)` |
| `WriteEpochExtract` | `EXTRACT(EPOCH FROM e)::bigint` | `EXTRACT(EPOCH FROM e)::BIGINT` | `UNIX_TIMESTAMP(e)` | `CAST(strftime('%s', e) AS INTEGER)` | `UNIX_SECONDS(e)` | `UNIX_TIMESTAMP(e)` | `CAST(UNIX_TIMESTAMP(e) AS LONG)` |

## Arrays

| Method | PostgreSQL | DuckDB | BigQuery | Spark | MySQL/SQLite |
|---|---|---|---|---|---|
| `WriteArrayLiteralOpen` | `ARRAY[` | `[` | `[` | `array(` | n/a (JSON arrays) |
| `WriteArrayLiteralClose` | `]` | `]` | `]` | `)` | n/a |
| `WriteArrayLength` | `COALESCE(ARRAY_LENGTH(e, dim), 0)` | `COALESCE(array_length(e), 0)` | `ARRAY_LENGTH(e)` | `COALESCE(size(e), 0)` (errors on dim>1) | varies |
| `WriteListIndex` | `a[i + 1]` | `a[i + 1]` | `a[SAFE_OFFSET(i)]` | `a[i]` | varies |
| `WriteListIndexConst` | `a[i+1]`; `(lit)[i+1]` for a literal or call | `a[i+1]` | `a[SAFE_OFFSET(i)]` | `a[i]` | varies |
| `WriteEmptyTypedArray` | `ARRAY[]::T[]` | `[]::T[]` | `ARRAY<T>[]` | `CAST(array() AS ARRAY<T>)` | `JSON_ARRAY()` (MySQL); `json_array()` (SQLite) |

## JSON

| Method | PostgreSQL | DuckDB | MySQL | SQLite | BigQuery | Spark |
|---|---|---|---|---|---|---|
| `WriteJSONFieldAccess` (final) | `b->>'f'` | `b->>'f'` | `b->>'$.f'` | `json_extract(b, '$.f')` | `JSON_VALUE(b, '$.f')` | `get_json_object(b, '$.f')` |
| `WriteJSONFieldAccess` (intermediate) | `b->'f'` | `b->'f'` | `b->'$.f'` | `json_extract(b, '$.f')` | `JSON_QUERY(b, '$.f')` | `get_json_object(b, '$.f')` |
| `WriteJSONExistence` | `b ? 'f'` | `json_exists(b, '$.f')` | `JSON_CONTAINS_PATH(b, 'one', '$.f')` | `json_type(b, '$.f') IS NOT NULL` | `JSON_VALUE(b, '$.f') IS NOT NULL` | `get_json_object(b, '$.f') IS NOT NULL` |
| `WriteJSONArrayElements` | `jsonb_array_elements(e)` (must be set-returning!) | `json_each(e)` (the converter uses `JSONArraySourceWriter`) | varies | `json_each(e)` | `UNNEST(JSON_VALUE_ARRAY(e))` as text, else `UNNEST(JSON_QUERY_ARRAY(e))` | `EXPLODE(from_json(e, 'ARRAY<STRING>'))` |
| `WriteJSONArrayMembership` (RHS of `lhs = `) | `ANY(ARRAY(SELECT jsonb_func(e)))` | `EXISTS (SELECT 1 FROM json_each(e) WHERE json_extract_string(value, '$') = elem)` | `JSON_OVERLAPS(JSON_ARRAY(elem), e)` | `(SELECT value FROM json_each(e))` | `UNNEST(JSON_VALUE_ARRAY(e))` | `(SELECT col FROM (SELECT EXPLODE(from_json(e, 'ARRAY<STRING>')) AS col) t)` |

## Timestamps

| Method | PostgreSQL | DuckDB | MySQL | SQLite | BigQuery | Spark |
|---|---|---|---|---|---|---|
| `WriteDuration` | `INTERVAL N UNIT` | `INTERVAL N UNIT`; negative `INTERVAL (-N) UNIT` | `INTERVAL N UNIT` | `'+N units'` | `INTERVAL N UNIT` | `INTERVAL N UNIT` |
| `WriteTimestampArithmetic` | `ts +/- iv` | `ts +/- iv` | `ts +/- iv` | `datetime(ts, '...')` | `TIMESTAMP_ADD/SUB(ts, iv)` | `ts +/- iv` |
| `WriteExtract` (DOW) | `EXTRACT(DOW FROM e)` | `EXTRACT(DOW FROM e)` | `DAYOFWEEK(e) - 1` | `strftime('%w', e)` | `(EXTRACT(DAYOFWEEK FROM e) - 1)` | `(dayofweek(e) - 1)` | OpenSearch: `DAYOFWEEK(e) - 1` |

OpenSearch: `WriteTimestampArithmetic` is `DATE_ADD(ts, iv)` / `DATE_SUB(ts, iv)`; a time-zone argument to `WriteExtract` is rejected (no `AT TIME ZONE`); `MILLISECOND` durations are scaled to `MICROSECOND`.

DOW convention: CEL wants `Sunday=0..Saturday=6`. PostgreSQL, DuckDB and SQLite (`%w`) give Sunday=0 already; MySQL, OpenSearch and BigQuery `DAYOFWEEK` return Sunday=1..Saturday=7 (subtract 1); Spark `dayofweek()` matches BigQuery.

## String functions

| Method | PostgreSQL | DuckDB | MySQL | SQLite | BigQuery | Spark |
|---|---|---|---|---|---|---|
| `WriteContains` | `POSITION(n IN h) > 0` | `CONTAINS(h, n)` | `LOCATE(n, h) > 0` | `INSTR(h, n) > 0` | `STRPOS(h, n) > 0` | `LOCATE(n, h) > 0` |
| `WriteSplit` | `STRING_TO_ARRAY(s, d)` | `STRING_SPLIT(s, d)` | unsupported | unsupported | `SPLIT(s, d)` | `split(s, d)` |
| `WriteJoin` | `ARRAY_TO_STRING(a, d, '')` | `ARRAY_TO_STRING(a, d)` | varies | varies | `ARRAY_TO_STRING(a, d)` | `array_join(a, d)` |

## Comprehensions

| Method | PostgreSQL | DuckDB | BigQuery | Spark | SQLite |
|---|---|---|---|---|---|
| `WriteUnnest` | `UNNEST(s)` | `UNNEST(s)` | `UNNEST(s)` | `EXPLODE(s)` | `json_each(s)` |
| `WriteArraySubqueryOpen` | `ARRAY(SELECT ` | `ARRAY(SELECT ` | `ARRAY(SELECT ` | `(SELECT collect_list(` | `(SELECT json_group_array(` |
| `WriteArraySubqueryExprClose` | `` | `` | `` | `)` | `)` |

## Validation + capabilities

| Method | PostgreSQL | DuckDB | MySQL | SQLite | BigQuery | Spark | OpenSearch |
|---|---|---|---|---|---|---|---|
| `MaxIdentifierLength` | 63 | 0 (unlimited) | 64 | 0 (unlimited) | 300 | 128 | 0 (unlimited) |
| `SupportsRegex` | true | true | true | **false** | true | true | true |
| `SupportsNativeArrays` | true | true | false | false | true | true | false |
| `SupportsJSONB` | true | false | false | false | false | false | false |
| `SupportsIndexAnalysis` | true | true | true | true | true | **false** | **false** |
| `SupportsSubqueryExpressions` | true | true | true | true | true | true | **false** |

`WriteBooleanFieldPredicate` writes a boolean column used directly as a predicate (the whole condition, an AND/OR/NOT operand, a CASE WHEN condition, a comprehension predicate). Every dialect but OpenSearch writes the column unchanged; OpenSearch writes `col = true`, because the plugin ignores a bare boolean column and rejects `NOT col`.

`SupportsSubqueryExpressions` gates `filter`, `map`, `exists_one` and `transformList`: those are written as value-position subqueries (`ARRAY(SELECT …)`, `(SELECT COUNT(*) …) = 1`), which OpenSearch cannot run. `WriteArraySubqueryOpen`/`WriteStructOpen` return nothing, so this capability is the only way a dialect can refuse them.

OpenSearch JSON/comprehension forms: `WriteJSONFieldAccess` → `b.f` (dot path), `WriteJSONExistence` → `b.f IS NOT NULL`, `WriteUnnest`/`WriteJSONArrayElements` → bare source, `WriteComprehensionExists` → `EXISTS (SELECT * FROM <body>)`, `WriteComprehensionNotExists` → unsupported (the nested handler rejects NOT in the subquery, which `all()` always needs); array length, list index, split/join and multi-value membership are unsupported.

## Optional interfaces

A dialect implements these only when its SQL differs from what the converter writes without them. They are optional so that `dialect.Dialect` does not change.

| Interface | Implemented by | What it changes |
|---|---|---|
| `BytesLengthWriter` | DuckDB | `size()` of bytes: `octet_length(e)` instead of `LENGTH(e)` |
| `TypedBytesLiteralWriter` | PostgreSQL, DuckDB | a bytes literal that nothing else types: `'\x…'::bytea`, `'\xHH…'::BLOB` |
| `TypedBytesParamWriter` | PostgreSQL | the same for a bound parameter: `$1::bytea` |
| `ListIndexOperandParenthesizer` | PostgreSQL | a subscripted list that is not a variable or field is parenthesized: `(ARRAY[1, 2])[1]` |
| `UnnestAliasWriter` | DuckDB | the alias after a comprehension's `UNNEST`: `AS _t(x)` (before DuckDB 2.0 `AS x` binds a struct) |
| `JSONPathAccessWriter` | MySQL, DuckDB | nested JSON access in one call: `b->>'$.a.f'` (MySQL); `(b->'a'->>'f')`, and `(b->'a'->'f')` read as JSON (DuckDB: a chain is always parenthesized) |
| `JSONAccessOperandParenthesizer` | DuckDB | a JSON access that is an operand is parenthesized, `age > 30 AND (b->>'f') = 'x'`, `'x' = (b->>'f')`, unless it is the left operand of a comparison that is a whole condition or parenthesized group (before DuckDB 2.0, `->>` binds more loosely than an operator to its left) |
| `RegexMatchExprWriter` | MySQL, DuckDB, BigQuery, Spark, OpenSearch | `matches()` with a pattern that is not a literal: `t REGEXP p`, `regexp_matches(t, p)`, `REGEXP_CONTAINS(t, p)`, `t RLIKE p`, `(t REGEXP p) = 1`; without it, `t ~ p` |
| `ListConcatWriter` | MySQL, SQLite | `list + list`: `JSON_MERGE_PRESERVE(a, b)` (`\|\|` is logical OR on MySQL); unsupported on SQLite (no function joins two JSON arrays); without it, `a \|\| b` |
| `NumericCastWriter` | BigQuery | a JSON number compared or in arithmetic: `CAST(e AS FLOAT64)`; without it, `(e)` and `WriteCastToNumeric` |
| `JSONArraySourceWriter` | DuckDB | a comprehension over a JSON array: `UNNEST(CAST(e AS VARCHAR[])) AS _t(x)` (`JSON[]` for objects); without it, `WriteJSONArrayElements(e) AS x` |
| `JSONAccessRightOperandParenthesizer` | PostgreSQL | a JSON access on the right of `\|\|` or `~` is parenthesized: `'x' \|\| (b->>'f')` (they share the precedence of `->>`) |
| `LikePatternConcatWriter` | MySQL | `startsWith`/`endsWith` with a pattern that is not a literal: `CONCAT(REPLACE(…), '%')`; without it, `REPLACE(…) \|\| '%'` |
| `StringPositionWriter` | SQLite, BigQuery | `indexOf`/`lastIndexOf`: `INSTR(s, x)`, `STRPOS(s, x)`; without it, `POSITION(x IN s)` |
| `StringReverseWriter` | SQLite | `reverse`/`lastIndexOf`: unsupported (no `REVERSE`); without it, `REVERSE(s)` |
| `SubstringBoundWriter` | PostgreSQL | a `SUBSTRING` position or length that is not an int literal (`substring`, `charAt`, `indexOf`/`lastIndexOf` with an offset): `CAST(e AS INTEGER)`, since `SUBSTRING` takes `integer` and a CEL int is `bigint`; without it, `e` (in parentheses where it is subtracted) |
| `ListSubquerySourceWriter` | MySQL | a `map`/`filter` iterated by another comprehension: derived table `(SELECT e AS value FROM …) AS y`; without it, the array subquery inside `WriteUnnest` |
