# Changelog

## [Unreleased]

## [4.32.0] - 2027-01-01
### Fixed
The defects that conformance suite v0.34.0 found (its SPEC.md, "JSON key chains": `has()` inside an expression, An index reads only a list, `has()` of a key of an element, List indexes that read nothing; "JSON lists": Membership in a `dyn` value; "Computed list indexes": An index into a JSON list), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite, and DuckDB 1.4.5, 1.5.6 and 2.0.0:
- **`has()` inside an expression is the guarded form with no parentheses of its own**: `CASE WHEN jsonb_typeof(tree->'a') = 'object' THEN ... END IS FALSE`.
- **`has()` of a key of a loop element tests the element.** SQLite writes `CASE WHEN r.type = 'object' THEN ... END`; Spark, which reads the elements of a JSON list as text, fails with `ErrUnsupportedDialectFeature`.
- **`in` over a `dyn` or `map` JSON value tests the elements of an array and the keys of an object**: `CASE jsonb_typeof(tree->'m') WHEN 'array' THEN ... WHEN 'object' THEN tree->'m'->'k' IS NOT NULL END`, on every SQL dialect; before, an object was read as a list.
- **A trailing list index reads only an array** on PostgreSQL `jsonb` and MySQL: `CASE WHEN jsonb_typeof(doc->'labels') = 'array' THEN doc->'labels'->>0 END`, and the same for an index followed by another index. `->>0` of a `jsonb` scalar read the scalar, and MySQL's `[0]` of a non-array the value itself.
- **A literal list index that is negative, a fraction, or 2147483648 or more reads nothing**: `tree.rows[-1].a.b == "s"` is `NULL = 's'`, keeping the forms around it. Before, a negative index, a fraction and a uint past the int range were refused (`ErrInvalidArguments`), and an index from 2147483648 to 2^63-1 was written into the path (`tree->'rows'->2147483648`, which PostgreSQL does not run: `jsonb -> bigint` does not exist). The index never reaches the SQL.
- **A computed index into a JSON list is a step of the path**, checked for being an integral number in `0..2147483647`: `tree->'rows'->(CASE WHEN jsonb_typeof(tree->'n') = 'number' THEN ... END)->'a'->>'b'`; an int index is bounded the same way. Before, `tree.labels[age - 29]` was `tree->>'labels'[age - 29 + 1]`, which PostgreSQL does not run.
- **Spark `from_json` of a key `_corrupt_record`** names another corrupt-record column, so the key is read.
- **A value sought in a JSON array or object is not read as a column of `json_each`** on SQLite and DuckDB: where it names `key` or `value` (or another column of `json_each`), directly or through its column alias, it is evaluated outside the subquery, `COALESCE(key IN (SELECT key FROM json_each(page)), FALSE)`, false for a NULL value, so that `key in page` cannot read `json_each`'s own `key` (`... WHERE key = key`). This also covers membership in a JSON array column.
- **Membership in a loop element keeps the element JSON**: `tree.rows.exists(r, "q" in r)` reads the elements with `jsonb_array_elements` on PostgreSQL (not `_text`, on which `jsonb_typeof` fails) and as JSON on MySQL; SQLite takes the element's type from `json_each`'s `type` column, as a string element's text would parse as JSON; Spark refuses.
- **A compound value sought in a map is one operand**: `(name + "x") in page` is `page->(name || 'x')` on PostgreSQL, where `->` binds more tightly than `||`, and `tree.a in page` is `page->(tree->>'a')`, where `page->tree->>'a'` read `page->tree`.
- **An int read from JSON as a computed list index is read as a JSON number**: `tree.labels[string_int_map.one]` no longer compares `string_int_map->>'one'`, text, with the bounds.
- **`has()` through a computed index on a loop element** takes the element's test, as any `has()` on a loop element does (SQLite `r.type = 'object'`, Spark refuses).
- **A value sought that is read from a missing JSON key stays NULL** in a `dyn` membership: `!(tree.k in tree.o)` is `NOT (... CASE WHEN tree->>'k' IS NOT NULL THEN <membership> END ...)`. Before, the `COALESCE(..., FALSE)` of PostgreSQL, BigQuery and Spark and the `EXISTS` of SQLite and DuckDB made it FALSE, so the negation selected the row, and MySQL's `JSON_ARRAY(NULL)` found a JSON null element.
- **A NULL column sought in a JSON object is FALSE below the top** on MySQL (`COALESCE(name MEMBER OF(JSON_KEYS(X)), FALSE)`), DuckDB (`COALESCE(list_contains(...), FALSE)`) and Spark (`COALESCE(map_contains_key(M, name), CASE WHEN M IS NOT NULL THEN FALSE END)`), whose key tests gave NULL.
- **A loop element kept as JSON is read as its scalar's text where it is compared or in arithmetic**: `tree.rows.exists(r, r == "x" || "q" in r)` is `(r #>> '{}') = 'x'` on PostgreSQL, `JSON_UNQUOTE(r.value)` on MySQL, `(r ->> '$')` on DuckDB and `JSON_VALUE(r)` on BigQuery; before, PostgreSQL compared `jsonb` with text.
- **SQLite's `rowid`, `_rowid_` and `oid`** are columns of `json_each` too: a value sought that names one is evaluated outside the subquery.

### Changed
- **BEHAVIOUR CHANGE: changed SQL**: `has()` inside an expression; `has()` on a SQLite loop element; `in` over a dyn or map JSON value (all SQL dialects); a trailing list index on PostgreSQL `jsonb` and MySQL; list indexes that read nothing (now `NULL`, were refused); computed indexes into JSON lists. **Newly rejected** (`ErrUnsupportedDialectFeature`): `has()` of a key of a loop element on Spark; Spark membership in a JSON value whose path ends at a list index, and in a loop element; `has()` through a computed index on a Spark loop element.
- New in package `dialect` (all additive, optional): the interfaces `JSONLoopElementTestWriter` (SQLite, Spark), `JSONListIndexTypedWriter` and `JSONPathAccessTypedWriter` (PostgreSQL), `JSONDynMembershipWriter` (PostgreSQL, MySQL, SQLite, DuckDB, BigQuery, Spark), `JSONOuterMembershipWriter` (SQLite, DuckDB), `JSONLoopElementMembershipWriter` (SQLite, Spark), `JSONMapKeyMembershipCall` (Spark), `JSONNullTestOfWriter` (the six SQL dialects), `JSONValueNullTestOfWriter` (Spark) and `JSONComputedIndexWriter` (the six SQL dialects) and `JSONScalarTextWriter` (PostgreSQL, MySQL, DuckDB, BigQuery); the type `JSONComputedIndexForm` and its constants; the constant `MaxJSONListIndex`; and the helpers `WriteCoalescedFalse`, `CheckJSONComputedIndexPath`, `WriteBoundedIntIndex`, `WriteJSONNumberIndex` and `WriteConcatJSONPath`. The built-in dialects gain the methods of those interfaces.
- **Conformance suite updated to v0.34.0**: 850 cases.

## [4.31.0] - 2027-01-01
### Fixed
The defects that conformance suite v0.33.0 found (its SPEC.md, "JSON key chains": Chains on loop elements, A chain after a list index, Parentheses, `has()` where CEL fails; "`has()` on BigQuery and Spark"; "Limits" → "Steps of a chain"):
- **A key chain on a loop element is the field chain.** The iteration variable of a comprehension over a JSON list of objects is a JSON value, so `v["k"]`, `i["sku"].code` and `v["a"].b` now give exactly the SQL of `v.k`, `i.sku.code` and `v.a.b` under `exists()`, `all()`, `exists_one()` and `filter()`, in every context (equality, the JSON null test, the numeric cast, `has()`, `!has()`, `in`, `size()`, `startsWith()`). They were read as list indexes (`v[1]`, `JSON_EXTRACT(v.value, '$[0]')`). An iteration variable over a list of strings is still compared as text, even when it has the name of a JSON variable.
- **A chain after a list index is one JSON path.** `tree.rows[0].a.b`, `tree["rows"][0]["a"]["b"]` and `product.metadata["variants"][0].color` are `tree->'rows'->0->'a'->>'b'` on PostgreSQL, `tree->>'$.rows[0].a.b'` on MySQL, `json_extract(tree, '$.rows[0].a.b')` on SQLite, `(tree->'rows'->0->'a'->>'b')` on DuckDB, `JSON_VALUE(tree, '$.rows[0].a.b')` on BigQuery and `get_json_object(tree, '$.rows[0].a.b')` on Spark, in every context (null test, numeric cast, `has()`, `in`, `size()`, comprehensions, a second index, string functions). It was `tree->'rows'->>0.a.b`, which PostgreSQL does not parse, and the like on the other dialects. An index reads only a list: on MySQL, which reads `[0]` of a value that is not an array as the value itself, every read of such a path is guarded, `CASE WHEN JSON_TYPE(tree->'$.rows') = 'ARRAY' THEN tree->>'$.rows[0].a.b' END` (the value, the null test, `has()`, `JSON_LENGTH`, the list of `in` and `exists()`), and on PostgreSQL `has()` after an index is the `->` chain `tree->'rows'->0->'a'->'b' IS NOT NULL`, since `jsonb_extract_path` reads `'0'` as a key of an object too. On OpenSearch, which has no list index, it fails with `ErrUnsupportedDialectFeature` (it failed with "Unsupported type in expression" for `size()`). The list index counts one level of depth.
- **`has()` where CEL fails matches no row.** Away from the top of the condition (under `!`, in a comparison, a conditional, `all()`), `has()` of a JSON key is guarded by the test that its parent is an object: `NOT (CASE WHEN jsonb_typeof(tree->'a') = 'object' THEN jsonb_extract_path(tree, 'a', 'b') IS NOT NULL END)`, with `json_typeof` for a `json` column, `JSON_TYPE(...) = 'OBJECT'` on MySQL, `json_type(...) = 'object'` on SQLite, `json_type(...) = 'OBJECT'` on DuckDB and `JSON_TYPE(JSON_QUERY(...)) = 'object'` on BigQuery; for one key the parent is the column itself. `!has(tree.a.b)` selected rows whose `a` is missing, a number, a string or JSON null, and rows whose column is NULL. At the top `has()` keeps its form.
- **Spark `has()` of a path reads the parent with `from_json`**: `map_contains_key(from_json(tree, 'STRUCT<`a`: MAP<STRING, STRING>>').`a`, 'b')`, with nested STRUCTs for deeper paths and an `ARRAY` and `get(..., i)` after an index. `get_json_object` strips the quotes of a string, so `array_contains(json_object_keys(get_json_object(tree, '$.a')), 'b')` was true where `a` is the string `{"b":null}`. After a list index the element is read with `get_json_object` and parsed by itself, inside `CASE WHEN get_json_object(tree, '$.rows[0].a') IS NOT NULL THEN ... END`. One-key `has()` keeps `array_contains(json_object_keys(x), 'k')`.
- **More forms of a chain after a list index.** `has(tree.rows[0].a)`, where the key is read directly off a list element, is a JSON presence test on the one path (`tree->'rows'->0->'a' IS NOT NULL` on PostgreSQL, the guarded `JSON_CONTAINS_PATH` on MySQL, with the object guard under `!`); it was `tree->'rows'->>0.a IS NOT NULL`, which does not parse. Spark, which has no exact form for it, refuses it with `ErrUnsupportedDialectFeature`. `tree.rows[0][0].a` is one path (`tree->'rows'->0->0->>'a'`); it failed with `ErrInvalidJSONPath`. `tree.rows[1.0].a` is `tree.rows[1].a`; the chain ended at the index. With `WithJSONVariables("tree")`, `tree[0].labels.exists(...)` reads the list with `jsonb_array_elements_text`, not the `json_` function.
- **A uint or double constant list index reads the element it names.** `tree.rows[1u]` and `tree.rows[1.0]` read element 0, since the index was taken as an int and a uint or double constant has none (`tree->'rows'->>0`); they now give exactly the SQL of `tree.rows[1]`. A uint index above the int range (`tree.rows[18446744073709551615u]`, which also read element 0) fails with `ErrInvalidArguments`, as `math.MaxInt64` does, and so does a double index that is not an integer (`tree.rows[1.5]`). An index after which keys follow is kept as a uint64 to the SQL, so none is narrowed or wraps around.
- **Spark `has()` of a path refuses a key it cannot quote.** The keys before the last are written as backquoted names inside the `from_json` schema string and the field access, so `Dialect.WriteJSONExtractPath`, called directly with a key that is not a plain name, now fails with `dialect.ErrInvalidJSONPathKey`; a key with a backquote, a quote and `--` could end the literal. The converter passes only plain names, so its output is unchanged.
- **PostgreSQL one-key `has()` is `x->'k' IS NOT NULL`** on a `jsonb` value too; `x ? 'k'` is true of the JSON string `"k"`, where CEL fails. So `has()` on a `jsonb` column no longer writes a `?` operator, and converts with `PlaceholderQuestion`.

### Changed
- **BEHAVIOUR CHANGE: changed SQL**: `has()` of a JSON key away from the top (guarded, above); PostgreSQL one-key `has()` (`x->'k' IS NOT NULL` for `x ? 'k'`); Spark `has()` of a path of two or more keys (`from_json`); an index with a string literal on a loop element over JSON objects (the field form); a chain after a constant list index of a JSON value (one path); a uint or integral double constant list index (the element it names, not element 0). **Newly rejected** on OpenSearch (`ErrUnsupportedDialectFeature`): a key after a list index of a JSON value. **Newly rejected** on every dialect (`ErrInvalidArguments`): a uint list index above the int range and a double list index that is not an integer. **Who is affected:** callers who negate `has()` of JSON keys or use it inside other operators, who use `has()` of paths on Spark, who index loop elements with string literals, or who read keys after a list index.
- New in package `dialect`: the optional interfaces `JSONObjectTestWriter` (implemented by PostgreSQL, MySQL, SQLite, DuckDB and BigQuery) and `JSONObjectGuardedExistenceWriter` (MySQL), and `JSONPathIndex`, `JSONPathIndexOf`, `JSONPathHasIndex`, `IsJSONPathKey`, `WriteJSONPathString` and `ErrInvalidJSONPathKey`: a JSON path passed to a dialect may now hold a list index step (`"[0]"`) after which keys follow, only for a dialect that implements `JSONListIndexWriter`. `JSONPathIndexOf` accepts only the exact text `JSONPathIndex` writes (`[`, a uint64 in decimal without sign or leading zero, `]`), and the dialects write an index step from its number, never from the segment's text, so a segment such as `"[0]') OR 1=1 --"` is a key and is escaped. The converter tells a key from an index step by the expression it comes from, not by its text. PostgreSQL and BigQuery now also implement `JSONPathAccessWriter`, writing what `WriteJSONFieldAccess` wrote step by step. Go API compatible: no existing interface or function signature changed.
- **Conformance suite updated to v0.33.0**: 781 cases. The fixtures add `rows` and `cells` to `tree` and `tree_json`, non-object parents on people rows 6 to 8 and product row 6, a NULL product row 7 and people rows 9 and 10, and an OpenSearch override for a row's JSON column, which this runner (it loads no OpenSearch fixtures) needs no change for; the runner needed no change. `conformance/gaps.yaml` is empty.

## [4.30.0] - 2027-01-01
### Fixed
The defects that conformance suite v0.32.0 found (its SPEC.md, "JSON key chains" and "Limits" → "Depth and length" → "Steps of a chain"), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite (modernc) and DuckDB (Go driver; 1.4.5, 1.5.6 and 2.0.0 by hand):
- **A key read by index with a string literal is the field of that name.** On a JSON variable, a `dyn` variable declared through `WithJSONVariables` or a schema JSON column, `tree["a"]["b"]`, `tree.a["b"]`, `tree["a"].b`, `tree["a"].c.d` and `product.metadata["specs"].color` now give exactly the SQL of the field chain `tree.a.b` (`tree->'a'->>'b'` on PostgreSQL, `tree->>'$.a.b'` on MySQL, `tree.a.b` on OpenSearch), in every context: `==`, `!=` and negated `==` with the JSON null test, numeric comparison with its cast, `has()` (a key holding JSON null is present), `size()`, `in`, the range of `exists()`/`all()`, a list index after the chain and string functions. The index was read as a list index (`tree->>0.b`, `product.metadata[1].color`), which fails on the engines; OpenSearch refused it ("list indexing"). The PostgreSQL function family follows the root column (`json_typeof` for a `json` column).
- **Every step of a chain counts toward the depth limit.** The steps of a JSON field chain were not counted, so `tree.a…a == "x"` with 99, 200 or more keys, and `has()` of 200 fields, converted. Each field or index step is now one level (the root at depth 1), so 98 keys convert and 99 fail with `ErrMaxDepthExceeded`, in both forms. A chain is collected once, and fails as soon as it passes the limit.
- **A key that is not a plain name fails with `ErrInvalidFieldName` at any step of a chain**: `tree.a["b c"]` was read as a list index and converted.

### Changed
- **BEHAVIOUR CHANGE: newly rejected** (`ErrMaxDepthExceeded`): JSON field chains deeper than the depth limit (`WithMaxDepth`, default 100), counting each step; (`ErrInvalidFieldName`): a key that is not a plain name read by index anywhere in a chain on a JSON value (`tree.a["b c"]`). **Changed SQL**: a string-literal index on a JSON value (JSON variable, `dyn` JSON variable or schema JSON column) is written as the field of that name, on every dialect; it was written as a list index. **Newly accepted** on OpenSearch: such index chains, written as the field chain's dotted path. **Who is affected:** callers who index JSON values with string literals, or whose JSON field chains are near the depth limit. A string index after a numeric list index (`t.rows[0]["a"]`), and on an iteration variable, is written as before.
- Go API compatible: no interface or function signature changed.
- **Conformance suite updated to v0.32.0**: 708 cases. The fixtures add the JSON columns `people.tree`, `product.tree` (jsonb) and `product.tree_json` (json), and `default` gains `tree: dyn`; the runner needed no change. `conformance/gaps.yaml` is empty.

## [4.29.0] - 2027-01-01
### Fixed
The defects that conformance suite v0.31.0 found (its SPEC.md, "Reserved words" → "JSON keys", and "Limits" → "Column names"), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite (modernc) and DuckDB (Go driver; 1.4.5, 1.5.6 and 2.0.0 by hand):
- **A JSON key meets no reserved word.** A key is data inside a quoted string or path (`page->>'update'`, `'$.update'`), so `page.update == "now"` on MySQL and SQLite, `page.qualify` on MySQL, DuckDB and BigQuery, `product.metadata.specs.lateral` and `has(product.metadata.update)` now convert; they failed with `ErrInvalidFieldName`. A key read by index, `page["select"]`, is no longer checked against the root package's generic PostgreSQL-like list (nor its 63-character limit) on any dialect. A key must still be a plain name (letters, digits, underscore, not starting with a digit). OpenSearch, which writes a key bare as a segment of a dotted path, still refuses a key on its list (`page.score`, `page["select"]`), now for every key of a nested path too, with `ErrInvalidFieldName`.
- **Column-name length limits are the suite's.** BigQuery refuses a field name (after column aliases) over 300 characters (it checked none), and OpenSearch one over 50,000. PostgreSQL 63 and MySQL 64 are unchanged; SQLite, DuckDB and Spark keep none. The limits apply to the SQL name written: a variable with a column alias (`WithColumnAliases`) is checked by its alias, not its CEL name, on every dialect, so a long CEL name aliased to a short column converts, and a short one aliased to a column past the limit fails. Loop-variable limits are unchanged: OpenSearch checks a loop variable's format and reserved words with no length limit (it now implements `dialect.LoopVariableNameValidator`).

### Changed
- **BEHAVIOUR CHANGE: newly accepted**: JSON keys that are reserved words of the dialect, on the six SQL dialects, read as a field, by index, in a nested path or under `has()`; JSON keys read by index longer than 63 characters. **Newly rejected** (`ErrInvalidFieldName`): field and column names over 300 characters on BigQuery and over 50,000 on OpenSearch. The key of a map index on a map that is not a JSON variable, written bare as `m.key`, is now checked with the dialect's `ValidateFieldName` instead of the generic list. **Who is affected:** callers with such JSON keys or such long column names.
- **Newly accepted** on every dialect: a variable whose CEL name breaks the field-name rules (length, reserved word) but whose column alias meets them; the CEL name is not written.
- New optional interface `dialect.JSONKeyValidator` (`ValidateJSONKey`), implemented by OpenSearch; OpenSearch also implements `dialect.LoopVariableNameValidator`. Go API compatible: no existing interface or function signature changed.
- **Conformance suite updated to v0.31.0**: 655 cases. The runner builds the new `long-names` environment as `default`. `conformance/gaps.yaml` is empty.

## [4.28.0] - 2026-12-31
### Changed
- **BEHAVIOUR CHANGE: the reserved words each dialect refuses are now the lists of the conformance suite's SPEC.md** (appendix "Reserved words", suite v0.30.0), checked on the engines: PostgreSQL 101 words, MySQL 264, SQLite 63, DuckDB 105, BigQuery 97, Spark 83, OpenSearch 163. A field name or a comprehension loop variable on its dialect's list fails with `ErrInvalidFieldName` (case ignored); any other word is accepted. **Newly rejected**, for example: `system_user`, `lateral`, `ilike`, `full`, `tablesample` on PostgreSQL; `qualify`, `lateral`, `window`, `rank`, `row_number`, `over` on MySQL; `qualify`, `pivot`, `asof`, `glob` on DuckDB; `qualify`, `graph_table` on BigQuery; `offset`, `recursive`, `execute` on Spark; `score`, `query`, `match_phrase`, `filter` and about 100 other search keywords on OpenSearch. **Newly accepted**, for example: `update`, `insert`, `delete`, `drop`, `alter` on PostgreSQL; `hour`, `minute`, `month`, `year`, `update`, `map`, `struct` on Spark; `hour`, `month`, `date`, `timestamp`, `left` on OpenSearch; `current_date`, `exists`, `grant` on DuckDB; and 83 SQLite keywords that SQLite takes as names, such as `key`, `action`, `replace`, `plan`. **Who is affected:** callers whose column, field or loop-variable names are such words. Keys of JSON values (map index keys) keep the earlier generic check.
- `ReservedKeywords()` of each built-in dialect returns the new list. Go API compatible: no interface or function signature changed; `identsafe.Words` is internal.
- `scripts/sync-conformance.sh` also copies the suite's `SPEC.md` to `conformance/SPEC.md`, against which `conformance/reserved_words_test.go` checks every dialect's list.
- **Conformance suite updated to v0.30.0**: 644 cases. The runner builds the new `keywords` environment. Loop variables were already checked before a comprehension over an empty list is folded (SPEC.md "Empty lists", "Names come first"). `conformance/gaps.yaml` is empty.

## [4.27.0] - 2026-12-31
### Changed
- **Conformance suite updated to v0.29.0**: 631 cases. The 11 new cases (a loop variable checked where it is bound, whether or not the body reads it, against the dialect's alias limit and reserved words; the alias-limit edges on PostgreSQL 63/64, MySQL 256/257 and BigQuery 300/301) pass without a library change. `conformance/gaps.yaml` is empty.

## [4.26.0] - 2026-12-30
### Fixed
The defect that conformance suite v0.28.0 found (its SPEC.md, "Identifier length"), confirmed by running the generated SQL on MySQL 8.0 and 8.4:
- **A loop variable meets the dialect's limit on an alias, not on a column name.** On MySQL `string_list.exists(x, x == "b")` with a 100-character `x` failed with `ErrInvalidFieldName` ("exceeds MySQL maximum identifier length of 64 characters"); a loop variable is a table alias, a `JSON_TABLE` alias or a lambda parameter, never a table column, so MySQL checks it against 256 characters. BigQuery now checks a loop variable against its 300-character alias limit (it checked none). PostgreSQL keeps 63 bytes, and refuses a longer CEL loop variable, which it would truncate. Field and column names keep their checks, MySQL's 64 included.

### Changed
- **BEHAVIOUR CHANGE: newly accepted** on MySQL: loop variables of 65 to 256 characters. **Newly rejected** (`ErrInvalidFieldName`) on BigQuery: loop variables over 300 characters, which BigQuery refuses.
- New optional interface `dialect.LoopVariableNameValidator` (`ValidateLoopVariableName`), implemented by MySQL and BigQuery. Go API compatible: no existing interface or function signature changed.
- **Conformance suite updated to v0.28.0**: 620 cases. The runner passes an environment's `column_aliases` to `WithColumnAliases`. `conformance/gaps.yaml` is empty.

## [4.25.0] - 2026-12-30
### Fixed
The defects that conformance suite v0.27.0 found (its SPEC.md, "NULL columns", "Comprehensions on Spark" and "JSON lists"), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite (modernc) and DuckDB (Go driver; 1.4.5, 1.5.6 and 2.0.0 by hand):
- **`==` of two columns is null-safe at the top too.** `name == mark` was `name = mark`, which misses the row where both are NULL, where CEL's `null == null` is true; it is `name IS NOT DISTINCT FROM mark` (`<=>` on MySQL and Spark, `IS` on SQLite). The same holds for a column against an element and for two elements, in the `WHERE` of `exists()`, the `exists_one()` count, `filter()` predicates and Spark lambdas: `t IS NOT DISTINCT FROM product.slug`. A column compared with a literal or a parameter keeps `=` at the top. OpenSearch keeps refusing two columns.
- **Spark `filter()` is the strict `aggregate()` whenever its predicate can be NULL where CEL fails**, and `exists_one()` takes the `forall()` guard by the same rule. Plain `filter()` is kept only for a boolean literal, `==`/`!=` of literals, parameters, columns or elements, and `!`/`&&`/`||` of those. A bare boolean column, an ordering comparison (`t > "s"`), an operand that may fail (`page.title == "home"`) and the JSON-null test beside a constant dropped the failing element and could select the row.
- **Generated loop names follow the suite's identifier limits**: MySQL 256 characters (an alias), no limit on Spark; PostgreSQL 63 and BigQuery 300 as before.

### Changed
- **BEHAVIOUR CHANGE: SQL text changes users may notice**: the forms above. **Who is affected:** callers comparing the SQL text.
- Spark's `MaxIdentifierLength()` returns 0 (no limit), as SPEC states; it was 128. MySQL's stays 64, the field-name limit; the new optional interface `dialect.GeneratedNameLengthLimiter` (MySQL: 256) gives the limit on a generated name where it differs. Go API compatible: no existing interface or function signature changed.
- Tests: every testcontainers test terminates the container returned by `Run` even when `Run` fails, and the `pg` package's container tests skip under `-short`.
- **Conformance suite updated to v0.27.0**: 613 cases. `conformance/gaps.yaml` is empty.

## [4.24.0] - 2026-12-30
### Fixed
The defects that conformance suite v0.26.0 found (its SPEC.md, "Computed list indexes", "JSON lists", "Missing keys and JSON null", "NULL columns" and "Comprehensions on Spark"), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite (modernc) and DuckDB (Go driver; 1.4.5, 1.5.6 and 2.0.0 by hand):
- **Loop variables that differ only in case.** In `["x"].exists(Y, doc.labels.exists(y, y == Y))` PostgreSQL (`AS y(y)`), SQLite, DuckDB, Spark and BigQuery fold `y` and `Y` into one name, so the predicate compared the element with itself. An iteration variable that equals, ignoring ASCII case, a name read inside its comprehension (an outer iteration variable or a variable of the environment) takes the first free generated name, `y_1`, `y_2`, ..., on every dialect: `jsonb_array_elements_text(doc->'labels') AS y_1`.
- **An element beside a `dyn` value, away from the top.** Over a list of scalars whose predicate compares the element with a `dyn` JSON value, `exists()` below the top is `TRUE IN (SELECT p ...)`, `all()` is `FALSE NOT IN (SELECT p ...)` and `exists_one()` is the NULL-preserving `(SELECT CASE WHEN COUNT(*) = COUNT(p) ...)` (on Spark guarded by `forall()`), inside the list guard; `EXISTS`, `NOT EXISTS` and `COUNT(*) ... WHERE p` passed over the NULL of a missing value.
- **SQLite and Spark read a JSON path of several keys as one path**: `json_extract(x, '$.a.b')`, `json_type(x, '$.a.b')` and `get_json_object(x, '$.a.b')`. The nested form read the text of a JSON string at `a` as JSON.
- **BigQuery indexes every list with `SAFE_OFFSET`**: `OFFSET` aborted the whole query where one row indexed past the end.
- **Spark `filter()` over the JSON-null forms is the strict `aggregate()`**: the two-values form and the form beside an operand that may fail are NULL where a key is missing, and plain `filter()` dropped the element.
- **A wrapper of a built-in dialect no longer inherits its JSON-null opt-in.** A type that embeds a built-in dialect and overrides only `WriteJSONNullTest` got the form for two values that can be null; with a test that is FALSE for a missing key, `doc.brand != name` selected rows with a missing brand and a NULL name.

### Changed
- **BEHAVIOUR CHANGE: SQL text changes users may notice**: the forms above. **Who is affected:** callers comparing the SQL text.
- **BEHAVIOUR CHANGE: newly rejected** (`ErrUnsupportedDialectFeature`) on OpenSearch: `==` and `!=` of two columns, wherever they are (`NOT name = mark` selected a document with neither field). **Who is affected:** OpenSearch callers with such queries.
- New optional dialect interface `dialect.JSONNullTestNullForMissingOf`, asked in preference to `dialect.JSONNullTestNullForMissing` with the dialect being converted to; the built-ins answer true only for their own concrete type. A wrapper whose JSON-null tests are still NULL for a missing key opts in by implementing it. Go API compatible: no existing interface or function changed.
- **Conformance suite updated to v0.26.0**: 601 cases. `conformance/gaps.yaml` is empty.

## [4.23.0] - 2026-12-30
### Fixed
The defects that conformance suite v0.25.0 found (its SPEC.md, "Missing keys and JSON null", "JSON lists", "Comprehensions on Spark" and "Environments"), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite (modernc) and DuckDB (Go driver; 1.4.5, 1.5.6 and 2.0.0 by hand):
- **A JSON null beside another value that can be null.** Where both operands of `==` or `!=` can be null, a `dyn` JSON value (which may also be missing) or a column, the comparison is `CASE WHEN Na OR Nb THEN Na AND Nb ELSE a = b END` (`NOT (Na AND Nb)` and `!=` for `!=`), wherever it is, the top included. `product.pair.a != product.pair.b` was `CASE WHEN jsonb_typeof(product.pair->'a') = 'null' THEN TRUE ELSE ... END`, true for two JSON nulls and for a JSON null beside a missing key, and NULL for a value beside a JSON null; a plain `==` at the top missed two nulls. On Spark the null test is `schema_of_variant(variant_get(parse_json(x), '$.k')) = 'VOID'`, which needs Spark 4.0 or later (as `is_variant_null()` already did). This covers a field of an element (`v.color == product.slug`) too; a Spark element beside such a value takes neither `<=>` nor a failure test.
- **A JSON null beside an operand that may fail.** Beside a value of a `map<K,V>` variable, arithmetic, a call or an index, the JSON-null branch requires that operand: `slots[0] != page.title` is `CASE WHEN jsonb_typeof(slots->0) = 'null' AND page->>'title' IS NOT NULL THEN TRUE ELSE ... END`; it was true where the page has no title and CEL fails.
- **PostgreSQL: names that differ only in case collide.** `["outer"].exists(X, labels.exists(x, x == "z"))` and `labels.exists(AGE, AGE == "x")` named only the row, `AS x` and `AS AGE`, and PostgreSQL folded them to the outer column `x` and the int column `age`; they are `AS x(x)` and `AS AGE(AGE)`.
- **Spark `filter()` accumulator names compare without regard to case.** Beside the iteration variable or a column `__RESULT__` the accumulator was `__result__`, the same name to Spark (duplicate lambda arguments, or a hidden column); it is `__result_1__`.

### Changed
- **BEHAVIOUR CHANGE: SQL text changes users may notice**: the comparisons above. **Who is affected:** callers comparing the SQL text.
- **BEHAVIOUR CHANGE: newly rejected** (`ErrUnsupportedDialectFeature`) on OpenSearch: `==` at the top of a `dyn` JSON value and a column or another `dyn` value, which converted before. **Who is affected:** OpenSearch callers with such existing queries, which now fail to convert.
- Without `WithVariables`, a PostgreSQL alias collides only with the names the expression uses and its loop variables; the names of the schemas given to `WithSchemas`, and `WithJSONVariables` names the expression does not use, no longer count, so the SQL depends only on the expression and the schemas it reads.
- New optional dialect interfaces `dialect.JSONValueNullTestWriter` (Spark) and `dialect.JSONNullTestNullForMissing` (PostgreSQL, MySQL, SQLite, DuckDB, BigQuery). The form for two values that can be null is written only on a dialect that implements one of them; a third-party dialect whose `JSONNullTestWriter` may be FALSE for a missing key keeps the earlier form. Go API compatible: no existing interface or function changed.
- With `WithVariables`, the SQL name (`WithColumnAliases`) of a declared variable is taken by a PostgreSQL alias whether or not the expression uses the variable.
- BigQuery integration tests terminate their emulator containers in `t.Cleanup`, also where the emulator fails to start and the test is skipped; they were left behind stopped.
- **Conformance suite updated to v0.25.0**: 590 cases. `conformance/gaps.yaml` is empty.

## [4.22.0] - 2026-12-29
### Fixed
The defects that conformance suite v0.24.0 found (its SPEC.md, "JSON lists", "Missing keys and JSON null", "NULL list columns" and "Comprehensions on Spark"), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite (modernc) and DuckDB (Go driver; 1.4.5, 1.5.6 and 2.0.0 by hand):
- **PostgreSQL: an inner loop variable with the name of an outer one gets its own column.** `["outer"].exists(x, labels.exists(x, x == "z"))` wrote `jsonb_array_elements_text(labels) AS x`, where `x` found the outer element and selected nothing; it is `AS x(x)`. The same holds for a loop variable named like any variable of the environment, used elsewhere or not, once the variables are named with the new `WithVariables` option: `doc.labels.exists(age, age == "x")` compared the int column `age` with `'x'` and failed.
- **A JSON null element of a dyn JSON list is CEL's null.** `slots[0] != "x"` was `slots->>0 != 'x'`, NULL for a JSON null element where CEL is true; it is `CASE WHEN jsonb_typeof(slots->0) = 'null' THEN TRUE ELSE slots->>0 != 'x' END` (and `THEN FALSE` for `==` below the top), on every dialect but OpenSearch. An index past the end is still NULL.
- **`all()` over `map()`/`filter()` of a list that may be NULL is guarded** by the NULL test of that list, and `exists()`/`exists_one()` below the top: the subquery of `map()` over a NULL list gives no rows, so `labels.map(x, x).all(y, y == "x")` selected every row whose labels are missing.
- **Spark `filter()` accumulator and start value.** The accumulator of the single-pass `aggregate()` is `__result__`, or the first of `__result_1__`, `__result_2__`, ... that the list, the predicate, the iteration variable and enclosing lambdas leave free: a column named `__result__` was captured. Where the type of an element is not known (a `dyn` list, a repeated JSON column without `element_type`) the start is `slice(L, 1, 0)`, not `CAST(array() AS ARRAY<STRING>)`.

### Added
- `WithVariables(names ...string)`: the names of the variables of the CEL environment (`env.Variables()`), which the converter is not otherwise given.

### Changed
- **BEHAVIOUR CHANGE: SQL text changes users may notice**: PostgreSQL JSON source aliases (`AS x(x)`), JSON-null tests on dyn list indexes, guards on comprehensions over `map()`/`filter()`, and the Spark `filter()` accumulator and start. **Who is affected:** callers comparing the SQL text.
- New optional dialect interfaces: `dialect.JSONIndexNullTestWriter` (all but OpenSearch) and `dialect.HigherOrderStrictFilterAccumulatorWriter` (Spark), which takes the accumulator name and an empty element type where it is not known. The converter prefers it; a dialect with only `dialect.HigherOrderStrictFilterWriter`, unchanged, keeps `__result__` and the cast start.
- **Conformance suite updated to v0.24.0**: 562 cases. The runner names every declared variable to `WithVariables`; `conformance/gaps.yaml` is empty.

## [4.21.0] - 2026-12-29
### Fixed
The defects that conformance suite v0.23.0 found (its SPEC.md, "Limits", "JSON lists", "Duration accessors", "Comprehensions on Spark", "NULL lists in a concatenation" and "OpenSearch"), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite (modernc) and DuckDB (Go driver; 1.4.5, 1.5.6 and 2.0.0 by hand):
- **The output length limit counts the whole SQL.** It was checked on entry to each visit, so a long literal written last got through (`name == "<60,000 a's>"`); parameterized conversion counts the bytes of bound strings too. Deep input fails with `ErrMaxDepthExceeded` on every dialect without exhausting the stack, checked on a 2 MiB stack under `-race`. An AST built by hand deeper than four times the depth limit (the CEL parser stops near 250 levels) is refused before cel-go's recursive conversion to protobuf form, which overflowed the stack at 20,000 levels.
- **A `dyn` variable named to `WithJSONVariables` is a JSON list**: `"z" in labels` was `'z' IN labels` (a syntax error); it is `'z' = ANY(ARRAY(SELECT jsonb_array_elements_text(labels)))` on PostgreSQL, `JSON_OVERLAPS(JSON_ARRAY('z'), labels)` on MySQL, and so on. `labels[0]` is a path step (`labels->>0`), cast as the other side of a comparison says (`(ranks->>0)::numeric > 2`); comprehensions range over its elements.
- **An index into an untyped JSON list column** is a path step too, and an element of a `list<int>` in integer division is cast to the integer type (`CAST(nums_doc->'nums'->>0 AS BIGINT) / 2`).
- **JSON lists of numbers are typed arrays**: `1 in nums_doc.nums` compared 1 with text; it is `1 = ANY(CAST(ARRAY(SELECT jsonb_array_elements_text(...)) AS BIGINT[]))` on PostgreSQL, `CAST(... AS BIGINT[])` on DuckDB, `ARRAY(SELECT CAST(e AS INT64) FROM UNNEST(JSON_VALUE_ARRAY(...)) AS e)` on BigQuery and `from_json(..., 'ARRAY<BIGINT>')` on Spark. A concatenation with one (`nums_doc.nums + [4]`), refused before, uses the same forms.
- **A loop variable hides a JSON variable of its name, and a comprehension's range is read outside it**: `["x"].exists(page, doc.labels.exists(doc, doc == page))` read `doc.value->>'$.labels'` on MySQL and SQLite; on PostgreSQL the source is `AS doc(doc)`, since `AS doc` named only the row and `doc` found the outer column.
- **DuckDB duration totals are exact**: `epoch_us(d) // 1000` (was 1000 for `duration("1001ms").getMilliseconds()`).
- **Spark `filter()` whose predicate can fail is one pass**: `aggregate(L, CAST(array() AS ARRAY<T>), (__result__, x) -> CASE p WHEN TRUE THEN concat(__result__, array(x)) WHEN FALSE THEN __result__ END)`, NULL where a predicate is; the earlier `CASE WHEN forall(...) THEN filter(...) END` repeated the list and predicate, doubling at each level of nesting.
- **MySQL** reads an element of a list of strings as text in a concatenation (`tags->>'$[0]'`); `JSON_EXTRACT` kept the quotes. An untyped JSON list concatenation is `JSON_MERGE_PRESERVE(ranks, JSON_ARRAY(1))`.
- **PostgreSQL**: an index into a literal list of lists is parenthesised (`(ARRAY[ARRAY['a']])[1][1]`); an empty list branch of a conditional is `'{}'` (`ARRAY[]` fails).
- **OpenSearch** refuses membership in a conditional of lists, and a comprehension inside another over a literal list.

### Changed
- **BEHAVIOUR CHANGE: newly rejected** (`ErrUnsupportedDialectFeature`): a concatenation with a JSON list whose element type is not declared, except on MySQL; on OpenSearch, membership in a conditional of lists and nested comprehensions over literal lists. Expressions whose output exceeds the length limit through their last term now fail with `ErrMaxOutputLengthExceeded`. **Who is affected:** callers converting such expressions, who got SQL that failed or gave wrong results.
- **BEHAVIOUR CHANGE: SQL text changes users may notice**: DuckDB duration accessors, Spark `filter()` with a failure test, typed JSON number lists, dyn JSON variables, DuckDB JSON list indexes (`labels->>0`, one pair of parentheses on a chain), MySQL string-list indexes and PostgreSQL source aliases. **Who is affected:** callers comparing the SQL text.
- New optional dialect interfaces: `dialect.TypedJSONListWriter` (PostgreSQL, DuckDB, BigQuery, Spark), `dialect.HigherOrderStrictFilterWriter` (Spark), `dialect.TextListIndexWriter` (MySQL), `dialect.EmptyListBranchWriter` (PostgreSQL) and `dialect.JSONSourceColumnNamer` (PostgreSQL). DuckDB no longer implements `dialect.IntegerDivisionOperandCaster` for duration accessors.
- **Conformance suite updated to v0.23.1**: 538 cases. The runner names `dyn` variables to `WithJSONVariables`. v0.23.1 brings the BigQuery text of `arrays/concatenation_nested_conditional_membership_negated` into line with SPEC.md, which this library already wrote; `conformance/gaps.yaml` is empty.


## [4.20.0] - 2026-12-29
### Fixed
The defects that conformance suite v0.22.0 found (its SPEC.md, "NULL lists in a concatenation", "Lists of lists", "NULL list columns", "JSON uints", "Integer division", "Duration accessors", "Timestamp accessors", "Computed list indexes", "JSON lists", "Negation as an operand" and "Comprehensions on Spark"), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite (modernc) and DuckDB (Go driver; 1.4.5, 1.5.6 and 2.0.0 by hand):
- **A concatenation of lists is NULL where a list is.** PostgreSQL's `||` takes a NULL array as an empty one, so `size(string_list + ["x"]) == 1` selected a row whose list is NULL; it is `CASE WHEN T(a) AND T(b) THEN a || b END`, `T` the NULL test of each operand (per branch for a conditional, the source list for `map()`/`filter()`). On MySQL and DuckDB a `map()`/`filter()` operand of `+`, or a branch of a conditional that is one, is guarded in place. `size()` of `map()`/`filter()` over a conditional or a concatenation is guarded by `T`. An empty literal operand is left out (`l + []` is `l`; `ARRAY[]` failed on PostgreSQL).
- **Lists of lists**: `size()` of a list-of-lists column on PostgreSQL is `COALESCE(ARRAY_LENGTH(x, 1), CARDINALITY(x))` (`CARDINALITY` counted every scalar); BigQuery refuses a list of lists.
- **Schema list fields are guarded as list columns are**: a native repeated field (`product.sizes`) and a repeated JSON field (`product.notes`, `product.tags`, `product.items`) get `all()` guarded everywhere, `exists()`/`exists_one()` and membership away from the top, and `size()` of `map()`/`filter()`. The unguarded forms selected rows whose list is NULL.
- **JSON uints** are cast to exact types: `NUMERIC` on PostgreSQL and BigQuery, `UNSIGNED` on MySQL, `UBIGINT` on DuckDB, `DECIMAL(20, 0)` on Spark; division is `DIV(a, b)` on PostgreSQL. A `DOUBLE` rounded 2^63 + 1 to 2^63. Spark refuses a uint division, SQLite and OpenSearch any JSON uint; BigQuery writes a uint literal above 2^63 - 1 as `NUMERIC '...'`.
- **SQLite `%` is `%`**: its `MOD()` is a REAL, wrong above 2^53.
- **Duration accessors are totals**: `duration("90m").getMinutes()` is 90, not 30: `TRUNC(EXTRACT(EPOCH FROM d) / 60)` on PostgreSQL and DuckDB, `DIV(UNIX_MICROS(TIMESTAMP_MICROS(0) + d), n)` on BigQuery, `unix_micros(timestamp_micros(0) + d) div n` on Spark; refused on MySQL, SQLite and OpenSearch.
- **Spark**: zone accessors use `from_utc_timestamp(x, zone)` (`AT TIME ZONE` does not parse); every list index is `get(L, i)` (`L[i]` failed the query under ANSI mode); a `filter()` whose predicate can fail is `CASE WHEN forall(L, x -> (p) IS NOT NULL) THEN filter(L, x -> p) END`; a field of a row in a list of rows has the failure test `r IS NOT NULL`.
- **`NOT` as a comparison operand is parenthesised**: `active = (NOT adult)` (a syntax error on MySQL and Spark without them), `active = (adult = false)` on OpenSearch.
- **An index into a JSON list is a step of the path**: `doc->'labels'->>0` on PostgreSQL (was `doc->>'labels'[1]`, a syntax error), `doc->>'$.labels[0]'` on MySQL, and so on.

### Changed
- **BEHAVIOUR CHANGE: newly rejected** (`ErrUnsupportedDialectFeature`): duration accessors on MySQL, SQLite and OpenSearch; JSON uints on SQLite and OpenSearch, and their division on Spark; lists of lists on BigQuery. **Who is affected:** callers converting such expressions, who got SQL that gave wrong results.
- **BEHAVIOUR CHANGE: SQL text changes users may notice**: the guards above (concatenations on PostgreSQL, schema list fields on every dialect, Spark `filter()`), SQLite `%`, Spark `get()` and `from_utc_timestamp`, duration accessors, JSON uint casts, parenthesised `NOT` operands and JSON list indexes. **Who is affected:** callers comparing the SQL text.
- New optional dialect interfaces carry these rules, so `dialect.Dialect` does not change: `dialect.ListConcatNullGuarder` (PostgreSQL), `dialect.BuiltListConcatOperandGuarder` (MySQL, DuckDB), `dialect.NestedListsDialect` (BigQuery), `dialect.JSONUintDialect` (every dialect; SQLite and OpenSearch refuse, Spark refuses division), `dialect.UintLiteralWriter` (BigQuery), `dialect.DurationAccessorWriter` (PostgreSQL, DuckDB, BigQuery, Spark) and `dialect.JSONListIndexWriter` (all but OpenSearch). SQLite now implements `dialect.ModuloOperatorDialect` and no longer `dialect.IntegerDivisionOperandCaster`.
- **Conformance suite updated to v0.22.1**: 481 cases. The runner builds the new `unsigned` and `row-lists` environments and takes the PostgreSQL and MySQL image tags from `CEL2SQL_CONFORMANCE_<ENGINE>_VERSION`. v0.22.1 brings 21 cases on `product.tags`/`product.items` into line with SPEC.md's guard over repeated JSON fields, which this library already writes; `conformance/gaps.yaml` is empty.


## [4.19.0] - 2026-12-29
### Fixed
The defects that conformance suite v0.21.0 found (its SPEC.md, "Integer division", "JSON numbers", "Timestamps from numbers", "NULL list columns", "Durations" and "Comprehensions on Spark"), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite (modernc) and DuckDB (Go driver; 1.4.5, 1.5.6 and 2.0.0 by hand); the Spark text was run by the suite on Spark 3.5.3 and 4.3.0:
- **`/` of two ints truncates toward zero on every dialect.** MySQL's `/` gave a `DECIMAL`, DuckDB's and Spark's a `DOUBLE` and BigQuery's a `FLOAT64`, so `age / 7 == 4` selected nothing. It is now `a DIV b` on MySQL, `a // b` on DuckDB, `DIV(a, b)` on BigQuery and `a div b` on Spark; PostgreSQL, SQLite and OpenSearch keep `/`. On OpenSearch `%` is `a % b`: its `MOD(-10, 7)` is 4.
- **Division by zero.** `age / 0` and `age % 0` fail with `ErrInvalidArguments`. A divisor that is not an int literal is `NULLIF(d, 0)`, NULL where CEL fails, on every engine (PostgreSQL and DuckDB 2.0 failed the whole query).
- **A JSON int in integer division or in `timestamp()` is cast to the dialect's integer type**: `CAST(x->>'k' AS BIGINT)` (`SIGNED`, `INTEGER`, `INT64`), at any depth of the arithmetic of the operand or argument. Its numeric form divided exactly on PostgreSQL and DuckDB, and BigQuery's `TIMESTAMP_SECONDS` rejects a `FLOAT64`. `timestamp(string_int_map.one)` was the JSON text uncast, which PostgreSQL and DuckDB reject.
- **Integer division of a timestamp accessor** (review of this change): an accessor that is more than one SQL term keeps its grouping as an operand of `/` or `%` (`created_at.getMonth() / 2` was `CAST(strftime('%m', created_at) AS INTEGER) - 1 / 2` on SQLite, and so on every dialect; it is `(... - 1) / 2`), and on PostgreSQL, whose `EXTRACT` is a numeric that `/` divides exactly, an accessor in an operand of `/` is cast to `BIGINT`: `CAST(EXTRACT(YEAR FROM created_at) AS BIGINT) / 100`, also inside arithmetic. A JSON `uint` is cast to the dialect's unsigned type (`UNSIGNED` on MySQL, `UBIGINT` on DuckDB), so a value above the largest signed integer keeps its sign.
- **Further integer-division and list fixes** (found by review of the Rust port): SQLite's `MOD()` is a REAL, so `%` in an operand of `/` is `CAST(MOD(a, b) AS INTEGER)` there (`(7 % 4) / 2` was 1.5); a conditional in an operand of `/` or in `timestamp()` passes the integer casts to its branches, not its condition (`(c ? m.one : m.two) / 2` cast neither JSON int); on PostgreSQL `size()` of a concatenation of lists of lists is `COALESCE(ARRAY_LENGTH(x, 1), CARDINALITY(x))`, since `CARDINALITY` counts every scalar; on MySQL a `map()`/`filter()` in a concatenation is `COALESCE(<list>, JSON_ARRAY())`, guarded by its list where that may be NULL, since an empty `JSON_ARRAYAGG` is NULL and made the whole concatenation NULL; on Spark the failure test of a conditional parenthesises any operator in its condition (`(NOT active) IS NOT NULL`), and a field of an element that is a row of a native list takes no test.
- **MySQL `timestamp(n)` is `TIMESTAMP '1970-01-01 00:00:00' + INTERVAL n SECOND`.** `FROM_UNIXTIME(n)` writes the instant in the session's time zone and is NULL for a negative `n`.
- **`size()` of `map()` or `filter()` is guarded by any list that may be NULL**: a repeated JSON column (`product.notes`), a list read from a JSON key and a split, as well as a list column; the non-column lists on BigQuery too. `size(product.notes.filter(n, n != "x")) == 0` selected rows whose notes are NULL.
- **`size(a + b)` takes no `COALESCE`**, which made two NULL lists 0.
- **A timestamp moved by a sum or difference of durations is moved by each in turn**: `created_at - (duration("1h") + duration("1m"))` was `created_at - INTERVAL 1 HOUR + INTERVAL 1 MINUTE`, which adds the minute; it is `... - INTERVAL 1 HOUR - INTERVAL 1 MINUTE`, `julianday(created_at, '-1 hours', '-1 minutes')` on SQLite (was NULL), and nested `TIMESTAMP_SUB`/`DATE_SUB` on BigQuery and OpenSearch (was invalid).
- **A timestamp moved by a conditional duration** is `created_at + (CASE ... END)` on BigQuery (`TIMESTAMP_ADD` of a `CASE` is invalid) and is refused on MySQL.
- **On Spark an element compared with an operand that CEL may reject is tested**: `!string_list.exists(x, x == page.title)` was `NOT exists(..., x -> x <=> get_json_object(page, '$.title'))`, which selected rows without a title; it is `CASE WHEN get_json_object(page, '$.title') IS NOT NULL THEN x <=> ... END`, and `CASE WHEN ... THEN NOT (x <=> ...) END` for `!=`. A literal, parameter, column, row field or element has no test; a conditional tests its condition (`CASE WHEN adult IS NOT NULL THEN ...`), or each branch that has a test. An element that is itself a list is compared with `<=>` too.

### Changed
- **BEHAVIOUR CHANGE: newly rejected**: integer `/` or `%` by the literal 0 (`ErrInvalidArguments`, every dialect); a duration in a list on MySQL, SQLite and OpenSearch, and a timestamp moved by a conditional duration on MySQL (`ErrUnsupportedDialectFeature`). **Who is affected:** callers converting such expressions, who now get an error instead of SQL that failed or compared wrongly.
- **BEHAVIOUR CHANGE: SQL text changes users may notice**: integer division on MySQL, DuckDB, BigQuery and Spark; `NULLIF(d, 0)` around a non-literal integer divisor on every dialect; `%` on OpenSearch; JSON ints cast in division and `timestamp()`; MySQL `timestamp(n)`; the new `size()` guards; `size(a + b)`; duration sums; Spark's failure test. **Who is affected:** callers comparing the SQL text.
- New optional dialect interfaces carry these rules, so `dialect.Dialect` does not change: `dialect.IntegerDivisionDialect` (MySQL, DuckDB, BigQuery, Spark), `dialect.ModuloOperatorDialect` (OpenSearch), `dialect.IntegerDivisionOperandCaster` (PostgreSQL, SQLite), `dialect.NestedListLengthWriter` (PostgreSQL), `dialect.EmptyAggregateListDialect` (MySQL) and `dialect.TimestampIntervalValueWriter` (BigQuery, MySQL). `dialect.TimestampMove` gains `Conditional`.
- **Conformance suite updated to v0.21.0**: 442 cases, adding 37 and changing the text of 6. The sync added 36 entries (122 case and dialect pairs) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` is empty.

## [4.18.0] - 2026-12-28
### Fixed
The real defects that conformance suite v0.20.0 found (its SPEC.md, "Timestamps from numbers", "NULL list columns", "Comprehensions on Spark" and "Durations outside timestamp arithmetic"), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite (modernc) and DuckDB (Go driver; 1.4.5, 1.5.6 and 2.0.0 by hand); the Spark text was run by the suite on Spark 3.5.3 and 4.3.0:
- **`timestamp(n)` of an int is `n` seconds after the Unix epoch.** It was written as the cast for a string, which PostgreSQL and DuckDB reject, MySQL makes NULL, SQLite reads as a Julian day number, and GoogleSQL and OpenSearch do not have. It is now `to_timestamp(n)` on PostgreSQL and DuckDB, `FROM_UNIXTIME(n)` on MySQL and OpenSearch, `datetime(n, 'unixepoch')` on SQLite (`julianday(n, 'unixepoch')` in a comparison of two timestamps, with any moves after `'unixepoch'`), and `TIMESTAMP_SECONDS(n)` on BigQuery. Spark keeps `CAST(n AS TIMESTAMP)`, which reads seconds. `FROM_UNIXTIME` is NULL for a negative `n` on MySQL and OpenSearch.
- **On Spark every list length is `array_size(...)`.** `size()` is -1 for a NULL array with `spark.sql.legacy.sizeOfNull`, the Spark 3 default and Spark 4's without ANSI mode, so `size(string_list) < 1` selected a row whose list is NULL. A list column, a JSON list, a split and a `filter()`/`transform()` all use `array_size()` (Spark 3.3 or later), and `exists_one()` no longer takes a list guard: `NOT (array_size(filter(string_list, x -> x = 'unique')) = 1)`. The `COALESCE` form of `WriteArrayLength` is `COALESCE(array_size(x), 0)`.
- **`size()` of `map()` or `filter()` over a NULL list column is NULL** on PostgreSQL, MySQL, SQLite and DuckDB: the subquery over a NULL list gave an empty list, so `size(string_list.filter(x, x != "bad")) == 0` selected a row whose list is NULL. The length is now `CASE WHEN string_list IS NOT NULL THEN <length> END`, wherever it is; chained `map()`/`filter()` are guarded by the list at the bottom.
- **On Spark an element compared with any expression is null-safe** below the top of the condition: `!labels.exists(l, l == product.name + "!")` was `NOT exists(..., l -> l = concat(product.name, '!'))`, NULL on a list holding a null where CEL gives true; it is `l <=> concat(...)`. This also applies inside `forall()`.
- **A duration outside timestamp arithmetic is refused on MySQL, SQLite and OpenSearch** with `ErrUnsupportedDialectFeature`: a comparison of two durations (`INTERVAL 10 SECOND > INTERVAL 9 SECOND` is a syntax error on MySQL, and SQLite compared `'+10 seconds' > '+9 seconds'` as text, which is false) and the difference of two timestamps (a number made of the digits of each value on MySQL). PostgreSQL, DuckDB, BigQuery and Spark compare intervals as before.
- **`exists_one()` compared with something is parenthesised** where it is written as a bare `<count> = 1` (Spark, BigQuery, and a literal list on any dialect): `active == tags.exists_one(x, x == "a")` was `active = array_size(filter(...)) = 1`, a boolean compared with an integer; it is `active = (array_size(filter(...)) = 1)`.
- **`size()` of a conditional list is the conditional of the sizes of its branches**: `size(c ? a : b)` is `CASE c WHEN TRUE THEN <size(a)> WHEN FALSE THEN <size(b)> END` on every dialect, each branch written as `size()` of that list by itself. `size(active ? tags : ["a"])` was `COALESCE(<length of the CASE>, 0)`, which counted a NULL list as empty; the branch `tags` is now `CARDINALITY(tags)` (`JSON_LENGTH`, `json_array_length`, `array_length`, `array_size`) and NULL for a NULL list, and a `filter()` or `map()` branch keeps the guard of its list column, so `size(active ? tags.filter(x, x == "z") : ["c"])` is NULL where `tags` is. Taking the length of the whole CASE instead, as a first version of this change did, gave 4 for `size(active ? [[1, 2], [3, 4]] : [[5, 6]])` on PostgreSQL (`CARDINALITY` counts every element of a two-dimensional array), and NULL on MySQL for a branch that is an empty `filter()` (`JSON_ARRAYAGG` over no rows is NULL); each branch is now `COALESCE(ARRAY_LENGTH(x, 1), 0)` and `COALESCE(JSON_LENGTH(...), 0)` there. SQLite's `json_group_array` and DuckDB's `ARRAY(SELECT ...)` give an empty list for no rows and were not affected by the latter. `size([])` of an empty literal list is `0`, also as a branch: PostgreSQL rejects `ARRAY[]` ("cannot determine type of empty array") even in a branch that is not taken, so `size(active ? tags : []) == 0` and `size([]) == 0` failed there.

### Changed
- **BEHAVIOUR CHANGE: newly rejected with `ErrUnsupportedDialectFeature` on MySQL, SQLite and OpenSearch**: a comparison of two durations and the difference of two timestamps. **Who is affected:** callers converting such expressions on these dialects, who now get an error instead of SQL that failed or compared wrongly. A timestamp plus or minus a duration is unaffected. On SQLite `duration("1500us") > duration("1ms")` is still refused, with this error message rather than the precision one.
- **BEHAVIOUR CHANGE: SQL text changes users may notice**: `timestamp(n)` of an int on every dialect but Spark; on Spark `array_size(...)` for every list length and no `exists_one()` list guard, and `<=>` between an element and an expression below the top; `size()` of `map()`/`filter()` of a list column guarded on PostgreSQL, MySQL, SQLite and DuckDB; `size()` of a conditional written per branch on every dialect. **Who is affected:** callers comparing the SQL text; Spark callers need Spark 3.3 or later for `array_size()`.
- New optional dialect interfaces carry these rules, so `dialect.Dialect` does not change: `dialect.TimestampFromSecondsWriter` (every built-in dialect but Spark) and `dialect.DurationValuesDialect` (MySQL, SQLite, OpenSearch). `dialect.TimestampOperand` gains `UnixSeconds`; a third-party `dialect.TimestampComparisonWriter` should read it.
- **Conformance suite updated to v0.20.0**: 405 cases, adding 16 and changing the Spark text of 32 and the PostgreSQL, MySQL, SQLite and DuckDB text of 2. The sync added 83 entries (83 case and dialect pairs: 44 real defects, 39 text-only) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` is empty.

## [4.17.0] - 2026-12-28
### Fixed
The real defects that conformance suite v0.19.0 found (its SPEC.md, "Comprehensions on Spark", "Durations", "Timestamp literals" and "Timestamp comparisons on SQLite"), confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite (modernc) and DuckDB (Go driver; 1.4.5, 1.5.6 and 2.0.0 by hand); the Spark text was run by the suite on Spark 3.5.3:
- **On Spark a comprehension is a higher-order function.** It was a subquery over `EXPLODE`, which does not run on Spark: `AS x` names the table `EXPLODE` gives, not its column, and a subquery over `EXPLODE` of a column of the outer row cannot resolve it. `l.exists(x, p)` is now `exists(L, x -> p)`, `l.all(x, p)` `forall(L, x -> p)`, `l.exists_one(x, p)` `size(filter(L, x -> p)) = 1`, `l.map(x, e)` `transform(L, x -> e)` (with a filter, `transform(filter(L, x -> f), x -> e)`) and `l.filter(x, p)` `filter(L, x -> p)`, where `L` is a column, a literal `array(...)`, `from_json(x, 'ARRAY<STRING>')` for a JSON list, or another comprehension. `exists()` and `forall()` are three-valued, so they take no list guard and replace `TRUE IN`/`FALSE NOT IN` over a list of objects; below the top of the condition the predicate of `exists()` uses the null-safe forms (`NOT exists(string_list, x -> x <=> 'a')`). `exists_one()` keeps its guard below the top, and over a list of objects whose predicate reads a field is `CASE WHEN forall(L, x -> (p) IS NOT NULL) THEN size(filter(L, x -> p)) = 1 END`. `size()` of a built list is `size(...)` without `COALESCE`.
- **A duration finer than a dialect keeps is refused** with `ErrUnsupportedDialectFeature`: on every dialect one that is not a whole number of microseconds (`duration("1ns")` was `INTERVAL '0 MICROSECOND'`, which adds nothing), and on SQLite one that is not a whole number of milliseconds (`duration("1500us")` was `'+0.0015 seconds'`, which SQLite rounds to 2 ms).
- **On SQLite arithmetic on a timestamp outside a comparison keeps its fraction**: every move is `strftime('%Y-%m-%d %H:%M:%f', x, m)`, nested one call per move. `(updated_at + duration("1h")).getMilliseconds()` was `datetime(updated_at, '+1 hours')`, which dropped the fraction of `updated_at`, and selected no row. Date, time and datetime values of the SQL date types keep `date()`, `time()` and `datetime()`.
- **`timestamp(ts)` of a timestamp is `ts` alone on every dialect**: `timestamp(updated_at) == updated_at` was `CAST(updated_at AS DATETIME) = updated_at` on MySQL, which rounds the column's fraction and selected one of four rows (the cast was text-only on the other dialects).
- **On MySQL `timestamp(x)` of a string that is not a literal is `CAST(x AS DATETIME(6))`**: `CAST(x AS DATETIME)` is `DATETIME(0)` and rounded a fraction in `x`.

### Changed
- **BEHAVIOUR CHANGE: newly rejected with `ErrUnsupportedDialectFeature`**: a duration that is not a whole number of microseconds on every dialect, and on SQLite one that is not a whole number of milliseconds. **Who is affected:** callers converting such durations, who now get an error instead of SQL that ignored or rounded the excess.
- **BEHAVIOUR CHANGE: SQL text changes users may notice**: every comprehension on Spark; SQLite timestamp arithmetic outside a comparison (`strftime(...)`, was `datetime(x, m)`); `timestamp(ts)` of a timestamp (no cast); MySQL `timestamp(x)` of a non-literal string (`DATETIME(6)`). **Who is affected:** callers comparing the SQL text. Spark's `exists()` and `forall()` need Spark 3.0 or later.
- New optional dialect interfaces carry these rules, so `dialect.Dialect` does not change: `dialect.HigherOrderComprehensionWriter` with `dialect.HigherOrderFunction` (Spark), and `dialect.DurationPrecisionDialect` (SQLite). Spark now also asserts `dialect.ListLengthWriter`, which it already implemented.
- **Conformance suite updated to v0.19.0**: 389 cases, adding ten and changing the Spark text of 73. The sync added 85 entries (91 case and dialect pairs: 87 real defects, 4 text-only) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` is empty.

## [4.16.0] - 2026-12-28
### Fixed
The real defects that conformance suite v0.18.0 found (its SPEC.md, "Regular expression safety", "Timestamp comparisons on SQLite" and "Durations"), each confirmed by running the generated SQL on SQLite (3.51.0 and the modernc driver) and MySQL 8.0 and 8.4; the PostgreSQL, DuckDB, BigQuery, Spark and OpenSearch SQL is unchanged:
- **On SQLite a comparison of two timestamps compares the `julianday()` of each side.** SQLite holds a timestamp as text, which compares as time only when both sides have as many digits in their fraction of a second: `updated_at == timestamp("2024-05-01T08:00:07.100Z")` was `updated_at = strftime('%Y-%m-%d %H:%M:%f', '2024-05-01T08:00:07.100Z')`, which does not select a row stored as `2024-05-01 08:00:07.1`, and `<`/`>=` selected the wrong rows likewise. It is now `julianday(updated_at) = julianday('2024-05-01T08:00:07.100Z')`: a column or other timestamp expression is `julianday(x)`, a literal `julianday(s)` written as it is, and a timestamp plus or minus durations or intervals `julianday(x, m1, m2, ...)` (`julianday(created_at, '-1 hours') < julianday('2024-01-01T00:00:00Z')`, was `datetime(created_at, '-1 hours') < datetime('...')`, which also dropped the fraction of `created_at`). A `timestamp(x)` of a string that is not a literal, or of a dyn value such as a JSON field, is `julianday(x)` there, as `datetime(x)` would drop the fraction of `x` first, and `timestamp(ts)` of a timestamp is `ts`'s own operand (`julianday(created_at)`, was `julianday(datetime(created_at))`), also around or between moves: `timestamp(created_at + duration("1s"))` is `julianday(created_at, '+1 seconds')` (reported by review of this change). The null-safe forms of `==` and `!=` apply to the two `julianday()` values (`julianday(updated_at) IS NOT julianday(created_at)`). Outside a comparison, such as the operand of an accessor, the `datetime()`/`strftime()` forms remain, and a literal with four to six digits of fraction is still `ErrUnsupportedDialectFeature`.
- **A duration under a second runs on MySQL and SQLite.** MySQL has no `MILLISECOND` unit: `x + duration("100ms")` was `x + INTERVAL 100 MILLISECOND`, a syntax error on 8.0 and 8.4; it is `x + INTERVAL 100000 MICROSECOND`. SQLite has no millisecond modifier: it was `'+100 milliseconds'`, for which `datetime()` gives NULL; it is `'+0.1 seconds'` (a microsecond duration `'+0.000001 seconds'`). Outside a comparison, arithmetic by such a duration is `strftime('%Y-%m-%d %H:%M:%f', x, '+0.1 seconds')`, as `datetime()` would add the fraction and drop it: `(updated_at + duration("100ms")).getMilliseconds()` was 0 on every row. Reported by review of this change.
- **On MySQL, Spark and OpenSearch a regular expression whose bracket expression holds a `[` or `&&` is refused** with `ErrInvalidRegexPattern` (rule 8 of "Regular expression safety"). ICU and Java read a `[` in a set as a nested class and `&&` as an intersection, where RE2 reads members: `^[[(]` did not compile there, `^[[:alpha:]]` selected `:)` on Spark, and `[a&&b]` matched nothing. An escaped `\[` is a member everywhere and still converts (`^[\[(]`); PostgreSQL, DuckDB and BigQuery accept these patterns as before.

### Changed
- **BEHAVIOUR CHANGE: newly rejected with `ErrInvalidRegexPattern` on MySQL, Spark and OpenSearch**: a pattern with a `[` inside a bracket expression (a POSIX class such as `[[:alpha:]]` or `[[:digit:]]` included) or with `&&` in one. **Who is affected:** callers matching such patterns on these dialects, who now get an error; write `\[` for a literal bracket, or a class escape such as `\d` for a POSIX class.
- **BEHAVIOUR CHANGE: SQL text changes users may notice**: on SQLite every comparison of two timestamps is now `julianday(...) <op> julianday(...)` (was the bare column against `datetime('...')` or `strftime('%Y-%m-%d %H:%M:%f', '...')`, and `datetime(x, m)` for arithmetic), bound as `julianday(?)` in the parameterized conversion; a duration under a second is `INTERVAL n MICROSECOND` on MySQL and `'+0.1 seconds'` on SQLite, where arithmetic by one outside a comparison is `strftime('%Y-%m-%d %H:%M:%f', x, m)` (was `datetime(x, m)`). **Who is affected:** callers comparing the SQL text, and SQLite callers whose comparisons relied on the text order of timestamps. A `julianday()` comparison cannot use a plain index on the column; an index on the expression `julianday(column)` serves it.
- The error message for `([a[b]c)]+)+b` on MySQL, Spark and OpenSearch names the nested class rather than RE2's parse error; it is `ErrInvalidRegexPattern` as before.
- A new optional dialect interface carries the SQLite rule, so `dialect.Dialect` does not change: `dialect.TimestampComparisonWriter`, with `dialect.TimestampOperand` and `dialect.TimestampMove`. A third-party dialect that does not implement it keeps its comparison of two timestamps as written.
- **Conformance suite updated to v0.18.0**: 379 cases, adding 42 and changing the SQLite text of seven. The sync added 21 entries (27 case and dialect pairs: 17 real defects, 10 text-only) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` is empty.

## [4.15.0] - 2026-12-27
### Fixed
The real defects that conformance suite v0.17.0 found (its SPEC.md, "has() on BigQuery and Spark", "double()", "Joining a list", "Splitting a string", "Rewriting regular expressions", "Timestamp literals" and "Computed list indexes"), each confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite, DuckDB 1.4.5, 1.5.6, 2.0.0 and 2.0.1, and OpenSearch 3.5.0 where the dialect is affected:
- **A regular expression reaches the engine as written.** `(?:` was replaced with `(` everywhere in the text on PostgreSQL, MySQL, DuckDB and BigQuery, also where it is not a group: `[(?:]` (the set of `(`, `?` and `:`) became `[(]`, and `\(?:` (an optional `(` and then `:`) became `\(`, so `mark.matches("^(?:[(?:])")` selected one of three rows. `(?:` is now passed unchanged on every dialect, as PostgreSQL's ARE, MySQL's ICU, RE2 and Java all read it.
- **On PostgreSQL only a class escape outside a bracket expression is rewritten**: `[\d-]` stays `[\d-]`; it was `[[[:digit:]]-]`, which does not match `5`. An escape (`\\d`) and quoted text (`\Q...\E`) are copied as they stand too.
- **On PostgreSQL `\B` is `\Y`**, ARE's zero-width "not at a word boundary". It was `[^[:alnum:]_]`, which consumes a non-word character, so `name.matches("\\Bli")` missed `alice`. Not covered by the suite; found by its author.
- **`(?:ab)+` converts**: the `?` of `(?:` and `(?i)` was counted as a quantifier, and a quantified non-capturing group was refused as a nested quantifier (`ErrInvalidRegexPattern`) on every dialect. `(?:a+)+` is still refused.
- **A quantified group holding a bracket expression with a `)` is checked for nested quantifiers**: the ReDoS guard read a `)`, `|` or quantifier inside `[...]` as syntax, so `([)*a]+)+b` closed its group at the `)` of the set and passed, though it is `([...]+)+b` (this predates v0.17.0); with the change above, `(?:[)*a]+)+b` passed too. Each bracket expression, escape and `\Q...\E` is now one character to the guard, so these are refused with `ErrInvalidRegexPattern` on every dialect, as is `(a|[)a])*b`, a quantified alternation. The quantified-alternation check also follows nested groups now: `(a|(aa))+b`, `(x(a|aa))+b` and `(a|aa){2,}b` passed it (and, with `(?:` no longer counted as a quantifier, `(a|(?:aa))+b` and `(?:a|(?:aa))*b` did too); a group repeated by `*`, `+` or `{n,}`/`{n,m}` that holds an alternation at any depth is refused. A `+`, `(` or `{` that is a member of a set or part of an escape is no longer read as syntax either: `([+])+`, `(\p{L})+`, `\++` and `[(?=]x` now convert. Reported by review of this change.
- **`has()` on a JSON field on BigQuery and Spark is true for a key whose value is JSON null**: `JSON_QUERY(x, '$.k') IS NOT NULL` on BigQuery and `array_contains(json_object_keys(x), 'k')` on Spark (for a path, the keys of the parent: `array_contains(json_object_keys(get_json_object(x, '$.a')), 'b')`). `JSON_VALUE(...) IS NOT NULL` and `get_json_object(...) IS NOT NULL` are NULL for a JSON null. Under a comprehension the iteration variable takes the place of the column.
- **On MySQL `double(x)` is `CAST(x AS DOUBLE)`**: `CAST(x AS DECIMAL)` is `DECIMAL(10, 0)`, which rounds, so `height > double("1.65")` compared with 2. `DOUBLE` as a cast target needs MySQL 8.0.17 or later.
- **On MySQL and SQLite a timestamp literal keeps its fraction of a second**: `timestamp("2024-03-08T15:25:07.123Z")` is `CAST(s AS DATETIME(6))` on MySQL, whose `CAST(s AS DATETIME)` rounds the fraction, and `strftime('%Y-%m-%d %H:%M:%f', s)` on SQLite, whose `datetime(s)` drops it. A whole second, or a fraction of zeros only, keeps `CAST(s AS DATETIME)` and `datetime(s)`. A `timestamp(x)` of a value that is not a literal keeps its form. On SQLite, arithmetic on such a literal keeps the fraction too: `timestamp("2024-03-08T15:25:07.500Z") + duration("1s")` is `strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', '2024-03-08T15:25:07.500Z'), '+1 seconds')`, where `datetime(x, '+1 seconds')` dropped it and the sum equalled no literal; arithmetic on anything else keeps `datetime(x, m)`.
- **On SQLite a computed list index is in parentheses**: `json_extract(l, '$[' || (i) || ']')`. `||` binds more tightly than `+`, and `'$[' || n + 1 || ']'` was a number, which `json_extract` rejects ("bad JSON path").
- **On Spark a literal split delimiter is quoted as a regular expression**: `name.split(".")` is `split(name, '\\.')`, and the bound value is `\.`. Spark's `split` reads its delimiter as a Java regular expression, and `split(s, '.')` splits at every character.

### Changed
- **BEHAVIOUR CHANGE: newly rejected with `ErrUnsupportedDialectFeature`**: `join()` on MySQL (it was `JSON_UNQUOTE(list)`, the JSON text of the list, whatever the delimiter); `split()` on Spark with a delimiter that is not a string literal, which cannot be quoted (with no limit, or a limit of 2 or more); and on SQLite a timestamp literal with a fraction of four to six digits, which `strftime`'s `%f`, holding milliseconds, cannot keep. **Who is affected:** callers converting these expressions, who now get an error.
- **BEHAVIOUR CHANGE: SQL text changes users may notice**: regex patterns containing `(?:` now keep it on PostgreSQL, MySQL, DuckDB and BigQuery (`name ~ '(?:ab)'`, was `name ~ '(ab)'`); a PostgreSQL pattern with a class escape inside a bracket expression, or with `\B`, changes as above; `has()` on a JSON field on BigQuery and Spark; `double()` on MySQL (`DOUBLE`, was `DECIMAL`); a timestamp literal with a fraction on MySQL and SQLite; a split delimiter literal on Spark; a computed list index on SQLite. **Who is affected:** callers comparing the SQL text. The BigQuery `has()` form assumes a `JSON` column: on a JSON-formatted `STRING`, `JSON_QUERY` gives SQL NULL for a JSON null too.
- New optional dialect interfaces carry these rules, so `dialect.Dialect` does not change: `dialect.SplitDelimiterQuoter` (Spark) and `dialect.TimestampLiteralWriter` (MySQL, SQLite). A third-party dialect that implements neither keeps its `WriteSplit` delimiter and `WriteTimestampCast`.
- **Conformance suite updated to v0.17.0**: 337 cases, adding 15, changing `json/json_has_field` and `strings/join`, and newly asserting seven `has()` cases on BigQuery and Spark. The sync added 22 cases (44 case and dialect pairs: 43 real defects, 1 text-only) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` is empty.

## [4.14.0] - 2026-12-21
### Fixed
The real defects that conformance suite v0.16.0 found (its SPEC.md, "NULL columns", "NULL list columns", "Comparisons with true and false", "Missing keys and JSON null", "Empty lists", "Splitting a string" and "Intervals"), each confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite, DuckDB 1.4.5, 1.5.6, 2.0.0 and 2.0.1, and OpenSearch 3.5.0:
- **`!=` of a column is null-safe**: a NULL column is CEL's `null`, and `null != "a"` is true, where SQL's `!=` gives NULL. `name != "a"` is `name IS DISTINCT FROM 'a'` on PostgreSQL, DuckDB and BigQuery, `NOT (name <=> 'a')` on MySQL and Spark, `name IS NOT 'a'` on SQLite and `NOT name = 'a'` on OpenSearch, wherever it is; it missed every row whose `name` is NULL, at the top of the condition too. This holds where an operand is a column (a variable, or a field of a row-typed variable that is not JSON, as `product.name`) or the element of a comprehension over a list of scalars, and the other is a literal, a parameter or another such value: `tags.all(t, t != "x")`, `product.metadata.labels.exists(l, l != "new")`. Any other operand (`size(name)`, a JSON value) keeps `!=`.
- **`==` and `in` of a column are null-safe below the top of the condition**: `!(name == "a")` is `NOT (name IS NOT DISTINCT FROM 'a')` (`<=>` on MySQL and Spark, `IS` on SQLite), the condition of a conditional `CASE name IS NOT DISTINCT FROM 'a' WHEN TRUE ...`, and `!(name in ["a", "b"])` is `NOT (CASE WHEN name IS NULL THEN FALSE ELSE name = ANY(ARRAY['a', 'b']) END)`; each selected nothing for a NULL `name`, where CEL selects the row. MySQL's `JSON_OVERLAPS` is false for NULL already and is unchanged. On OpenSearch a column's `x = v` and `NOT x = v` are each other's negation (`!(name == "a")` is `NOT name = 'a'`, `!(name in ["a", "b"])` is `NOT name = 'a' AND NOT name = 'b'`), and in a conditional's condition `x == v` is `x IS NOT NULL AND x = v`. At the top `==` keeps `=`.
- **A NULL list column is NULL in every operation, as CEL fails on it**: `size(string_list)` is `CARDINALITY(string_list)` on PostgreSQL, `JSON_LENGTH(...)` on MySQL, `json_array_length(...)` on SQLite, `array_length(...)` on DuckDB and `size(...)` on Spark, with no `COALESCE`, which made it 0 so that `size(string_list) == 0` selected a NULL list; `all()` is `CASE WHEN string_list IS NOT NULL THEN NOT EXISTS (...) END` wherever it is; `exists()` and `exists_one()` are guarded likewise below the top (under `!`, or as a conditional's condition); and membership below the top is guarded on SQLite and DuckDB, whose forms are false for a NULL list. BigQuery, which stores no NULL array, is never guarded. This applies to a variable declared as a list.
- **A boolean expression compared with `true` or `false` is NULL where CEL fails**: `(page.title == "home") != true` is `(page->>'title' = 'home') != TRUE`, and below the top `== false` is `(e) = FALSE`; `IS NOT TRUE` and `IS FALSE` gave a value for NULL, so they selected the rows without a title. A boolean column keeps `IS TRUE`, `IS NOT TRUE` and so on; at the top `== true` keeps `IS TRUE`. On OpenSearch the literal is lower case and `!` takes the inverse operator: `(page.title = 'home') != false`.
- **`exists_one()` over a list of objects whose predicate reads a field** is `(SELECT CASE WHEN COUNT(*) = COUNT(p) THEN COUNT(CASE WHEN p THEN 1 END) = 1 END FROM ...)` on every dialect, NULL unless the predicate is not NULL on every element: `(SELECT COUNT(*) ... WHERE p) = 1` passed over an item without `qty`, and selected rows where CEL fails. `exists_one()` over a list read from a JSON key is guarded below the top as `exists()` is.
- **Membership in a list read from a JSON key, below the top, is `COALESCE(<form>, FALSE)`** inside its guard on PostgreSQL, BigQuery and Spark: `= ANY` is NULL for a list holding a null and not the value, where CEL's `in` is false, so `!("old" in product.metadata.labels)` missed a row whose labels are `[null, "new"]`. Spark's `array_contains` is now guarded too.
- **A field of a comprehension's element tested against `[]` is not folded to `FALSE`**: `!product.items.exists(i, i.qty in [])` is `NOT (TRUE IN (SELECT CASE WHEN jsonb_typeof(i->'qty') = 'null' THEN FALSE ELSE CASE WHEN i->>'qty' IS NOT NULL THEN FALSE END END FROM ...))`; folding made `exists()` false on an item with no `qty`.
- **On PostgreSQL `split()` is `regexp_split_to_array(s, '***=' || d)`**: `STRING_TO_ARRAY('', d)` is `{}` and `STRING_TO_ARRAY(s, '')` is `{s}`, where CEL gives `[""]` and the characters of `s`. The director `***=` makes the delimiter a literal string; the delimiter is concatenated, so that it is bound as before in the parameterized conversion. Every split form changes, those with a limit and `size()` included.
- **`time(s)` is `CAST(s AS TIME)`** (`TIME(s)` on SQLite): `TIME('08:30:00')` does not parse on PostgreSQL or DuckDB, fails on OpenSearch, and BigQuery's `TIME()` does not take a string. A time plus or minus `interval()` is `TIME_ADD`/`TIME_SUB` on BigQuery and `CAST(DATE_ADD(x, ...) AS TIME)` on OpenSearch, whose `DATE_ADD` of a time is a timestamp on the current day.
- **On OpenSearch an integer literal branch of a conditional next to one that is not is `CAST(n AS LONG)`**: `(age > 30 ? age : 100) > 40` failed ("All result types of CASE clause must be the same, but found [LONG, INTEGER]").

### Changed
- **BEHAVIOUR CHANGE: `!=` of a column now matches rows where the column is NULL**, as CEL's `null != v` is true, on every built-in dialect: `name != "a"` selects a row whose `name` is NULL. Before, SQL's `!=` gave NULL there and the row was not selected. `==` and `in` below the top of the condition change likewise, so `!(name == "a")` and `!(name in [...])` now select it too. **Who is affected:** callers whose `!=` conditions relied on excluding NULL rows (write `name != null && name != "a"` to keep that), and callers comparing the SQL text, which changes from `x != v` to `x IS DISTINCT FROM v`, `NOT (x <=> v)`, `x IS NOT v` or `NOT x = v`.
- **BEHAVIOUR CHANGE: the SQL text of every PostgreSQL `split()` changes**, from `STRING_TO_ARRAY(s, d)` to `regexp_split_to_array(s, '***=' || d)`, in the forms with a limit and in `size()` too. It selects the same rows except for an empty string and an empty delimiter, where it now follows CEL. **Who is affected:** callers comparing the SQL text, and those relying on `STRING_TO_ARRAY`'s results for `""` or an empty delimiter.
- **BEHAVIOUR CHANGE: SQL text changes** for `size()`, `all()`, `exists()`, `exists_one()` and membership of a list column, for comparisons of a boolean expression with `true` or `false`, for `exists_one()` over a list of objects, for `time(s)`, and on OpenSearch for a conditional's integer branch, as above. A list column, and the null-safe forms, apply to a variable and to a field of a row-typed variable without a schema as much as with one. **Who is affected:** callers comparing the SQL text.
- **BEHAVIOUR CHANGE: newly rejected on OpenSearch with `ErrUnsupportedDialectFeature`**: `!` of any `exists()` over a list of scalars (`!string_list.exists(x, x == "a")`, which was `NOT string_list = 'a'`): the `must_not` selects a document whose list is NULL, where CEL fails. **Who is affected:** OpenSearch callers converting these expressions, who now get an error.
- New optional dialect interfaces carry these rules, so `dialect.Dialect` does not change: `dialect.NullSafeComparisonWriter` (PostgreSQL, MySQL, SQLite, DuckDB, BigQuery, Spark), `dialect.NullSafeArrayMembershipDialect` (MySQL), `dialect.ListLengthWriter` (PostgreSQL, MySQL, SQLite, DuckDB, Spark), `dialect.ListMembershipNullPropagator` (PostgreSQL, MySQL, Spark), `dialect.NonNullListColumnsDialect` (BigQuery), `dialect.JSONListMembershipCoalescer` (PostgreSQL, BigQuery, Spark), `dialect.TimeFromStringWriter` (SQLite) and `dialect.TimeIntervalArithmeticWriter` (BigQuery, OpenSearch). A third-party dialect that implements none keeps `!=`, gets every list column guarded, and gets `CAST(s AS TIME)`.
- **Conformance suite updated to v0.16.0**: 322 cases, adding 26 and changing the SQL of about 30 and the rows of about 60 (new fixture rows with NULL columns and lists). The sync added 59 cases (281 case and dialect pairs: 95 real defects, 186 text-only) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` is empty.

## [4.13.0] - 2026-12-21
### Fixed
The real defects that conformance suite v0.15.0 found (its SPEC.md, "Splitting a string" and "Intervals"), each confirmed by running the generated SQL on PostgreSQL 16 and 17, SQLite, DuckDB 1.4.5, 1.5.6, 2.0.0 and 2.0.1, and, for the timestamp forms below, MySQL 8.0 and 8.4 and OpenSearch 3.5.0:
- **`split(d, n)` keeps the rest of the string in the last piece**: `"run test now".split(" ", 2)` is `["run", "test now"]`. A limit of 2 or more took the first `n` pieces of the whole split, `(STRING_TO_ARRAY(name, ' '))[1:2]`, so the last piece was cut at the next delimiter and `name.split(" ", 2)[1] == "test now"` selected nothing. It is now `CASE WHEN CARDINALITY(A) > n THEN (A)[1:n-1] || ARRAY_TO_STRING((A)[n:], d) ELSE A END` on PostgreSQL, `CASE WHEN array_length(A) > n THEN A[1:n-1] || [array_to_string(A[n:], d)] ELSE A END` on DuckDB and `CASE WHEN ARRAY_LENGTH(A) > n THEN ARRAY_CONCAT(ARRAY_SLICE(A, 0, n-2), [ARRAY_TO_STRING(ARRAY_SLICE(A, n-1, -1), d)]) ELSE A END` on BigQuery (which was `ARRAY(SELECT x FROM UNNEST(...) WITH OFFSET WHERE OFFSET < n)`, an empty array for a NULL string), with `A` the split without a limit, `n - 1` and `n - 2` folded into numbers, and the delimiter bound each time it is written in the parameterized conversion. Spark's `split(s, d, n)` is unchanged.
- **`split(d, 0)` and `split(d, 1)` are NULL for a NULL string**: `CASE WHEN s IS NOT NULL THEN ARRAY[]::text[] END` and `CASE WHEN s IS NOT NULL THEN ARRAY[s] END` (`[]::text[]`/`[s]` on DuckDB, `ARRAY<STRING>[]`/`[s]` on BigQuery, `CAST(array() AS ARRAY<STRING>)`/`array(s)` on Spark). The bare list had a length on every row, so `pattern.split(" ", 1).size() == 1` selected rows whose `pattern` is NULL. On MySQL, SQLite and OpenSearch, which have no split, they are now rejected with `ErrUnsupportedDialectFeature` as any other split is; MySQL and SQLite converted them.
- **Every negative limit is no limit**, as in cel-go: `name.split(" ", -2)` is `STRING_TO_ARRAY(name, ' ')`. Only -1 was accepted, and other negative limits failed with `ErrUnsupportedOperation`.
- **An index puts a `CASE` operand in parentheses**: `(CASE ... END)[2]`, `(CASE ... END)[OFFSET(1)]` on BigQuery, for a constant index or a dynamic one.
- **On SQLite, a date, time, datetime or timestamp plus or minus `interval(n, UNIT)` is `date(x, m)`, `time(x, m)` or `datetime(x, m)`**: `birthday + '+'||1||' months'` was arithmetic on text, a number, and selected nothing or every row. A subtraction negates the modifier, `'-'||1||' months'`. An interval whose quantity is not an unsigned integer literal is written in parentheses with no sign of its own, `(-2)||' days'`, `(age - 19)||' days'`, `(?)||' days'`: `'+'||-2||' days'` is `'+-2 days'`, which `date()` rejects, and `'+'||age - 19||' days'` groups as `('+'||age) - (19||' days')`. Its subtraction is `-(-2)||' days'`. The choice goes through a new optional interface, `dialect.IntervalArithmeticWriter`, which SQLite implements; `dialect.Dialect` does not change.
- **On OpenSearch, a CEL timestamp plus or minus `interval(n, UNIT)` is `DATE_ADD`/`DATE_SUB`**, as a date and a datetime already were: `created_at + INTERVAL -2 DAY` failed on OpenSearch 3.5.0 ("+ function expected ..., but got [TIMESTAMP,INTERVAL]"). The suite asserts a date and a datetime only.

### Changed
- **BEHAVIOUR CHANGE: the SQL text of `split()` with a limit changes** for a limit of 2 or more on PostgreSQL, DuckDB and BigQuery, and of 0 and 1 on those and Spark, as above; a limit of -2 or less now converts. A limit that is not an integer literal is still `ErrUnsupportedOperation`, with a new message. The converter now calls `WriteSplitWithLimit` only for a limit of 2 or more (it did for 2 or more before as well; -1, 0 and 1 never reached it), and the built-in dialects write the rest-of-string form there. **Who is affected:** callers comparing the SQL text, and those relying on the first-n-pieces result.
- **BEHAVIOUR CHANGE: the SQL text of `interval(n, UNIT)` changes on SQLite and Spark** where `n` is not an unsigned (SQLite) or signed (Spark) integer literal, in the parameterized conversion included: SQLite writes `(n)||' days'`, and Spark `(expr) * INTERVAL 1 DAY` and `(?) * INTERVAL 1 DAY` (it was `INTERVAL age - 19 DAY` and `INTERVAL ? DAY`, which a Spark interval literal does not take). Its arithmetic changes on SQLite as above. The PostgreSQL, MySQL, DuckDB, BigQuery and OpenSearch forms of the interval are unchanged. **Who is affected:** callers comparing the SQL text.
- **Conformance suite updated to v0.15.0**: 296 cases, adding 15 for `split()` with a limit and intervals with a negative or computed quantity, and changing `timestamps/date_plus_interval` to assert SQLite. The sync added 14 cases (42 case and dialect pairs) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` is empty.

## [4.12.0] - 2026-12-21
### Fixed
- **`size()` of a `split()` takes no `COALESCE(..., 0)`** (conformance suite v0.14.1, SPEC.md, "Splitting a string"): `name.split(" ").size() == 3` is `CARDINALITY(STRING_TO_ARRAY(name, ' ')) = 3` on PostgreSQL, `array_length(STRING_SPLIT(name, ' ')) = 3` on DuckDB and `size(split(name, ' ')) = 3` on Spark, and so with a limit (`CARDINALITY((STRING_TO_ARRAY(name, ' '))[1:2])`). The split of a NULL string is NULL, and CEL fails on `null.split(...)`, but `COALESCE` made its length 0, so `pattern.split(" ").size() < 1` selected every row whose `pattern` is NULL (PostgreSQL 16 and 17, DuckDB 1.4.5, 1.5.6, 2.0.0 and 2.0.1). On PostgreSQL the length is `CARDINALITY`, as `ARRAY_LENGTH(a, 1)` is NULL for an empty array. BigQuery already wrote `ARRAY_LENGTH(SPLIT(...))`; MySQL, SQLite and OpenSearch are unchanged. The size of a native array column keeps its form. The choice goes through a new optional interface, `dialect.SplitLengthWriter`, which PostgreSQL, DuckDB and Spark implement; `dialect.Dialect` does not change. **Who is affected:** callers comparing the SQL text, and those relying on the size of a NULL string's split being 0.

### Changed
- **Conformance suite updated to v0.14.1**, which changes `strings/split_size` and `strings/split_literal_size` to expect the length of a split without `COALESCE`. The sync added both cases on PostgreSQL, DuckDB and Spark (6 case and dialect pairs, all text-only on the fixtures) to `conformance/gaps.yaml`, closed by the fix above, and closed the two BigQuery entries; `gaps.yaml` is now empty.

## [4.11.0] - 2026-12-21
### Fixed
The real defects that conformance suite v0.14.0 found, each confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite, DuckDB 1.4.5, 1.5.6, 2.0.0 and 2.0.1, and OpenSearch 3.5.0:
- **A conditional is NULL where its condition is** (the suite's SPEC.md, "Conditionals"): `c ? a : b` is `CASE c WHEN TRUE THEN a WHEN FALSE THEN b END` on every dialect. `CASE WHEN c THEN a ELSE b END` took the `ELSE` for a NULL condition, where CEL fails: `(adult ? "y" : "n") == "n"` selected a row whose `adult` is NULL, `(page.title == "home" ? 1 : 0) == 0` every row without a title, `(product.metadata.brand == "Acme" ? 1 : 0) == 0` a row without a brand, and `(product.items.exists(i, i.qty > 5) ? 1 : 0) == 0` a row whose item has no `qty`. The condition is written as a condition below the top and not as a whole condition, so on DuckDB a JSON access in it is parenthesized, `CASE (page->>'title') = 'home' WHEN ...` (it was bare after `CASE WHEN`).
- **`size()` of a `dyn` JSON value is the length of the JSON array** (SPEC.md, "JSON lists"), read as membership reads it: `jsonb_array_length(product.metadata->'labels')` (`json_array_length` for a `json` column), `JSON_LENGTH(product.metadata->'$.labels')`, `json_array_length(json_extract(product.metadata, '$.labels'))`, `json_array_length(product.metadata->'labels')` on DuckDB with a chain parenthesized, `ARRAY_LENGTH(JSON_QUERY_ARRAY(JSON_QUERY(product.metadata, '$.labels')))` and `size(from_json(get_json_object(product.metadata, '$.labels'), 'ARRAY<STRING>'))`, with no `COALESCE`. Conversion failed with "Unsupported type in expression" on every dialect; on OpenSearch it now fails with `ErrUnsupportedDialectFeature`.
- **On MySQL, `TRUE IN (...)` is bare only under a `NOT` that is at the top of the condition** (SPEC.md, "Missing keys and JSON null", MySQL). Under any `NOT` it was bare, so `!(!product.items.exists(i, i.qty > 5))` was `NOT NOT (TRUE IN (SELECT ... FROM JSON_TABLE(...)))`, which selected nothing on MySQL 8.0 and 8.4; it is now `NOT NOT ((TRUE IN (...)) = TRUE)`. The suite does not assert this shape.

### Changed
- **BEHAVIOUR CHANGE: the SQL text of every conditional changes**, from `CASE WHEN c THEN a ELSE b END` to `CASE c WHEN TRUE THEN a WHEN FALSE THEN b END`, on every dialect. Where `c` is never NULL both select the same rows. `string(bool)` is unchanged. **Who is affected:** callers that compare the generated SQL text, and those relying on a NULL condition taking the `else` branch.
- **BEHAVIOUR CHANGE: newly rejected on OpenSearch with `ErrUnsupportedDialectFeature`**: an `exists()` over a list held in a field used as a value, as the condition of a conditional (`(string_list.exists(x, x == "b") ? 1 : 0) == 1`) or as an operand of a comparison (`product.items.exists(i, i.qty > 5) == true`). The plugin runs these as a script, in which the field has one value: the first selected nothing on OpenSearch 3.5.0, and the second failed there ("Failed to serialize expression"). An `exists()` over a literal list is unaffected. **Who is affected:** OpenSearch callers converting these expressions, who now get an error.
- **Conformance suite updated to v0.14.0**: 281 cases, adding 23 cases for conditionals, the MySQL any-of rule and `size()` of a `dyn` JSON list, and changing 3 (`basic/ternary`, `basic/ternary_comparison`, `operators/not_conditional`). The sync added 17 cases (109 case and dialect pairs) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` again lists only `split()` on BigQuery. `dialect.Dialect` does not change.

## [4.10.0] - 2026-12-20
### Fixed
The real defects that conformance suite v0.13.0 found (its SPEC.md, "Missing keys and JSON null"), each confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite, DuckDB 1.4.5, 1.5.6, 2.0.0 and 2.0.1, and OpenSearch 3.5.0. A key that a JSON value lacks is an error in CEL, so the row must not be selected; a key whose value is JSON null is `null` in CEL, which compares as a value. In SQL both are NULL. The converter now tracks whether a condition is at the top of the `WHERE` clause (or of a comprehension subquery's `WHERE`), where only `AND` and `OR` stand above it and FALSE and NULL select the same rows, and keeps the plain form there. Elsewhere, under `NOT`, in a ternary's condition or as a value, the SQL is now NULL where CEL fails and FALSE or TRUE where CEL gives false or true:
- **A list read from a JSON key** (`product.metadata.labels`, `doc.labels`) is NULL where the key is missing. Below the top, membership in it and `exists()` over it are guarded: `NOT (CASE WHEN product.metadata->'labels' IS NOT NULL THEN 'new' = ANY(ARRAY(SELECT jsonb_array_elements_text(product.metadata->'labels'))) END)`. `!("new" in product.metadata.labels)` and `!product.metadata.labels.exists(...)` selected every row without labels. A JSON value sought in such a list is guarded too (`CASE WHEN page->>'title' IS NOT NULL AND doc->'labels' IS NOT NULL THEN ... END`), and on MySQL is `page->>'$.title' MEMBER OF(doc->'$.labels')`, which is NULL where either is. MySQL's `JSON_OVERLAPS` and Spark's `array_contains` membership are NULL for a NULL list already and are not guarded; their `exists()` is.
- **`all()` over a list read from a JSON key is guarded wherever it is**, the top included: `CASE WHEN product.metadata->'labels' IS NOT NULL THEN NOT EXISTS (...) END`. `NOT EXISTS` over the no rows of a missing list is true, so it selected every row without the list.
- **`exists()` and `all()` over a list of JSON objects whose predicate reads a field of the element** use SQL's own any-of, which is NULL where no element decides and one lacks the field, as CEL fails: below the top `exists()` is `TRUE IN (SELECT (i->>'qty')::numeric > 5 FROM jsonb_array_elements(product.items) AS i)`, and `all()` is `FALSE NOT IN (SELECT ...)` wherever it is. `NOT EXISTS (... WHERE p)` and `NOT EXISTS (... WHERE NOT (p))` counted an element without the field as matching, so `!product.items.exists(i, i.qty > 5)` and `product.items.all(i, i.qty < 10)` selected a row whose item has no `qty`. On MySQL this replaces the `COUNT(*)` forms; there, outside the two shapes the suite asserts (`FALSE NOT IN` at the top, `TRUE IN` directly under `NOT`) and outside a guard's `CASE`, the form is written `(<form>) = TRUE`, since MySQL 8.0 and 8.4 turn it into a semijoin that selects other rows: `NOT (FALSE NOT IN (SELECT ... FROM JSON_TABLE(product.items, ...) AS i))` selected nothing, where `NOT ((FALSE NOT IN (...)) = TRUE)` selects row 1.
- **A `dyn` JSON value is tested for JSON null** (a field of a JSON column, of a JSON list element, or of a variable named to `WithJSONVariables` whose values are `dyn`): `!=` everywhere is `CASE WHEN jsonb_typeof(product.metadata->'brand') = 'null' THEN TRUE ELSE product.metadata->>'brand' != 'Acme' END`, and `==` and `in` below the top take `THEN FALSE`. The test is `jsonb_typeof`/`json_typeof` on PostgreSQL, `JSON_TYPE(x->'$.k') = 'NULL'` on MySQL, `json_type(x, '$.k') = 'null'` on SQLite, `json_type(x->'k') = 'NULL'` on DuckDB, `JSON_TYPE(JSON_QUERY(x, '$.k')) = 'null'` on BigQuery and `is_variant_null(variant_get(parse_json(x), '$.k'))` on Spark. `product.metadata.brand != "Acme"` and `!(product.metadata.brand == "Acme")` missed a row whose brand is JSON null. A value of a `map<K, V>` variable has the type `V` and is not tested.
- **A JSON value tested against an empty list below the top** is `CASE WHEN page->>'title' IS NOT NULL THEN FALSE END`: `!(page.title in [])` was `NOT FALSE`, which selected rows without a title. On OpenSearch it is `page.title IS NOT NULL` (it was `1 = 1`).
- **`size()` of a JSON list takes no `COALESCE`**: `jsonb_array_length(doc->'labels') = 0` (and `JSON_LENGTH`, `json_array_length`, `size(from_json(...))`). `COALESCE(..., 0)` made a missing list 0, so `size(doc.labels) == 0` selected every row without labels.
- **A JSON number sought in a list of numbers is converted** as one compared with a number is: `(string_int_map->>'one')::numeric = ANY(ARRAY[1, 5])`, `(string_int_map->>'$.one') + 0 MEMBER OF(JSON_ARRAY(1, 5))`. It failed on PostgreSQL ("operator does not exist: text = integer") and DuckDB, and selected nothing on MySQL.
- **`map()` and `filter()` of an empty list literal are the empty list**, so membership in them and `exists()` over them fold to `FALSE` (`1 = 0` on OpenSearch). The subqueries failed on PostgreSQL ("cannot determine type of empty array"), on DuckDB 2.0.0 and on MySQL ("Illegal mix of collations"), and OpenSearch rejected them.

### Changed
- **BEHAVIOUR CHANGE: newly rejected on OpenSearch with `ErrUnsupportedDialectFeature`**: `!` of an `exists()` over a list read from a JSON key (a missing list and an empty one both have no values, and the `must_not` selects both); and `!=` of a `dyn` JSON value, or its `==` or `in` below the top of the condition (`!(product.metadata.brand == "Acme")`, `!(product.metadata.brand in [...])`, `!(product.metadata.brand in [])`): OpenSearch does not index a JSON null, so it cannot be told from a missing key. Each converted before and selected the wrong documents on OpenSearch 3.5.0. **Who is affected:** OpenSearch callers converting these expressions, who now get an error.
- **The size of a JSON array column takes no `COALESCE` either** (`size(t.tags)` is `jsonb_array_length(t.tags)`, `JSON_LENGTH(t.tags)`, ...), on the same reasoning: an empty JSON array has length 0, and a NULL column, which CEL cannot read as a list, is no longer counted as empty. The suite does not assert a JSON array column's size. **Who is affected:** callers comparing the SQL text, and those relying on `size(col) == 0` to select a NULL JSON array column.
- New optional dialect interfaces carry these rules, so `dialect.Dialect` does not change: `dialect.JSONNullTestWriter` (PostgreSQL, MySQL, SQLite, DuckDB, BigQuery, Spark), `dialect.JSONListMembershipNullPropagator` (MySQL, Spark) and `dialect.AnyOfComparisonWriter` (MySQL). A dialect that implements neither keeps its forms. `WriteJSONArrayLength` no longer writes `COALESCE` on PostgreSQL, MySQL, SQLite, DuckDB and Spark.
- **Conformance suite updated to v0.13.0**: 258 cases, adding 19 cases for missing keys and JSON null and changing 2 (`json/json_list_size` drops `COALESCE`; `json/json_array_objects_exists_negated` is `NOT (TRUE IN (...))`). The sync added 20 cases (122 case and dialect pairs) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` again lists only `split()` on BigQuery.

## [4.9.0] - 2026-12-20
### Fixed
The real defects that conformance suite v0.12.0 and v0.12.1 found, each confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite, DuckDB 1.4.5, 1.5.6, 2.0.0 and 2.0.1, and OpenSearch 3.5.0:
- **Membership in an empty list literal, and `all()`, `exists()` or `exists_one()` over one, is the constant that is its value** (the suite's SPEC.md, "Empty lists"), on every dialect: `name in []` is `FALSE`, `!(name in [])` is `NOT FALSE`, `[].exists(x, x == name) || age > 40` is `FALSE OR age > 40`, `[].all(...)` is `TRUE`. On PostgreSQL the list forms failed ("cannot determine type of empty array": `name = ANY(ARRAY[])`, `UNNEST(ARRAY[])`); on MySQL `exists()` over `JSON_TABLE(JSON_ARRAY(), ...)` failed against a column of another collation ("Illegal mix of collations"); on OpenSearch `name IN ()` ran on the legacy engine and selected every document, and `!(name in [])` and `[].exists(...)` were rejected. On the other dialects the list forms selected the right rows, and only the text changes.
- **On OpenSearch a boolean literal that is a condition is `1 = 0` or `1 = 1`** (SPEC.md, "OpenSearch", "Constant conditions"): as the whole condition or an operand of `&&`, `||` or `!`, so `age > 40 && false` is `age > 40 AND 1 = 0`, `!false` is `1 = 1`, and an empty-list condition above is `1 = 0` or `1 = 1`. The SQL plugin drops a bare `TRUE` or `FALSE` there: `age > 40 AND FALSE` selected what `age > 40` does, `WHERE false` every document, and `FALSE OR c` ran on the legacy engine, which fails. A literal compared with a value is unchanged (`adult = true`).
- **On MySQL the membership of a JSON value in a list is `v MEMBER OF(list)`** (SPEC.md, "A JSON value in a list"): `page->>'$.title' MEMBER OF(JSON_ARRAY('home', 'test'))`, for a field of a JSON column at any depth and an index of a variable named to `WithJSONVariables`. It was `JSON_OVERLAPS(JSON_ARRAY(v), list)`, which is false where the document lacks the key, since `JSON_ARRAY(NULL)` is `[null]`, so `!(page.title in ["home", "about"])` selected every row without a title, where CEL fails. A column keeps `JSON_OVERLAPS(JSON_ARRAY(col), list)`. The choice goes through a new optional interface, `dialect.JSONValueMembershipWriter`, which MySQL implements; `dialect.Dialect` does not change.

### Changed
- **Conformance suite updated to v0.12.1**: 239 cases, adding OpenSearch negation pushdown, `exists()` with the constant on the left and over nested paths two steps deep, empty lists, and boolean literals as conditions on OpenSearch; v0.12.1 changes the MySQL form of a JSON value in a list. The sync added 5 cases (24 case and dialect pairs) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` again lists only `split()` on BigQuery.

## [4.8.0] - 2026-12-20
### Changed
The OpenSearch dialect now writes the forms that conformance suite v0.11.0 settled by running every case on OpenSearch 3.5.0 (the suite's SPEC.md, "OpenSearch"). Each form runs on the SQL plugin's current engine, not its legacy one, and selects the documents CEL selects. Against suite v0.11.0 the earlier forms failed 70 case and dialect pairs on OpenSearch: 56 selected the wrong documents, failed on the engine, ran only on the legacy engine, or converted where the suite expects `unsupported-dialect-feature`; 14 were text-only. **Who is affected:** OpenSearch callers that compare the generated SQL text, and those converting the expressions listed under BEHAVIOUR CHANGE. The other dialects are unchanged.
- **Negation is pushed down to the leaves.** The plugin runs `NOT c` as a `must_not` query, which also selects a document whose field is missing or null: `NOT (page.title = 'test')` selected every document without a title. Now `!(a && b)` is `NOT a OR NOT b` and `!(a || b)` is `NOT a AND NOT b`, each pushed further; a comparison takes the inverse operator (`page.title != 'test'`, `age <= 30`); `!(x in ["a", "b"])` is `x != 'a' AND x != 'b'`; `IS NULL` and `IS NOT NULL` swap; `!s.startsWith("a")` is `LOCATE('a', s) != 1`, and `!s.matches(p)` is `(s REGEXP ...) != 1`.
- **Booleans are compared with `=`.** `x == true` is `x = true` and `x == false` is `x = false` (they were `IS TRUE` and `IS FALSE`, which run on the legacy engine only, and `CAST(0 AS BOOLEAN) IS FALSE` failed there); `x != true` is `NOT x = true`, which like `IS NOT TRUE` selects a missing `x`; `!adult` is `adult = false` (it was `NOT adult = true`, which selected a document without `adult`).
- **`exists()` is written without a subquery.** `EXISTS (SELECT * FROM parent.field AS x WHERE ...)` runs on the legacy engine only, which rejects it over a multi-valued field ("Unsupported subquery") and when the qualifier is the index ("Unsupported place to use nested field under parent"). Over a multi-valued field, one comparison of the element with a constant is that comparison on the field, written on the left: `string_list.exists(x, x == "good")` is `string_list = 'good'`, `scores.exists(s, 86 < s)` is `scores > 86`, and `!string_list.exists(x, x == "a")` is `NOT string_list = 'a'`. Over a literal list it is the OR of the predicate for each element: `[17, 45].exists(a, a == age)` is `(17 = age OR 45 = age)`. Over a `nested` field or a JSON list of objects, one comparison of a field of the element with a constant is `nested(list.field, list) op constant`: `product.metadata.variants.exists(v, v.color == "red")` is `nested(product.metadata.variants.color, product.metadata.variants) = 'red'`, and a JSON number is `(nested(product.items.qty, product.items)) > 5`.
- **`startsWith` and `endsWith` use `LOCATE`**: `LOCATE('a', name) = 1` and `LOCATE(REVERSE('z'), REVERSE(name)) = 1`. `LIKE` ignores case on OpenSearch, on a `keyword` too, so `name LIKE 'a%'` selected `Alice`. The value is taken as it is, so `%`, `_` and `\` are no longer escaped as for a pattern.
- **`matches()` matches any part of the string.** The plugin's `REGEXP` is Java's `Pattern.matches`, which matches the whole string, so `(name REGEXP 'a+') = 1` selected only names that are all `a`. The pattern is now wrapped: `(name REGEXP '[\\s\\S]*(?:a+)[\\s\\S]*') = 1`, and a pattern that is not a literal `(name REGEXP CONCAT('[\\s\\S]*(?:', pattern, ')[\\s\\S]*')) = 1`.
- **A `SUBSTRING` bound that is not an int literal is `CAST(x AS INT)`**, and in `indexOf` with such an offset the offset added back is cast too: the plugin's `SUBSTRING` takes `INTEGER` ("but got [STRING,LONG]"), and the branches of a `CASE` must have one type. With `ConvertParameterized`, an int literal offset in that sum is now written as a number, as it already was inside `SUBSTRING`.
- **Unary minus of anything but a number literal is `0 - x`** (`0 - (EXTRACT(MONTH FROM created_at) - 1)`): the plugin does not parse `-x`. As an operand of arithmetic it is parenthesized, `(0 - age) * 2`.
- **A date or time plus or minus an interval is `DATE_ADD`/`DATE_SUB`**, as a timestamp and a duration already were: `DATE_ADD(birthday, INTERVAL 1 MONTH)`. `birthday + INTERVAL 1 MONTH` failed ("+ function expected ..., but got [DATE,INTERVAL]").
- **BEHAVIOUR CHANGE: newly rejected on OpenSearch with `ErrUnsupportedDialectFeature`**, because no form selects the documents CEL selects: `has()` on a field of a JSON or map value (OpenSearch does not index a JSON null, so a null cannot be told from a missing key); `size()` of a string, `lastIndexOf()` with or without an offset, and `substring()` bounds computed from `size()` (`LENGTH` counts bytes and there is no `CHAR_LENGTH`); `format()`; any `exists()` other than the three shapes above, such as one whose predicate uses `!=`, two comparisons, a column or another variable, a string function, arithmetic on a field, `has()`, or another comprehension; `!` of an `exists()` over a list of objects or a literal list; and `!` of anything but a comparison, `in` a literal list, a boolean column, `has()`, `startsWith`, `endsWith`, `contains`, `matches`, `&&`, `||` or `!`. Each converted before and ran on the legacy engine, failed there, or selected the wrong documents. `all()`, `exists_one()`, `map()` and `filter()` were rejected already.
- New optional dialect interfaces carry these rules, so `dialect.Dialect` does not change: `dialect.SearchQueryDialect` (negation, booleans, comprehensions, unary minus, date arithmetic and `format()`), `dialect.StringAffixWriter` (`startsWith`/`endsWith`) and `dialect.UniformCaseTypesDialect` (the `indexOf` offset); OpenSearch also implements `dialect.SubstringBoundWriter`. Its `WriteStringLength`, `WriteJSONExistence`, `WriteJSONExtractPath`, `WriteJSONArrayElements`, `WriteComprehensionExists` and `WriteUnnest` now return `dialect.ErrUnsupportedFeature`.
- **Conformance suite updated to v0.11.0**: 217 cases; the OpenSearch expectations are corrected against OpenSearch 3.5.0, and no other dialect's expectation changed. The sync added 70 OpenSearch case and dialect pairs to `conformance/gaps.yaml`, all closed by the changes above; `gaps.yaml` again lists only `split()` on BigQuery.

## [4.7.0] - 2026-12-19
### Changed
- **A double literal is written in the form the conformance suite fixes** (SPEC.md, "Double literals"), the same text on every dialect: the shortest digits that read back as the same double; with a point when the value is zero or its magnitude is at least 1e-4 and less than 1e15 (`1000000.0`, `123456789.5`, `999999999999999.0`, `0.0001`, `-0.0`); otherwise with an exponent that has a lower-case `e`, no `+` and no leading zeros (`1e15`, `1e16`, `-1.5e16`, `1e-5`, `9.999e-5`, `5e-324`, `1.7976931348623157e308`). It was strconv's `'g'` form, which used an exponent from 1e6 up and below 1e-4 and wrote it with a sign and two digits: `1e+06`, `1.234567895e+08`, `9.99999999999999e+14`, `1e+16`, `1e-05`, `1.7976931348623157e+308`. **Who is affected:** callers that compare the generated SQL text. Both forms select the same rows on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite and DuckDB 1.4.5, 1.5.6, 2.0.0 and 2.0.1, with one exception the suite accepts: on DuckDB (and, by their documentation, MySQL and Spark) a literal with a point is a DECIMAL, so a product of two literals of ordinary size whose digits together do not fit in 64 bits now fails on DuckDB (`123456789.5 * 123456789.5`, "Overflow in multiplication of DECIMAL(18)"), where `1.234567895e+08` was a DOUBLE. From 1e15 up and below 1e-4 the exponent keeps the literal a DOUBLE, so `1e16 * 1e16` and products of small literals neither overflow nor lose digits. Bound parameters are unchanged. NaN and the infinities, which no CEL literal can produce, are written `NaN`, `+Inf` and `-Inf` as before.
- **Conformance suite updated to v0.10.0**: 216 cases, adding double literals on each side of 1e-4 and 1e15, the extremes (`5e-324`, `1.7976931348623157e308`), negative values in both forms, products of literals, and a JSON number times `1e16`. The sync added 7 cases (49 case and dialect pairs, all text-only) to `conformance/gaps.yaml`, all closed by the change above; `gaps.yaml` again lists only `split()` on BigQuery.

## [4.6.0] - 2026-12-18
### Fixed
- **A double literal that is a whole number keeps its decimal point**, on every dialect: `7.0 / 4.0` is `7.0 / 4.0`, `-1.0` is `-1.0`. They were written `7 / 4` and `-1`, which engines read as integers: on PostgreSQL and SQLite `/` between two integers truncates (`height > 7.0 / 4.0` selected every row, and `product.metadata.delta / 2.0` divided a JSON number that SQLite reads as an integer, selecting nothing), and on PostgreSQL and DuckDB `100000.0 * 100000.0` failed ("integer out of range", "Overflow in multiplication of INT32"). A double is otherwise written as before, in the shortest form that reads back as the same value (`50000.5`), and a value of large or small magnitude keeps its exponent form (`1e+06`, `1e-05`), which every engine reads as a fraction. Bound parameters are unchanged: a double is bound as a `float64`. Confirmed on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite and DuckDB 1.4.5, 1.5.6, 2.0.0 and 2.0.1.

### Changed
- **Conformance suite updated to v0.9.0**: 208 cases, adding double literals that are whole numbers (`height > 7.0 / 4.0`, `salary < 100000.0 * 100000.0`, a JSON number divided by `2.0`, and one read from a comprehension's iteration variable divided by `4.0`). The sync added 4 cases (28 case and dialect pairs) to `conformance/gaps.yaml`, all closed by the fix above; `gaps.yaml` again lists only `split()` on BigQuery.
- **Conformance suite updated to v0.8.0**: 204 cases, adding JSON numbers read from the elements of a JSON list inside a comprehension, compared (`product.items.exists(i, i.qty > 5)`) or used in arithmetic (`i.qty * 1.5 > 14.5`), over JSON array-of-object columns (`jsonb` and `json`) and `dyn` lists held in JSON columns. All 8 pass on every dialect without changes to the library; `gaps.yaml` still lists only `split()` on BigQuery.

## [4.5.0] - 2026-12-18
### Fixed
The real defects that conformance suite v0.7.0 found, each confirmed by running the generated SQL on MySQL 8.0 and 8.4 (the cases' SQL on the other engines is unchanged, and was run on PostgreSQL 16 and 17 and DuckDB 1.4.5, 1.5.6, 2.0.0 and 2.0.1):
- **On MySQL, a comprehension over a list held in JSON whose elements are read as JSON reads them through a `JSON` column of `JSON_TABLE`**: a `dyn` list of objects reached through a JSON column or a variable named to `WithJSONVariables` (`product.metadata.variants.exists(v, v.color == "red")`, `has(v.sku.code)`), a typed list of maps in a JSON value, and the list that a `map` or `filter` over such a list reads. It was `COLUMNS(value TEXT PATH '$')`, which is NULL for an object, so nothing matched. Now `JSON_TABLE(product.metadata->>'$.variants', '$[*]' COLUMNS(value JSON PATH '$')) AS v`. A list of strings, numbers or booleans, and a `dyn` list whose elements are used as scalars, keep the `TEXT` column. SQLite and OpenSearch write the same SQL as before.

### Changed
- **BEHAVIOUR CHANGE: `indexOf()` with a negative literal offset is rejected** with `ErrInvalidArguments` (`name.indexOf("o", -1)`), on every dialect and in both APIs, as `lastIndexOf()` already was. CEL makes a negative offset an error, so no row can match; it converted to `SUBSTRING(name, 0)` and selected rows. **Who is affected:** callers converting such an expression, who now get an error. An offset that is not a literal cannot be checked at conversion.
- **Conformance suite updated to v0.7.0**: 196 cases, adding `indexOf` with an offset (a match at the offset, an offset at or past the end, an offset that is an expression, a negative offset) and comprehensions over a `dyn` list of objects in a `jsonb` and a `json` column. The sync added 5 cases (11 case and dialect pairs) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` again lists only `split()` on BigQuery.

## [4.4.0] - 2026-12-18
### Fixed
- **PostgreSQL `json` columns (not `jsonb`) no longer get `jsonb`-only functions or the `?` operator**, which do not exist for `json`. Confirmed on PostgreSQL 16 and 17 with a key holding a value, a key holding JSON null, a missing key and a missing parent:
  - `has()` on a nested path (`has(t.j.a.b)`) is `t.j->'a'->'b' IS NOT NULL`. It was `jsonb_extract_path(t.j, 'a', 'b') IS NOT NULL` ("function jsonb_extract_path(json, unknown, unknown) does not exist"). `->` gives a key whose value is JSON null as the JSON value null, so the key counts as present, as for `jsonb`.
  - `size()` of a `json` array column is `COALESCE(json_array_length(t.jtags), 0)`. It was `jsonb_array_length` ("function jsonb_array_length(json) does not exist").
  - `has()` on the iteration variable of a comprehension over a `json` array column (`t.jitems.exists(i, has(i.k))`) is `i->'k' IS NOT NULL`. It was `i ? 'k'` ("operator does not exist: json ? unknown").
  - Membership in a list held in a JSON value uses `json_array_elements_text` for `json`, as size does `json_array_length`.

  A column counts as `json` when its schema field says JSON and nothing about it says `jsonb` (`IsJSONB`, or `jsonb` as its type or element type); otherwise, and for variables named to `WithJSONVariables`, the `jsonb` forms are written as before. `jsonb` columns are unchanged. The choice goes through a new optional interface, `dialect.JSONTypeWriter`, which PostgreSQL implements; `dialect.Dialect` does not change.

The real defects that conformance suite v0.6.0 found, each confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite and DuckDB 1.4.5, 1.5.6, 2.0.0 and 2.0.1 (BigQuery and Spark are text-only in the suite):
- **`lastIndexOf(sub, offset)` honours the offset.** It finds the last match that starts at or before the offset, searching the prefix that ends where such a match would end, after testing that the offset is inside the string: `CASE WHEN LENGTH(s) > 3 AND POSITION(REVERSE(sub) IN REVERSE(SUBSTRING(s, 1, 3 + LENGTH(sub)))) > 0 THEN LENGTH(SUBSTRING(s, 1, 3 + LENGTH(sub))) - POSITION(...) - LENGTH(sub) + 1 ELSE -1 END` (`CHAR_LENGTH` on MySQL, `STRPOS` on BigQuery). The offset was ignored, so a later match was found (`"Carol".lastIndexOf("o", 2)` was 3, not -1) and an offset past the end gave a match instead of -1. A literal offset is written as a number in the parameterized form too.
- **A `SUBSTRING` position or length that is not an int literal is `CAST(x AS INTEGER)` on PostgreSQL**, in `substring()`, `charAt()` and `indexOf`/`lastIndexOf` with an offset: `SUBSTRING(name, CAST(LENGTH(name) - 2 AS INTEGER) + 1, CAST(LENGTH(name) AS INTEGER) - CAST(LENGTH(name) - 2 AS INTEGER))`. PostgreSQL's `SUBSTRING` takes `integer`, and a CEL int is `bigint`, so a bound that was a `BIGINT` column or held a bound parameter failed ("function substring(text, bigint) does not exist"). Other dialects keep the start in parentheses where it is subtracted, `LENGTH(name) - (LENGTH(name) - 2)`. An int literal end is written as a number in the parameterized form too, as a literal start already was.
- **`has()` on a path below an iteration variable bound to JSON values, or below a variable named to `WithJSONVariables`** (`product.items.exists(i, has(i.sku.code))`, `has(doc.a.b)`), tests the whole path in the value, as on a column: `jsonb_extract_path(i, 'sku', 'code') IS NOT NULL` (`p->'sku'->'code' IS NOT NULL` over a `json` column), `JSON_CONTAINS_PATH(i.value, 'one', '$.sku.code')`, `json_type(i.value, '$.sku.code') IS NOT NULL`, `json_exists(i, '$.sku.code')`. The first key was read as text: `i->>'sku'->'code'` failed on PostgreSQL ("operator does not exist: text -> unknown").
- **On MySQL, the `JSON_TABLE` column for elements read as JSON is `JSON`**, not `TEXT`: a `TEXT` column is NULL for an object, so a comprehension over a JSON array of objects selected nothing.
- **Membership in, and a comprehension over, a list reached through a JSON column whose CEL type is `dyn`** (`"new" in product.metadata.labels`, `product.metadata.specs.finishes.exists(...)`) read the list as JSON and its elements as text, as for a `map<string, list<string>>` variable: `'new' = ANY(ARRAY(SELECT jsonb_array_elements_text(product.metadata->'labels')))`, `jsonb_array_elements_text(...)` as a comprehension source (the `json_` functions on a `json` column). It was `= ANY(<the list as text>)` on every dialect, which fails on PostgreSQL, MySQL, SQLite and DuckDB, and `UNNEST(<text>)`, which fails on PostgreSQL and DuckDB. On OpenSearch the membership is now rejected, as for other JSON lists.
- **A JSON array column whose schema gives no element type** takes its elements as text when they are compared with a string: membership of a string (`jsonb_array_elements_text`, `json_array_elements_text` on a `json` column) and a comprehension that does not read fields of its variable (`jsonb_array_elements_text`, `CAST(... AS VARCHAR[])` on DuckDB, `JSON_VALUE_ARRAY` on BigQuery). They were taken as JSON and compared with a string, which fails on PostgreSQL ("invalid input syntax for type json") and DuckDB ("Malformed JSON"). A comprehension that reads fields of its variable still takes them as JSON.
- **A JSON access of more than one step on DuckDB is parenthesized also when it is read as JSON**, a function argument included: `json_each((product.metadata->'specs'->'finishes'))`, `CAST((doc->'a'->'labels') AS VARCHAR[])`.

### Changed
- **BEHAVIOUR CHANGE: `lastIndexOf()` with a negative literal offset is rejected** with `ErrInvalidArguments` (`name.lastIndexOf("o", -1)`), on every dialect and in both APIs. CEL makes a negative offset an error, so no row can match; the offset was ignored and the SQL selected rows. **Who is affected:** callers converting such an expression, who now get an error. An offset that is not a literal cannot be checked at conversion.
- **New optional dialect interface `dialect.SubstringBoundWriter`**, which PostgreSQL implements (`CAST(x AS INTEGER)`). `dialect.Dialect` does not change; a dialect that does not implement it writes the bound as before.
- **Conformance suite updated to v0.6.0**: 188 cases, adding `lastIndexOf` with an offset, `substring` with bounds that are not literals, and JSON lists (`has()` on a path under an iteration variable, membership in and comprehensions over `dyn` JSON lists, arrays with no element type), on `jsonb` and `json` columns. The sync added 19 cases (80 case and dialect pairs) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` again lists only `split()` on BigQuery.

## [4.3.0] - 2026-12-18
### Fixed
The real defects that conformance suite v0.5.0 found, each confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite and DuckDB 1.4.5, 1.5.6 and 2.0.x (BigQuery and Spark are text-only in the suite). This closes every gap the sync to v0.5.0 added: 17 cases, 33 case and dialect pairs.
- **A JSON number is converted wherever it is compared or is an operand of arithmetic**, on either side, in the form of the suite's "JSON numbers": `(m->>'k')::numeric` on PostgreSQL, `(m->>'$.k') + 0` on MySQL, `(json_extract(m, '$.k')) + 0` on SQLite, `(m->>'k')::DOUBLE` on DuckDB, `CAST(JSON_VALUE(m, '$.k') AS FLOAT64)` on BigQuery, `(get_json_object(m, '$.k')) + 0` on Spark, `(m.k)` on OpenSearch. A JSON number is a JSON access whose CEL type is a number (a value of a `map<string,int>` variable) or that meets a number. It was converted only as the left operand of a comparison with a number, so `m.one + 1 == 2` was `m->>'one' + 1 = 2`, read as `m->>('one' + 1)` on PostgreSQL ("invalid input syntax for type integer") and an error on DuckDB; `size(l) == m.one` compared integer with text on PostgreSQL ("operator does not exist"); and BigQuery had `(JSON_VALUE(...))::FLOAT64`, a syntax error there. As the operand of `*`, `/` or unary minus the conversion is parenthesized once more: `((m->>'$.k') + 0) * 2`.
- **A comprehension over a list held in a JSON value** (`doc.labels.exists(l, l == "x")`) reads the list as JSON and expands its elements: `jsonb_array_elements_text(doc->'labels')` on PostgreSQL, `UNNEST(CAST(doc->'labels' AS VARCHAR[])) AS _t(l)` on DuckDB, `UNNEST(JSON_VALUE_ARRAY(JSON_QUERY(doc, '$.labels')))` on BigQuery, `EXPLODE(from_json(get_json_object(doc, '$.labels'), 'ARRAY<STRING>'))` on Spark. It was `UNNEST(doc->>'labels')`, which fails on PostgreSQL and DuckDB. A list of objects expands as JSON (`jsonb_array_elements`, `CAST(... AS JSON[])`). MySQL, SQLite and OpenSearch, where a list is JSON text already, are unchanged.
- **A comprehension over a JSON array column on DuckDB** (`product.tags.exists(t, ...)`) is `UNNEST(CAST(product.tags AS VARCHAR[])) AS _t(t)`. It was `json_each(product.tags) AS t`, which binds `t` to the row of `json_each`, a struct, so every predicate on `t` failed. On BigQuery the elements of a JSON array of strings are read with `JSON_VALUE_ARRAY`; `JSON_QUERY_ARRAY` kept their quotes, so `t LIKE 'elec%'` never matched and `t != 'toys'` always held.
- **`has()` on a nested JSON path on PostgreSQL** is `jsonb_extract_path(...) IS NOT NULL`. `jsonb_extract_path_text` gives SQL NULL for a key whose value is JSON null, so such a key counted as absent.
- **A JSON access on the right of `||` or `~` on PostgreSQL** is parenthesized: `'x' || (page->>'title')`, `'Acme' ~ (doc->>'brand')`. The three operators share a precedence and group left to right, so `'x' || page->>'title'` was `('x' || page)->>'title'` ("invalid input syntax for type json"). String concatenation with one string operand and one typed `dyn`, such as a JSON value, is now recognized as concatenation (`name + doc.brand` was `name + doc->>'brand'`).
- **`startsWith` and `endsWith` with a pattern that is not a literal on MySQL** join the escaped pattern and `%` with `CONCAT`. `REPLACE(...) || '%'` used `||`, logical OR on MySQL, and was a syntax error before `ESCAPE`.
- **`map` or `filter` iterated by another comprehension on MySQL** (`string_list.map(x, x + "!").exists(y, ...)`) is a derived table, `(SELECT CONCAT(x.value, '!') AS value FROM JSON_TABLE(string_list, ...) AS x) AS y`. A subquery inside `JSON_TABLE`'s argument does not see the row's columns on 8.0 and 8.4 ("Unknown column 'string_list' in 'a table function argument'"). It counts toward the nesting limit as the array subquery does.
- **`indexOf` on SQLite and BigQuery** uses `INSTR(s, x)` and `STRPOS(s, x)`. `POSITION(x IN s)` is read by SQLite as a subquery ("no such table: name"), and BigQuery has no `POSITION`. `lastIndexOf` uses the same function, so it is `STRPOS(REVERSE(s), REVERSE(x))` on BigQuery.

### Changed
- **BEHAVIOUR CHANGE: list concatenation on SQLite is rejected** with `ErrUnsupportedDialectFeature` (`a + b` where both are lists). It was `a || b`, and a list is JSON text on SQLite, so `json_array(1) || json_array(2, 3)` is `[1][2,3]`, which is not JSON, and `x in a + b` gave wrong answers. SQLite has no function that joins two JSON arrays. **Who is affected:** SQLite callers that convert an expression joining two lists, who now get an error instead of SQL that gave a wrong answer.
- **BEHAVIOUR CHANGE: `reverse()` and `lastIndexOf()` on SQLite are rejected** with `ErrUnsupportedDialectFeature`. They wrote `REVERSE(...)`, and SQLite has no such function ("no such function: REVERSE"), so the SQL failed when run.
- **Seven new optional dialect interfaces**: `dialect.NumericCastWriter` (BigQuery), `dialect.JSONArraySourceWriter` (DuckDB), `dialect.JSONAccessRightOperandParenthesizer` (PostgreSQL), `dialect.LikePatternConcatWriter` (MySQL), `dialect.StringPositionWriter` (SQLite, BigQuery), `dialect.StringReverseWriter` (SQLite) and `dialect.ListSubquerySourceWriter` (MySQL). SQLite also implements `dialect.ListConcatWriter`. `dialect.Dialect` does not change; a dialect that implements none of them writes what it wrote before.
- **Conformance suite updated to v0.5.0**: 169 cases, adding JSON values (`has()` on JSON null, numbers, concatenation, comprehensions over JSON lists and JSON array columns), comprehension forms, the nesting limit and strings-extension functions, and asserting list concatenation as unsupported on SQLite. The sync added 17 cases (33 case and dialect pairs) to `conformance/gaps.yaml`, all closed by the fixes above; `gaps.yaml` again lists only `split()` on BigQuery.

## [4.2.0] - 2026-12-18
### Fixed
The real defects that conformance suite v0.4.0 found, each confirmed by running the generated SQL on PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite and DuckDB 1.4.5, 1.5.6 and 2.0.x (BigQuery and Spark are text-only in the suite). This closes 12 of the 14 cases in `conformance/gaps.yaml` (23 of 25 case and dialect pairs); `split()` on BigQuery, which selects the same rows and differs only in text, stays listed.
- **A JSON access that is an operand on DuckDB is now parenthesized**: `age > 30 AND (page->>'title') = 'test'`, `(page->>'title') = 'test' OR (page->>'title') = 'about'`, `'test' = (page->>'title')`. Before DuckDB 2.0, `->` and `->>` bind more loosely than whatever stands to their left, so `age > 30 AND page->>'title' = 'test'` failed ("Failed to cast value to numerical") and `'test' = page->>'title'` was read as `('test' = page)->>'title'` ("Malformed JSON"). The access stays bare where nothing can precede it, as the left operand of a comparison that is the whole condition (also a `CASE WHEN` condition or a comprehension's `WHERE`) or the whole of a parenthesized group: `page->>'title' = 'test'`, `NOT (page->>'title' = 'test')`. The rule covers every operator the converter writes around an access, including `IN`, `LIKE` (`startsWith`, `endsWith`), arithmetic and concatenation, and `page["title"]` as well as `page.title`. Other dialects are unchanged.
- **Membership in a list held in a JSON value** (`"x" in doc.labels`, where `doc` is a `map<string, list<string>>` named to `WithJSONVariables`) now reads the list as JSON and expands its elements, as for a JSON array column: `'x' = ANY(ARRAY(SELECT jsonb_array_elements_text(doc->'labels')))` on PostgreSQL, `EXISTS (SELECT 1 FROM json_each(doc->'labels') WHERE json_extract_string(value, '$') = 'x')` on DuckDB, `'x' IN UNNEST(JSON_VALUE_ARRAY(JSON_QUERY(doc, '$.labels')))` on BigQuery, `array_contains(from_json(get_json_object(doc, '$.labels'), 'ARRAY<STRING>'), 'x')` on Spark. It read the list as text: `'x' = ANY(doc->>'labels')` failed on PostgreSQL and DuckDB, and BigQuery's `JSON_VALUE` of an array is NULL. MySQL (`doc->'$.labels'` for `doc->>'$.labels'`) and SQLite (an `EXISTS` form for `IN (SELECT value ...)`) selected the right rows before and change only in text. `size(doc.labels)` reads the list as JSON too: `COALESCE(jsonb_array_length(doc->'labels'), 0)` on PostgreSQL, where it was `ARRAY_LENGTH(doc->>'labels', 1)`.
- **List concatenation on MySQL** (`[1] + [2, 3]`, `tags + string_list`) is now `JSON_MERGE_PRESERVE(a, b)`. It was `a || b`, which is logical OR on MySQL, so `x in a + b` failed with error 3146 ("Invalid data type for JSON data in argument 2 to function json_overlaps").
- **`(?i)` in `matches()` on MySQL and BigQuery** is now honoured. MySQL writes `REGEXP_LIKE(name, '^alice$', 'i')`, which ignores case whatever the column's collation; `name REGEXP '^alice$'` dropped the flag and matched case-sensitively under a case-sensitive collation. BigQuery keeps the flag in the RE2 pattern, `REGEXP_CONTAINS(name, '(?i)^alice$')`, as Spark already did; it was dropped. `WriteRegexMatch` on BigQuery now also puts `(?i)` in front of the pattern when called with `caseInsensitive`.
- **`matches()` with a pattern that is not a literal** (`name.matches(pattern)`) now uses each dialect's own match: `name REGEXP pattern` on MySQL, `regexp_matches(name, pattern)` on DuckDB, `REGEXP_CONTAINS(name, pattern)` on BigQuery, `name RLIKE pattern` on Spark and `(name REGEXP pattern) = 1` on OpenSearch. It was `name ~ pattern` on every dialect: a syntax error on MySQL, not a regex operator on BigQuery, Spark or OpenSearch, and a whole-string match on DuckDB before 2.0. PostgreSQL keeps `name ~ pattern`. A target or pattern that is an operator expression is now parenthesized, `name ~ ('^' || pattern)`, where `~` and `||` have the same precedence on PostgreSQL.

### Changed
- **BEHAVIOUR CHANGE: `split()` on MySQL is rejected** with `ErrUnsupportedDialectFeature`, as on SQLite. It wrote `JSON_ARRAY(str)`, which ignores the delimiter and is always one element, so `name.split(" ").size() == 3` silently selected nothing. MySQL has no function that splits a string into an array, and building JSON text by replacing the delimiter breaks when the delimiter occurs inside an escape that `JSON_QUOTE` writes. `split()` with a limit is rejected too; a limit of 0 or 1, which needs no splitting, is unchanged. **Who is affected:** MySQL callers that convert an expression with `split()`, who now get an error instead of SQL that gave a wrong answer.
- **Three new optional dialect interfaces**, `dialect.JSONAccessOperandParenthesizer` (DuckDB), `dialect.RegexMatchExprWriter` (MySQL, DuckDB, BigQuery, Spark, OpenSearch) and `dialect.ListConcatWriter` (MySQL). `dialect.Dialect` does not change; a dialect that implements none of them writes what it wrote before.
- **`conformance/gaps.yaml`** now lists only `strings/split_size` and `strings/split_literal_size` on BigQuery (`ARRAY_LENGTH(SPLIT(...))` where the suite expects `COALESCE(ARRAY_LENGTH(SPLIT(...)), 0)`, the same rows).

## [4.1.0] - 2026-12-18
### Fixed
The remaining defects recorded in `conformance/gaps.yaml`, each confirmed by running the generated SQL on the engine versions the conformance suite tests (PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite, DuckDB 1.4.5, 1.5.6 and 2.0.x). This closed all 21 case and dialect pairs then in `gaps.yaml`, against suite v0.3.0. Each fix changes the SQL text only on the dialect named.
- **List membership on MySQL** (`name in ["a", "b"]`, `"a" in tags`) is now `JSON_OVERLAPS(JSON_ARRAY(elem), list)`. It was `JSON_CONTAINS(list, CAST(elem AS JSON))`, and `CAST(... AS JSON)` parses a string as JSON text, so any string element failed with error 3141 "Invalid JSON text in argument 1 to function cast_as_json". `JSON_OVERLAPS` needs MySQL 8.0.17 or later.
- **Indexing a list literal or a function result on PostgreSQL** is now parenthesized: `[1, 2, 3][0]` is `(ARRAY[1, 2, 3])[1]` and `name.split(",")[1]` is `(STRING_TO_ARRAY(name, ','))[2]`. Without the parentheses PostgreSQL reports `syntax error at or near "["`. A variable or field is subscripted as before (`tags[1]`).
- **`matches()` on DuckDB** is now `regexp_matches(target, 'pattern')`, with `'i'` as a third argument for `(?i)`. It was `target ~ 'pattern'`, which before DuckDB 2.0 must match the whole string, so `name.matches("a+")` selected only names made entirely of a's; and `~*` does not exist before 2.0.
- **Comprehensions on DuckDB** (`all`, `exists`, `exists_one`, `filter`, `map`) now alias the source `UNNEST(list) AS _t(x)`. Before DuckDB 2.0, `UNNEST(list) AS x` names a table and `x` is a struct holding the element, so `x = 'good'` failed with a conversion error and `x || '_suffix'` gave `{'unnest': a}_suffix`. A JSON array source (`json_each`) keeps `AS x`.
- **A negative duration on DuckDB** is now `INTERVAL (-30) MINUTE`. `INTERVAL -30 MINUTE` is a DuckDB parser error. The count of `interval(n, UNIT)` is parenthesized for the same reason unless it is an unsigned literal, so with `ConvertParameterized` it is now `INTERVAL ($1) MONTH`, which DuckDB parses, where `INTERVAL $1 MONTH` was a syntax error on every version.
- **Nested JSON access on MySQL** (`product.metadata.specs.color`) is now one path, `product.metadata->>'$.specs.color'`. It was `product.metadata->'$.specs'->>'$.color'`, a syntax error (1064): MySQL allows `->` and `->>` only directly after a column. This also applies to a nested JSON array used in a membership test.
- **Nested JSON access on DuckDB** is now parenthesized, `(product.metadata->'specs'->>'color') = 'red'`. DuckDB 2.0.0 reads the unparenthesized form as `metadata->('specs'->>('color' = 'red'))` and fails with a binder error. One level (`metadata->>'brand'`) is unchanged.
- **JSON array membership on DuckDB** (`"electronics" in product.tags`) now compares `json_extract_string(value, '$') = elem` inside `json_each`. `value` is JSON, so `value = 'electronics'` cast the string to JSON and failed with "Malformed JSON".

### Changed
- **Parameter order for MySQL list membership.** Because the element now comes first in `JSON_OVERLAPS(JSON_ARRAY(elem), list)`, `ConvertParameterized` binds the element's parameter before the list's: `"x" in tags.map(t, t + "_s")` gives `["x", "_s"]` where it gave `["_s", "x"]`. Callers that pass `Result.Parameters` as returned are not affected.
- **Conformance suite updated to v0.4.0**: 133 cases, adding JSON access precedence on DuckDB, membership in a JSON list held in a map column, `(?i)` in `matches()`, a regex pattern from a column, `split()`, and list concatenation (now also asserted on MySQL), with two new fixture columns, `people.pattern` and `people.doc` (`map<string,list<string>>`); the runner needed no changes. `conformance/gaps.yaml` gains 14 cases (25 case and dialect pairs) from a run on PostgreSQL 17, MySQL 8.4, SQLite and DuckDB 2.0.1: a JSON access right of `AND`, inside `OR` or right of `=` is not parenthesised on DuckDB, which 2.0 reads correctly and 1.x does not; a JSON list in a map column is read as text; `||` is emitted for list concatenation on MySQL, where it is logical OR; `(?i)` is dropped on MySQL and BigQuery; a pattern from a column is written `~` on every dialect; and `split()` on MySQL ignores the delimiter where it should be refused. None is fixed in this change.
- **Three new optional dialect interfaces**, `dialect.ListIndexOperandParenthesizer` (PostgreSQL), `dialect.UnnestAliasWriter` (DuckDB) and `dialect.JSONPathAccessWriter` (MySQL, DuckDB). `dialect.Dialect` does not change; a dialect that implements none of them writes what it wrote before.

## [4.0.0] - 2026-12-17

**This is a major version: the module path is now `github.com/spandigital/cel2sql/v4`.**

### Migrating from v3
1. Change every import from `github.com/spandigital/cel2sql/v3` to `github.com/spandigital/cel2sql/v4` (including `.../dialect/...`, `.../pg` and the other subpackages), then run `go get github.com/spandigital/cel2sql/v4@v4.0.0` and `go mod tidy`.
2. **`getDayOfWeek()` now numbers Sunday as 0**, as the CEL language definition does. Expressions written for the old numbering select different rows, with no error: a Monday filter written `getDayOfWeek() == 0` must become `== 1`. See "Changed" below.
3. **A dialect implemented outside this module** must add `WriteBoolToInt`, `WriteBoolToString` and `WriteStringLength` to satisfy `dialect.Dialect`.
4. Review the "Fixed" list: several fixes change the SQL text, and the SQL now returns the right answer where it did not before.

### Added
- **Conformance suite runner**: `conformance/` holds a pinned copy of the shared [cel2sql conformance suite](https://github.com/SPANDigital/cel2sql-conformance) and a runner that is part of `go test ./...`. It checks the generated SQL text on all seven dialects, and executes it on PostgreSQL, MySQL, SQLite and DuckDB to compare the rows selected. Known failures are listed in `conformance/gaps.yaml`: an unlisted failure fails the run, and so does a listed case that passes. `make conformance` runs it alone; `make conformance-sync REF=<tag or commit>` updates the pinned copy. See CONTRIBUTING.md.
- **Conformance suite updated** to commit `fea5aee`: 92 cases, 73 of them executed on real engines. The runner now names every `map<K,V>` variable to `WithJSONVariables`, reads an environment's `functions` list, declares the `matches-function` capability, and connects to MySQL as `utf8mb4`. `conformance/gaps.yaml` was regenerated from a run on PostgreSQL 17, MySQL 8.4, SQLite and DuckDB 2.0.1 and now lists 26 cases (30 case and dialect pairs) where the generated SQL differs from the suite; none is fixed in this change.
- **Conformance suite updated to v0.2.0**: 113 cases, adding one case with and one without a time zone for every timestamp accessor and two casts of a boolean column. `conformance/gaps.yaml` gains 11 cases (26 case and dialect pairs) from a run on PostgreSQL 17, MySQL 8.4, SQLite and DuckDB 2.0.1: `getDayOfWeek` numbers Monday as 0 where CEL has Sunday, `getSeconds` keeps the fraction on PostgreSQL, `getMilliseconds` and `getDayOfYear` are wrong or invalid on several dialects, and `string()` of a NULL boolean gives `'false'` on MySQL and SQLite. None is fixed in this change.
- **Conformance suite updated to v0.3.0**: 119 cases, adding four with a timestamp accessor inside arithmetic, which pass on every dialect, and two for `size()` of bytes. `conformance/gaps.yaml` gains 6 cases (7 case and dialect pairs) from a run on PostgreSQL 17, MySQL 8.4, SQLite and DuckDB 2.0.1: `size()` of bytes is `LENGTH`, which DuckDB rejects for a BLOB; a bytes literal is written untyped, so PostgreSQL and DuckDB measure it as text; and Spark `getSeconds` is `EXTRACT(SECOND ...)`, which keeps the fraction, where the suite now expects `second(...)`. None is fixed in this change.
### Fixed
Defects found by the conformance suite. Each changes the SQL text for the dialects named; the other dialects are unchanged.
- **`int()` of a boolean on PostgreSQL** is now `CAST(expr AS INTEGER)`. It was `CAST(expr AS BIGINT)`, which PostgreSQL rejects ("cannot cast type boolean to bigint"). This applies to any boolean argument, not only a literal; every other source type still casts to `BIGINT`.
- **`string()` of a boolean on MySQL and SQLite** is now `CASE WHEN expr THEN 'true' WHEN NOT expr THEN 'false' END`, which is NULL for a NULL boolean as the cast on the other dialects is. A boolean literal, which cannot be NULL, gets the shorter `CASE WHEN TRUE THEN 'true' ELSE 'false' END`. It was `CAST(expr AS CHAR)` / `CAST(expr AS TEXT)`, which give `'1'` and `'0'` because those databases have no boolean type.
- **`size()` of a string on MySQL** is now `CHAR_LENGTH(expr)`. It was `LENGTH(expr)`, which counts bytes on MySQL, so a string with a character outside ASCII was measured too long. `lastIndexOf()` used the same function and is fixed with it. `size()` of a `bytes` value is not affected; see below for DuckDB.
- **Timestamp accessors with a time zone on MySQL** (`getHours("Asia/Tokyo")`, and likewise `getFullYear`, `getMonth`, `getDate`, `getDayOfMonth`, `getDayOfWeek`, `getDayOfYear`, `getMinutes`, `getSeconds`, `getMilliseconds`) now convert with `CONVERT_TZ(expr, '+00:00', zone)`. They wrote `AT TIME ZONE`, which MySQL does not have; `getDayOfWeek` dropped the zone silently. `CONVERT_TZ` takes the column to hold UTC, and needs the server's time zone tables for a zone name.
- **Timestamp accessors with a time zone on SQLite are now rejected** with `ErrUnsupportedDialectFeature`. They used to drop the zone and return the UTC value, a wrong answer with no error. SQLite has no time zone data. Accessors without a zone are unchanged.
- **`ErrUnsupportedDialectFeature` and `dialect.ErrUnsupportedFeature` are now the same error.** The dialects returned the second, so `errors.Is(err, cel2sql.ErrUnsupportedDialectFeature)` missed most unsupported-feature errors. Code that tests for either name keeps working.
- **`getSeconds()` on PostgreSQL** is now `FLOOR(EXTRACT(SECOND FROM expr))`. `EXTRACT(SECOND ...)` keeps the fraction there, so `getSeconds() == 7` did not match a timestamp at 07.123 seconds.
- **`getMilliseconds()`** now returns the milliseconds within the second, 0 to 999, on every dialect. PostgreSQL and DuckDB returned the seconds as well (7123 for 07.123 s) and now write `FLOOR(EXTRACT(MILLISECONDS FROM expr)) % 1000` and `EXTRACT(MILLISECONDS FROM expr) % 1000`. MySQL wrote a unit it does not have and now writes `EXTRACT(MICROSECOND FROM expr) DIV 1000`. SQLite returned the whole seconds and now writes `CAST(substr(strftime('%f', expr), 4) AS INTEGER)`. BigQuery now uses its own unit name, `MILLISECOND`.
- **`getDayOfYear()` on MySQL and BigQuery** now writes `DAYOFYEAR(expr) - 1` and `EXTRACT(DAYOFYEAR FROM expr) - 1`. Both wrote `EXTRACT(DOY ...)`, a unit neither has.
- **A timestamp accessor inside arithmetic** is now put in parentheses when its SQL is more than one term. `2 * created_at.getMonth()` was written `2 * EXTRACT(MONTH FROM created_at) - 1`, which is a different number; it is now `2 * (EXTRACT(MONTH FROM created_at) - 1)`.
- **`size()` of a bytes value on DuckDB** is now `octet_length(expr)`, chosen by the checked CEL type. It was `LENGTH(expr)`, which DuckDB rejects for a BLOB ("No function matches the given name and argument types 'length(BLOB)'"). The other dialects keep `LENGTH(expr)`, which counts bytes for a binary value there.
- **`size()` of a bytes literal on PostgreSQL and DuckDB** now counts bytes. `size(b"\xc3\xab")` was `LENGTH('\xc3ab')`, an untyped string that both read as 6 characters of text; it is now `LENGTH('\xc3ab'::bytea)` on PostgreSQL and `octet_length('\xC3\xAB'::BLOB)` on DuckDB, where every byte is escaped because a string cast to BLOB reads `\xHH` as one byte and any other character as itself. The rule: a bytes literal is typed only where nothing else gives it a type, which is the operand of `size()`; in a comparison with a bytes value it stays untyped (`CAST('test' AS BYTEA) = '\x74657374'` is unchanged). With `ConvertParameterized` it is still a bound `[]byte`; inside `size()` on PostgreSQL the placeholder is now cast, `LENGTH($1::bytea)`, since PostgreSQL resolved `LENGTH($1)` to the text function and measured the bytes as text (or failed on a zero byte). MySQL, SQLite and Spark (`X'...'`) and BigQuery (`b"..."`) literals are binary by themselves and do not change. Three new optional interfaces carry this, `dialect.BytesLengthWriter`, `dialect.TypedBytesLiteralWriter` and `dialect.TypedBytesParamWriter`; `dialect.Dialect` does not change, and a dialect that implements none of them writes what it wrote before.
- **`getSeconds()` on Spark** is now `second(expr)`, or `second(expr AT TIME ZONE zone)` with a zone. It was `EXTRACT(SECOND FROM expr)`, which keeps the fraction of a second on Spark, so `getSeconds() == 7` did not match a timestamp at 7.5 seconds. With parameters the zone is still bound before the compared value.

### Changed
- **BEHAVIOUR CHANGE: `getDayOfWeek()` now numbers Sunday as 0**, as the CEL language definition does: 0 = Sunday, 1 = Monday, … 6 = Saturday. On PostgreSQL, MySQL, DuckDB and OpenSearch it used to number Monday as 0 (… 6 = Sunday). **Who is affected:** any expression that compares `getDayOfWeek()` with a number on those four dialects; SQLite, BigQuery and Spark already numbered Sunday as 0 and do not change. **Example:** for a Friday, `created_at.getDayOfWeek()` was 4 and is now 5; for a Sunday it was 6 and is now 0. A filter for Monday that was `created_at.getDayOfWeek() == 0` must become `== 1`. The SQL changes from `(EXTRACT(DOW FROM x) + 6) % 7` to `EXTRACT(DOW FROM x)` on PostgreSQL and DuckDB, and from `(DAYOFWEEK(x) + 5) % 7` to `DAYOFWEEK(x) - 1` on MySQL and OpenSearch. The same expression evaluated by cel-go already gave the new values, so SQL and CEL now agree.
- **`getMilliseconds()` on Spark is rejected** with `ErrUnsupportedDialectFeature`. It wrote `EXTRACT(MILLISECONDS ...)`, a field Spark's `EXTRACT` does not document; no replacement has been run on Spark yet.
- **`dialect.Dialect` has three new methods**, `WriteBoolToInt`, `WriteBoolToString` and `WriteStringLength`. A dialect implemented outside this module must add them.
- **Test-only dependencies**: `gopkg.in/yaml.v3` and the DuckDB driver `github.com/duckdb/duckdb-go/v2` are imported by the conformance runner's test files. The library itself does not import them, and still needs no cgo.

## [3.11.2] - 2026-12-17
### Changed
- **Dependencies updated**, including `cel.dev/cel-go` 0.32.0 to 0.33.4, `github.com/jackc/pgx/v5` to 5.13.0, `github.com/go-sql-driver/mysql` to 1.11.0 and `modernc.org/sqlite` to 1.61.1.
- **Stricter type checking from cel-go 0.33**: inside a comprehension (`all`, `exists`, `filter`, `map`), the iteration variable is now typed precisely. An expression that compares a double field with an integer literal, such as `employees.all(e, e.salary > 80000)`, no longer compiles. Write the literal as a double: `80000.0`. This is CEL's own type check and happens before cel2sql is called.

### Fixed
- **Documentation**: examples under `docs/` and `examples/` used the reserved word `user` as a variable and did not run; they now use `usr`. Output shown for bare booleans no longer includes `IS TRUE`, which is emitted only for `== true`. The getting started guide compared a double column with an integer literal.
- **CI**: the benchmark job no longer fails on pull requests when it cannot post its alert comment.

## [3.11.1] - 2026-12-15
### Security
- **Backslashes in inline string literals** (MySQL, BigQuery, Spark, OpenSearch SQL): `Convert` escaped quotes but not backslashes. On databases where a backslash is an escape character inside a quoted string, a value ending in `\'` closed the literal early and the rest of the value was read as SQL. String literals, `LIKE` patterns, regular expression patterns and JSON key names are now escaped by each dialect's own rules. `ConvertParameterized` was not affected for bound values; PostgreSQL, SQLite and DuckDB were not affected with default settings. MySQL servers running with `NO_BACKSLASH_ESCAPES`, and Spark sessions with `spark.sql.parser.escapedStringLiterals=true`, are not supported by inline `Convert`; use `ConvertParameterized` there.

- **Go toolchain requirement raised to 1.26.12**, which clears the standard library advisories reported against 1.26.9.
- **Dependencies**: `golang.org/x/net` to 0.64.0 (GO-2026-7051, GO-2026-7052) and `github.com/klauspost/compress` to 1.20.2 (GO-2026-6865).

### Fixed
- **PostgreSQL durations**: `duration("1h")` produced `INTERVAL 1 HOUR`, which PostgreSQL rejects. It now produces `INTERVAL '1 HOUR'`.
- **SQLite duration subtraction**: `ts - duration("1h")` produced the modifier `'-'||'+1 hours'`, which makes `datetime()` return NULL. It now produces `'-1 hours'`.
- **DuckDB `startsWith` and `endsWith`**: the `ESCAPE` clause held two characters, which DuckDB rejects. It now holds one.
- **`LIKE` on BigQuery, and run-time patterns on PostgreSQL, SQLite and DuckDB**: wildcard escapes were written with the wrong number of backslashes for the dialect.
- **Spark quotes**: a quote in a string is written as `\'`, because `''` is read as two literals before Spark 4.1.
- **README**: the quick start used the reserved word `user` as a variable and did not run; several examples showed output the library does not produce.


## [3.11.0] - 2026-10-15
### Added
- **OpenSearch SQL dialect** (`dialect/opensearch`) and type provider
  (`opensearch`). The dialect targets the OpenSearch SQL plugin
  (`POST _plugins/_sql`): MySQL-flavoured syntax with `REGEXP`, `CONCAT()`,
  `LOCATE()`, `DATE_ADD`/`DATE_SUB`, `?` placeholders, dot-path access to
  `object` fields and PartiQL-style `EXISTS (SELECT * FROM p.nested AS v …)`
  for `exists` over `nested` fields. Features the engine cannot express
  (array values, list indexing, `size()` of a list, `split`/`join`, bytes
  literals, `filter`/`map`/`exists_one`/`all`, time-zone extraction) are
  rejected at conversion time. Verified against OpenSearch 3.5 with the
  default (V2) engine. The provider loads index mappings with
  `GET /<index>/_mapping` through `*opensearchapi.Client`
  (`github.com/opensearch-project/opensearch-go/v4`), turning `object`
  properties into nested schemas and `nested` properties into lists of them.
  An integration test runs the generated SQL against a testcontainers
  OpenSearch node.
- `Dialect.WriteBooleanFieldPredicate()` — a new method for a boolean column
  used directly as a predicate (the whole condition, an AND/OR/NOT operand, a
  CASE WHEN condition, a comprehension predicate). Every existing dialect
  writes the column unchanged; OpenSearch writes `col = true`, since its SQL
  plugin silently matches every document for a bare boolean column.
- `Dialect.SupportsSubqueryExpressions()` — a new capability method. Every
  existing dialect returns `true`; the converter now rejects `filter`, `map`,
  `exists_one` and `transformList` comprehensions for dialects that return
  `false` instead of emitting a value-position subquery they cannot run.

### Security
- Go toolchain requirement raised to 1.26.9 and `golang.org/x/net` bumped to
  0.61.0, clearing the GO-2026-6599…6617 stdlib and HTTP/2 advisories.


## [3.10.0] - 2026-09-09
### Fixed
- **Comprehension variables are JSON because of what they range over, not what
  they are called.** `isJSONObjectFieldAccess` decided that field access on a
  comprehension variable should extract from a JSON document whenever the
  variable was named `attr`, `item`, `element`, `obj`, `feature` or `review`.
  Both directions were wrong: a `jsonb[]` column iterated as `row` was treated as
  a composite and produced `row.status`, while an array of a composite type
  iterated as `item` produced `item->>'name'` for a real column. The name even
  leaked outside comprehensions — with a schema declaring `name` as `text`,
  `item.name.size()` rendered as `LENGTH(item->>'name')`.

  A comprehension variable bound to JSON documents is now treated exactly like
  one declared through `WithJSONVariables`, scoped to the comprehension body, so
  the existing JSON path machinery handles it. Nested access benefits in
  particular: `r.metadata.active` over a `jsonb[]` now routes through the path
  builder to `r->'metadata'->>'active'`, where the name-based branch would have
  extracted the first segment as text and then dotted into it.

- **Numeric casts on JSON values no longer depend on the field's name.**
  `isNumericJSONField` carried a list of nineteen field names — `level`, `score`,
  `price`, `rating`, `megapixels`, `vram`, `helpful` and so on — that decided
  whether an extracted JSON value was wrapped in `::numeric`. The cast is already
  driven by the compared type in `visitCall`, which is where v3.7.0 left it when
  it removed the matching heuristic from `visitIdent`; the list was redundant.
  `(item->>'price')::numeric > 10` is unchanged, now because 10 is numeric rather
  than because the field is called `price`.

  With these two gone, no hardcoded column- or variable-name list remains in the
  converter.

- **`has()` now detects JSON columns from the schema instead of a hardcoded name
  list.** `isDirectJSONFieldAccess` and `isJSONColumn` recognised a column as JSON
  only when it was named one of `metadata`, `properties`, `content`, `structure`,
  `taxonomy`, `analytics` or `classification` — names that came from one
  application's schema and were never documented. They were the two survivors of
  the sweep in #62 (#61, #59), which converted every other JSON detection path to
  use `WithSchemas`.

  This produced **invalid SQL** for any JSONB column named something else.
  `getJSONRootAndPath` used the list as its only stopping condition when locating
  the JSON column boundary, so the column name was swallowed into the path and the
  table alias was emitted as the JSON document:

  ```sql
  -- has(record.payload.active), payload declared jsonb via WithSchemas
  -- before: PostgreSQL rejects this — 'record' is the row, not a jsonb value
  jsonb_extract_path_text(record, 'payload', 'active') IS NOT NULL
  -- after
  record.payload ? 'active'
  ```

  Both helpers now use the existing `getTableAndFieldFromSelectChain` +
  `isFieldJSON` lookups, matching `shouldUseJSONPath`. Deep paths are unchanged:
  in `documents.content.metadata.corpus`, `metadata` is still a path segment
  rather than a column, because a boundary requires the operand to be a table
  identifier — the check `isTableReference` used to make by hand, which is now
  redundant and has been removed.

- **`has()` honours `WithJSONVariables`.** A variable declared through that option
  is a JSONB column, so `has(tags.colour)` now produces `tags ? 'colour'` as
  documented in `docs/operators-reference.md`, rather than the JSON arrow form.
  The name-based implementation never consulted `jsonVars` at all.

### Changed
- **BREAKING: field access on a comprehension variable follows the schema.**
  Iterating an array of a composite type now yields column access (`e.name`) and
  iterating a `jsonb`/`jsonb[]` range yields extraction (`e->>'name'`), whichever
  the variable is called. Callers who relied on a variable name to force JSON
  treatment should declare the range as JSON in `WithSchemas`; callers who
  happened to name a plain variable `item` or `obj` get column access, which is
  what the schema already said.

- **BREAKING: `has()` on a JSON column requires the column to be declared.**
  Callers who relied on a column being treated as JSON purely because of its name,
  without passing `WithSchemas` or `WithJSONVariables`, now get the ordinary
  `column IS NOT NULL` form. Declare the column — `WithSchemas` with
  `IsJSON`/`IsJSONB` set, or `WithJSONVariables` for a flat JSONB column — to
  restore the previous SQL. Callers already passing schemas are unaffected, and
  those with JSON columns outside the seven names get correct SQL for the first
  time. This is the same class of change as the v3.7.0 removal of the name-based
  numeric-cast heuristic.

### Added
- **`WithPlaceholderStyle` option** — render `?` for every bind parameter instead
  of the dialect's native placeholder, for callers whose driver or query builder
  rebinds placeholders itself (GORM, `sqlx.Rebind`, squirrel). Those number
  placeholders from their own running count across the whole statement, so a
  fragment that arrives already numbered as `$1, $2` is passed through untouched
  and reaches the database unbound. `PlaceholderDialect` remains the default and
  output is unchanged for every existing caller; the style is orthogonal to the
  dialect and is a no-op for MySQL, SQLite and Spark, whose native placeholder is
  already `?`. `WithParamStartIndex` has no visible effect under
  `PlaceholderQuestion` — the two options serve opposite situations.

  Rewriting `$n` to `?` after conversion is not a safe substitute: `matches()`
  inlines its pattern as a string literal, so `matches('a$1b')` puts a literal
  `$1` in the SQL that such a rewrite would corrupt.

  **Known limitation**: PostgreSQL spells jsonb existence as the `?` operator, so
  `has()` on a JSONB column would emit a `?` that a placeholder-scanning consumer
  cannot distinguish from a bind marker. `ConvertParameterized` returns an error
  in that case rather than SQL that would silently bind wrong. Only PostgreSQL is
  affected; every other dialect writes JSON existence as a function call. Emitting
  `jsonb_exists(...)` under this style would lift the restriction, but the
  operator form is what the planner reliably matches against a GIN index, so that
  is a performance trade rather than a free win.

## [3.9.3] - 2026-09-09
### Changed
- **Dependencies**: 22 grouped minor/patch Go module bumps (#190) —
  `cloud.google.com/go/bigquery` 1.81.0 → 1.83.0,
  `github.com/go-sql-driver/mysql` 1.10.0 → 1.10.1,
  `google.golang.org/api` 0.293.0 → 0.297.0,
  `google.golang.org/grpc` 1.83.1 → 1.83.2 and
  `modernc.org/sqlite` 1.57.0 → 1.58.0 among the direct updates, plus
  `golang.org/x/crypto` 0.55.0 → 0.56.0,
  `github.com/klauspost/compress` 1.19.2 → 1.20.0 and the
  OpenTelemetry 1.45.0 → 1.46.0 set among the indirect ones. The `go`
  directive stays on 1.26.7. No cel2sql API or behavior changes.

## [3.9.2] - 2026-08-28
### Changed
- **Dependencies**: 8 grouped minor/patch Go module bumps (#187), all
  indirect — `cloud.google.com/go/auth` 0.23.1 → 0.23.2,
  `github.com/docker/go-connections` 0.7.0 → 0.8.1,
  `github.com/ebitengine/purego` 0.10.1 → 0.10.2,
  `github.com/moby/moby/client` 0.5.0 → 0.5.1,
  `github.com/shirou/gopsutil/v4` 4.26.6 → 4.26.7,
  `go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp`
  0.69.0 → 0.70.0, `modernc.org/libc` 1.75.3 → 1.75.4 and
  `modernc.org/memory` 1.12.0 → 1.12.1.
- **CI**: `github/codeql-action` 3 → 4 in the security workflow (#188).

  This section was backfilled during the v3.9.3 release: v3.9.2 was tagged
  and published on 2026-08-28 without a CHANGELOG entry.

## [3.9.1] - 2026-08-23
### Changed
- **CI**: retired the scheduled Dependency Update workflow (#176). Its PRs
  were created with the default `GITHUB_TOKEN`, so CI never ran on them,
  and its blanket `go get -u` bumped the `go` directive to unpatched .0
  releases. Dependabot takes over fully: gomod updates now include indirect
  dependencies, grouped weekly for minor/patch bumps (majors stay separate),
  plus weekly grouped GitHub Actions updates.
- **Dependencies**: first grouped dependabot updates — 32 minor/patch Go
  module bumps in one PR (#184), `github.com/google/flatbuffers`
  23.5.26 → 25.12.19 (#185), and 5 GitHub Actions bumps (#183).
- **CI**: the fuzz workflow pins Go as `1.26.x` with `check-latest`; the
  bare `1.26` pin resolved to go1.26.6 under `setup-go@v7`'s
  `GOTOOLCHAIN=local` and refused go.mod's `go 1.26.7` (#183).

## [3.9.0] - 2026-08-22
### Changed
- **cel-go moves to the `cel.dev/cel-go` module path** (#172): cel-go
  v0.32.0 renamed its module, and v0.31.0 was the last release under
  `github.com/google/cel-go`. All imports and docs now use the new path,
  picking up v0.32.0 (JWT/HMAC libraries, timestamp parsing helpers,
  concurrency fixes). No cel2sql API changes — but applications that pass
  `*cel.Ast` values into cel2sql must build them with `cel.dev/cel-go`
  types from the same cel-go version, so this is effectively a
  compile-time migration for consumers too.
- **Go 1.26 toolchain** (#174): the `go` directive moves to 1.26.7 (latest
  1.26 patch, keeping the OSV/govulncheck stdlib scans clean) and all CI
  workflows build with Go 1.26.x. golangci-lint in CI moves v2.6 → v2.12,
  with `goconst` tuned to stop flagging type-name switches, keyword maps,
  and fixture data. Consumers now need a Go 1.26+ toolchain (older `go`
  binaries with toolchain auto-download still work).

## [3.8.10] - 2026-08-22
### Fixed
- **MySQL comprehensions**: `exists` and `all` now generate
  `(SELECT COUNT(*) FROM JSON_TABLE(...)) > 0` / `= 0` instead of
  `EXISTS` / `NOT EXISTS` subqueries. The MySQL 8.x optimizer transforms a
  correlated `EXISTS` into a semijoin and loses the correlation to a
  `JSON_TABLE` source, so the previous SQL executed without error but
  silently matched nothing (works from MySQL 9.x; COUNT comparisons are
  never transformed). Discovered by the new integration test that executes
  generated comprehension SQL against a real MySQL. Adds
  `Dialect.WriteComprehensionExists` / `WriteComprehensionNotExists`;
  MySQL integration tests now run against MySQL 8.4 LTS (8.0 is EOL).

## [3.8.9] - 2026-08-22
### Fixed
- **SQLite/MySQL comprehensions**: a reference to a comprehension's iteration
  variable now names the value rather than the source alias. `json_each` and
  `JSON_TABLE` are table-valued functions, so `approvals.exists(a, a ==
  "alice")` generated `WHERE a = ?` against a row of `key, value, type, …` —
  SQL the converter reported as a success and the database rejected with
  "no such column: a". Dialects write the reference themselves now, through
  the new `Dialect.WriteIterVarRef`.

### Security
- Updated dependencies to fix known vulnerabilities: `google.golang.org/grpc`
  1.81.1 → 1.83.1 (GO-2026-6061), `golang.org/x/text` 0.38.0 → 0.41.0
  (GO-2026-5970), `github.com/google/cel-go` 0.28.1 → 0.31.0
  (GHSA-gcjh-h69q-9w9g), `github.com/moby/go-archive` 0.2.0 → 0.3.3
  (GHSA-hfg8-hc9c-6c3h), plus a Go 1.25.13 toolchain bump for stdlib fixes.

### Changed
- Updated `cloud.google.com/go/bigquery` to 1.81.0, `google.golang.org/api`
  to 0.293.0, `modernc.org/sqlite` to 1.57.0, and transitive dependencies.

## [3.8.8] - 2026-06-29
### Changed
- **Dependencies**
  - `modernc.org/sqlite` 1.52.0 → 1.53.0 (#151)
  - `github.com/testcontainers/testcontainers-go` 0.42.0 → 0.43.0 (#149)
  - `github.com/testcontainers/testcontainers-go/modules/postgres` 0.42.0 → 0.43.0 (#150)
  - `github.com/testcontainers/testcontainers-go/modules/mysql` 0.42.0 → 0.43.0 (#148)
  - `github.com/testcontainers/testcontainers-go/modules/gcloud` 0.42.0 → 0.43.0 (#152)

### Fixed
- **CI**
  - Grant the Dependency Update workflow `contents: write` so it can push the
    `update-dependencies` branch (was failing with a 403 push permission error) (#153).
  - Raise the scheduled Fuzzing job `timeout-minutes` to 45 so the three 10-minute
    fuzz functions finish before the job times out (#153).

## [3.8.7] - 2026-06-18
### Changed
- **Dependencies**
  - `google.golang.org/api` 0.284.0 → 0.285.0 (#146)

## [3.8.6] - 2026-06-15
### Changed
- **Dependencies**
  - `google.golang.org/api` 0.283.0 → 0.284.0 (#142)

## [3.8.5] - 2026-06-14
### Fixed
- **JSON array membership (`in`) now generates a correct boolean predicate on
  every dialect.** Each dialect now owns the full predicate, emitting both the
  element and the array expression, instead of relying on the caller to prepend
  `elem = `. This resolves semantically wrong SQL on several dialects:
  - **MySQL**: switched from `JSON_CONTAINS(arr, CAST(? AS JSON))` (which
    emitted a stray `?` and ignored the element) to
    `JSON_OVERLAPS(JSON_ARRAY(elem), arr)`.
  - **SQLite/DuckDB**: switched from a bare `(SELECT value FROM json_each(arr))`
    scalar subquery to `EXISTS (SELECT 1 FROM json_each(arr) WHERE value = elem)`.
  - **BigQuery**: switched from the invalid `= UNNEST(...)` form to
    `elem IN UNNEST(JSON_VALUE_ARRAY(arr))`.
  - **PostgreSQL**: unchanged semantics (`elem = ANY(ARRAY(SELECT jsonFunc(arr)))`).
  - **Spark**: `array_contains(from_json(arr, 'ARRAY<STRING>'), elem)`.

  Ported from cel2sql4j ([SPANDigital/cel2sql4j@1835215](https://github.com/SPANDigital/cel2sql4j/commit/1835215bb1244b3b15c82315f264354566cfa499)).

## [3.8.4] - 2026-06-08
### Changed
- **Dependencies**
  - `google.golang.org/api` 0.279.0 → 0.283.0 (#140)
  - `google.golang.org/grpc` 1.81.0 → 1.81.1 (#139)
  - `github.com/jackc/pgx/v5` 5.9.2 → 5.10.0 (#138)

## [3.8.3] - 2026-06-08
### Security
- **Cleared a wave of Go security advisories** (#136) flagged by the OSV
  Security Scan and govulncheck. Bumped the `go` directive 1.25.9 → 1.25.11
  (stdlib GO-2026-4918/-4971/-4976/-4977/-4980/-4981/-4982/-4986 and the
  newer -5037/-5038/-5039) and pinned indirect dependencies to their fixed
  versions:
  - `golang.org/x/crypto` 0.50.0 → 0.52.0 (GO-2026-5005/-5006/-5013..-5021/-5023/-5033)
  - `golang.org/x/net` 0.53.0 → 0.55.0 (GO-2026-5025..-5030)
  - `golang.org/x/sys` 0.43.0 → 0.45.0 (GO-2026-5024)

### Changed
- **Dependencies**
  - `modernc.org/sqlite` 1.50.0 → 1.52.0 (#133)
  - `github.com/google/cel-go` 0.28.0 → 0.28.1 (#135)
  - `google.golang.org/api` 0.277.0 → 0.279.0 (#134)
  - `cloud.google.com/go/bigquery` 1.76.0 → 1.77.0 (#131)
  - `google.golang.org/grpc` 1.80.0 → 1.81.0 (#130)

## [3.8.2] - 2026-05-01
### Changed
- **Dependencies**
  - `google.golang.org/api` 0.276.0 → 0.277.0 (#128)
  - `github.com/go-sql-driver/mysql` 1.9.3 → 1.10.0 (#127)

## [3.8.1] - 2026-04-27
### Changed
- **Dependencies**
  - `github.com/google/cel-go` 0.27.0 → 0.28.0 (#125)
  - `modernc.org/sqlite` 1.46.1 → 1.50.0 (#124)
  - `cloud.google.com/go/bigquery` 1.74.0 → 1.76.0 (#123)
  - `github.com/lib/pq` 1.11.2 → 1.12.3 (#122)

## [3.8.0] - 2026-04-27
### Added
- **Apache Spark SQL dialect** (#117) — sixth supported dialect, alongside
  PostgreSQL, MySQL, SQLite, DuckDB, and BigQuery. Includes the full
  `dialect.Dialect` implementation (RLIKE regex, `get_json_object` for JSON,
  `array(...)` literals, 0-indexed array access, `EXPLODE`/`collect_list`
  for comprehensions), plus a `*sql.DB`-based type provider that introspects
  schemas via `DESCRIBE TABLE` (works with any database/sql driver such as
  gohive). Index analysis is intentionally disabled in v1 because Spark
  indexing is storage-layer-specific (Delta Z-order vs Iceberg sort vs
  plain Parquet).

### Documentation
- **Claude Code skills under `.claude/skills/`** (#118, #120):
  - `skill-authoring` — codifies authoring discipline for agent skills
    (progressive disclosure, ≤500-line SKILL.md, scripts over prose).
    Transferred from SPANDigital/ai#16.
  - `add-sql-dialect` — captures the ~25-file procedure of adding a new
    dialect, including a method-divergence matrix across the 6 dialects,
    a testcase-coverage check script, and a build-tagged template that
    generates expected SQL for every shared test case.
  - `add-cel-feature` — covers wiring a new CEL operator/function/macro
    across all dialects, with a converter file map and a
    dialect-method-checklist.
  - `release-cel2sql` — the release flow itself, including a
    `prepare_release.py` script that splits `[Unreleased]` into a dated
    versioned section and prints the branch/commit/tag commands.

## [3.7.1] - 2026-04-27

### Fixed
- **Spurious `##[error]` annotations on green CI runs** (#115) — `t.Log` output in
  `TestEscapeJSONFieldNameFunction` matched the Go problem matcher's
  `<file>:<line>:<col>` pattern and produced false error annotations
  (most visibly on the v3.7.0 Release run). Replaced the colon after each
  filename with an em-dash; behavior unchanged.

### Changed
- **Dependencies**
  - `google.golang.org/api` 0.269.0 → 0.276.0 (#112)
  - `google.golang.org/grpc` 1.79.3 → 1.80.0 (#108)

## [3.7.0] - 2026-04-27

### Added
- **WithJSONVariables option** (#113) — declare CEL variable names that map to flat
  JSONB columns so `context.host == "x"` produces `context->>'host' = 'x'` without a
  parent table struct. Both dot notation (`tags.color`) and bracket notation
  (`tags["color"]`) are supported, including arbitrarily nested paths
  (`tags.corpus.section` → `tags->'corpus'->>'section'`). Backported from
  observeinc/cel2sql fork with extensions.
- **WithColumnAliases option** (#113) — map CEL variable names to different SQL column
  names (e.g., `name` → `usr_name`). Combines with `WithJSONVariables` for aliased
  JSONB columns (`tbl_tags->>'color'`). Alias values are validated via the dialect's
  field-name validator. Backported from observeinc/cel2sql fork.
- **WithParamStartIndex option** (#113) — for `ConvertParameterized`, set the first
  placeholder index (e.g., `WithParamStartIndex(5)` produces `$5, $6, ...`). Useful
  when embedding the CEL fragment in a larger parameterized query. Values less than 1
  clamp to 1. Backported from observeinc/cel2sql fork PR #2.

### Changed
- **BREAKING: Removed name-based numeric-cast heuristic in `visitIdent`** (#113) —
  identifiers named `score`, `value`, `num`, `amount`, `count`, or `level` are no
  longer auto-cast to `::numeric`. The heuristic was a footgun that incorrectly cast
  plain (non-JSON) variables that happened to share these names. Numeric casting is
  now driven solely by JSON text-extraction context (handled in `visitCall`). Callers
  that relied on the implicit cast should add an explicit cast in CEL or use the
  JSON comprehension paths. Backported from observeinc/cel2sql fork PR #1.
- **Dependencies (security)** (#114, #107)
  - `testcontainers-go` 0.40.0 → 0.42.0; switches from the legacy
    `github.com/docker/docker` SDK to `github.com/moby/moby/client`, removing the
    SDK from the dependency graph and clearing the unfixed GO-2026-4887 (Moby AuthZ
    bypass) and GO-2026-4883 (HTTP request smuggling) advisories.
  - Go directive 1.25.7 → 1.25.9 (clears GO-2026-4601, 4602, 4865, 4869, 4870,
    4946, 4947 in the stdlib).
  - `jackc/pgx/v5` 5.8.0 → 5.9.2 (clears GHSA-j88v-2chj-qfwx).
  - `golang.org/x/net` 0.50.0 → 0.53.0 (clears GO-2026-4559).
  - `filippo.io/edwards25519` 1.1.0 → 1.1.1.

## [3.6.0] - 2026-02-25

### Added
- **Multi-Dialect SQL Support** (#104)
  - Introduced `Dialect` interface for pluggable SQL generation (`dialect/dialect.go`)
  - PostgreSQL dialect extracted from converter into `dialect/postgres/` (zero behavior change)
  - MySQL dialect implementation (`dialect/mysql/`)
  - SQLite dialect implementation (`dialect/sqlite/`)
  - DuckDB dialect implementation (`dialect/duckdb/`)
  - BigQuery dialect implementation (`dialect/bigquery/`)
  - `WithDialect()` option for `Convert()` and `ConvertParameterized()` (defaults to PostgreSQL)
  - Per-dialect type providers: `mysql/provider.go`, `sqlite/provider.go`, `duckdb/provider.go`, `bigquery/provider.go`
  - Dialect-agnostic schema types in `schema/` package
  - Shared test case infrastructure (`testcases/`, `testutil/`) with per-dialect expected SQL
  - Dialect registry for name-based lookup (`dialect.Register()`, `dialect.Get()`)

## [3.5.0] - 2026-01-08

### Changed
- **Go 1.25.5 Requirement** (#96)
  - Upgraded minimum Go version from 1.24 to 1.25.5
  - Fixed 21 security vulnerabilities in Go standard library:
    * 16 stdlib vulnerabilities
    * 3 golang.org/x/crypto vulnerabilities
    * 2 uncalled vulnerabilities
  - Updated all CI workflows to use Go 1.25.x
  - Removed Go 1.24.x from test matrix
  - Upgraded golangci-lint to v2.6 for Go 1.25 compatibility

- **Dependency Updates**
  - golang.org/x/crypto: v0.45.0 → v0.46.0 (#97)
  - github.com/docker/docker: v28.5.1 → v28.5.2 (#97)
  - github.com/jackc/pgx/v5: v5.7.5 → v5.8.0 (#95)
  - github.com/testcontainers/testcontainers-go/modules/postgres: v0.38.0 → v0.40.0 (#94)
  - golang.org/x/sync: v0.18.0 → v0.19.0
  - golang.org/x/sys: v0.38.0 → v0.39.0
  - golang.org/x/text: v0.31.0 → v0.32.0
  - golang.org/x/term: v0.37.0 → v0.38.0

### Fixed
- Fixed perfsprint linting errors by replacing string concatenation with strings.Builder (#96)

### Added
- **Test Coverage Improvements** (#92)
  - Added comprehensive test coverage for priority functions
  - Enhanced test suite for existing functionality

## [3.4.0] - 2025-10-31

### Added
- **Multi-Dimensional Array Support** (fixes #49)
  - Added `Dimensions` field to `pg.FieldSchema` to store array dimensionality (1D, 2D, 3D, 4D+)
  - Implemented `detectArrayDimensions()` to automatically detect dimensions from PostgreSQL type strings
    * Supports bracket notation: `integer[]` (1D), `integer[][]` (2D), `integer[][][]` (3D)
    * Supports underscore notation: `_int4` (1D), `_int4[]` (2D), `_int4[][]` (3D)
    * Correctly combines both notations (e.g., `_int4[]` = 2D array)
  - Updated `LoadTableSchema()` to query `udt_name` column and detect dimensions automatically
  - Modified `getArrayDimension()` to use CEL typeMap for accurate type resolution
  - Enhanced ARRAY_LENGTH SQL generation to use detected dimensions: `ARRAY_LENGTH(field, N)`
  - Full backward compatibility: defaults to dimension 1 when no schema provided
  - Comprehensive test coverage: 22 unit tests + integration tests for 1D-4D arrays
  - Example: `size(matrix)` where `matrix integer[][]` → `COALESCE(ARRAY_LENGTH(matrix, 2), 0)`

- **CEL String Extension Functions: split(), join(), format()** (fixes #87)
  - Implemented `split(delimiter [, limit])` → `STRING_TO_ARRAY()` with full limit support
    * Basic splitting: `"a,b,c".split(",")` → `STRING_TO_ARRAY('a,b,c', ',')`
    * With limit: `"a,b,c".split(",", 2)` → `(STRING_TO_ARRAY('a,b,c', ','))[1:2]`
    * Limit=0: Returns empty array `ARRAY[]::text[]`
    * Limit=1: Returns original string in array (no split)
    * Limit=-1: Unlimited splits (default)
  - Implemented `join([delimiter])` → `ARRAY_TO_STRING()`
    * Basic joining: `["a", "b"].join(",")` → `ARRAY_TO_STRING(ARRAY['a', 'b'], ',', '')`
    * No delimiter: `["a", "b"].join()` → Uses empty string delimiter
    * Null handling: Replaces nulls with empty strings
  - Implemented `format(args)` → `FORMAT()` with specifier support
    * Supported specifiers: `%s` (string), `%d` (decimal), `%f` (float)
    * Unsupported specifiers return clear errors (`%b`, `%x`, etc.)
    * Format string must be constant (max 1000 chars)
    * Arguments must be constant list
    * Argument count validation
  - All functions work in comprehensions (exists, all, filter, map)
  - Security validations: null byte checks, format string limits, specifier whitelisting
  - Comprehensive test suite with 100+ test cases
  - Performance benchmarks added
  - Working example in `examples/string_extensions/`
  - Note: `quote()` not implemented (not part of CEL `ext.Strings()` standard extension)

### Fixed
- **Comprehension Pattern Matching Validation** (fixes #44)
  - Strengthened `analyzeComprehensionPattern()` with result expression validation for all comprehension types
  - Added validation that result expressions match expected patterns (identity, append, count, etc.)
  - Enhanced `isConditionalCountStep()` to validate exact accumulator increment structure (accu + 1)
  - Prevents potential misidentification of custom hand-written accumulator expressions
  - Added comprehensive edge case tests in `comprehensions_edge_cases_test.go` (22 test cases)
  - Covers pattern detection order, complex nested expressions, empty lists, chained operations

## [3.3.0] - 2025-10-31

### Fixed
- **LIKE Pattern Escaping** (fixes #40, #43, #84)
  - Fixed LIKE pattern escaping to use ESCAPE E'\\' syntax for proper backslash handling
  - Updated startsWith() and endsWith() to properly escape special LIKE characters (%, _, \)
  - Prevents SQL syntax errors from patterns containing backslashes

- **JSON Comprehensions** (fixes #48, #84)
  - Fixed comprehensions over JSON arrays to properly use jsonb_array_elements()
  - Corrects SQL generation for expressions like `data.items.all(i, i.quantity > 0)`
  - Ensures JSON array comprehensions work correctly with PostgreSQL

- **String Functions Panic** (fixes #85, #86)
  - Fixed panic: index out of range when using CEL string extension functions as methods
  - Added defensive checks in callCasting, visitCallIndex, visitCallMapIndex, visitCallListIndex, visitCallUnary
  - All string functions now properly handle both method calls (target) and function calls (args)

### Added
- **CEL String Extension Functions** (#86)
  - Implemented 10 CEL string extension functions with PostgreSQL SQL conversion:
    * `lowerAscii()` → `LOWER()`
    * `upperAscii()` → `UPPER()`
    * `trim()` → `TRIM()`
    * `charAt(index)` → `SUBSTRING(str, index+1, 1)`
    * `indexOf(search, [offset])` → `POSITION()` with -1 for not found
    * `lastIndexOf(search)` → Uses `REVERSE()` logic
    * `substring(start, [end])` → `SUBSTRING()` with proper index conversion
    * `replace(old, new, [limit])` → `REPLACE()` (limit=-1 only)
    * `reverse()` → `REVERSE()`
  - Clear error messages for unsupported functions (split, join, format, quote)
  - Comprehensive test coverage in string_functions_test.go

## [3.2.0] - 2025-10-31

### Fixed
- **Standardized Error Message Format** (fixes #38, #83)
  - Added 16 exported sentinel errors (`ErrUnsupportedExpression`, `ErrInvalidFieldName`, etc.) to enable `errors.Is()` checking
  - Improved error wrapping with consistent `fmt.Errorf()` and `%w` patterns across ~60 error sites
  - Enhanced error messages with operation context for better debugging
  - Maintained security-conscious error handling (no credential exposure in pg package)
  - Benefits: Better debugging, programmatic error handling, improved maintainability

- **Byte Array Length Validation** (fixes #36, #82)
  - Added maximum byte array length limit of 10,000 bytes to prevent resource exhaustion (CWE-400)
  - Protection applies to non-parameterized mode (hex encoding causes 4x expansion)
  - Parameterized mode bypasses limit (bytes passed directly to database driver)
  - Clear error messages guide users when limits are exceeded

### Added
- **Comprehensive Performance Benchmarks in CI/CD** (fixes #52)
  - Automated benchmark tracking with historical data storage on GitHub Pages
  - Visual performance charts at https://spandigital.github.io/cel2sql/dev/bench/
  - PR comments when performance changes exceed 150%
  - Benchmarks cover all major features: operators, comprehensions, JSON, regex, timestamps

## [3.1.0] - 2025-10-30

### Added
- **Query Analysis and Index Recommendations** (fixes #50, #81)
  - New `AnalyzeQuery()` function to analyze CEL expressions and recommend database indexes
  - Automatic detection of B-tree, GIN, and GIN with pg_trgm index opportunities
  - Support for JSON path operations, array operations, and regex pattern matching
  - Complete working example in `examples/index_analysis/`
  - Benefits: Discover missing indexes, optimize query performance, improve production monitoring

### Documentation
- **Regex Conversion Limitations** (fixes #46, #80)
  - Added detailed documentation of automatic RE2 to POSIX regex conversions
  - Listed unsupported RE2 features that will return errors (lookahead, lookbehind, named groups)
  - Added examples of supported character class conversions (`\d`, `\w`, `\s`, `\b`)
  - Clarified case-insensitive flag handling with `~*` operator

## [3.0.0] - 2025-10-30

### Breaking Changes
- **Schema API Redesign for O(1) Performance** (fixes #28)
  - Changed `pg.Schema` from type alias `[]FieldSchema` to a struct with internal indexing
  - Schema field lookups now O(1) constant time instead of O(n) linear search
  - **Migration Guide**:
    - Old: `schema := pg.Schema{{Name: "field", Type: "text"}}`
    - New: `schema := pg.NewSchema([]pg.FieldSchema{{Name: "field", Type: "text"}})`
    - Use `schema.Fields()` to iterate fields
    - Use `schema.FindField(name)` for O(1) lookups
  - Benchmarks show constant 241ns lookup time regardless of schema size (10, 100, or 1000 fields)
  - All examples, tests, and documentation updated

### Performance
- **10-100x faster schema lookups** for large schemas
  - 10 fields: ~same performance
  - 100 fields: ~10x faster
  - 1000 fields: ~100x faster
  - Critical for applications with complex database schemas

### Security
- **Nested Comprehension Depth Limits**: Added protection against resource exhaustion from deeply nested comprehensions (fixes #35)
  - Implemented maximum nesting depth of 3 for CEL comprehensions (all, exists, exists_one, filter, map)
  - Prevents DoS attacks through expensive nested UNNEST/subquery operations (CWE-400)
  - Clear error messages guide users to restructure overly complex queries
  - Example protected pattern: `list1.map(x, list2.filter(y, list3.exists(z, z > y)))` now limited to depth 3

## [2.10.0] - 2025-10-10

### Added
- **Comprehensive Fuzzing Infrastructure**: Go native fuzzing for security and reliability testing
  - Three specialized fuzz tests: `FuzzConvert`, `FuzzEscapeLikePattern`, `FuzzConvertRE2ToPOSIX`
  - Fuzzing dictionary with 100+ tokens (CEL operators, SQL injection vectors, regex patterns, Unicode)
  - CI/CD integration: 60s on PRs, 10-minute weekly runs, manual trigger support
  - Automatic crash artifact preservation and regression testing
  - Successfully discovered 3 security vulnerabilities within minutes of initial runs

### Fixed
- **Critical Security Fixes**: Null byte handling vulnerabilities discovered by fuzzing
  - Fixed null bytes in string literals causing SQL corruption (#14)
  - Fixed null bytes in LIKE patterns for `startsWith()` and `endsWith()` functions (#16)
  - Fixed null bytes in regex patterns for `matches()` function (#18)
  - All three fixes prevent null bytes (`\x00`) from reaching PostgreSQL queries
- **Panic to Error**: Replaced panic with proper error handling in timestamp operation validation

### Documentation
- Completely rewrote README.md for better first-time user experience
- Added beginner-friendly examples and clear getting started guide
- Improved API documentation with real-world use cases

### Security
This release includes critical security fixes that prevent SQL corruption from null byte injection. All users are strongly encouraged to upgrade.

## [2.9.0] - 2025-10-09

### Fixed
- **PostgreSQL 17 Compatibility**: Comprehensive fix for all PostgreSQL 17 incompatible functions
  - Fixed ternary operator (`? :`) to generate `CASE WHEN ... THEN ... ELSE ... END` instead of `IF()`
  - Fixed Unix timestamp conversion to use `EXTRACT(EPOCH FROM ...)::bigint` instead of `UNIX_SECONDS()`
  - Fixed type casting to use correct PostgreSQL type names:
    - `BOOL` → `BOOLEAN`
    - `BYTES` → `BYTEA`
    - `INT64` → `BIGINT`
    - `FLOAT64` → `DOUBLE PRECISION`
    - `STRING` → `TEXT`
  - Fixed date part extraction to use correct PostgreSQL field names:
    - `DAYOFYEAR` → `DOY`
    - `DAYOFWEEK` → `DOW`
    - `MILLISECOND` → `MILLISECONDS`
  - Fixed struct construction to use `ROW()` instead of `STRUCT()`
  - Fixed timezone conversion to use `AT TIME ZONE` operator for 2-argument `timestamp()` calls

### Added
- **PostgreSQL 17 Integration Tests**: Comprehensive test suite validating all fixes against real PostgreSQL 17 database
  - 12 integration tests covering CASE WHEN, type casting, EXTRACT operations, and complex combinations
  - All tests validate both SQL generation correctness and actual query execution results
  - Updated all test containers from PostgreSQL 15 to PostgreSQL 17

### Technical Details
- All generated SQL now validated against PostgreSQL 17 for correctness
- Maintains backward compatibility with existing CEL expressions
- All 100+ unit tests and integration tests pass with PostgreSQL 17

### Examples
```cel
// Ternary operator (conditional)
age > 30 ? "senior" : "junior"                     // → CASE WHEN age > 30 THEN 'senior' ELSE 'junior' END

// Unix timestamp conversion
int(created_at)                                    // → EXTRACT(EPOCH FROM created_at)::bigint

// Type casting
bool(age > 30)                                     // → CAST(age > 30 AS BOOLEAN)
int(score)                                         // → CAST(score AS BIGINT)
string(age)                                        // → CAST(age AS TEXT)

// Date part extraction
created_at.getDayOfYear()                          // → EXTRACT(DOY FROM created_at) - 1
created_at.getDayOfWeek()                          // → EXTRACT(DOW FROM created_at) - 1

// Timezone conversion (2-arg timestamp)
timestamp(created_at, "America/New_York")          // → created_at AT TIME ZONE 'America/New_York'
```

## [2.8.1] - 2025-10-09

### Fixed
- **String Functions**: Fixed `startsWith()` and `endsWith()` functions to generate valid PostgreSQL SQL
  - Previously generated non-existent `STARTS_WITH()` and `ENDS_WITH()` functions
  - Now correctly converts to PostgreSQL `LIKE` patterns:
    - `string.startsWith("prefix")` → `string LIKE 'prefix%'`
    - `string.endsWith("suffix")` → `string LIKE '%suffix'`
  - Added proper escaping for LIKE special characters (`%`, `_`, `\`)
  - Updated all test cases to reflect correct PostgreSQL syntax

### Examples
```cel
// String function fixes
name.startsWith("John")                             // → name LIKE 'John%'
path.endsWith("/module1")                          // → path LIKE '%/module1'
dcType == "Article" && isPartOf.endsWith("/docs") // → dcType = 'Article' AND isPartOf LIKE '%/docs'
```

## [2.8.0] - 2025-07-19

### Added
- **Regex Pattern Matching**: Comprehensive support for CEL `matches()` function with automatic RE2 to POSIX conversion
  - Support for both `string.matches(pattern)` and `matches(string, pattern)` syntax
  - Automatic conversion of RE2 regex patterns to PostgreSQL POSIX ERE format
  - Character class conversions: `\d` → `[[:digit:]]`, `\w` → `[[:alnum:]_]`, `\s` → `[[:space:]]`
  - Word boundary conversion: `\b` → `\y` (PostgreSQL extension)
  - Comprehensive test coverage with 6 unit tests and 7 PostgreSQL integration tests
- **JSON/JSONB Field Existence**: Enhanced `has()` macro support for JSON/JSONB field existence checks
  - Direct field access: `has(table.json_column.field)` using `?` operator for JSONB
  - Nested path existence: `has(table.json_column.nested.field)` using `jsonb_extract_path_text()`
  - Mixed JSON/JSONB support with appropriate operator selection
  - Comprehensive validation with real PostgreSQL database tests

### Examples
```cel
// Regex pattern matching
user.email.matches(".*@example\\.com")          // → user.email ~ '.*@example\.com'
user.code.matches("^[A-Z]{3}\\d{3}$")          // → user.code ~ '^[A-Z]{3}[[:digit:]]{3}$'
user.phone.matches("^\\d{3}-\\d{4}$")          // → user.phone ~ '^[[:digit:]]{3}-[[:digit:]]{4}$'
matches(user.description, "\\btest\\b")         // → user.description ~ '\ytest\y'

// JSON field existence checks
has(metadata.corpus)                            // → metadata ? 'corpus'
has(metadata.corpus.section)                   // → jsonb_extract_path_text(metadata, 'corpus', 'section') IS NOT NULL
has(properties.visibility)                     // → properties->'visibility' IS NOT NULL
```

### Fixed
- **Code Quality**: Resolved all golangci-lint issues for improved code maintainability
  - Simplified conditional logic (replaced else-if patterns)
  - Optimized error handling (use `errors.New` where appropriate)
  - Cleaned unused parameters and improved code flow

### Technical Details
- Uses PostgreSQL's `~` operator for regex pattern matching with POSIX ERE syntax
- Automatic RE2 to POSIX pattern conversion for common regex features
- Enhanced JSON path handling for both JSON and JSONB data types
- All existing functionality remains unchanged and fully backward compatible
- Comprehensive test coverage including real PostgreSQL database validation

## [2.7.2] - 2025-07-19

### BREAKING CHANGES
- **Module Path Update**: Updated module path to `github.com/spandigital/cel2sql/v3` for Go module versioning compliance
- **Import Changes Required**: All users must update their imports to include the `/v2` suffix

### Fixed
- **Go Module Compliance**: Fixed "module contains a go.mod file, so module path must match major version" error
- **Module Versioning**: Proper Go module versioning for v2+ releases according to Go module standards

### Migration Required
Users must update their import statements:

```go
// OLD (v2.7.1 and earlier)
import "github.com/spandigital/cel2sql"
import "github.com/spandigital/cel2sql/pg"
import "github.com/spandigital/cel2sql/sqltypes"

// NEW (v2.7.2 and later)
import "github.com/spandigital/cel2sql/v3"
import "github.com/spandigital/cel2sql/v3/pg"
import "github.com/spandigital/cel2sql/v3/sqltypes"
```

### Technical Details
- Updated `go.mod` module path to include `/v2` suffix
- Updated all internal package imports throughout codebase
- Updated documentation and examples to reflect new import paths
- All functionality remains unchanged - only import paths have changed
- Maintains full backward compatibility at API level

### Note
This change is required for proper Go module versioning compliance. Go modules v2+ must include the major version in the module path when the module contains a go.mod file.

## [2.7.1] - 2025-07-19

### Dependencies
- **Updated Dependencies**: Upgraded core dependencies for security and compatibility
  - Bumped `github.com/google/cel-go` from v0.25.0 to v0.26.0 for improved CEL expression handling
  - Bumped `github.com/testcontainers/testcontainers-go/modules/postgres` to v0.38.0 for enhanced PostgreSQL testing support
- **Improved Compatibility**: All dependency updates maintain backward compatibility
- **Security**: Updated dependencies include latest security patches and improvements

### Technical Details
- No breaking changes - fully backward compatible
- All existing APIs and functionality remain unchanged
- Enhanced performance and reliability from dependency updates
- Maintained 100% test coverage with all tests passing

## [2.7.0] - 2025-01-20

### Added
- 🚀 **Comprehensive JSON/JSONB Nested Path Support**: Full support for deep nested JSON path expressions in PostgreSQL
- **Advanced JSON Path Generation**: Automatic conversion of CEL expressions like `table.metadata.corpus.section` to PostgreSQL JSON paths `table.metadata->'corpus'->>'section'`
- **Intelligent JSON Operator Selection**: Automatic selection between `->` (JSON navigation) and `->>` (text extraction) operators
- **Automatic Type Casting**: Smart detection and casting for numeric comparisons (e.g., `(version.major)::numeric > 1`)
- **Complex Nested Structure Support**: Support for 4+ levels of JSON nesting with proper path generation
- **JSON Array Membership**: Enhanced support for array membership operations with `jsonb_array_elements_text()`
- **Mixed JSON/JSONB Support**: Seamless handling of both JSON and JSONB column types in the same query

### Enhanced
- **JSON Field Detection**: Improved detection of JSON/JSONB fields in table schemas for automatic path generation
- **Nested Path Building**: Recursive path building with proper PostgreSQL JSON operator precedence
- **Test Coverage**: Added comprehensive test suite with 15+ JSON/JSONB nested path test cases
- **Error Handling**: Better error messages for invalid JSON path expressions

### Technical Details
- Enhanced `json.go` with `shouldUseJSONPath()`, `hasJSONFieldInChain()`, and `buildJSONPath()` functions
- Updated `cel2sql.go` with automatic numeric casting detection for JSON text extractions
- Added comprehensive PostgreSQL test data with complex nested JSON/JSONB structures
- Improved type checking and validation for nested JSON field access
- Added utilities for JSON field type detection and path validation

### Testing
- Added `create_json_nested_path_test_data.sql` with comprehensive test scenarios
- Created `TestJSONNestedPathExpressions` with 15 test cases covering various nesting patterns
- Enhanced testcontainer integration for PostgreSQL JSON/JSONB testing
- Verified compatibility with PostgreSQL 15+ JSON features

## [2.6.1] - 2025-07-14

### Improved
- **Code Architecture**: Refactored large `cel2sql.go` file into logical, maintainable modules for better code organization
- **Modular Design**: Created dedicated modules for specific concerns:
  - `json.go` - JSON/JSONB handling functions and constants (268 lines)
  - `operators.go` - Operator mappings (26 lines)  
  - `timestamps.go` - Timestamp and duration handling (207 lines)
  - `utils.go` - Utility and type-checking functions (107 lines)
- **Maintainability**: Reduced main `cel2sql.go` from ~1,700 lines to 1,094 lines with focused responsibilities
- **Developer Experience**: Improved code navigation and readability for better maintenance
- **Testing**: Maintained 100% backward compatibility with all existing tests passing
- **Code Quality**: Clean linting with 0 issues and 60.5% code coverage maintained

### Technical Details
- Extracted JSON/JSONB-related functionality to dedicated module
- Separated operator mappings for cleaner organization
- Isolated timestamp/duration logic for better maintainability
- Centralized utility functions for code reuse
- Preserved all existing functionality with zero breaking changes
- Enhanced code modularity while maintaining API compatibility

## [2.6.0] - 2025-07-14

### Added
- 🔥 **JSON/JSONB Comprehensions Support**: Full support for CEL comprehensions on JSON/JSONB arrays
- **Advanced JSON Array Operations**: Support for `exists()`, `all()`, `exists_one()` on JSON/JSONB arrays
- **Numeric JSON Field Casting**: Automatic casting of numeric JSON fields (e.g., `(score)::numeric`)
- **Nested JSON Array Access**: Support for comprehensions on nested JSON arrays (e.g., `settings.permissions`)
- **JSON Type Safety**: Null and type checks for JSON/JSONB comprehensions using `jsonb_typeof()`
- **Mixed JSON/JSONB Support**: Proper handling of both JSON and JSONB column types
- **Complex JSON Queries**: Support for complex expressions combining multiple comprehensions

### Enhanced
- **JSON Array Function Selection**: Intelligent selection between `jsonb_array_elements_text` and `json_array_elements_text`
- **JSON Path Operations**: Enhanced nested JSON access with proper `->` and `->>` operators
- **Comprehension Type Detection**: Improved detection of JSON vs regular array comprehensions
- **SQL Generation**: Optimized SQL generation for JSON/JSONB array operations
- **Error Handling**: Better error messages for JSON/JSONB comprehension issues

### Technical Details
- Added `isJSONArrayField()` function to detect JSON/JSONB array fields
- Added `getJSONArrayFunction()` to select appropriate PostgreSQL JSON array functions
- Added `isNestedJSONAccess()` for handling nested JSON field access
- Added `needsNumericCasting()` for automatic numeric casting in JSON comprehensions
- Enhanced `visitAllComprehension()`, `visitExistsComprehension()`, `visitExistsOneComprehension()` with JSON support
- Added comprehensive test suite with real PostgreSQL JSON/JSONB data
- Fixed TODO comment: "Comprehensions are now supported (all, exists, exists_one, filter, map)"

### Examples
```sql
-- CEL: json_users.tags.exists(tag, tag == "developer")
-- SQL: EXISTS (SELECT 1 FROM jsonb_array_elements_text(json_users.tags) AS tag WHERE json_users.tags IS NOT NULL AND jsonb_typeof(json_users.tags) = 'array' AND tag = 'developer')

-- CEL: json_users.scores.all(score, score > 70)
-- SQL: NOT EXISTS (SELECT 1 FROM jsonb_array_elements_text(json_users.scores) AS score WHERE json_users.scores IS NOT NULL AND jsonb_typeof(json_users.scores) = 'array' AND NOT ((score)::numeric > 70))

-- CEL: json_users.attributes.exists_one(attr, attr.skill == "JavaScript" && attr.level >= 9)
-- SQL: (SELECT COUNT(*) FROM json_array_elements(json_users.attributes) AS attr WHERE json_users.attributes IS NOT NULL AND json_typeof(json_users.attributes) = 'array' AND attr->>'skill' = 'JavaScript' AND (attr->>'level')::numeric >= 9) = 1
```

## [2.4.0] - 2025-01-11

### Added
- Comprehensive JSON/JSONB support for PostgreSQL columns
- JSON path operations (`->>`) for CEL field access on JSON/JSONB columns
- Support for nested JSON field access in CEL expressions (e.g., `users.preferences.theme`)
- Comprehensive test coverage for JSON/JSONB operations with real data
- Enhanced CEL-to-SQL conversion with PostgreSQL JSON path syntax

### Changed
- Updated SQL generation to automatically detect JSON/JSONB columns and use proper path syntax
- Enhanced type provider to track JSON/JSONB column types for conversion
- Improved test data with realistic JSON structures for comprehensive testing

### Technical Details
- Added `shouldUseJSONPath` function to detect JSON field access patterns
- Enhanced `visitSelect` function to handle JSON path operations
- JSON fields are converted to PostgreSQL `field->>'key'` syntax
- Maintains backward compatibility with existing CEL expressions

## [2.3.0] - 2025-01-11

### Added
- Comprehensive integration tests using testcontainers for PostgreSQL
- Support for array type detection from PostgreSQL information_schema
- Enhanced test coverage for date arithmetic and array operations
- Automated test data generation for comprehensive testing
- Integration tests validating complete CEL-to-SQL-to-results workflow

### Changed
- Updated SQL generation to use PostgreSQL-specific syntax consistently
- Updated string literals to use single quotes (PostgreSQL standard)
- Updated `contains` function to use `POSITION` instead of `CONTAINS`
- Updated array length function to use `ARRAY_LENGTH(..., 1)`
- Updated timestamp handling to use `CAST(..., AS TIMESTAMP WITH TIME ZONE)`
- Improved array type detection to handle PostgreSQL's `ARRAY` type suffix
- Enhanced boolean handling to use `IS TRUE`/`IS FALSE` for PostgreSQL

### Fixed
- Fixed array type detection in `pg/provider.go` to properly handle PostgreSQL array types
- Fixed string literal quoting in SQL generation for PostgreSQL compatibility
- Fixed timestamp function generation for PostgreSQL date/time operations
- Fixed all test expectations to match actual PostgreSQL output
- Fixed CEL boolean handling for proper PostgreSQL boolean operations

### Removed
- Removed MySQL-style backtick quoting from SQL generation
- Removed demo and debug files to clean up the codebase

### Security
- Improved SQL injection prevention through proper quoting
- Enhanced parameterized query support

## [2.2.0] - 2025-01-10

### Added
- Initial comprehensive PostgreSQL migration
- Enhanced type system integration

## [2.1.1] - 2025-01-10

### Fixed
- Bug fixes and improvements

## [2.1.0] - 2025-01-10

### Added
- Enhanced CEL expression support

## [2.0.0] - 2025-07-10

### BREAKING CHANGES
- Migrated from BigQuery to PostgreSQL as the primary database backend
- Removed all BigQuery-specific dependencies and code
- Removed the `bq/` package entirely
- Updated type system to use PostgreSQL-native types

### Added
- PostgreSQL support with modern pgx v5 driver
- New `pg/` package for PostgreSQL type provider integration
- Comprehensive PostgreSQL schema support with composite types and arrays
- Modern security scanning with govulncheck, OSV Scanner, and gosec
- Improved CI/CD pipeline with latest GitHub Actions
- Enhanced error handling and linting configuration

### Changed
- **BREAKING**: All BigQuery-specific APIs have been removed
- **BREAKING**: Type provider now uses PostgreSQL schema format
- **BREAKING**: Database connection handling now uses pgxpool.Pool
- Updated to Go 1.23+ with support for Go 1.24
- Modernized GitHub Actions workflows (checkout@v4, setup-go@v5)
- Simplified golangci-lint configuration with essential linters only
- Improved dependency management and security scanning

### Removed
- **BREAKING**: All `cloud.google.com/go/bigquery` dependencies
- **BREAKING**: BigQuery-specific type mappings and schema handling
- **BREAKING**: `bq.TypeProvider` - replaced with `pg.TypeProvider`
- Deprecated Nancy vulnerability scanner
- Outdated GitHub Actions and workflow configurations

### Fixed
- CEL API deprecation warnings properly suppressed
- Improved error handling in code generation
- Fixed security scanner installation and configuration
- Resolved golangci-lint configuration issues

### Migration Guide
To migrate from v1.x to v2.0.0:

1. **Replace BigQuery imports**:
   ```go
   // OLD
   import "github.com/SPANDigital/cel2sql/bq"
   
   // NEW
   import "github.com/SPANDigital/cel2sql/pg"
   ```

2. **Update type provider usage**:
   ```go
   // OLD
   provider := bq.NewTypeProvider(dataset)
   
   // NEW
   schema := pg.Schema{
       {Name: "field_name", Type: "text", Repeated: false},
       // ... more fields
   }
   provider := pg.NewTypeProvider(map[string]pg.Schema{"TableName": schema})
   ```

3. **Update database connections**:
   ```go
   // NEW - Use pgxpool for PostgreSQL connections
   pool, err := pgxpool.New(context.Background(), "postgresql://...")
   ```

This is a major version release that provides better performance, modern tooling, and PostgreSQL-native support while maintaining the core CEL-to-SQL conversion functionality.
