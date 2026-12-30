# cel2sql

> Convert [CEL (Common Expression Language)](https://cel.dev/) expressions to SQL for PostgreSQL, MySQL, SQLite, DuckDB, BigQuery, Apache Spark SQL, and OpenSearch SQL

[![CI](https://github.com/SPANDigital/cel2sql/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/SPANDigital/cel2sql/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/badge/Go-1.26%2B-blue)](https://golang.org)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-17-336791)](https://www.postgresql.org)
[![MySQL](https://img.shields.io/badge/MySQL-8.0-4479A1)](https://www.mysql.com)
[![SQLite](https://img.shields.io/badge/SQLite-3-003B57)](https://www.sqlite.org)
[![DuckDB](https://img.shields.io/badge/DuckDB-1.x-FFF000)](https://duckdb.org)
[![BigQuery](https://img.shields.io/badge/BigQuery-GCP-4285F4)](https://cloud.google.com/bigquery)
[![Spark](https://img.shields.io/badge/Spark-3.x-E25A1C)](https://spark.apache.org)
[![OpenSearch](https://img.shields.io/badge/OpenSearch-3.5.0-005EB8)](https://opensearch.org)
[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)
[![Benchmarks](https://img.shields.io/badge/benchmarks-performance%20tracking-green)](https://spandigital.github.io/cel2sql/dev/bench/)

**cel2sql** makes it easy to build dynamic SQL queries using CEL expressions. Write type-safe, expressive filters in CEL and automatically convert them to SQL for your database of choice.

This is the original cel2sql, in Go. It has ports in Python, Java and .NET, with Rust in development; see [The cel2sql family](#the-cel2sql-family).

## Quick Start

### Installation

```bash
go get github.com/spandigital/cel2sql/v4
```

### Basic Example

```go
package main

import (
    "fmt"
    "cel.dev/cel-go/cel"
    "github.com/spandigital/cel2sql/v4"
    "github.com/spandigital/cel2sql/v4/pg"
)

func main() {
    // 1. Define your database table schema
    userSchema := pg.NewSchema([]pg.FieldSchema{
        {Name: "name", Type: "text"},
        {Name: "age", Type: "integer"},
        {Name: "active", Type: "boolean"},
    })

    // 2. Create CEL environment. The variable is named usr, not user:
    //    cel2sql rejects SQL reserved words such as user as identifiers.
    env, _ := cel.NewEnv(
        cel.CustomTypeProvider(pg.NewTypeProvider(map[string]pg.Schema{
            "User": userSchema,
        })),
        cel.Variable("usr", cel.ObjectType("User")),
    )

    // 3. Write your filter expression in CEL
    ast, _ := env.Compile(`usr.age >= 18 && usr.active`)

    // 4. Convert to SQL
    sqlWhere, _ := cel2sql.Convert(ast)

    fmt.Println(sqlWhere)
    // Output: usr.age >= 18 AND usr.active

    // 5. Use in your query
    query := "SELECT * FROM users WHERE " + sqlWhere
}
```

## Why cel2sql?

✅ **Multi-Dialect**: PostgreSQL, MySQL, SQLite, DuckDB, BigQuery, Apache Spark SQL, and OpenSearch SQL from a single API
✅ **Type-Safe**: Catch errors at compile time, not runtime
✅ **Rich Features**: JSON/JSONB, arrays, regex, timestamps, and more
✅ **Well-Tested**: passes all 389 cases (2611 of 2611 case and dialect units, 100%) of the shared [conformance suite](https://github.com/SPANDigital/cel2sql-conformance), with the SQL run on real databases
✅ **Easy to Use**: Simple API, comprehensive documentation
✅ **Secure by Default**: Built-in protections against SQL injection and ReDoS attacks
✅ **Performance Tracked**: [Continuous benchmark monitoring](https://spandigital.github.io/cel2sql/dev/bench/) to prevent regressions

## Security Features

cel2sql includes comprehensive security protections:

- 🛡️ **Field Name Validation** - Prevents SQL injection via field names
- 🔒 **JSON Field Escaping** - Automatic quote escaping in JSON paths
- 🚫 **ReDoS Protection** - Validates regex patterns to prevent catastrophic backtracking
- 🔄 **Recursion Depth Limits** - Prevents stack overflow from deeply nested expressions (default: 100)
- 📏 **SQL Output Length Limits** - Prevents memory exhaustion from extremely large SQL queries (default: 50,000 chars)
- 🔢 **Byte Array Length Limits** - Prevents memory exhaustion from large hex-encoded byte arrays (max: 10,000 bytes)
- ⏱️ **Context Timeouts** - Optional timeout protection for complex expressions

All security features are enabled by default with zero configuration required.

## Advanced Options

cel2sql supports optional advanced features via functional options:

```go
import (
    "context"
    "log/slog"
    "github.com/spandigital/cel2sql/v4"
)

// Basic conversion
sql, err := cel2sql.Convert(ast)

// With schemas for JSON/JSONB support
sql, err := cel2sql.Convert(ast,
    cel2sql.WithSchemas(schemas))

// With context for timeouts
ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()
sql, err := cel2sql.Convert(ast,
    cel2sql.WithContext(ctx),
    cel2sql.WithSchemas(schemas))

// With logging for observability
logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
sql, err := cel2sql.Convert(ast,
    cel2sql.WithContext(ctx),
    cel2sql.WithSchemas(schemas),
    cel2sql.WithLogger(logger))
```

**Available Options:**
- `WithDialect(dialect.Dialect)` - Select target SQL dialect (default: PostgreSQL)
- `WithSchemas(map[string]pg.Schema)` - Provide table schemas for JSON detection
- `WithJSONVariables(vars ...string)` - Declare CEL variables that map to flat JSONB columns
- `WithColumnAliases(map[string]string)` - Map CEL variable names to different SQL column names
- `WithVariables(names ...string)` - Name the variables of the CEL environment (e.g. from `env.Variables()`), so that a loop variable named like one that the expression does not otherwise use still gets its own column on PostgreSQL (`AS age(age)`); names are compared without regard to ASCII case. Without it, only the names the expression uses and its loop variables count (not unused `WithJSONVariables` names)
- `WithContext(context.Context)` - Enable cancellation and timeouts
- `WithLogger(*slog.Logger)` - Enable structured logging
- `WithMaxDepth(int)` - Set custom recursion depth limit (default: 100)
- `WithMaxOutputLength(int)` - Set custom SQL output length limit (default: 50000)
- `WithParamStartIndex(int)` - First placeholder index for `ConvertParameterized` (default: 1)

## Multi-Dialect Support

cel2sql supports 7 SQL dialects. PostgreSQL is the default; select other dialects with `WithDialect()`:

```go
import (
    "github.com/spandigital/cel2sql/v4"
    "github.com/spandigital/cel2sql/v4/dialect/mysql"
    "github.com/spandigital/cel2sql/v4/dialect/sqlite"
    "github.com/spandigital/cel2sql/v4/dialect/duckdb"
    "github.com/spandigital/cel2sql/v4/dialect/bigquery"
    "github.com/spandigital/cel2sql/v4/dialect/spark"
    "github.com/spandigital/cel2sql/v4/dialect/opensearch"
)

// PostgreSQL (default - no option needed)
sql, err := cel2sql.Convert(ast)

// MySQL
sql, err := cel2sql.Convert(ast, cel2sql.WithDialect(mysql.New()))

// SQLite
sql, err := cel2sql.Convert(ast, cel2sql.WithDialect(sqlite.New()))

// DuckDB
sql, err := cel2sql.Convert(ast, cel2sql.WithDialect(duckdb.New()))

// BigQuery
sql, err := cel2sql.Convert(ast, cel2sql.WithDialect(bigquery.New()))

// Apache Spark SQL
sql, err := cel2sql.Convert(ast, cel2sql.WithDialect(spark.New()))

// OpenSearch SQL (the OpenSearch SQL plugin, POST _plugins/_sql)
sql, err := cel2sql.Convert(ast, cel2sql.WithDialect(opensearch.New()))
```

### Dialect Comparison

| Feature | PostgreSQL | MySQL | SQLite | DuckDB | BigQuery | Spark | OpenSearch |
|---------|-----------|-------|--------|--------|----------|-------|------------|
| String concat | `\|\|` | `CONCAT()` | `\|\|` | `\|\|` | `\|\|` | `concat()` | `CONCAT()` |
| Regex | `~ / ~*` | `REGEXP`; `(?i)` is `REGEXP_LIKE(x, p, 'i')` | unsupported | `regexp_matches()` | `REGEXP_CONTAINS()`, `(?i)` kept in the pattern | `RLIKE` | `(x REGEXP '[\\s\\S]*(?:p)[\\s\\S]*') = 1` (`REGEXP` matches the whole string) |
| Regex, pattern from a column | `x ~ col` | `x REGEXP col` | unsupported | `regexp_matches(x, col)` | `REGEXP_CONTAINS(x, col)` | `x RLIKE col` | `(x REGEXP CONCAT('[\\s\\S]*(?:', col, ')[\\s\\S]*')) = 1` |
| JSON access | `->>'f'` | `->>'$.f'`, nested `->>'$.a.f'` | `json_extract()` | `->>'f'`, nested `(x->'a'->>'f')`; parenthesized as an operand&nbsp;[^dj] | `JSON_VALUE()` | `get_json_object()` | dot path `a.b.f` |
| List concatenation | `\|\|` | `JSON_MERGE_PRESERVE()` | unsupported (no function joins two JSON arrays) | `\|\|` | `\|\|` | `\|\|` | n/a (no list values) |
| `split()` | `regexp_split_to_array(s, '***=' \|\| d)` | unsupported | unsupported | `STRING_SPLIT()` | `SPLIT()` | `split()`; a literal delimiter is quoted as a regular expression (`'\\.'`), and one that is not a literal is unsupported | unsupported |
| `join()` | `ARRAY_TO_STRING(l, d, '')` | unsupported | unsupported | `ARRAY_TO_STRING()` | `ARRAY_TO_STRING()` | `array_join()` | unsupported |
| `has()` of a JSON key | `x ? 'k'`, nested `jsonb_extract_path(x, ...) IS NOT NULL` | `JSON_CONTAINS_PATH()` | `json_type(x, '$.k') IS NOT NULL` | `json_exists()` | `JSON_QUERY(x, '$.k') IS NOT NULL` | `array_contains(json_object_keys(x), 'k')` | unsupported |
| `indexOf()` | `POSITION(x IN s)` | `POSITION(x IN s)` | `INSTR(s, x)` | `POSITION(x IN s)` | `STRPOS(s, x)` | `POSITION(x IN s)` | `POSITION(x IN s)` |
| `indexOf(x, offset)` | `CASE WHEN POSITION(x IN SUBSTRING(s, offset + 1)) > 0 THEN … + offset - 1 ELSE -1 END`; a literal offset is folded into the position (`SUBSTRING(s, 4)`), one that is not a literal is `CAST(… AS INTEGER)`; an offset at or past the end is -1; a negative literal offset is an error | same, without the cast | same, with `INSTR`, without the cast | same, without the cast | same, with `STRPOS`, without the cast | same, without the cast | same, with `CAST(… AS INT)`, in the sum as well |
| `reverse()`, `lastIndexOf()` | `REVERSE()` | `REVERSE()` | unsupported | `REVERSE()` | `REVERSE()` | `REVERSE()` | `REVERSE()` |
| `lastIndexOf(x, offset)` | `CASE WHEN LENGTH(s) > offset AND …` over the prefix `SUBSTRING(s, 1, offset + LENGTH(x))`; a negative literal offset is an error | same, with `CHAR_LENGTH` | unsupported | same | same, with `STRPOS` | same | unsupported (`LENGTH` counts bytes) |
| `substring()`, `charAt()` bound that is not a literal | `CAST(x AS INTEGER)` (`SUBSTRING` takes `integer`, not `bigint`) | `x` | `x` | `x` | `x` | `x` | `CAST(x AS INT)` |
| JSON number compared or in arithmetic | `(x->>'k')::numeric` | `(x->>'$.k') + 0` | `(json_extract(x, '$.k')) + 0` | `(x->>'k')::DOUBLE` | `CAST(JSON_VALUE(x, '$.k') AS FLOAT64)` | `(get_json_object(x, '$.k')) + 0` | `(x.k)` |
| List membership&nbsp;[^el] | `= ANY(...)` | `JSON_OVERLAPS(JSON_ARRAY(x), ...)`; a JSON value `v MEMBER OF(...)` | `IN (SELECT value FROM json_each(...))` | `= ANY(...)` | `IN UNNEST(...)` | `array_contains()` | `IN (...)` |
| Arrays | `ARRAY[...]` | JSON arrays | JSON arrays | `[...]` | `[...]` | `array(...)` | `IN (...)` lists only |
| Array index | 1-indexed; a literal is parenthesized, `(ARRAY[...])[1]` | n/a | n/a | 1-indexed | 0-indexed (`OFFSET`) | 0-indexed | n/a |
| UNNEST | `UNNEST(x)` | `JSON_TABLE(... COLUMNS(value TEXT PATH '$'))`; `JSON PATH` for elements read as JSON, such as objects | `json_each(x)` | `UNNEST(x) AS _t(v)`; a JSON array `UNNEST(CAST(x AS VARCHAR[])) AS _t(v)` | `UNNEST(x)` | none: a comprehension is a higher-order function, `exists(L, x -> p)`, `forall()`, `size(filter()) = 1`, `transform()`, `filter()` | none: `exists()` only, as a comparison on the field (see the notes below) |
| Param placeholder&nbsp;[^ph] | `$1, $2` | `?, ?` | `?, ?` | `$1, $2` | `@p1, @p2` | `?, ?` | `?, ?` |
| Timestamp cast (`timestamp(ts)` of a timestamp is `ts` alone everywhere) | `TIMESTAMP WITH TIME ZONE` | `DATETIME(6)`; a literal of a whole second `DATETIME` | `datetime()`; a literal with milliseconds `strftime('%Y-%m-%d %H:%M:%f', s)`, a finer one unsupported; in a comparison of two timestamps each side is `julianday()` | `TIMESTAMPTZ` | `TIMESTAMP` | `TIMESTAMP` | `TIMESTAMP` |
| Duration under a second, `x + duration("100ms")` (finer than a microsecond unsupported everywhere) | `x + INTERVAL '100 MILLISECOND'` | `x + INTERVAL 100000 MICROSECOND` | `'+0.1 seconds'` modifier: `strftime('%Y-%m-%d %H:%M:%f', x, m)` for any move of a timestamp, `julianday(x, '+0.1 seconds')` in a comparison; finer than a millisecond unsupported | `x + INTERVAL 100 MILLISECOND` | `TIMESTAMP_ADD(x, INTERVAL 100 MILLISECOND)` | `x + INTERVAL 100 MILLISECOND` | `DATE_ADD(x, INTERVAL 100000 MICROSECOND)` |
| `time(s)` (SQL `TIME`) | `CAST(s AS TIME)` | `CAST(s AS TIME)` | `TIME(s)` | `CAST(s AS TIME)` | `CAST(s AS TIME)` | `CAST(s AS TIME)` (Spark 4.1+) | `CAST(s AS TIME)` |
| `TIME` ± `interval()` | `x + INTERVAL '1 HOUR'` | `x + INTERVAL 1 HOUR` | `time(x, m)` | `x + INTERVAL 1 HOUR` | `TIME_ADD(x, INTERVAL 1 HOUR)` | `x + INTERVAL 1 HOUR` | `CAST(DATE_ADD(x, INTERVAL 1 HOUR) AS TIME)` |
| Contains | `POSITION()` | `LOCATE()` | `INSTR()` | `CONTAINS()` | `STRPOS()` | `LOCATE()` | `LOCATE()` |
| String `size()` | `LENGTH()` | `CHAR_LENGTH()` | `LENGTH()` | `LENGTH()` | `LENGTH()` | `LENGTH()` | unsupported (`LENGTH` counts bytes) |
| Bytes `size()` | `LENGTH()` | `LENGTH()` | `LENGTH()` | `octet_length()` | `LENGTH()` | `LENGTH()` | `LENGTH()` |
| Bytes literal in `size()`&nbsp;[^bl] | `'\x…'::bytea` | `X'…'` | `X'…'` | `'\xHH\xHH…'::BLOB` | `b"\ooo…"` | `X'…'` | unsupported |
| `string(bool)` | `CAST` | `CASE WHEN x THEN 'true' WHEN NOT x THEN 'false' END` | same `CASE` | `CAST` | `CAST` | `CAST` | `CAST` |
| `getDayOfWeek()` (0 = Sunday) | `EXTRACT(DOW …)` | `DAYOFWEEK(x) - 1` | `strftime('%w', x)` | `EXTRACT(DOW …)` | `EXTRACT(DAYOFWEEK …) - 1` | `dayofweek(x) - 1` | `DAYOFWEEK(x) - 1` |
| `getSeconds()` (whole seconds) | `FLOOR(EXTRACT(SECOND …))` | `EXTRACT(SECOND …)` | `strftime('%S', x)` | `EXTRACT(SECOND …)` | `EXTRACT(SECOND …)` | `second(x)` | `EXTRACT(SECOND …)` |
| `getMilliseconds()` (0 to 999) | `FLOOR(EXTRACT(MILLISECONDS …)) % 1000` | `EXTRACT(MICROSECOND …) DIV 1000` | `substr(strftime('%f', x), 4)` | `EXTRACT(MILLISECONDS …) % 1000` | `EXTRACT(MILLISECOND …)` | unsupported | `FLOOR(MICROSECOND(x) / 1000)` |
| Time zone in `getHours(tz)` etc. | `AT TIME ZONE` | `CONVERT_TZ(x, '+00:00', tz)` | unsupported | `AT TIME ZONE` | `AT TIME ZONE` | `AT TIME ZONE` | unsupported |
| Index analysis | BTREE, GIN, GIN+trgm | BTREE, FULLTEXT | BTREE | ART | CLUSTERING, SEARCH_INDEX | not supported in v1 | not supported |

[^bl]: A bytes literal is typed only where nothing else gives it a type, which is the operand of
`size()`; on PostgreSQL and DuckDB an untyped `'\x…'` is text. In a comparison with a bytes column it
is written untyped, as `data = '\x6162'`. With `ConvertParameterized` it is a bound `[]byte`, cast as
`$1::bytea` inside `size()` on PostgreSQL.

[^dj]: Before DuckDB 2.0, `->` and `->>` bind more loosely than an operator to their left:
`age > 30 AND page->>'title' = 'test'` fails and `'test' = page->>'title'` is read as
`('test' = page)->>'title'`. So on DuckDB a JSON access that is an operand is written
`(page->>'title')`, except as the left operand of a comparison that is the whole condition or the
whole of a parenthesized group (`page->>'title' = 'test'`, `NOT (page->>'title' = 'test')`), where
nothing can precede it.

[^el]: Membership in an empty list literal, and `all()`, `exists()` or `exists_one()` over one, is
the constant that is its value on every dialect: `name in []` is `FALSE` (`1 = 0` on OpenSearch),
`[].all(...)` is `TRUE`. PostgreSQL cannot type an empty array (`name = ANY(ARRAY[])` fails). On
MySQL a JSON value, which is NULL where the document lacks the key, is tested with `MEMBER OF`, so
its membership is NULL there and its negation selects nothing, as CEL, which fails on such a row;
`JSON_OVERLAPS(JSON_ARRAY(NULL), ...)` is false.

[^ph]: The default. `WithPlaceholderStyle(PlaceholderQuestion)` emits `?` for any
dialect — see [Placeholder Style](#placeholder-style).

#### NULL columns

A NULL column is CEL's `null`, and so is a NULL element of a list of scalars:
`null != "a"` is true, `null == "a"` false and `null in ["a"]` false, where
SQL's `!=`, `=` and `IN` give NULL. Following the conformance suite's SPEC.md
("NULL columns", "NULL list columns", "Comparisons with true and false"):

- `!=` of a column (a variable, a field of a row-typed variable, or the element
  of a comprehension over a list of scalars) and a literal, a parameter or
  another column is null-safe wherever it is: `age != 20` is
  `age IS DISTINCT FROM 20` on PostgreSQL, DuckDB and BigQuery,
  `NOT (age <=> 20)` on MySQL and Spark, `age IS NOT 20` on SQLite and
  `NOT age = 20` on OpenSearch. `==` keeps `=` at the top of the condition,
  where FALSE and NULL select the same rows, and is null-safe below it
  (`IS NOT DISTINCT FROM`, `<=>`, `IS`): `!(name == "a")` is
  `NOT (name IS NOT DISTINCT FROM 'a')`. Below the top, `name in ["a", "b"]` is
  `CASE WHEN name IS NULL THEN FALSE ELSE <membership> END` (MySQL's
  `JSON_OVERLAPS` is false for NULL already). Any other operand, such as
  `size(name)` or a JSON value, keeps the plain operators.
- A list column that is NULL fails every operation in CEL: `size(list)` has no
  `COALESCE` (`CARDINALITY(list)` on PostgreSQL), `all()` is
  `CASE WHEN list IS NOT NULL THEN ... END` wherever it is, `exists()` and
  `exists_one()` are guarded below the top, and membership below the top is
  guarded on SQLite and DuckDB. BigQuery stores no NULL array and is never
  guarded.
- A boolean expression that is not a column compared with `true` or `false` is
  `(e) != TRUE` wherever it is and `(e) = TRUE` below the top; a boolean column
  keeps `IS TRUE`, `IS NOT TRUE` and so on.

#### OpenSearch SQL notes

OpenSearch is a search engine, so its SQL plugin has no array values, no JSON
functions and no array-building subqueries, and it translates the `WHERE`
condition to a search query. The dialect writes the forms that the
[conformance suite](https://github.com/SPANDigital/cel2sql-conformance) settled
on OpenSearch 3.5.0 (its SPEC.md, "OpenSearch"): each runs on the plugin's
current engine, not its legacy one, and selects the documents CEL selects.
Anything else returns `ErrUnsupportedDialectFeature`:

- `object` fields are plain dot paths: `p.dims.width > 5` → `p.dims.width > 5`;
  `has(p.dims.height)` → `p.dims.height IS NOT NULL`. `has()` on a field of a
  JSON or map value is rejected: OpenSearch does not index a JSON null, so a
  null value cannot be told from a missing key.
- `NOT c` is a `must_not` query, which also selects a document whose field is
  missing, so negation is pushed down to the leaves: `!(a && b)` →
  `NOT a OR NOT b` (each pushed further), `!(x < 1)` → `x >= 1`,
  `!has(f)` → `f IS NULL`, `!s.startsWith("a")` → `LOCATE('a', s) != 1`. For a
  column `x`, `x = v` and `NOT x = v` are each other's negation, as CEL's
  `null != v` is true: `x != 1` and `!(x == 1)` → `NOT x = 1`,
  `!(x in ["a", "b"])` → `NOT x = 'a' AND NOT x = 'b'`; a JSON value takes the
  inverse operator, `!(page.title == "a")` → `page.title != 'a'`. In the
  condition of a conditional, which runs as a script, `x == v` is
  `x IS NOT NULL AND x = v`. Any other operand of `!` is rejected.
- Booleans: `b` → `b = true`, `!b` → `b = false`, `b == true` → `b = true`,
  `b != true` → `NOT b = true` (which, like `IS NOT TRUE`, selects a missing
  `b`). `IS TRUE` and `IS FALSE` run on the legacy engine only. A condition
  that is not a column compared with `true` or `false` is `(e) != true`, and
  its negation takes the inverse operator: `!((x > 1) == false)` →
  `(x > 1) != false`.
- An integer literal branch of a conditional next to a branch that is not one
  is `CAST(n AS LONG)`: the plugin requires one type for every branch, and an
  int column is a `LONG`.
- A boolean literal that is a condition is `1 = 0` or `1 = 1`: `x > 1 && false`
  → `x > 1 AND 1 = 0`, `!false` → `1 = 1`. The plugin drops a bare `TRUE` or
  `FALSE` in a condition.
- Of the comprehensions only `exists()` is translated, in three shapes:
  - over a multi-valued field, one comparison of the element with a constant
    (`==`, `<`, `<=`, `>`, `>=`) is that comparison on the field, written on the
    left: `p.tags.exists(t, t == "sale")` → `p.tags = 'sale'`;
  - over a literal list, the OR of the predicate for each element:
    `["a", "b"].exists(n, p.name == n)` → `(p.name = 'a' OR p.name = 'b')`;
  - over a `nested` field or a JSON list of objects, one comparison of a field
    of the element with a constant:
    `p.variants.exists(v, v.sku == "A")` → `nested(p.variants.sku, p.variants) = 'A'`.

  `all()`, `exists_one()`, `map()`, `filter()`, a comprehension inside another,
  and any other predicate (`!=`, two comparisons, a column or string function in
  the predicate) are rejected, as is `!` of any `exists()`: its `must_not`
  also selects a document whose list is empty, missing or NULL.
- A missing list cannot be told from an empty one, nor a JSON null from a
  missing key: `!` of an `exists()` over a list read from a JSON key, and `!=`
  of a `dyn` JSON value, or its `==` or `in` below the top of the condition, are
  rejected. `!(page.title in [])`, for a value of a map variable, is
  `page.title IS NOT NULL`.
- An `exists()` over a list held in a field is a query, and has no value in
  the script that a conditional or a comparison runs as: as the condition of a
  `? :`, or as an operand of a comparison (`items.exists(...) == true`), it is
  rejected.
- `startsWith`/`endsWith` are `LOCATE(p, s) = 1` and
  `LOCATE(REVERSE(q), REVERSE(s)) = 1`: `LIKE` ignores case on OpenSearch.
- `matches()` becomes `(col REGEXP '[\s\S]*(?:p)[\s\S]*') = 1`: the plugin's
  `REGEXP` returns an integer and matches the whole string (Java's
  `Pattern.matches`), so the pattern is wrapped to match any part of it. Java
  regex is a superset of the safe RE2 subset, and an inline `(?i)` is kept.
- `size()` of a string and `lastIndexOf()` are rejected: `LENGTH` counts bytes
  and there is no `CHAR_LENGTH`. A `SUBSTRING` bound that is not a literal is
  `CAST(x AS INT)`. `format()` is rejected.
- Unary minus of anything but a number literal is `0 - x`. Timestamp and date
  arithmetic uses `DATE_ADD` / `DATE_SUB`; day-of-week is 0 for Sunday, as CEL
  defines it; time-zone arguments to `getHours()` and friends are rejected (no
  `AT TIME ZONE`).
- A boolean column used as a predicate is written `col = true`: the plugin
  silently matches every document for a bare `col`.
- String functions need a `keyword` field or `fielddata=true`; a plain `text`
  field raises an error.
- List indexing, `size()` of a list, `split`, `join`, bytes literals and `in`
  against anything but a literal list are rejected at conversion time.

### Per-Dialect Type Providers

Each dialect has its own type provider for mapping database types to CEL types. All providers support both pre-defined schemas (`NewTypeProvider`) and dynamic schema loading (`LoadTableSchema`):

```go
import "github.com/spandigital/cel2sql/v4/pg"       // PostgreSQL (pgxpool connection string)
import "github.com/spandigital/cel2sql/v4/mysql"     // MySQL (*sql.DB)
import "github.com/spandigital/cel2sql/v4/sqlite"    // SQLite (*sql.DB)
import "github.com/spandigital/cel2sql/v4/duckdb"    // DuckDB (*sql.DB)
import "github.com/spandigital/cel2sql/v4/bigquery"  // BigQuery (*bigquery.Client)
import "github.com/spandigital/cel2sql/v4/spark"     // Spark SQL (*sql.DB; uses DESCRIBE TABLE)
import "github.com/spandigital/cel2sql/v4/opensearch" // OpenSearch (*opensearchapi.Client; uses GET /<index>/_mapping)
```

## Query Analysis and Index Recommendations

cel2sql can analyze your CEL queries and recommend database indexes to optimize performance. The `AnalyzeQuery()` function returns both the converted SQL and **dialect-specific** index recommendations.

### How It Works

`AnalyzeQuery()` examines your CEL expression and detects patterns that would benefit from indexing, then generates dialect-appropriate DDL:

- **Comparison operations** (`==, >, <, >=, <=`) → B-tree (PG/MySQL/SQLite), ART (DuckDB), Clustering (BigQuery)
- **JSON/JSONB path operations** (`->>, ?`) → GIN (PG), functional index (MySQL), Search Index (BigQuery), ART (DuckDB)
- **Regex matching** (`matches()`) → GIN with pg_trgm (PG), FULLTEXT (MySQL)
- **Array operations** (comprehensions, `IN` clauses) → GIN (PG), ART (DuckDB)

### Usage

```go
// PostgreSQL (default dialect)
sql, recommendations, err := cel2sql.AnalyzeQuery(ast,
    cel2sql.WithSchemas(schemas))

// Or specify a dialect
sql, recommendations, err := cel2sql.AnalyzeQuery(ast,
    cel2sql.WithSchemas(schemas),
    cel2sql.WithDialect(mysql.New()))

if err != nil {
    log.Fatal(err)
}

// Use the generated SQL
rows, err := db.Query("SELECT * FROM users WHERE " + sql)

// Review and apply index recommendations
for _, rec := range recommendations {
    fmt.Printf("Column: %s\n", rec.Column)
    fmt.Printf("Type: %s\n", rec.IndexType)
    fmt.Printf("Reason: %s\n", rec.Reason)
    fmt.Printf("Execute: %s\n\n", rec.Expression)
}
```

### Per-Dialect Index Types

| Pattern | PostgreSQL | MySQL | SQLite | DuckDB | BigQuery | Spark | OpenSearch |
|---------|-----------|-------|--------|--------|----------|-------|------------|
| Comparison | BTREE | BTREE | BTREE | ART | CLUSTERING | _(skip)_ | _(skip)_ |
| JSON access | GIN | BTREE (functional) | _(skip)_ | ART | SEARCH_INDEX | _(skip)_ | _(skip)_ |
| Regex | GIN + pg_trgm | FULLTEXT | _(skip)_ | _(skip)_ | _(skip)_ | _(skip)_ | _(skip)_ |
| Array membership | GIN | _(skip)_ | _(skip)_ | ART | _(skip)_ | _(skip)_ | _(skip)_ |
| Comprehension | GIN | _(skip)_ | _(skip)_ | ART | _(skip)_ | _(skip)_ | _(skip)_ |

Spark indexing depends on the storage layer (Delta Z-order, Iceberg sort, plain Parquet) and is out of scope for v1; index analysis is disabled for the Spark dialect. OpenSearch indexes every mapped field itself and has no user-managed SQL indexes, so index analysis is disabled there too. Unsupported patterns in other dialects are silently skipped.

### Example

```go
celExpr := `person.age > 18 && person.metadata.verified == true`
ast, _ := env.Compile(celExpr)

// PostgreSQL recommendations
sql, recs, _ := cel2sql.AnalyzeQuery(ast, cel2sql.WithSchemas(schemas))
// Recommendations:
// 1. CREATE INDEX idx_person_age_btree ON table_name (person.age);
// 2. CREATE INDEX idx_person_metadata_gin ON table_name USING GIN (person.metadata);

// MySQL recommendations
sql, recs, _ = cel2sql.AnalyzeQuery(ast,
    cel2sql.WithSchemas(schemas),
    cel2sql.WithDialect(mysql.New()))
// Recommendations:
// 1. CREATE INDEX idx_person_age_btree ON table_name (person.age);
// 2. CREATE INDEX idx_person_metadata_json ON table_name ((CAST(person.metadata->>'$.path' AS CHAR(255))));

// BigQuery recommendations
sql, recs, _ = cel2sql.AnalyzeQuery(ast,
    cel2sql.WithSchemas(schemas),
    cel2sql.WithDialect(bigquery.New()))
// Recommendations:
// 1. ALTER TABLE table_name SET OPTIONS (clustering_columns=['person.age']);
// 2. CREATE SEARCH INDEX idx_person_metadata ON table_name (person.metadata);
```

### When to Use

- **Development**: Discover which indexes your queries need
- **Performance tuning**: Identify missing indexes causing slow queries
- **Production monitoring**: Analyze user-generated filter expressions

See `examples/index_analysis/` for a complete working example with all 5 dialects.

## Parameterized Queries

cel2sql supports **parameterized queries** (prepared statements) for improved performance, security, and monitoring.

### Benefits

🚀 **Performance** - PostgreSQL caches query plans for parameterized queries, enabling plan reuse across executions
🔒 **Security** - Parameters are passed separately from SQL, providing defense-in-depth SQL injection protection
📊 **Monitoring** - Same query pattern appears in logs/metrics, making analysis easier

### Usage

```go
// Convert to parameterized SQL
result, err := cel2sql.ConvertParameterized(ast)
if err != nil {
    log.Fatal(err)
}

fmt.Println(result.SQL)         // "usr.age > $1 AND usr.name = $2"
fmt.Println(result.Parameters)  // [18 "John"]

// Execute with database/sql
rows, err := db.Query(
    "SELECT * FROM users WHERE " + result.SQL,
    result.Parameters...,
)
```

### Placeholder Style

Each dialect renders its native placeholder by default (`$1` for PostgreSQL and
DuckDB, `?` for MySQL/SQLite/Spark/OpenSearch, `@p1` for BigQuery). Callers whose driver or
query builder rebinds placeholders itself — GORM, `sqlx.Rebind`, squirrel — need
`?` regardless of dialect, because they number placeholders from their own count
across the whole statement and cannot renumber a fragment that arrives numbered:

```go
result, err := cel2sql.ConvertParameterized(ast,
    cel2sql.WithPlaceholderStyle(cel2sql.PlaceholderQuestion))
// result.SQL: "name = ? AND age > ?"

db.Where(result.SQL, result.Parameters...).Find(&users)  // GORM
```

See [docs/parameterized-queries.md](docs/parameterized-queries.md#placeholder-style)
for why rewriting `$n` yourself is unsafe, and for the one PostgreSQL expression
(`has()` on a JSONB column) this style rejects.

### What Gets Parameterized?

**Parameterized** (values become placeholders):
- ✅ String literals: `'John'` → `$1`
- ✅ Numeric literals: `42`, `3.14` → `$1`, `$2`
- ✅ Byte literals: `b"data"` → `$1`

**Kept Inline** (for query plan optimization):
- ❌ `TRUE`, `FALSE` - Boolean constants
- ❌ `NULL` - Null values

PostgreSQL's query planner optimizes better when it knows boolean and null values at plan time.

### Example Comparison

```go
celExpr := `usr.age > 18 && usr.active == true && usr.name == "John"`
ast, _ := env.Compile(celExpr)

// Non-parameterized (inline values)
sql, _ := cel2sql.Convert(ast)
// SQL: usr.age > 18 AND usr.active IS TRUE AND usr.name = 'John'

// Parameterized (placeholders + parameters)
result, _ := cel2sql.ConvertParameterized(ast)
// SQL: usr.age > $1 AND usr.active IS TRUE AND usr.name = $2
// Parameters: [18 "John"]
// Note: TRUE is kept inline for query plan efficiency
```

### Prepared Statements

For maximum performance with repeated queries, use prepared statements:

```go
result, _ := cel2sql.ConvertParameterized(ast)

// Prepare once
stmt, err := db.Prepare("SELECT * FROM users WHERE " + result.SQL)
defer stmt.Close()

// Execute multiple times with different parameters
rows1, _ := stmt.Query(25)  // age > 25
rows2, _ := stmt.Query(30)  // age > 30
rows3, _ := stmt.Query(35)  // age > 35 (reuses cached plan!)
```

See the [parameterized example](examples/parameterized/) for a complete working demo with PostgreSQL integration.

## Common Use Cases

### 1. User Filters

```go
// CEL: Simple comparison
usr.age > 21 && usr.country == "USA"
// SQL: usr.age > 21 AND usr.country = 'USA'
```

### 2. Text Search

```go
// CEL: String operations
usr.email.startsWith("admin") || usr.name.contains("John")
// SQL: usr.email LIKE 'admin%' ESCAPE E'\\' OR POSITION('John' IN usr.name) > 0
```

### 3. Date Filters

```go
// CEL: Date comparisons
usr.created_at > timestamp("2024-01-01T00:00:00Z")
// SQL: usr.created_at > CAST('2024-01-01T00:00:00Z' AS TIMESTAMP WITH TIME ZONE)
```

### 4. JSON/JSONB Fields

```go
// CEL: JSON field access
usr.preferences.theme == "dark"
// SQL: usr.preferences->>'theme' = 'dark'
```

### 5. Array Operations

```go
// CEL: Check if all items match
usr.scores.all(s, s >= 60)
// SQL: NOT EXISTS (SELECT 1 FROM UNNEST(usr.scores) AS s WHERE NOT (s >= 60))
```

### 6. Multi-Dimensional Arrays

cel2sql supports PostgreSQL multi-dimensional arrays (1D, 2D, 3D, 4D+) with automatic dimension detection:

```go
// Define schema with multi-dimensional arrays
schema := pg.NewSchema([]pg.FieldSchema{
    {Name: "tags", Type: "text", Repeated: true, Dimensions: 1},      // 1D: text[]
    {Name: "matrix", Type: "integer", Repeated: true, Dimensions: 2},  // 2D: integer[][]
    {Name: "cube", Type: "float", Repeated: true, Dimensions: 3},      // 3D: float[][][]
})

// CEL: size() automatically uses correct dimension
ast, _ := env.Compile("size(data.matrix) > 0")
// SQL: COALESCE(ARRAY_LENGTH(data.matrix, 2), 0) > 0

// Or load dimensions automatically from database
provider, _ := pg.NewTypeProviderWithConnection(ctx, connString)
provider.LoadTableSchema(ctx, "products")  // Dimensions detected from schema
```

**Dimension Detection:**
- Detects dimensions from PostgreSQL type strings (`integer[][]`, `_int4[]`)
- Works with both bracket notation and underscore notation
- Defaults to 1D for backward compatibility when no schema is provided

## Documentation

- 📖 **[Getting Started Guide](docs/getting-started.md)** - Step-by-step tutorial
- 🔧 **[JSON/JSONB Support](docs/json-support.md)** - Working with JSON data
- 🎯 **[Array Comprehensions](docs/comprehensions.md)** - Advanced array operations
- 🔍 **[Regex Matching](docs/regex-matching.md)** - Pattern matching with regex
- 🛡️ **[Security Guide](docs/security.md)** - Security features and best practices
- 📚 **[Operators Reference](docs/operators-reference.md)** - Complete operator list
- 💡 **[Examples](examples/)** - More code examples
- ✅ **[Conformance suite](CONTRIBUTING.md#the-conformance-suite)** - The test cases cel2sql shares with the rest of [the cel2sql family](#the-cel2sql-family)
- 📝 **[Changelog](CHANGELOG.md)** - What changed in each release

## Supported Features

| Feature | CEL Example | PostgreSQL SQL |
|---------|-------------|----------------|
| Comparisons | `age > 18` | `age > 18` |
| Logic | `active && verified` | `active AND verified` |
| Strings | `name.startsWith("A")` | `name LIKE 'A%' ESCAPE E'\\'` |
| Lists | `"admin" in roles` | `'admin' = ANY(roles)` |
| Multi-Dim Arrays | `size(matrix) > 0` | `COALESCE(ARRAY_LENGTH(matrix, 2), 0) > 0` |
| JSON | `data.key == "value"` | `data->>'key' = 'value'` |
| Regex | `email.matches(r".*@test\.com")` | `email ~ '.*@test\.com'` |
| Dates | `created_at.getFullYear() == 2024` | `EXTRACT(YEAR FROM created_at) = 2024` |
| Conditionals | `age > 30 ? "senior" : "junior"` | `CASE age > 30 WHEN TRUE THEN 'senior' WHEN FALSE THEN 'junior' END` |

### Regex Matching Limitations

cel2sql automatically converts CEL's RE2 regex patterns to PostgreSQL POSIX regex. While most common patterns work, some RE2 features are **not supported** and will return errors:

**Supported:**
- ✅ Basic patterns: `.*`, `[a-z]+`, `\d{3}`
- ✅ Case-insensitive flag: `(?i)pattern` → Uses `~*` operator (`REGEXP_LIKE(x, 'p', 'i')` on MySQL; kept in the pattern on BigQuery and Spark)
- ✅ A pattern held in a column, `name.matches(pattern)`: passed to the engine unchanged, with the dialect's match operator or function; it cannot be converted or checked
- ✅ Character classes: `\d`, `\w`, `\s`, `\b`, `\B` (converted to POSIX on PostgreSQL, outside a bracket expression only: `[\d-]` is passed as written)
- ✅ Non-capturing groups: `(?:...)`, passed to the engine as written; `(?:ab)+` is accepted, `(?:a+)+` is refused as a nested quantifier

**Unsupported:**
- ❌ Lookahead assertions: `(?=...)`, `(?!...)`
- ❌ Lookbehind assertions: `(?<=...)`, `(?<!...)`
- ❌ Named capture groups: `(?P<name>...)`
- ❌ Inline flags (except `(?i)`): `(?m)`, `(?s)`, `(?-i)`, etc.
- ❌ On MySQL, Spark and OpenSearch, a `[` inside a bracket expression (a POSIX class such as `[[:alpha:]]` included) or `&&` in one: ICU and Java read a nested class and an intersection, where RE2 reads members. An escaped `\[` is fine: `^[\[(]`
- ❌ A pattern that does not compile as RE2, on every dialect

**ReDoS Protection:**
cel2sql includes automatic validation to prevent Regular Expression Denial of Service attacks:
- Pattern length limited to 500 characters
- Nested quantifiers blocked: `(a+)+` ❌
- Quantified alternation blocked: `(a|a)*` ❌
- Capture group limit: 20 maximum
- Nesting depth limit: 10 levels

See [Regex Matching documentation](docs/regex-matching.md) for complete details, safe pattern examples, and performance tips.

## Type Mapping

| CEL Type | PostgreSQL | MySQL | SQLite | DuckDB | BigQuery |
|----------|-----------|-------|--------|--------|----------|
| `int` | `bigint` | `SIGNED` | `INTEGER` | `BIGINT` | `INT64` |
| `double` | `double precision` | `DOUBLE` | `REAL` | `DOUBLE` | `FLOAT64` |
| `bool` | `boolean` | `UNSIGNED` | `INTEGER` | `BOOLEAN` | `BOOL` |
| `string` | `text` | `CHAR` | `TEXT` | `VARCHAR` | `STRING` |
| `bytes` | `bytea` | `BINARY` | `BLOB` | `BLOB` | `BYTES` |
| `list` | `ARRAY` | JSON array | JSON array | `LIST` | `ARRAY` |
| `timestamp` | `timestamptz` | `DATETIME` | `datetime()` | `TIMESTAMPTZ` | `TIMESTAMP` |
| `duration` | `INTERVAL` | `INTERVAL` | string modifier | `INTERVAL` | `INTERVAL` |

## Dynamic Schema Loading

Load table schemas directly from your database at runtime instead of defining them manually. Each dialect provider supports introspecting table schemas from a live database connection.

### PostgreSQL

```go
import "github.com/spandigital/cel2sql/v4/pg"

// PostgreSQL accepts a connection string and manages its own connection pool
provider, _ := pg.NewTypeProviderWithConnection(ctx, "postgres://user:pass@localhost/db")
defer provider.Close()

provider.LoadTableSchema(ctx, "users")

env, _ := cel.NewEnv(
    cel.CustomTypeProvider(provider),
    cel.Variable("usr", cel.ObjectType("users")),
)
```

### MySQL

```go
import (
    "database/sql"
    _ "github.com/go-sql-driver/mysql"
    "github.com/spandigital/cel2sql/v4/mysql"
)

// MySQL accepts a *sql.DB — you own the connection
db, _ := sql.Open("mysql", "user:pass@tcp(localhost:3306)/mydb?parseTime=true")
defer db.Close()

provider, _ := mysql.NewTypeProviderWithConnection(ctx, db)
provider.LoadTableSchema(ctx, "users")

env, _ := cel.NewEnv(
    cel.CustomTypeProvider(provider),
    cel.Variable("usr", cel.ObjectType("users")),
)

sql, _ := cel2sql.Convert(ast, cel2sql.WithDialect(mysqlDialect.New()),
    cel2sql.WithSchemas(provider.GetSchemas()))
```

### SQLite

```go
import (
    "database/sql"
    _ "modernc.org/sqlite"
    "github.com/spandigital/cel2sql/v4/sqlite"
)

db, _ := sql.Open("sqlite", "mydb.sqlite")
defer db.Close()

provider, _ := sqlite.NewTypeProviderWithConnection(ctx, db)
provider.LoadTableSchema(ctx, "users")

env, _ := cel.NewEnv(
    cel.CustomTypeProvider(provider),
    cel.Variable("usr", cel.ObjectType("users")),
)

sql, _ := cel2sql.Convert(ast, cel2sql.WithDialect(sqliteDialect.New()),
    cel2sql.WithSchemas(provider.GetSchemas()))
```

### DuckDB

```go
import (
    "database/sql"
    "github.com/spandigital/cel2sql/v4/duckdb"
)

// DuckDB accepts *sql.DB — works with any DuckDB driver (requires CGO)
db, _ := sql.Open("duckdb", "mydb.duckdb")
defer db.Close()

provider, _ := duckdb.NewTypeProviderWithConnection(ctx, db)
provider.LoadTableSchema(ctx, "users")

env, _ := cel.NewEnv(
    cel.CustomTypeProvider(provider),
    cel.Variable("usr", cel.ObjectType("users")),
)

sql, _ := cel2sql.Convert(ast, cel2sql.WithDialect(duckdbDialect.New()),
    cel2sql.WithSchemas(provider.GetSchemas()))
```

### BigQuery

```go
import (
    "cloud.google.com/go/bigquery"
    bqprovider "github.com/spandigital/cel2sql/v4/bigquery"
)

// BigQuery uses the BigQuery client API (not database/sql)
client, _ := bigquery.NewClient(ctx, "my-project")
defer client.Close()

provider, _ := bqprovider.NewTypeProviderWithClient(ctx, client, "my_dataset")
provider.LoadTableSchema(ctx, "users")

env, _ := cel.NewEnv(
    cel.CustomTypeProvider(provider),
    cel.Variable("usr", cel.ObjectType("users")),
)

sql, _ := cel2sql.Convert(ast, cel2sql.WithDialect(bigqueryDialect.New()),
    cel2sql.WithSchemas(provider.GetSchemas()))
```

### Notes

- **PostgreSQL** manages its own connection pool via `pgxpool` — call `provider.Close()` when done.
- **MySQL, SQLite, DuckDB** accept a `*sql.DB` you provide — you own the connection lifecycle. `Close()` is a no-op.
- **BigQuery** accepts a `*bigquery.Client` + dataset ID — you own the client lifecycle. `Close()` is a no-op.
- All providers also support pre-defined schemas via `NewTypeProvider(schemas)` if you don't need runtime introspection.

See [Getting Started Guide](docs/getting-started.md) for more details.

## Requirements

- Go 1.26 or higher

### CGO Requirement (DuckDB only)

The DuckDB dialect's `LoadTableSchema` requires a DuckDB Go driver (e.g., `github.com/marcboeker/go-duckdb`) which depends on **CGO** and a C/C++ compiler. This means:

- You must have `CGO_ENABLED=1` (the Go default on most platforms)
- A C/C++ compiler must be installed (GCC, Clang, or MSVC)
- Cross-compilation requires a C cross-compiler for the target platform

**All other dialects (PostgreSQL, MySQL, SQLite, BigQuery) use pure Go drivers and do not require CGO.**

If you only use DuckDB with pre-defined schemas via `duckdb.NewTypeProvider()` (no live database connection), CGO is **not** required.

## Contributing

Contributions are welcome! Please see [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

## The cel2sql family

cel2sql is implemented in five languages. Every implementation converts CEL to SQL for the same seven dialects — PostgreSQL, MySQL, SQLite, DuckDB, BigQuery, Spark and OpenSearch — and is held to the same [conformance suite](https://github.com/SPANDigital/cel2sql-conformance): each case is a CEL expression, the SQL it must become on each dialect, and the rows that SQL must select on a real database.

| Language | Repository | Package | Install |
|---|---|---|---|
| Go (the original) — this library | [cel2sql](https://github.com/SPANDigital/cel2sql) | [`github.com/spandigital/cel2sql/v4`](https://pkg.go.dev/github.com/spandigital/cel2sql/v4) | `go get github.com/spandigital/cel2sql/v4` |
| Python | [pycel2sql](https://github.com/SPANDigital/pycel2sql) | [`pycel2sql`](https://pypi.org/project/pycel2sql/) | `pip install pycel2sql` |
| Java | [cel2sql4j](https://github.com/SPANDigital/cel2sql4j) | [`com.spandigital:cel2sql4j`](https://central.sonatype.com/artifact/com.spandigital/cel2sql4j) | Gradle or Maven, see the cel2sql4j README |
| .NET | [Cel2Sql.NET](https://github.com/SPANDigital/Cel2Sql.NET) | `Cel2Sql` (not yet on NuGet) | build from source |
| Rust | [cel2sql-rs](https://github.com/SPANDigital/cel2sql-rs) | [`cel2sql`](https://crates.io/crates/cel2sql) | `cargo add cel2sql` |

This library pins suite [v0.28.0](https://github.com/SPANDigital/cel2sql-conformance/releases/tag/v0.28.0) in `conformance/VERSION` and passes every case. The rows runner takes engine versions from `CEL2SQL_CONFORMANCE_POSTGRESQL_VERSION` and `CEL2SQL_CONFORMANCE_MYSQL_VERSION`. See how every implementation does on each case on the [parity page](https://spandigital.github.io/cel2sql-conformance/parity.html), and this library's known gaps in [`conformance/gaps.yaml`](conformance/gaps.yaml).

## License

Apache 2.0 - See [LICENSE](LICENSE) for details.

## Related Projects

- [CEL-Go](https://github.com/cel-expr/cel-go) - Common Expression Language implementation in Go
- [CEL Spec](https://github.com/cel-expr/cel-spec) - Common Expression Language specification

## Need Help?

- 📖 Check the [documentation](docs/)
- 💬 [Open an issue](https://github.com/SPANDigital/cel2sql/issues)
- 🌟 Star the repo if you find it useful!
