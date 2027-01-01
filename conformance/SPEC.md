# The conformance suite format

This document says what the data files mean and what a runner must do with them. A **port** is one implementation of cel2sql: the Go original, or the Java, .NET or Python library. A **runner** is the test code in a port that reads this suite and checks the port against it.

The words *must*, *must not* and *may* are used as requirements on a runner.

## Files

| Path | Contents |
|---|---|
| `cases/<group>.yaml` | Test cases. One file per group. |
| `environments.yaml` | The CEL variables each case can use. |
| `fixtures/datasets.yaml` | The tables that execution checks run against. |
| `fixtures/ddl/<engine>.sql` | The same tables as SQL, generated. One statement per line. A column whose name is longer than the engine allows is left out ([Limits](#limits), "Column names"). |
| `fixtures/opensearch/<dataset>.json`, `.ndjson` | The same tables as OpenSearch indices, generated: the body that creates the index (settings and mappings), and a `_bulk` body with one document per row. |
| `schema/cases.schema.json` | A JSON Schema for the case files. |

All files are UTF-8. YAML files use YAML 1.2 features that every common parser supports: block and flow collections, plain, single-quoted and double-quoted scalars, and literal block scalars (`|-`).

## Dialects and engines

A **dialect** is a SQL target: `postgresql`, `mysql`, `sqlite`, `duckdb`, `bigquery`, `spark`, `opensearch`.

An **engine** is a dialect whose SQL the suite also executes: `postgresql`, `mysql`, `sqlite`, `duckdb`, `opensearch`. The first four are the ones every port can run in continuous integration; OpenSearch needs a running node, so a port runs it only if it can start one.

A port need not implement every dialect. A runner skips the dialects its port does not have.

## A case

```yaml
- id: escaping/literal_backslash_quote
  note: A backslash before the closing quote must not let the value run on as SQL.
  cel: |-
    name == "x\\' OR 1=1 -- "
  env: default
  sql:
    postgresql: |-
      name = 'x\'' OR 1=1 -- '
    mysql: |-
      name = 'x\\'' OR 1=1 -- '
  params:
    sql:
      postgresql: name = $1
      mysql: name = ?
    values:
      - string: "x\\' OR 1=1 -- "
  rows:
    dataset: people
    ids: [4]
```

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | `<group>/<name>`, where `<group>` is the file name without `.yaml`. Unique, and never reused for a different case. |
| `note` | no | Why the case exists. Not used by a runner. |
| `cel` | yes | The CEL expression. |
| `env` | yes | A name from `environments.yaml`. |
| `requires` | no | Capabilities the port needs. See [Capabilities](#capabilities). |
| `sql` | no | Expected output of the **inline** conversion, per dialect. |
| `params` | no | Expected output of the **parameterized** conversion. |
| `error` | no | Dialects on which conversion must fail. |
| `unsupported` | no | Dialects on which the case is not asserted, each with a reason. |
| `rows` | see below | The rows the generated SQL must select on a real engine. |
| `unexecuted` | see below | Why the case has no `rows`. |

A case has at least one of `sql`, `params` or `error`. A dialect appears in at most one of `sql`/`params.sql`, `error.dialects` and `unsupported`.

A case whose environment has a dataset, and which expects SQL on at least one engine, has either `rows` or `unexecuted`, never both. So every expectation that could be run is run, or says why not.

### Reading strings

A value written as a literal block scalar is exactly the characters on its line, with no escaping:

```yaml
    mysql: |-
      name = 'x\\'' OR 1=1 -- '
```

is the 25-character string `name = 'x\\'' OR 1=1 -- '`. The `-` after `|` means there is no trailing line break.

A value with white space at either end, or with a line break or tab in it, is double-quoted and uses YAML escapes: `"x\\' OR 1=1 -- "` is `x\' OR 1=1 -- `, ending in a space.

### `sql`

For each dialect listed that the port implements, the runner must:

1. Build the environment (see [Environments](#environments)) and compile `cel`.
2. Convert it with the port's inline conversion for that dialect, using the port's default options.
3. Compare the result with the listed text. They must be equal, character for character.

A dialect that is not listed under `sql`, `error` or `unsupported` is not asserted. That is a gap in the suite, not a statement that the dialect lacks the feature.

### `params`

`params.sql` is the expected SQL text of the parameterized conversion, per dialect, with placeholders in that dialect's default style. `params.values` is the expected parameter list, in order. It is the same for every dialect.

Each value is a one-entry map naming its type: `string`, `int`, `double`, `bool` or `bytes_hex`. The runner must compare both the type and the value, treating all of a language's integer types as `int` and all of its floating-point types as `double`.

A case can have both `sql` and `params`. They are checked independently.

### `error`

On each dialect in `error.dialects`, conversion must fail. If the case has both `sql` and `params` semantics in the port, both conversions must fail.

`error.kind`, when present, says what kind of failure:

| Kind | Meaning |
|---|---|
| `compile-error` | The expression is rejected by the CEL type checker, before conversion. |
| `unsupported-expression` | The expression is valid CEL that cel2sql does not translate. |
| `unsupported-dialect-feature` | cel2sql translates it, but not for this dialect. |
| `invalid-field-name` | An identifier or a JSON key is not a plain name ([JSON key chains](#json-key-chains)), is a reserved word of the dialect ([Reserved words](#reserved-words)), or is longer than the dialect allows ([Limits](#limits)). |
| `invalid-arguments` | A function was called with arguments cel2sql does not accept. |
| `invalid-regex` | A regular expression is malformed or refused as unsafe. |
| `invalid-duration` | A duration literal cannot be parsed or represented. |
| `limit-exceeded` | A nesting-depth or output-length limit was passed. |

A runner must check the kind when its port can tell kinds apart, and otherwise must check only that conversion failed. A runner must never count a failure to *compile* as satisfying any kind other than `compile-error`.

When `error.kind` is absent, the runner checks only that compilation or conversion failed.

A case whose kind is `compile-error` always requires the `type-check` capability, because a port without a type checker has nothing that can reject the expression.

A runner that meets a kind it does not know treats it as "conversion must fail": a compile failure does not satisfy it.

### `unsupported`

The suite does not say what happens on these dialects. A runner must skip them and must not fail if the port happens to produce output.

### `rows`

`rows.dataset` names a table in `fixtures/datasets.yaml`, and `rows.ids` is the set of `id` values the condition must select.

The ids are what CEL gives for the expression on each row of the table. A row on which CEL evaluation would fail, such as `string_list[0]` on an empty list, is not selected.

A column that is NULL is CEL's `null`. CEL compares values of different types as unequal, so `adult != true` is true of a NULL `adult` and the row is selected, as it is by `adult IS NOT TRUE`. An operation that has no meaning for `null`, such as `!adult`, `string(adult)` or `int(adult)`, fails, and the row is not selected. SQL written for such an operation must therefore give NULL for NULL, never a value: `CASE WHEN adult THEN 'true' ELSE 'false' END` turns NULL into `'false'` and is wrong.

For each engine the port implements that is listed under `sql`, and not under `rows.except`, the runner must:

1. Load `fixtures/ddl/<engine>.sql`: execute each line in order, skipping blank lines and lines that begin with `--`. The file is UTF-8 and holds characters outside ASCII, so the connection must use UTF-8 (`utf8mb4` on MySQL).
2. Run `SELECT id FROM <dataset> WHERE <sql>`, where `<sql>` is the SQL **the port generated**, not the text in the suite.
3. Compare the returned ids with `rows.ids` as sets.

On OpenSearch there is no DDL. Instead, for each dataset, the runner deletes the index of that name if there is one, creates it with `PUT /<dataset>` and the body in `fixtures/opensearch/<dataset>.json`, and loads it with `POST /_bulk?refresh=true` and the body in `fixtures/opensearch/<dataset>.ndjson`. It runs `SELECT id FROM <dataset> AS <dataset> WHERE <sql>` through the SQL plugin (`POST /_plugins/_sql`), with the parameters of the parameterized SQL in the request's `parameters` array (`{"type": "string" | "long" | "double" | "boolean", "value": ...}`). The alias is needed: the plugin's current engine resolves a qualifier such as `product` in `product.price` only when it is an alias, and without one the query falls back to the plugin's legacy engine. The expected text runs on the current engine (see [OpenSearch](#opensearch)); a runner may check that its port's SQL does too. See [Tested engines](#tested-engines) for what the mapping assumes.

The fixture SQL drops and recreates each table it defines and touches nothing else. So a runner may load it into a database that holds other tables, and may load it more than once.

`rows.except` lists engines on which the result is not asserted, each with the reason. It records a known difference between the expected text and CEL on that engine; the text is still checked there.

If the case also has `params`, the runner should do the same with the parameterized SQL and its bound values, on each engine listed under both `sql` and `params.sql`. A case with `rows` always has `sql`.

The session time zone must be UTC. The fixture SQL sets it, so the queries must run in the same session that loaded the fixtures.

A runner uses the SQL the port generated so that a port whose text differs from the suite still shows whether its SQL is correct.

### `unexecuted`

The reason a case has no `rows` although its environment has a dataset. Most often the expression is not a condition: `size(string_list)` is an int and cannot be a `WHERE` clause. Such a case names a second case that runs the same SQL inside a comparison.

A runner does nothing with `unexecuted`. The text checks of the case apply as usual.

## Environments

Each entry in `environments.yaml` has:

| Field | Meaning |
|---|---|
| `variables` | Variable name to type. |
| `dataset` | The table whose columns back those variables, if the environment can be executed. |
| `requires` | Capabilities needed to build the environment. They apply to every case that uses it. |
| `functions` | Functions the environment declares beyond CEL's own, written as `name(argument types) -> result type`. |
| `schemas` | Table schemas to pass to the port's schema option, for environments that need one. |
| `column_aliases` | Variable name to the SQL name of its column, to pass to the port's column-aliases option. |

Types are written as `string`, `int`, `uint`, `double`, `bool`, `bytes`, `timestamp`, `duration`, `null`, `dyn`, `list<T>`, `map<K,V>` and `object<name>`. `T` may itself be a list, `list<list<string>>`, or a row type, `list<object<rec>>`. The `sql-datetime` environment also uses `sql.date`, `sql.time` and `sql.datetime`, described below.

- A port **with** a CEL type checker declares each variable with the corresponding CEL type. `null` is the CEL null type; a port that cannot declare a variable of null type declares it as `dyn`.
- A port **without** a type checker cannot use `variables` directly. It must pass a schema built from the environment's dataset columns, or from `variables` when the environment has no dataset: a `list<T>` entry is a repeated field, and a `map<K,V>` entry is a JSON field.

**Map variables are JSON columns.** A variable of type `map<K,V>` is stored as one JSON column, as the dataset shows. The type alone does not tell a port that, so the runner must: it names every `map<K,V>` variable of the environment to the port's JSON-variables option (`WithJSONVariables` in Go, `withJsonVariables` in Java, `JsonVariables` in .NET, `json_variables` in Python), or marks it as a JSON field in the schema where the port reads that. This is part of building the environment, not a departure from the port's default options. Without it `page.title` is emitted as a column of a table called `page`, which cannot run.

**`dyn` variables are JSON columns too.** A variable of type `dyn` (`labels`, `ranks`, `slots` and `tree` in `default`) is one JSON column that holds any JSON value, a list in the fixtures or, in `tree`, an object of objects, and the runner names it to the JSON-variables option as it names a `map<K,V>` variable. A port without a type checker reads it from the dataset, where the column is `json` or `jsonb`. Before v0.23.0 no environment declared a `dyn` variable.

**Variable names.** On PostgreSQL an iteration variable collides with any variable of the environment, used in the expression or not ([JSON lists](#json-lists)), so a port whose converter is not given the CEL environment learns the names from an option (`WithVariables` in Go). The runner names every variable of the environment to it, as part of building the environment. Where a caller passes no names, a port counts as taken only the names the expression itself uses, its variables and its iteration variables, and not every field of the schemas it was given, so that the SQL depends only on the expression and the schemas it reads. No case pins that, since a runner always passes the names. Before v0.25.0 the suite did not say what a port does without them.

**Column aliases.** `column_aliases` maps the CEL name of a variable to the SQL name of the column behind it: in the `aliased` environment `nick` is the column `name` and `alt` the column `name_1`. The runner passes the map, as it stands, to the port's column-aliases option (`WithColumnAliases` in Go, `withColumnAliases` in Java, `WithColumnAliases` in .NET, `column_aliases` in Python, `column_alias` once for each entry in Rust), as part of building the environment. The variables are still declared to the type checker, and named to the variable-names and JSON-variables options, by their CEL names. The SQL writes the column name, `nick == "Alice"` is `name = 'Alice'` (`basic/column_aliases`), and an iteration variable is compared with the column name ([JSON lists](#json-lists), "Column names"). A port without a type checker builds its schema from the dataset as before, whose columns have their SQL names. Each key is a variable of the environment that is not a row, and each value a plain name (letters, digits and `_`, not starting with a digit) that is a column of the dataset and, ignoring ASCII case, the column of no other variable; `conformance validate` checks this. A runner whose port has no column-aliases option fails the cases of the environment, and lists them in `gaps.yaml`. Before v0.28.0 no environment had column aliases.

**The `keywords` environment.** Its variables, `hour` and `score`, are columns of `people` whose names are words that libraries refused as field names, for the cases of [Reserved words](#reserved-words). It is built as `default` is, from its variables alone. Before v0.30.0 it did not exist.

**The `long-names` environment.** Its variables are int columns of `people` whose names are 63, 64, 65, 300 and 301 characters long, `lenN_` followed by `x` up to N characters, for the cases of [Limits](#limits), "Column names". It is built as `default` is, from its variables alone. Before v0.31.0 it did not exist.

**The strings extension.** A port with a CEL environment enables the CEL strings extension for a case that requires `strings-ext` or `format`, and not otherwise. A port with no environment to build has nothing to enable, and the rule does not apply to it.

**`format()`.** A port whose CEL library has the strings extension but no `format()` in it declares the function itself, for the cases that require `format`: the member function `string.format(list<dyn>) -> string`.

**`functions`.** A port with a type checker declares each listed function as a global overload with that signature. cel2sql translates the call; the function needs no implementation.

**Row-typed variables.** `object<name>` is a variable whose fields are the columns of the table `name` under `schemas`. It needs the `object-types` capability. `list<object<name>>` is a list whose elements are such rows (the `row-lists` environment, which has no dataset; its cases assert Spark only, where the list is an `ARRAY<STRUCT<...>>`). When the environment has a dataset, the dataset is that table, under the same name, so the generated SQL, which qualifies each column with `name.`, runs against it as it stands.

Each entry under `schemas` is one column. A port with a type checker gives the field this CEL type:

| `type` | CEL type |
|---|---|
| `text`, `character varying`, or any other name of the text family ([Addition and concatenation](#addition-and-concatenation)) | `string` |
| `bigint` | `int` |
| `double precision` | `double` |
| `json`, `jsonb` | `dyn` |

With `repeated: true` the field is `list<T>`, where `T` is the type of the row above. `json: true` says the column holds JSON, and `jsonb: true` that on PostgreSQL it is `jsonb` and not `json`; a port passes both to its schema option, because the SQL for a JSON column differs from the SQL for a plain one. `element_type` is the type of one element of a repeated column, in the same vocabulary as `type`: `text` for strings, `bigint` for ints, `json` or `jsonb` for objects. It may be absent, and then the schema does not say; a port passes the field without one (`product.keywords`, `product.aliases`). Before v0.24.0 no schema used `character varying` or `bigint`.

**New environments and a port that lacks a type.** `uint` is used only by the `unsigned` environment, and a list of rows only by `row-lists`, so that a runner which cannot build them fails those cases alone, and lists them in `gaps.yaml` until its port can.

### The `sql-datetime` environment

This environment exists for SQL date and time values that CEL itself does not have. It needs the `sql-date-types` capability and declares, beyond its `variables`:

- Types `sql.date`, `sql.time`, `sql.datetime`, `sql.interval` and `sql.date_part`.
- Constants `YEAR`, `MONTH`, `DAY`, `HOUR`, `MINUTE`, `SECOND` of type `sql.date_part`.
- Functions `date(...)`, `time(...)`, `datetime(...)`, `timestamp(sql.datetime, string)`, `interval(int, sql.date_part)`, `current_date()` and `current_datetime(string)`.
- Operators `+` and `-` between `sql.interval` and each of `sql.date`, `sql.time`, `sql.datetime` and the CEL `timestamp`, and `>` between two `sql.date` values. A port must declare all four: `created_at + interval(1, HOUR)` is a timestamp (`timestamps/timestamp_plus_interval`, `timestamps/timestamp_minus_interval`, `timestamps/timestamp_plus_interval_getMilliseconds`; before v0.20.0 no case moved a CEL timestamp by an interval).
- Member functions `getFullYear`, `getMonth`, `getDayOfMonth` and `getMinutes` on the date and time types.

The reference declarations are in the Go library, `testutil/env.go`, function `NewTimestampEnv`.

## Capabilities

A capability is something a case needs that not every port has. A runner holds the list of capabilities its port has, and must skip a case that requires one it lacks.

| Capability | The port can |
|---|---|
| `regex` | Translate `matches()`. Individual dialects may still reject it. |
| `matches-function` | Compile the function form `matches(string, string)`. CEL defines it beside the member form `string.matches(string)`, but not every CEL library has it. |
| `format` | Translate `format()`. |
| `strings-ext` | Compile the CEL strings extension functions, such as `split`, `join` and `lowerAscii`. |
| `native-arrays` | Target a dialect's native array type. |
| `json` | Translate access into JSON columns. |
| `object-types` | Declare a variable typed as a row of a table. |
| `sql-date-types` | Build the `sql-datetime` environment. |
| `type-check` | Reject an ill-typed expression at compile time. |

Skipping for a missing capability is not a failure and is not a gap: it is reported as a skip, with the capability named.

## Timestamp accessors

The ten accessors of a CEL timestamp have these results, from the CEL language definition (cel-spec, `doc/langdef.md`). Where SQL counts differently the expected text adjusts, and the cases in `cases/timestamps.yaml` are chosen so that an unadjusted form selects different rows.

| Accessor | Result |
|---|---|
| `getFullYear` | the year |
| `getMonth` | 0 to 11, 0 for January |
| `getDate` | day of the month, 1 to 31 |
| `getDayOfMonth` | day of the month, 0 to 30 |
| `getDayOfWeek` | 0 to 6, 0 for Sunday |
| `getDayOfYear` | 0 to 365 |
| `getHours`, `getMinutes`, `getSeconds` | whole numbers; a fraction of a second is dropped |
| `getMilliseconds` | the milliseconds within the second, 0 to 999 |

Where the SQL of an accessor is more than one term, such as `EXTRACT(MONTH FROM x) - 1` or `EXTRACT(MICROSECOND FROM x) DIV 1000`, it is written in parentheses when it is an operand of `+`, `-`, `*`, `/`, `%` or unary minus: `created_at.getMonth() * 2` is `(EXTRACT(MONTH FROM created_at) - 1) * 2`. Beside a comparison it needs none, and the comparison cases have none. An accessor of one term gets no parentheses, and one whose SQL is already in parentheses, such as BigQuery's `(EXTRACT(DAYOFWEEK FROM x) - 1)`, gets no second pair. The cases ending in `_in_arithmetic` and `_negated` check this. The value an accessor reads is written as it stands, without parentheses, when it is arithmetic: nothing outside binds to it inside `EXTRACT(MONTH FROM x)` or `strftime('%m', x)`, so `(scheduled_at + interval(-2, DAY)).getMonth()` is `EXTRACT(MONTH FROM scheduled_at + INTERVAL '-2 DAY') - 1` (`timestamps/datetime_plus_negative_interval`).

On Spark, `getSeconds` is `second(x)`, not `EXTRACT(SECOND FROM x)`: Spark's documentation gives `EXTRACT(SECOND ...)` as "the seconds field, including fractional parts", a `DECIMAL(8, 6)`, while `second()` gives the whole second (Spark SQL built-in functions, datetime functions).

Without an argument the result is in UTC. With a zone name it is the local time in that zone. In the parameterized conversion the zone is a bound parameter and comes before the value it is compared with. On Spark the local time is `from_utc_timestamp(x, zone)`, `EXTRACT(HOUR FROM from_utc_timestamp(created_at, 'Asia/Tokyo'))`: Spark has no `AT TIME ZONE`, and before v0.22.0 the suite wrote it, which does not parse (3.5.3 and 4.3.0). `from_utc_timestamp` reads its argument in the session time zone, which the suite requires to be UTC ([Tested engines](#tested-engines)); with that the ten cases ending in `_withTimezone` and `_withTimezone_comparison` select their rows on 3.5.3 and 4.3.0, with and without ANSI mode. SQLite has no time zone data, so an accessor with a zone must fail there with `unsupported-dialect-feature`.

## Intervals

`interval(n, UNIT)` in the `sql-datetime` environment is an interval of `n` units. Its quantity may be a literal of either sign, a parameter or an expression, and the form must hold for each:

| Dialect | `interval(2, DAY)` | `interval(-2, DAY)` | `interval(age - 19, DAY)` | parameter |
|---|---|---|---|---|
| postgresql | `INTERVAL '2 DAY'` | `INTERVAL '-2 DAY'` | `(age - 19) * INTERVAL '1 DAY'` | `($1) * INTERVAL '1 DAY'` |
| mysql | `INTERVAL 2 DAY` | `INTERVAL -2 DAY` | `INTERVAL age - 19 DAY` | `INTERVAL ? DAY` |
| sqlite | `'+'\|\|2\|\|' days'` | `(-2)\|\|' days'` | `(age - 19)\|\|' days'` | `(?)\|\|' days'` |
| duckdb | `INTERVAL 2 DAY` | `INTERVAL (-2) DAY` | `INTERVAL (age - 19) DAY` | `INTERVAL ($1) DAY` |
| bigquery | `INTERVAL 2 DAY` | `INTERVAL -2 DAY` | `INTERVAL age - 19 DAY` | `INTERVAL @p1 DAY` |
| spark | `INTERVAL 2 DAY` | `INTERVAL -2 DAY` | `(age - 19) * INTERVAL 1 DAY` | `(?) * INTERVAL 1 DAY` |
| opensearch | `INTERVAL 2 DAY` | `INTERVAL -2 DAY` | `INTERVAL age - 19 DAY` | `INTERVAL ? DAY` |

- **PostgreSQL** has no `INTERVAL n UNIT` form. An integer literal, with its sign, goes inside the string; anything else multiplies an interval of one unit.
- **Spark**'s interval literal takes a number, signed or not, and nothing else (Spark SQL reference, literals); an expression or a parameter multiplies an interval of one unit, which ANSI intervals allow (Spark 3.2 and later).
- **DuckDB** rejects `INTERVAL -2 DAY` and `INTERVAL $1 DAY` as syntax errors, so a quantity that is not an unsigned integer literal is in parentheses, as for a duration (`durations/timestamp_minus_negative_duration`).
- **MySQL** and **OpenSearch** read `INTERVAL age - 19 DAY` with the whole expression as the quantity (MySQL 8.0 and 8.4, OpenSearch 3.5.0), and **BigQuery**'s grammar is `INTERVAL int64_expression datetime_part`; none needs parentheses.
- **SQLite** has no interval type. An interval is a modifier of `date()`, `datetime()` or `time()`, a string such as `'+2 days'` or `'-2 days'`; the unit is in lower case with an `s`. An unsigned integer literal follows `'+'||`, as before: `'+'||1||' months'`. Any other quantity is written in parentheses with no sign of its own, `(-2)||' days'`, since a modifier needs none: `'+'||-2||' days'` is `'+-2 days'`, which `date()` rejects and gives NULL for, and `'+'||age - 19||' days'` is read as `('+'||age) - (19||' days')`, as `||` binds more tightly than `-`. A NULL quantity makes the modifier NULL, and so the result.

**Arithmetic.** On PostgreSQL, MySQL, DuckDB, BigQuery and Spark a date, datetime, time or timestamp and an interval are `x + interval` and `x - interval`, except a time on BigQuery (see **Times** below). On OpenSearch they are `DATE_ADD(x, interval)` and `DATE_SUB(x, interval)`, for a datetime, which is a `TIMESTAMP` there, as for a date: `scheduled_at + INTERVAL -2 DAY` fails ("+ function expected ..., but got [TIMESTAMP,INTERVAL]") ([Arithmetic and time](#arithmetic-and-time)). On SQLite `x + interval` is `date(x, m)` for a date, `datetime(x, m)` for a datetime and `time(x, m)` for a time, with `m` the modifier. A timestamp moved by a modifier, an interval or a duration, is `strftime('%Y-%m-%d %H:%M:%f', x, m)`, which keeps a fraction of a second, as a timestamp and a duration are `strftime('%Y-%m-%d %H:%M:%f', x, '+90 seconds')`, and `julianday(x, '+90 seconds')` in a comparison ([Timestamp comparisons on SQLite](#timestamp-comparisons-on-sqlite); [Durations](#durations)). `x - interval` takes the negated modifier: `'-'||1||' months'` for an unsigned literal, and otherwise the quantity negated in parentheses, `-(-2)||' days'`, `-(age - 19)||' days'`, `-(?)||' days'`. Flipping the leading sign of the other form would give `'--2 days'`.

The cases are `timestamps/interval_month`, `timestamps/interval_negative`, `timestamps/date_plus_interval`, those whose ids contain `negative_interval` or `interval_expression`, and, for a CEL timestamp, `timestamps/timestamp_plus_interval`, `timestamps/timestamp_minus_interval` and `timestamps/timestamp_plus_interval_getMilliseconds`. Before v0.15.0 no case gave a negative quantity or an expression, and `timestamps/date_plus_interval` did not assert SQLite.

**Times.** `time(s)` is `CAST(s AS TIME)`, and on SQLite `TIME(s)`, a function that gives the text of the time. `TIME('08:30:00')` does not parse on PostgreSQL, where `TIME(p)` is a type with a precision, nor on DuckDB (1.4.5, 1.5.6 and 2.0.0); on OpenSearch `fixed_time = TIME('08:30:00')` fails ("invalid to get timestampValue from value of type TIME") where the cast runs (3.5.0); and BigQuery's `TIME()` takes a `TIMESTAMP`, a `DATETIME` or three numbers, not a string (GoogleSQL time functions). SQLite has no `TIME` type, and `CAST('08:30:00' AS TIME)` is the number 8 there. Spark has a `TIME` type from 4.1 only (Spark SQL data types; literals), and the Spark text for a time, `CAST(s AS TIME)` and `x + INTERVAL ...`, needs Spark 4.1 or later, with `spark.sql.timeType.enabled` set: on 4.3.0 it is off by default, and a `TIME` column or literal fails ("UNSUPPORTED_TIME_TYPE"). With it on, `timestamps/time_constructor`, `timestamps/time_plus_interval` and `timestamps/time_minus_interval_expression` select their rows on 4.3.0, over a `TIME` column, with and without ANSI mode; a port that targets an earlier Spark may refuse a time there, which the suite records as a gap, not as an `unsupported` dialect.

A time and an interval are `x + interval` and `x - interval` as above, but for two dialects:

- **BigQuery**'s interval operators take a `DATE`, a `DATETIME` or a `TIMESTAMP` and not a `TIME`, and `TIMESTAMP_ADD` takes only a `TIMESTAMP` (GoogleSQL operators, interval arithmetic; time functions). A time is `TIME_ADD(x, INTERVAL n UNIT)` and `TIME_SUB(x, INTERVAL n UNIT)`, with the quantity written as in the table.
- **OpenSearch**'s `DATE_ADD` of a `TIME` is a `TIMESTAMP` on the current day, which equals no `TIME`: `DATE_ADD(fixed_time, INTERVAL 1 HOUR) = CAST('09:30:00' AS TIME)` selects nothing on 3.5.0. The result is cast back: `CAST(DATE_ADD(fixed_time, INTERVAL 1 HOUR) AS TIME)`.

On SQLite a time and an interval are `time(x, m)`, as above. See `timestamps/time_constructor`, `timestamps/time_plus_interval` and `timestamps/time_minus_interval_expression`. Before v0.16.0 no case used a time.

## `indexOf` with an offset

`s.indexOf(sub, offset)` is the index of the first match of `sub` in `s` that starts at or after `offset`. A match that starts exactly at `offset` counts: `"Carol".indexOf("o", 3)` is 3. An offset at or beyond the end of the string gives -1, and a negative offset is an error (cel-go, `ext/README.md`, IndexOf: `'hello mellow'.indexOf('ello', 20)` is -1, `indexOf('ello', -1)` an error).

The SQL searches the suffix of `s` from the offset on, with the form used without an offset, and adds the offset back to the position found:

```sql
CASE WHEN POSITION(sub IN SUBSTRING(s, offset + 1)) > 0
  THEN POSITION(sub IN SUBSTRING(s, offset + 1)) + offset - 1
  ELSE -1 END
```

`POSITION` is each dialect's own form, as without an offset (`INSTR(haystack, needle)` on SQLite, `STRPOS(haystack, needle)` on BigQuery). A literal offset is folded into the position, `SUBSTRING(s, 4)` for 3, and written as it is in the sum, `+ 3 - 1`. An offset that is not a literal is a `SUBSTRING` position like any other, so on PostgreSQL it is `CAST(offset AS INTEGER) + 1` (see [`SUBSTRING` arguments](#substring-arguments)); in the sum it is written as it stands, without the cast and without parentheses, since it is added. An offset beyond the end needs no test: `SUBSTRING` from past the end is the empty string on every engine, in which nothing is found.

**A negative offset.** CEL rejects a negative offset to `indexOf` or `lastIndexOf` on every string, so a literal negative offset to either must fail conversion with `invalid-arguments`, on every dialect. Folded as usual it would give `SUBSTRING(s, 0)`, which runs and finds matches CEL never reports. An offset that is not a literal cannot be checked at conversion; a case with one keeps it from being negative on every row it selects (`strings/index_of_offset_expression`).

The cases are those beginning `strings/index_of_offset` and `strings/index_of_negative_offset`. They do not cover an empty `sub`, for which CEL gives the offset, clamped to the length of the string.

## `lastIndexOf` with an offset

`s.lastIndexOf(sub, offset)` is the index of the last match of `sub` in `s` that **starts** at or before `offset`. A match that starts exactly at `offset` counts, and may end after it: `"Carol".lastIndexOf("o", 3)` and `"Carol".lastIndexOf("ol", 3)` are both 3. An offset at or beyond the end of the string gives -1, even where the string holds a match, and a negative offset is an error (cel-go, `ext/README.md`, LastIndexOf: `'hello mellow'.lastIndexOf('ello', 20)` is -1, `lastIndexOf('ello', -1)` an error).

The SQL searches the prefix of `s` that ends where a match starting at `offset` would end, `SUBSTRING(s, 1, offset + LENGTH(sub))`, with the form used without an offset, and first tests that the offset is inside the string:

```sql
CASE WHEN LENGTH(s) > offset AND POSITION(REVERSE(sub) IN REVERSE(p)) > 0
  THEN LENGTH(p) - POSITION(REVERSE(sub) IN REVERSE(p)) - LENGTH(sub) + 1
  ELSE -1 END
```

where `p` is that prefix, written out each time. `LENGTH` and `POSITION` are each dialect's own forms, as without an offset (`CHAR_LENGTH` on MySQL, `STRPOS(haystack, needle)` on BigQuery). `SUBSTRING(s, 1, offset)` is wrong: it drops a match that starts at the offset. Ignoring the offset is wrong too: it finds a later match. A literal negative offset must fail with `invalid-arguments`. SQLite has no `REVERSE`, so `lastIndexOf` must fail there with `unsupported-dialect-feature`, with or without an offset; `strings/last_index_of_negative_offset` does not assert SQLite, where either failure may come first.

The cases are `strings/last_index_of` and those beginning `strings/last_index_of_offset`. They do not cover an empty `sub`, for which CEL gives the offset, clamped to the length of the string.

## `SUBSTRING` arguments

`s.substring(start, end)` is `SUBSTRING(s, start + 1, end - start)`. With both bounds literals the two numbers are folded, as in `strings/substring`. Otherwise:

- A literal start is folded into the position, and subtracted as a number in the length: `name.substring(1, size(name))` is `SUBSTRING(name, 2, LENGTH(name) - 1)`.
- A start that is not a literal is written in parentheses in the length, so that a start of more than one term is subtracted whole: `name.substring(size(name) - 2, size(name))` is `SUBSTRING(name, LENGTH(name) - 2 + 1, LENGTH(name) - (LENGTH(name) - 2))`. `LENGTH(name) - LENGTH(name) - 2` is -2.

PostgreSQL declares `SUBSTRING(text, integer [, integer])` only, and a CEL int is `bigint`, which does not convert to `integer` implicitly ("function substring(text, bigint, bigint) does not exist"). This is so for a `BIGINT` column such as `age`, and for any int bound as a parameter, which drivers send as `int8`. So on PostgreSQL each bound that is not an integer literal is written `CAST(x AS INTEGER)`, which also keeps it in one piece and needs no parentheses: `SUBSTRING(name, CAST(LENGTH(name) - 2 AS INTEGER) + 1, CAST(LENGTH(name) AS INTEGER) - CAST(LENGTH(name) - 2 AS INTEGER))`. The rule is the same for a bound whose SQL is already `integer`, such as `LENGTH(name)`, so that it does not depend on knowing the SQL type of each expression. A value beyond the range of `integer` fails on PostgreSQL. See `strings/substring_expression_start` and `strings/substring_expression_end`.

## Splitting a string

`s.split(d)` is `regexp_split_to_array(s, '***=' || d)` on PostgreSQL, `STRING_SPLIT(s, d)` on DuckDB, `SPLIT(s, d)` on BigQuery and `split(s, d)` on Spark. MySQL and SQLite have no function that splits a string into an array, and a split fails there with `unsupported-dialect-feature` (`strings/split_size`).

`size()` of a split is the length of the array, with no `COALESCE(..., 0)` around it:

| Dialect | `name.split(" ").size()` |
|---|---|
| postgresql | `CARDINALITY(regexp_split_to_array(name, '***=' \|\| ' '))` |
| duckdb | `array_length(STRING_SPLIT(name, ' '))` |
| bigquery | `ARRAY_LENGTH(SPLIT(name, ' '))` |
| spark | `array_size(split(name, ' '))` |

The split of a NULL string is NULL on each of them, and so is its length. CEL fails on `null.split(...)`, so the length must be NULL there ([`rows`](#rows)): `COALESCE` made it 0, and `name.split(" ").size() == 0` would then select a row whose name is NULL. On PostgreSQL the length is `CARDINALITY`, which is 0 for an empty array, where `ARRAY_LENGTH(a, 1)` is NULL. On Spark the length is `array_size()`, which is NULL for a NULL array; `size(NULL)` is -1 with `spark.sql.legacy.sizeOfNull` and without ANSI mode, and `size(split(pattern, ' ', 2)) < 2` selected every row (`strings/split_limit_size_null`; [NULL list columns](#null-list-columns)). The length of a list column is written the same way ([NULL list columns](#null-list-columns)).

**The empty string and the empty delimiter.** CEL's `"".split(d)` is `[""]`, of size 1, and `s.split("")` is the characters of `s`. `STRING_TO_ARRAY('', d)` is `{}`, and `STRING_TO_ARRAY(s, '')` is `{s}` (PostgreSQL 16 and 17), so PostgreSQL splits with `regexp_split_to_array`, whose pattern `'***=' || d` begins with the director `***=`, which makes the rest of the pattern a literal string: no character of `d` is special, and an empty `d` splits `s` into its characters. It gives `{""}` for an empty string (`strings/split_empty_string`) and the characters for an empty delimiter (`strings/split_empty_delimiter`), as CEL does. The delimiter is concatenated, not folded into the pattern, so that it is written, and bound, as it is elsewhere: `regexp_split_to_array(name, '***=' || $1)`. DuckDB's `STRING_SPLIT` gives `['']` and the characters (1.4.5, 1.5.6 and 2.0.0), and BigQuery's `SPLIT` splits an empty delimiter into characters by its documentation. One split still differs: `"".split("")` is `[]` in CEL, and `{""}` on PostgreSQL and `['']` on DuckDB; no case covers it. Spark's `split` takes a regular expression, and its documentation does not say what an empty one gives, so `strings/split_empty_delimiter` does not assert Spark.

**The delimiter on Spark.** CEL's delimiter is a string, and Spark's `split` takes a Java regular expression (Spark SQL built-in functions, split): `split('bob@example.com', '.')` is sixteen empty strings on Spark 3.5.3. So on Spark a literal delimiter is written with a backslash before each character of `\^$.|?*+()[]{}`, and then as any string literal: `"a.b".split(".")` is `split(name, '\\.')`, the pattern `\.`, which splits `bob@example.com` into two (Spark 3.5.3). In the parameterized conversion the escaped text is the bound value, `\.`, so it differs from the value bound on the other dialects (`strings/split_regex_metacharacter`, `strings/split_regex_metacharacter_parameterized`). A delimiter that is not a literal cannot be escaped, and conversion must fail on Spark with `unsupported-dialect-feature` (`strings/split_delimiter_not_literal`). This holds with a limit too: `split(name, '\\.', 2)`. The other dialects take the delimiter as text: PostgreSQL's `'***='` makes the rest of its pattern literal, and DuckDB's `STRING_SPLIT` (1.4.5, 1.5.6, 2.0.0) and BigQuery's `SPLIT` (by its documentation) take a literal delimiter; a delimiter held in a column is passed as it is there. Before v0.17.0 no case split at a metacharacter or at a delimiter that is not a literal.

Before v0.16.0 the split was `STRING_TO_ARRAY(s, d)` on PostgreSQL, and the cases beginning `strings/split_` expected it; no title or name in the fixtures was empty, and no case split at an empty delimiter. Their rows are the same.

**A limit.** `s.split(d, n)` gives at most `n` pieces, the last of them holding the rest of the string; a limit of 0 gives the empty list, 1 the string itself as the only element, and a negative limit is no limit (cel-go, `ext/README.md`, Split; Go's `strings.SplitN`). `"run test now".split(" ", 2)` is `["run", "test now"]`. The limit decides the form, so it must be an integer literal, and it is written into the SQL as a number, never bound as a parameter. With `A` the split without a limit, as above, and `n` a literal:

| `n` | Form |
|---|---|
| less than 0 | `A` |
| 0 | `CASE WHEN s IS NOT NULL THEN <empty list> END` |
| 1 | `CASE WHEN s IS NOT NULL THEN <list of s> END` |
| 2 or more | see below |

The empty list is `ARRAY[]::text[]` on PostgreSQL, `[]::text[]` on DuckDB, `ARRAY<STRING>[]` on BigQuery and `CAST(array() AS ARRAY<STRING>)` on Spark; the list of `s` is `ARRAY[s]`, `[s]`, `[s]` and `array(s)`. The delimiter is not written. The `CASE` makes the list NULL where `s` is, as CEL fails on `null.split(d, n)`: `CARDINALITY(ARRAY[s])` is 1 for a NULL `s`. On Spark a limit of 0 must not be passed to `split`, where a limit of 0 or less is no limit (Spark SQL built-in functions, split).

With a limit of 2 or more, Spark's `split(s, d, n)` is CEL's split: "the resulting array's length will not be more than limit, and the resulting array's last entry will contain all input beyond the last matched regex". The other dialects have no limit, and where `A` has more than `n` pieces they keep the first `n - 1` and put the rest back together with the delimiter as the last; otherwise `A` is the answer. `n - 1`, `n` and `n - 2` are folded into numbers:

| Dialect | `name.split(" ", 2)` |
|---|---|
| postgresql | `CASE WHEN CARDINALITY(regexp_split_to_array(name, '***=' \|\| ' ')) > 2 THEN (regexp_split_to_array(name, '***=' \|\| ' '))[1:1] \|\| ARRAY_TO_STRING((regexp_split_to_array(name, '***=' \|\| ' '))[2:], ' ') ELSE regexp_split_to_array(name, '***=' \|\| ' ') END` |
| duckdb | `CASE WHEN array_length(STRING_SPLIT(name, ' ')) > 2 THEN STRING_SPLIT(name, ' ')[1:1] \|\| [array_to_string(STRING_SPLIT(name, ' ')[2:], ' ')] ELSE STRING_SPLIT(name, ' ') END` |
| bigquery | `CASE WHEN ARRAY_LENGTH(SPLIT(name, ' ')) > 2 THEN ARRAY_CONCAT(ARRAY_SLICE(SPLIT(name, ' '), 0, 0), [ARRAY_TO_STRING(ARRAY_SLICE(SPLIT(name, ' '), 1, -1), ' ')]) ELSE SPLIT(name, ' ') END` |
| spark | `split(name, ' ', 2)` |

`[1:n - 1]` is the first `n - 1` pieces on PostgreSQL and DuckDB and `[n:]` the rest; BigQuery's `ARRAY_SLICE` counts from 0 and takes `-1` for the last element. Joining the pieces after the first `n - 1` with the delimiter gives back the rest of the string, since the split cut it at every occurrence. The split of a NULL string is NULL, its length too, and the `CASE` takes the `ELSE`. In the parameterized conversion the delimiter is bound each time it is written, five times on PostgreSQL, DuckDB and BigQuery and once on Spark. As the operand of an index the form is in parentheses: `(CASE ... END)[2]`, and `(CASE ... END)[SAFE_OFFSET(1)]` on BigQuery. The size of the list is the length of the form, with no `COALESCE`, as above. Run on PostgreSQL 16 and 17 and DuckDB 1.4.5, 1.5.6 and 2.0.0; BigQuery and Spark are written from their documentation.

Taking the first `n` pieces of `A` (`(regexp_split_to_array(name, '***=' || ' '))[1:2]`, `split(name, ' ', 2)` aside) has the right length and the wrong last piece: `"run test now".split(" ", 2)[1]` is `test now`, not `test` (`strings/split_limit_rest`, `strings/split_limit_rest_membership`). On BigQuery `ARRAY(SELECT x FROM UNNEST(SPLIT(s, d)) ...)` is also an empty array, of length 0, for a NULL `s` (`strings/split_limit_size_null`). `[1:-1]` for a limit of -1 is empty on PostgreSQL (`strings/split_limit_negative`).

A limit that is not a literal decides at run time which of the forms is right, and conversion must fail with `unsupported-expression` (`strings/split_limit_expression`). Ignoring it splits at every delimiter. On MySQL, SQLite and OpenSearch, which have no split, either failure may come first.

The cases are those beginning `strings/split_limit`. Before v0.15.0 no case gave a limit.

Before v0.14.1 `strings/split_size` and `strings/split_literal_size` expected `COALESCE(..., 0)` around the length on PostgreSQL, DuckDB, BigQuery and Spark, with `ARRAY_LENGTH(..., 1)` on PostgreSQL. No name in the fixtures is NULL, and their rows are the same.

## Joining a list

`l.join(d)` is `ARRAY_TO_STRING(l, d, '')` on PostgreSQL, `ARRAY_TO_STRING(l, d)` on DuckDB and BigQuery and `array_join(l, d)` on Spark (`strings/join`). MySQL has no function that joins the elements of a JSON array, and `join()` must fail there with `unsupported-dialect-feature`: `JSON_UNQUOTE(l)` is the JSON text of the list, `["admin", "dev"]`, whatever the delimiter, and `GROUP_CONCAT` over `JSON_TABLE` truncates its result at `group_concat_max_len`, 1024 bytes by default, and is NULL for an empty list, whose join is the empty string. Before v0.17.0 `strings/join` did not assert MySQL. SQLite is not asserted.

## `double()`

`double(x)` is a cast to the dialect's double type:

| Dialect | `double(x)` |
|---|---|
| postgresql | `CAST(x AS DOUBLE PRECISION)` |
| mysql | `CAST(x AS DOUBLE)` |
| sqlite | `CAST(x AS REAL)` |
| duckdb, spark, opensearch | `CAST(x AS DOUBLE)` |
| bigquery | `CAST(x AS FLOAT64)` |

On MySQL `CAST(x AS DECIMAL)` is `DECIMAL(10, 0)`, which rounds: `CAST('1.5' AS DECIMAL)` is 2 (8.0 and 8.4). `DOUBLE` as a cast target needs MySQL 8.0.17 or later, which every tested version is. See `casts/cast_double_string` and `casts/cast_double_int`; before v0.17.0 no case used `double()`.

CEL's `double()` of a string that is not a number fails. On PostgreSQL and DuckDB the cast fails the whole query, and on SQLite and MySQL it gives 0 (MySQL with a warning). No case covers it.

## Integer division

CEL's `/` between two ints truncates toward zero, `-7 / 2` being -3, and so does `/` between two uints. Its `%` gives the remainder with the sign of the dividend, `-7 % 2` being -1 (cel-spec, `doc/langdef.md`; Go's `/` and `%`). Each dialect has a form that does both, for a negative operand too:

| Dialect | `a / b` | `a % b` |
|---|---|---|
| postgresql | `a / b` | `MOD(a, b)` |
| mysql | `a DIV b` | `MOD(a, b)` |
| sqlite | `a / b` | `a % b` |
| duckdb | `a // b` | `MOD(a, b)` |
| bigquery | `DIV(a, b)` | `MOD(a, b)` |
| spark | `a div b` | `MOD(a, b)` |
| opensearch | `a / b` | `a % b` |

- **`/` of two integers** truncates on PostgreSQL (16, 17), SQLite and OpenSearch (3.5.0, two `LONG`s). MySQL's `/` gives a `DECIMAL` (`7 / 2` is 3.5000, 8.0 and 8.4) and DuckDB's a `DOUBLE` (1.4.5, 1.5.6, 2.0.0), BigQuery's a `FLOAT64` (GoogleSQL operators) and Spark's a `DOUBLE`, so `age / 7 = 4` selected nothing there.
- **The truncating forms.** MySQL's `DIV`, DuckDB's `//` (`-7 // 2` is -3 on 1.4.5, 1.5.6 and 2.0.0, and exact for a `BIGINT` beyond 2^53, where `CAST(TRUNC(a / b) AS BIGINT)` is not), BigQuery's `DIV` ("`DIV(12, -7)` is -1", GoogleSQL mathematical functions) and Spark's `div` (3.5.3 and 4.3.0, with and without `spark.sql.ansi.enabled`) truncate. `DIV`, `//` and `div` bind as tightly as `*` and associate to the left, so an operand is in parentheses where it would be for `/`: `(age - 40) DIV 7`, `age DIV 2 * 2`. BigQuery's `DIV` takes its operands as arguments, without parentheses.
- **`%`.** `MOD()` has the sign of the dividend on every dialect but OpenSearch, whose `MOD(-10, 7)` is 4, the sign of the divisor; its `%` has the sign of the dividend, `(age - 40) % 7` (3.5.0). PostgreSQL's `%`, MySQL's, DuckDB's and Spark's would serve as well as `MOD()`; the suite keeps `MOD()`, which it wrote before. SQLite's `MOD()` is a `REAL`: it reads its operands as doubles, so the remainder of an int above 2^53 is wrong, `MOD(9007199254741025, 4)` being 0.0 where it is 1 (3.51), and `CAST(MOD(...) AS INTEGER) / 2` casts a remainder already wrong. SQLite's `%` takes two `INTEGER`s and gives the remainder with the sign of the dividend, `-7 % 2` being -1, so on SQLite `%` is written `%`, with an operand in parentheses where it would be for `/`: `(age - 40) % 7`, `age % NULLIF(age - 30, 0)`, `(age + 9007199254740995) % 4 / 2` (`operators/int_modulo_large`, `operators/int_modulo_large_in_division`). Before v0.22.0 the suite wrote `MOD()` on SQLite; `operators/modulo`, `operators/int_modulo_negative` and `operators/int_modulo_by_expression` changed their SQLite text, with the same rows.
- **A JSON int.** A value of a `map<string,int>` variable is written as a number of the dialect's numeric type ([JSON numbers](#json-numbers)), a `numeric` on PostgreSQL and a `DOUBLE` on DuckDB and Spark, whose quotient is not truncated. As an operand of `/` or `%` it is cast to the dialect's integer type; see [JSON numbers](#json-numbers).

**Division by zero.** CEL fails where the divisor is 0, and the row is not selected ([`rows`](#rows)). The engines differ: PostgreSQL (16, 17), DuckDB 2.0.0, BigQuery (by its documentation) and Spark with ANSI mode (3.5.3, 4.3.0) fail the whole query ("division by zero", `DIVIDE_BY_ZERO`), and MySQL, SQLite, DuckDB 1.4.5 and 1.5.6, Spark without ANSI mode and OpenSearch give NULL. So:

- A divisor that is an int literal other than 0 is written as it stands.
- A divisor that is the literal 0, `age / 0` or `age % 0`, fails in CEL on every row, and conversion must fail with `invalid-arguments` on every dialect (`operators/int_division_by_zero`, `operators/int_modulo_by_zero`), as a negative literal offset to `indexOf` does ([`indexOf` with an offset](#indexof-with-an-offset)).
- Any other divisor is written `NULLIF(d, 0)`, which is NULL where CEL fails, on every engine and in every mode: `age / NULLIF(age - 30, 0)`, `age DIV NULLIF(age - 30, 0)`, `DIV(age, NULLIF(age - 30, 0))`, `MOD(age, NULLIF(age - 30, 0))`, `age % NULLIF(age - 30, 0)` on OpenSearch, which runs it on the current engine (3.5.0). `d` is written as an argument, without parentheses (`operators/int_division_by_expression`, `operators/int_modulo_by_expression`).

The literal is checked in the CEL expression. In the parameterized conversion it is bound as any int literal is, with no `NULLIF`, since conversion has already checked it.

`/` and `%` between doubles are not affected: CEL's double division is the engines' `/` of doubles ([Double literals](#double-literals)). The cases are those beginning `operators/int_division` and `operators/int_modulo`, and `timestamps/timestamp_of_int_division`, where the quotient is the argument of `timestamp()`. Before v0.21.0 no case divided two ints, `operators/modulo` took positive operands only, and its OpenSearch text was `MOD(5, 3) = 2`. A JSON uint has its own forms ([JSON uints](#json-uints)). Not covered: uint operands that are not JSON values; an int that overflows, such as the most negative int divided by -1, which CEL rejects.

## Timestamp literals

`timestamp(s)` of a string literal is `CAST(s AS TIMESTAMP WITH TIME ZONE)` on PostgreSQL, `CAST(s AS TIMESTAMPTZ)` on DuckDB and `CAST(s AS TIMESTAMP)` on BigQuery, Spark and OpenSearch, whatever its fraction of a second. On MySQL and SQLite the form depends on the fraction:

| Literal | mysql | sqlite |
|---|---|---|
| a whole second, or a fraction of zeros only | `CAST(s AS DATETIME)` | `datetime(s)` |
| a fraction of up to three digits, not all zeros | `CAST(s AS DATETIME(6))` | `strftime('%Y-%m-%d %H:%M:%f', s)` |
| a fraction of four to six digits | `CAST(s AS DATETIME(6))` | fails with `unsupported-dialect-feature` |

Trailing zeros do not count as digits: `.500` has one, and `.000` none. MySQL's `CAST(s AS DATETIME)` is `DATETIME(0)`, which rounds the fraction (`07.500` becomes `08`, 8.0 and 8.4); SQLite's `datetime()` drops it. Either way `created_at == timestamp("2024-03-08T15:25:07.123Z")` selected nothing (`timestamps/timestamp_literal_milliseconds`), and `getMilliseconds()` of the literal was 0 (`timestamps/timestamp_literal_getMilliseconds`). SQLite holds a timestamp as text: `strftime`'s `%f` writes seconds with three decimals, and keeps only milliseconds, so a finer literal would compare as another instant (`timestamps/timestamp_literal_microseconds`). It also writes `.000` for a whole second, whose text then equals no stored whole second, `2024-01-01 10:00:00`; so a whole second keeps `datetime()` (`timestamps/timestamp_literal_zero_fraction`). The fixtures store a SQLite timestamp without a fraction when it has none, as `datetime()` writes it, and with the digits it has otherwise.

The rule is for a literal. `timestamp(x)` of a string that is not a literal cannot take its form from a value known only when the query runs:

- On **MySQL** it is `CAST(x AS DATETIME(6))`, as a literal with a fraction is. A `DATETIME(6)` keeps up to six digits of a fraction in `x`, and is compared by value, so a whole second in `x` still equals a whole second stored. `CAST(x AS DATETIME)` is `DATETIME(0)` and rounds: `CAST(CONCAT('2024-05-01T08:00:07', '.100Z') AS DATETIME)` is `08:00:07`, which selects the row stored at 07 and not the one at 07.1 (8.0 and 8.4; `timestamps/compare_timestamp_of_concatenation`). MySQL reads the `T` and the trailing `Z` of an ISO 8601 string, as it does in a literal, with warning 1292 for the `Z` ("Truncated incorrect datetime value"). The suite accepts the warning: in a `SELECT` the value is right (8.0 and 8.4). In strict mode, the default, the same warning is an error in a statement that changes data, so a condition holding such a cast fails with error 1292 in `UPDATE`, `DELETE` and `INSERT ... SELECT`, for a literal as for a string that is not one. `'2024-05-01T08:00:07.100+00:00'` and `'2024-05-01 08:00:07.100'` cast without a warning.
- On **SQLite** it is `datetime(x)` outside a comparison, which drops a fraction in `x`: `%f` would break equality with every whole second stored. In a comparison of two timestamps it is `julianday(x)`, which keeps it ([Timestamp comparisons on SQLite](#timestamp-comparisons-on-sqlite)).

A fraction finer than a microsecond is not covered on any dialect. Before v0.17.0 no timestamp literal had a fraction. Before v0.19.0 the suite said `timestamp(x)` of a string that is not a literal kept `CAST(x AS DATETIME)` on MySQL, and no case covered it.

`timestamp(x)` of a timestamp is `x`, and on every dialect it is written as `x` alone: `timestamp(updated_at) == updated_at` is `updated_at = updated_at`, and `julianday(updated_at) = julianday(updated_at)` on SQLite. A cast of a timestamp is not the identity everywhere: `CAST(updated_at AS DATETIME)` on MySQL rounds the column's fraction, and selects only the row stored at a whole second (8.0 and 8.4), and `datetime(updated_at)` on SQLite drops it (`timestamps/compare_timestamp_of_timestamp`). Before v0.19.0 no case had `timestamp()` of a timestamp.

On SQLite the SQLite column of the table is the form of a literal outside a comparison, such as the operand of an accessor (`timestamps/timestamp_literal_getMilliseconds`). In a comparison of two timestamps the literal is an argument of `julianday()`, as it is written ([Timestamp comparisons on SQLite](#timestamp-comparisons-on-sqlite)). A fraction of four to six digits fails there too.

## Timestamps from numbers

`timestamp(n)` of an int is the instant `n` seconds after the Unix epoch, 1970-01-01T00:00:00Z (cel-spec, `doc/langdef.md`, the int-to-timestamp conversion). It is written with each dialect's function from Unix seconds, whether `n` is a literal or any other int expression:

| Dialect | `timestamp(n)` |
|---|---|
| postgresql | `to_timestamp(n)` |
| mysql | `TIMESTAMP '1970-01-01 00:00:00' + INTERVAL n SECOND` |
| sqlite | `datetime(n, 'unixepoch')`, and `julianday(n, 'unixepoch')` in a comparison |
| duckdb | `to_timestamp(n)` |
| bigquery | `TIMESTAMP_SECONDS(n)` |
| spark | `CAST(n AS TIMESTAMP)` |
| opensearch | `FROM_UNIXTIME(n)` |

`n` is written as it stands, without parentheses, since it is the argument of a function: `timestamp(age * 60000000)` is `to_timestamp(age * 60000000)`. On MySQL it is the quantity of an `INTERVAL`, which MySQL reads whole, as in [Intervals](#intervals): `TIMESTAMP '1970-01-01 00:00:00' + INTERVAL age * 60000000 SECOND`.

The cast of a string is wrong for a number on every engine but Spark, and the libraries wrote it: PostgreSQL rejects `CAST(1704067200 AS TIMESTAMP WITH TIME ZONE)` ("cannot cast type integer to timestamp with time zone", 16 and 17), DuckDB rejects `CAST(1704067200 AS TIMESTAMPTZ)` ("Unimplemented type for cast", 1.4.5, 1.5.6 and 2.0.0), MySQL's `CAST(1704067200 AS DATETIME(6))` is NULL (8.0 and 8.4), and OpenSearch's `CAST(1704067200 AS TIMESTAMP)` fails ("cast_to_timestamp function expected {[STRING],[DATE],[TIME],[TIMESTAMP]}, but got [INTEGER]", 3.5.0). BigQuery has no conversion from `INT64` to `TIMESTAMP` (GoogleSQL conversion rules) and takes `TIMESTAMP_SECONDS` (GoogleSQL timestamp functions). SQLite reads a bare number as a Julian day number, not as Unix seconds: `julianday(1704067200)` and `datetime(1704067200)` are out of range and NULL, so `julianday(n)` and `julianday(datetime(n))` select nothing, and `datetime(n)` outside a comparison is NULL. The `'unixepoch'` modifier reads the number as seconds since 1970. Spark's `CAST(n AS TIMESTAMP)` of a `BIGINT` or an `INT` reads seconds, with and without `spark.sql.ansi.enabled` (3.5.3 and 4.3.0); `timestamp_seconds(n)` gives the same.

`to_timestamp` is a `timestamp with time zone` on PostgreSQL and a `TIMESTAMP WITH TIME ZONE` on DuckDB. MySQL's form is a `DATETIME`, the epoch moved by `n` seconds.

**MySQL.** `TIMESTAMP '1970-01-01 00:00:00' + INTERVAL n SECOND` is the `DATETIME` that holds the instant in UTC, as the fixtures' columns do ([Tested engines](#tested-engines)), whatever the session's `time_zone`, and is right for a negative `n`: `INTERVAL -1 SECOND` gives `1969-12-31 23:59:59` (8.0 and 8.4). Before v0.21.0 the suite wrote `FROM_UNIXTIME(n)`, which is wrong in two ways: it writes the instant in the session's `time_zone`, so that with `SET time_zone = '+02:00'` `FROM_UNIXTIME(1704067200)` is `2024-01-01 02:00:00`, two hours from the UTC `DATETIME` a column holds, and `timestamp(n) == created_at` selected nothing; and it is NULL for a negative `n`. The cases were run with `SET time_zone = '+02:00'` as well as in UTC, and select the same rows (8.0 and 8.4). A literal is not affected by the zone either: `CAST('2024-01-01T00:00:00Z' AS DATETIME)` is `2024-01-01 00:00:00` in any session, the offset being dropped.

The form is an expression of `+`, and composes as one:

- Compared with a timestamp, it is an operand as it stands, `created_at > TIMESTAMP '1970-01-01 00:00:00' + INTERVAL 1704067200 SECOND`; `+` binds more tightly than a comparison.
- As the operand of an accessor it is the argument of `EXTRACT`, without parentheses: `EXTRACT(YEAR FROM TIMESTAMP '1970-01-01 00:00:00' + INTERVAL age * 60000000 SECOND)` (`timestamps/timestamp_of_int_getFullYear`).
- Moved by a duration or an interval it takes the next `INTERVAL` after it: `timestamp(n) + duration("1h")` is `TIMESTAMP '1970-01-01 00:00:00' + INTERVAL n SECOND + INTERVAL 1 HOUR`, and `- duration("1h")` `... - INTERVAL 1 HOUR`, which MySQL reads from the left (8.0 and 8.4). On SQLite the same move is a modifier after `'unixepoch'`, `julianday(n, 'unixepoch', '+1 hours')` in a comparison and `strftime('%Y-%m-%d %H:%M:%f', datetime(n, 'unixepoch'), '+1 hours')` outside one ([Durations](#durations)). No case moves a timestamp from a number.

The cases are `timestamps/timestamp_of_int_compare`, `timestamps/timestamp_of_int_expression`, `timestamps/timestamp_of_int_getFullYear`, `timestamps/timestamp_of_negative_int_getFullYear`, `timestamps/timestamp_of_int_division`, `json/json_int_timestamp` and `json/json_int_in_timestamp`. Before v0.20.0 no case had `timestamp()` of a number; before v0.21.0 the MySQL text was `FROM_UNIXTIME(n)`, and no case had a negative `n`. OpenSearch's `FROM_UNIXTIME` is NULL for a negative `n` (3.5.0), and `timestamps/timestamp_of_negative_int_getFullYear` excepts OpenSearch from its rows ([Tested engines](#tested-engines)). Not covered: `n` bound as a parameter, and `int(timestamp)` of the result.

## Timestamp comparisons on SQLite

SQLite holds a timestamp as text, and compares text character by character. Text compares as time only when both values are written with the same number of digits in their fraction. `2024-05-01 08:00:07.1` is the instant `2024-05-01 08:00:07.100`, and as text it is less than it, a prefix; `2024-06-01 00:00:00.000` equals the whole second `2024-06-01 00:00:00` and is greater as text. The stored value may be written either way: the fixtures write each with the digits it has, and a database may hold any of them. `datetime(x, m)` also drops the fraction of `x`.

So on SQLite a comparison of two timestamps, by `==`, `!=`, `<`, `<=`, `>` or `>=`, compares the `julianday()` of each side, whatever the sides are:

| Operand | postgresql | sqlite |
|---|---|---|
| a column or other timestamp expression `x` | `x` | `julianday(x)` |
| a literal `timestamp(s)`, with any fraction of up to three digits | `CAST(s AS TIMESTAMP WITH TIME ZONE)` | `julianday(s)` |
| a timestamp and a duration or an interval, `x + d`, `x - d` | `x + INTERVAL ...` | `julianday(x, m)` |
| `timestamp(x)` of a string that is not a literal, or of a `dyn` value such as a field of a JSON column | `CAST(x AS TIMESTAMP WITH TIME ZONE)` | `julianday(x)` |
| `timestamp(x)` of a timestamp `x` | `x` | as `x` alone: `julianday(x)` for a column |
| `timestamp(n)` of an int `n` | `to_timestamp(n)` | `julianday(n, 'unixepoch')` |

`m` is the modifier of the duration ([Durations](#durations)), and `julianday()` takes the modifiers `datetime()` takes: `created_at - duration("60m") < timestamp("2024-01-01T00:00:00Z")` is `julianday(created_at, '-1 hours') < julianday('2024-01-01T00:00:00Z')`. The literal is written as it is, with its `T` and `Z`, which `julianday()` reads; the `strftime()` and `datetime()` forms of [Timestamp literals](#timestamp-literals) are not used in a comparison. SQLite computes a time to the millisecond, and two values in the same millisecond have the same `julianday()`, so the comparison is exact to the millisecond, as the `%f` form was. The null-safe forms of [NULL columns](#null-columns) apply to the two `julianday()` values.

`timestamp(x)` that is not of a literal is written from `x` itself: `timestamp("2024-05-01T08:00:07" + ".100Z") == updated_at` is `julianday('2024-05-01T08:00:07' || '.100Z') = julianday(updated_at)`, `timestamp(page.seen)` of a JSON field is `julianday(json_extract(page, '$.seen'))`, and `timestamp(updated_at)` is `julianday(updated_at)`; with a duration, `julianday(x, m)`. It is never `julianday(datetime(x))`: `datetime()` drops the fraction of `x` before `julianday()` reads it, and `timestamp(updated_at) == updated_at` then selects only the row stored at a whole second (`timestamps/compare_timestamp_of_concatenation`, `timestamps/compare_timestamp_of_timestamp`). `timestamp(n)` of an int is `julianday(n, 'unixepoch')` ([Timestamps from numbers](#timestamps-from-numbers)). Not covered: a `dyn` value, which no fixture holds as a timestamp.

`julianday()` is in every version of SQLite. `unixepoch(x, 'subsec')` would serve as well, from SQLite 3.42.

The cases are those beginning `timestamps/compare_` (`updated_at` holds fractions of one, two and three digits), `timestamps/timestamp_compare_literal`, `timestamps/timestamp_sub_duration`, `timestamps/timestamp_literal_milliseconds`, `timestamps/timestamp_literal_zero_fraction` and those in `cases/durations.yaml`. Before v0.18.0 the SQLite text compared the text of the two sides: `created_at > datetime('2024-06-01T00:00:00Z')`, `created_at = strftime('%Y-%m-%d %H:%M:%f', '2024-03-08T15:25:07.123Z')`, `datetime(created_at, '-1 hours') <= datetime('2021-09-01T18:00:00Z')`. The seven cases that expected it changed their SQLite text; their rows are the same. Not covered: a timestamp bound as a parameter, which is `julianday(?)` by the same rule, and a comparison of `sql.datetime` values in the `sql-datetime` environment.

**Milliseconds.** SQLite keeps no more than the millisecond: `julianday('2024-06-01 12:00:00.2504')` equals `julianday('2024-06-01T12:00:00.250Z')`, so `created_at == timestamp("2024-06-01T12:00:00.250Z")` selects row 26 there, which CEL does not. OpenSearch's `date` keeps milliseconds too, and selects it (3.5.0). `timestamps/compare_finer_than_millisecond_stored` excepts both from its rows; see [Tested engines](#tested-engines).

## Durations

A duration added to or subtracted from a timestamp is an interval. A duration that is not a whole number of seconds has these forms:

| Dialect | `x + duration("100ms")` | `x - duration("1500ms")` |
|---|---|---|
| postgresql | `x + INTERVAL '100 MILLISECOND'` | `x - INTERVAL '1500 MILLISECOND'` |
| mysql | `x + INTERVAL 100000 MICROSECOND` | `x - INTERVAL 1500000 MICROSECOND` |
| sqlite | `julianday(x, '+0.1 seconds')` in a comparison | `julianday(x, '-1.5 seconds')` in a comparison |
| duckdb | `x + INTERVAL 100 MILLISECOND` | `x - INTERVAL 1500 MILLISECOND` |
| bigquery | `TIMESTAMP_ADD(x, INTERVAL 100 MILLISECOND)` | `TIMESTAMP_SUB(x, INTERVAL 1500 MILLISECOND)` |
| spark | `x + INTERVAL 100 MILLISECOND` | `x - INTERVAL 1500 MILLISECOND` |
| opensearch | `DATE_ADD(x, INTERVAL 100000 MICROSECOND)` | `DATE_SUB(x, INTERVAL 1500000 MICROSECOND)` |

- **MySQL** has no `MILLISECOND` unit: `INTERVAL 100 MILLISECOND` is a syntax error on 8.0 and 8.4. The duration is a number of microseconds. `INTERVAL 0.1 SECOND` also runs, but the microseconds are the same for every duration and need no decimal.
- **OpenSearch** has no `MILLISECOND` unit either ("No enum constant ... MySqlIntervalUnit.MILLISECOND", 3.5.0), and takes `MICROSECOND`.
- **SQLite** has no millisecond modifier: `'+100 milliseconds'` is not a modifier, and `datetime()` and `julianday()` give NULL for it. The duration is a number of seconds with its fraction, written with the fewest digits, `'+0.1 seconds'`, `'-1.5 seconds'`. In a comparison it is a modifier of `julianday()` ([Timestamp comparisons on SQLite](#timestamp-comparisons-on-sqlite)), and outside one of `strftime('%Y-%m-%d %H:%M:%f', ...)` (below); `datetime(x, '+0.1 seconds')` would drop the fraction of the result. A duration that is not a whole number of milliseconds fails (below).

PostgreSQL, DuckDB, BigQuery (by its documentation) and Spark (3.5.3) read `MILLISECOND`. See `durations/timestamp_plus_milliseconds` and `durations/timestamp_minus_milliseconds`; before v0.18.0 no case had a duration of less than a second.

**Outside a comparison on SQLite.** A timestamp moved by a duration or an interval, such as the operand of an accessor, is `strftime('%Y-%m-%d %H:%M:%f', x, m)`, whatever the modifier and whatever `x` is: `datetime(x, m)` drops any fraction of a second, the one `x` holds as well as one the modifier adds, and `datetime()` is not used for arithmetic on a timestamp. `(updated_at + duration("1h")).getMilliseconds()` is `CAST(substr(strftime('%f', strftime('%Y-%m-%d %H:%M:%f', updated_at, '+1 hours')), 4) AS INTEGER)`, which is 100 for row 1, at 07.1 seconds, where `datetime(updated_at, '+1 hours')` gave 0. Each move is one call, so moves nest: `(updated_at + duration("1h") + duration("100ms"))` is `strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', updated_at, '+1 hours'), '+0.1 seconds')`. The operand keeps its own form: a timestamp literal that is a whole second is `datetime(s)` ([Timestamp literals](#timestamp-literals)), so `timestamp("2024-03-08T15:25:07Z") + duration("100ms")` is `strftime('%Y-%m-%d %H:%M:%f', datetime('2024-03-08T15:25:07Z'), '+0.1 seconds')`. A date, a time and a datetime of the `sql-datetime` environment keep `date(x, m)`, `time(x, m)` and `datetime(x, m)` ([Intervals](#intervals)). In a comparison the form is `julianday(x, m)` as above. The cases are `durations/timestamp_plus_milliseconds_getMilliseconds`, `durations/timestamp_plus_whole_milliseconds_getMilliseconds`, `durations/literal_plus_milliseconds_getMilliseconds`, `durations/timestamp_plus_hours_getMilliseconds` and `durations/timestamp_plus_hours_then_milliseconds_getMilliseconds`. Before v0.19.0 the suite wrote arithmetic on a timestamp outside a comparison as `datetime(x, m)` ([Intervals](#intervals)); no case had it, and no existing expectation changed.

**Durations finer than a dialect keeps.** No dialect keeps less than a microsecond, so a duration whose value is not a whole number of microseconds, such as `duration("1ns")` or `duration("1500ns")`, fails with `unsupported-dialect-feature` on every dialect: the libraries wrote `INTERVAL '0 MICROSECOND'` and `INTERVAL 0 MICROSECOND`, which add nothing (`durations/timestamp_plus_nanosecond`). SQLite computes a time to the millisecond: `strftime('%Y-%m-%d %H:%M:%f', '2024-05-01 08:00:07.1', '+0.0015 seconds')` is `2024-05-01 08:00:07.102`, not `07.1015`. So on SQLite a duration whose value is not a whole number of milliseconds, such as `duration("1500us")`, added to or subtracted from a timestamp, in a comparison or outside one, fails with `unsupported-dialect-feature` too, as a timestamp literal with four to six digits in its fraction does ([Timestamp literals](#timestamp-literals)). `duration("1500ms")` is a whole number of milliseconds and converts. The other dialects keep microseconds, and write a whole number of them as before: `INTERVAL '1500 MICROSECOND'` on PostgreSQL, `INTERVAL 1500 MICROSECOND` on MySQL, DuckDB, BigQuery and Spark, `DATE_ADD(x, INTERVAL 1500 MICROSECOND)` on OpenSearch (`durations/timestamp_plus_microseconds`, `durations/timestamp_plus_microseconds_getMilliseconds`). Before v0.19.0 the suite called a duration finer than a millisecond inexact on SQLite and covered none.

**Durations outside timestamp arithmetic.** A duration that is not added to or subtracted from a timestamp, such as either side of `duration("1500ms") > duration("1s")`, and the difference of two timestamps, `updated_at - created_at`, which is a duration, are intervals on PostgreSQL, DuckDB, BigQuery and Spark, and compare by length: `INTERVAL '1500 MILLISECOND' > INTERVAL '1 SECOND'`, `updated_at - created_at > INTERVAL 2904 HOUR` (PostgreSQL 16 and 17, DuckDB 1.4.5, 1.5.6 and 2.0.0, Spark 3.5.3 and 4.3.0; BigQuery by its documentation, `TIMESTAMP - TIMESTAMP` being an `INTERVAL`). On MySQL, SQLite and OpenSearch such a duration fails with `unsupported-dialect-feature`, whatever its precision:

- **MySQL** has no interval value: `INTERVAL 10 SECOND > INTERVAL 9 SECOND` is a syntax error, and `updated_at - created_at` is a number made of the digits of each `DATETIME` (8.0 and 8.4).
- **SQLite** has no interval either; a duration is a modifier, and `'+10 seconds' > '+9 seconds'` compares text and is false. `updated_at - created_at` subtracts the text, the difference of the years.
- **OpenSearch** compares an interval of microseconds wrongly, `INTERVAL 1500000 MICROSECOND > INTERVAL 1 SECOND` selecting nothing, and has no `-` of two timestamps (3.5.0).

So on SQLite a duration finer than a millisecond fails outside timestamp arithmetic as any other duration does, not for its precision. The rule holds wherever a duration is a value: compared, a member of a list (`duration("1h") in [duration("60m"), duration("2h")]`, `durations/duration_in_list`), or a branch of a conditional that is compared (`durations/conditional_duration_compare`). On SQLite `'+60 minutes' IN (... '+1 hours' ...)` compared text and was false. The cases are `durations/duration_compare_milliseconds`, `durations/duration_compare_seconds`, `durations/duration_compare_microseconds`, `durations/timestamp_difference_compare` and those two. Before v0.20.0 no case compared two durations or took the difference of two timestamps. Not covered: a duration as an operand of arithmetic other than with a timestamp, such as `duration("1s") + duration("2s") > duration("2s")`.

**A timestamp moved by a computed duration.** A duration added to or subtracted from a timestamp need not be a literal:

- **A sum or difference of durations** moves the timestamp by each in turn, with the sign each has in the whole: `x + (d1 + d2)` is `x + d1 + d2`, `x - (d1 + d2)` is `x - d1 - d2`, and `x - (d1 - d2)` is `x - d1 + d2`. A duration has a fixed length, so the order does not matter. Each move takes the form of a literal duration, so on BigQuery and OpenSearch the calls nest, `TIMESTAMP_SUB(TIMESTAMP_SUB(created_at, INTERVAL 1 HOUR), INTERVAL 1 MINUTE)` and `DATE_SUB(DATE_SUB(created_at, INTERVAL 1 HOUR), INTERVAL 1 MINUTE)`; on PostgreSQL, MySQL, DuckDB and Spark they follow each other, `created_at - INTERVAL 1 HOUR - INTERVAL 1 MINUTE`; and on SQLite, in a comparison, the modifiers follow each other in one `julianday()`, `julianday(created_at, '-1 hours', '-1 minutes')`, as for `x + d1 + d2` written so in CEL. The libraries wrote `created_at - INTERVAL 1 HOUR + INTERVAL 1 MINUTE`, which adds the minute, and `TIMESTAMP_SUB(x, INTERVAL 1 HOUR + INTERVAL 1 MINUTE)`, `DATE_SUB(x, INTERVAL 1 HOUR + INTERVAL 1 MINUTE)` and `julianday(x, '-1 hours' + '+1 minutes')`, which fail (BigQuery by its documentation, OpenSearch 3.5.0) or, on SQLite, make the modifier the number 0, for which `julianday()` is NULL (`durations/timestamp_plus_duration_sum`, `durations/timestamp_minus_duration_sum`). `created_at + (INTERVAL 1 HOUR + INTERVAL 1 MINUTE)` is a syntax error on MySQL (8.0 and 8.4) and fails on OpenSearch (3.5.0).
- **A conditional of durations** is an interval value on PostgreSQL, DuckDB, BigQuery and Spark, and the timestamp is moved by it with `+` or `-`: `created_at + (CASE age > 30 WHEN TRUE THEN INTERVAL '1 HOUR' WHEN FALSE THEN INTERVAL '2 HOUR' END)`. On BigQuery that is the interval operator, `TIMESTAMP + INTERVAL` (GoogleSQL interval arithmetic operators), since `TIMESTAMP_ADD` takes only `INTERVAL n unit` with `n` an `INT64`. On SQLite the branches are modifiers and the `CASE` is the modifier, `julianday(created_at, (CASE age > 30 WHEN TRUE THEN '+1 hours' WHEN FALSE THEN '+2 hours' END))`; on OpenSearch the branches are intervals, `DATE_ADD(created_at, (CASE ... END))`, which runs on the current engine (3.5.0). MySQL has no interval value, and `CASE ... THEN INTERVAL 1 HOUR ...` is a syntax error (8.0 and 8.4): the conditional fails there with `unsupported-dialect-feature` (`durations/timestamp_plus_conditional_duration`). A NULL condition makes the `CASE`, and so the moved timestamp, NULL, as CEL fails.

Not covered: a duration that is a column, the difference of two timestamps added to a third, and a sum inside a conditional or a conditional inside a sum. Before v0.21.0 no case moved a timestamp by anything but a literal duration.

## Duration accessors

`getHours()`, `getMinutes()`, `getSeconds()` and `getMilliseconds()` of a duration are the whole number of hours, minutes, seconds and milliseconds in it, truncated toward zero: 90 minutes is 1 hour, 90 minutes and 5400 seconds, and `duration("1500ms").getMilliseconds()` is 1500 (cel-spec, `doc/langdef.md`; cel-go). They are not the fields of a timestamp. `EXTRACT(MINUTE FROM INTERVAL '90 MINUTE')` is the minutes field, 30, on PostgreSQL (16, 17), DuckDB (1.4.5, 1.5.6, 2.0.0) and Spark (3.5.3, 4.3.0), and the libraries wrote it. So an accessor of a duration `d` is its length, divided:

| Dialect | `d.getMinutes()` | others |
|---|---|---|
| postgresql | `TRUNC(EXTRACT(EPOCH FROM d) / 60)` | `/ 3600` for hours, `TRUNC(EXTRACT(EPOCH FROM d))` for seconds, `TRUNC(EXTRACT(EPOCH FROM d) * 1000)` for milliseconds |
| duckdb | `epoch_us(d) // 60000000` | divisors 3600000000, 1000000 and 1000 |
| bigquery | `DIV(UNIX_MICROS(TIMESTAMP_MICROS(0) + d), 60000000)` | divisors 3600000000, 1000000 and 1000 |
| spark | `unix_micros(timestamp_micros(0) + d) div 60000000` | as for BigQuery, with `div` |

`EXTRACT(EPOCH FROM d)` is the length of `d` in seconds, with its fraction, on PostgreSQL, a `numeric` and exact (16, 17). On DuckDB it is a `DOUBLE`, and a duration that is not a whole number of seconds loses its last digit: `TRUNC(EXTRACT(EPOCH FROM INTERVAL 1001 MILLISECOND) * 1000)` is 1000 (1.4.5, 1.5.6, 2.0.0). `epoch_us(d)` is the length of `d` in whole microseconds, a `BIGINT`, on all three versions, a difference of two timestamps too, and `//` truncates it toward zero, so DuckDB divides it as BigQuery and Spark divide theirs (`durations/duration_getSeconds_exact`, `durations/duration_getMilliseconds_exact`). Before v0.23.0 the DuckDB form was PostgreSQL's; `durations/duration_getMinutes_total`, `durations/duration_getSeconds_total`, `durations/duration_getMilliseconds_total` and `durations/timestamp_difference_getHours` changed their DuckDB text, with the same rows. Spark has no length of a day-time interval; `timestamp_micros(0) + d` is the epoch moved by `d`, and `unix_micros` of it is the length of `d` in microseconds, whatever the session's time zone (3.5.3 and 4.3.0, with and without ANSI mode, in a session at `America/New_York` too). The BigQuery form is written from its documentation, with the `TIMESTAMP + INTERVAL` operator. `d` is a literal, `INTERVAL '90 MINUTE'`, or the difference of two timestamps, `updated_at - created_at`, in parentheses where it is an operand of `+`: `(updated_at - created_at).getHours()` on row 4, a negative -747.99 hours, is -747, where `EXTRACT(HOUR ...)` is -3 and `FLOOR` would give -748 (`durations/timestamp_difference_getHours`).

**An accessor in arithmetic.** An accessor is an int. As an operand of `/` or `%` the PostgreSQL form, a `numeric`, is cast to `BIGINT`, as a JSON int is ([JSON numbers](#json-numbers)), so that the division truncates: `CAST(TRUNC(EXTRACT(EPOCH FROM INTERVAL '30 SECOND')) AS BIGINT) / 4` is 7, where the `numeric` gave 7.5. The forms of DuckDB, BigQuery and Spark are integers already. Where the form is a division, on DuckDB and Spark, it is in parentheses as an operand of any arithmetic: `(epoch_us(INTERVAL 30 SECOND) // 1000000) // 4`, `(unix_micros(timestamp_micros(0) + INTERVAL 90 MINUTE) div 60000000) + age` (`durations/duration_getSeconds_divided`, `durations/duration_getMinutes_plus_column`). An accessor plus an int is addition, never concatenation ([Addition and concatenation](#addition-and-concatenation)).

A duration accessor reads a duration as a value, and fails with `unsupported-dialect-feature` on MySQL, SQLite and OpenSearch, as any duration outside timestamp arithmetic does ([Durations](#durations)). The cases are `durations/duration_getMinutes_total`, `durations/duration_getSeconds_total`, `durations/duration_getMilliseconds_total` and `durations/timestamp_difference_getHours`. Before v0.22.0 no case took an accessor of a duration.

## Indexes into lists of strings on MySQL

On MySQL a list is JSON, and `JSON_EXTRACT` of an element of a list of strings is the JSON string with its quotes. A comparison with a string reads it correctly, `JSON_EXTRACT(string_list, '$[0]') = 'a'` being true for `["a"]`, but a concatenation keeps the quotes: `CONCAT(JSON_EXTRACT(string_list, '$[0]'), name)` is `"a"Alice` (8.0, 8.4). So an element of a list of strings is read as text, as a JSON key is ([JSON lists](#json-lists)): `string_list->>'$[0]'` for a list column at a literal index, and `JSON_UNQUOTE(JSON_EXTRACT(l, p))` for any other list or index, a `map()` or `filter()` result, a literal list, or a computed path `CONCAT('$[', i, ']')`. An element that is itself a list, of a list of lists, stays JSON, and only the last index is read as text: `JSON_UNQUOTE(JSON_EXTRACT(JSON_EXTRACT(JSON_ARRAY(JSON_ARRAY('a')), '$[0]'), '$[0]'))`. An element of a list of ints keeps `JSON_EXTRACT`, which arithmetic and comparisons read as a number. SQLite's `json_extract` gives a string element as text already. The cases are `arrays/list_var_index` (MySQL and SQLite asserted from v0.23.0), `arrays/list_index_concat_column`, `arrays/list_index_computed_concat_column`, `arrays/list_of_lists_index_concat_column`, `comprehensions/map_index_concat_column` and `comprehensions/filter_index_concat_column`.

## Addition and concatenation

`+` adds numbers and joins strings and lists, and which it does is the type of its operands in CEL, not the form of their SQL. A call or an accessor whose result is an int is a number, whatever the other operand: `duration("90m").getMinutes() + age`, `created_at.getHours() + age`, `size(name) + age` and `name.indexOf("l") + age` are additions (`durations/duration_getMinutes_plus_column`, `timestamps/timestamp_getHours_plus_column`, `strings/size_plus_column`, `strings/index_of_plus_column`), and so is an element of a list of ints, `scores.map(page, page)[0] + age`, where the iteration variable has the name of a JSON variable (`comprehensions/map_index_shadowing_json_variable_plus_column`). A call whose result is a string is a string, with no literal on either side to say so: `string(age) + name`, `name.lowerAscii() + name`, `name.split(",")[0] + name`, `name + page.title`, `name + doc.labels[0]` and an element of a list of strings, of a `map()` or `filter()` of one, or of a list of lists, are concatenations (`strings/string_of_int_concat_column`, `strings/lower_ascii_concat_column`, `strings/split_index_concat_column`, `json/json_value_concat_column`, `json/json_list_index_concat_column`, and the cases of [Indexes into lists of strings on MySQL](#indexes-into-lists-of-strings-on-mysql)). An element of a `dyn` JSON list beside a string is a string, by the other operand (`json/json_dyn_variable_filter_index_concat_column`). A library classified some of these by whether an operand was a literal, and wrote a concatenation of an accessor and an int. The cases use a column as the other operand, so that no literal says which. A conditional with a conditional branch, as an operand of `||` or of `CONCAT`, is in parentheses, its inner conditional written as it stands (`strings/concat_nested_conditional`).

**Columns of the text family.** A column is a string operand when its declared type is of the text family. A port with a type checker knows it from the CEL type; a port without one reads it from the declared type, the `type` of a schema column, or the type of a dataset column where the port builds its schema from the dataset ([Environments](#environments)). The text family is these names, compared without regard to case, with or without a length or other argument in parentheses (`varchar(255)`, `CHAR(1)`):

| Names | Where they come from |
|---|---|
| `string` | CEL, the datasets, BigQuery, Spark |
| `text`, `varchar`, `char`, `character`, `character varying`, `bpchar` | SQL; `bpchar` is PostgreSQL's name for `char` |
| `tinytext`, `mediumtext`, `longtext` | MySQL |
| `keyword` | OpenSearch |

So two such columns joined by `+` are a concatenation, whatever their spelling: `name + name` is `name || name`, `product.name + product.name` `product.name || product.name`, where a port without a type checker wrote `+` and added two strings (`strings/string_columns_concat`, `strings/schema_text_columns_concat`); `product.name + product.slug`, `slug` declared `character varying`, is `product.name || product.slug` (`strings/schema_varchar_column_concat`); and a text column plus a JSON value, which is `dyn`, is a concatenation with the value read as text, `product.name || (product.metadata->>'brand')` (`strings/schema_text_column_concat_json_value`). A column with no declared type is not a string, and says nothing of `+`. Before v0.24.0 the suite did not say which type names were strings.

## Computed list indexes

`l[i]` with an index that is not an integer literal is, with `i` written as any expression:

| Dialect | `[10, 20, 30][i]` |
|---|---|
| postgresql | `(ARRAY[10, 20, 30])[i + 1]` |
| mysql | `JSON_EXTRACT(JSON_ARRAY(10, 20, 30), CONCAT('$[', i, ']'))` |
| sqlite | `json_extract(json_array(10, 20, 30), '$[' \|\| (i) \|\| ']')` |
| duckdb | `[10, 20, 30][i + 1]` |
| bigquery | `[10, 20, 30][SAFE_OFFSET(i)]` |
| spark | `get(array(10, 20, 30), i)` |

On Spark `L[i]` fails the whole query with ANSI mode, the default from Spark 4.0, wherever one row indexes past the end ("INVALID_ARRAY_INDEX", 3.5.3 and 4.3.0); `get(L, i)`, from Spark 3.4, counts from 0 and is NULL past the end with and without ANSI mode, as CEL fails there. Every list index is written `get(L, i)` on Spark, a literal one too: `get(array(1, 2, 3), 0)`, `get(string_list, 0)`, `get(split(name, ' ', 2), 1)`. Before v0.22.0 the Spark text was `L[i]`; `arrays/list_index_literal`, `arrays/list_var_index`, `arrays/list_index_computed` and `strings/split_limit_rest` changed, with the same rows. On SQLite `||` binds more tightly than every other binary operator, so the index is always in parentheses: `'$[' || json_array_length(string_list) + 1 || ']'` is `('$[' || ...) + (1 || ']')`, a number, and `json_extract` fails ("bad JSON path"). On the other dialects the index is an operand of its own (an argument of `CONCAT`, or the inside of a subscript or of `SAFE_OFFSET`) and needs none. OpenSearch has no list index, and it fails with `unsupported-dialect-feature`. See `arrays/list_index_computed`; before v0.17.0 no case had a computed index.

On BigQuery `L[OFFSET(i)]` fails the whole query wherever one row indexes past the end ("Produces an error if the index is out of range", GoogleSQL operators, array subscript operator), as `L[i]` does on Spark with ANSI mode, where CEL fails on that row only; `L[SAFE_OFFSET(i)]` counts from 0 and is NULL past the end, as CEL fails there. Every list index is written `L[SAFE_OFFSET(i)]` on BigQuery, a literal one too: `[1, 2, 3][SAFE_OFFSET(0)]`, `string_list[SAFE_OFFSET(0)]`, `ARRAY(SELECT ...)[SAFE_OFFSET(0)]`, `SPLIT(name, ',')[SAFE_OFFSET(0)]`. An index beside a JSON null test is an operand that may fail, and its NULL past the end keeps the null branch from being taken ([Missing keys and JSON null](#missing-keys-and-json-null); `json/json_null_value_computed_index_not_equals`). A JSON list is indexed by its path, `JSON_VALUE(doc, '$.labels[0]')`, which is NULL past the end already. BigQuery is checked as text only. Before v0.26.0 the BigQuery text was `L[OFFSET(i)]`; `arrays/list_index_literal`, `arrays/list_var_index`, `arrays/list_index_computed`, `arrays/list_index_concat_column`, `arrays/list_index_computed_concat_column`, `comprehensions/map_index_concat_column`, `comprehensions/filter_index_concat_column`, `comprehensions/map_index_shadowing_json_variable_plus_column`, `json/json_dyn_variable_filter_index_concat_column`, `json/json_dyn_variable_map_index_concat_column`, `strings/split_limit_rest` and `strings/split_index_concat_column` changed.

## JSON access on DuckDB

Before 2.0, DuckDB parses `->` and `->>` with lower precedence than whatever stands to their left in the same expression. Tested on 1.4.5 and 1.5.6:

- `age > 30 AND page->>'title' = 'test'` is read with `age > 30 AND page` as the left operand of `->>`, and fails ("Failed to cast value to numerical"). So does `x OR page->>'title' = 'test'`, and `NOT page->>'title' = 'test'`.
- `'test' = page->>'title'` is read as `('test' = page)->>'title'`, and fails ("Malformed JSON"). Parentheses around the whole comparison do not help.
- `page->>'title' = 'test'` on its own, or first inside a pair of parentheses, is read correctly.

2.0.0 reads all of these correctly. A form right on every tested version parenthesises the access, so on DuckDB a single-step JSON access is written in parentheses when it is an operand of a comparison, except in two places where nothing can precede it:

- the comparison is the whole condition and the access is its left operand: `page->>'title' = 'test'` (`basic/field_select`, `json/json_field_access`). The `WHERE` of a comprehension's subquery is a whole condition in this sense: `... AS _t(v) WHERE v->>'color' = 'red'` (`json/json_dyn_list_objects_exists`);
- the comparison is the whole of a parenthesised group, as the operand of `NOT` is: `NOT (page->>'title' = 'test')`.

Anywhere else it is parenthesised: `'test' = (page->>'title')`, `age > 30 AND (page->>'title') = 'test'`, and both sides of `(page->>'title') = 'test' OR (page->>'title') = 'about'`. An access that is a function argument begins its own expression and needs none: `json_each(doc->'labels')`. A chain of two or more steps is always parenthesised, because 2.0 misreads the chain itself (`json/json_nested_access`), and that includes a chain that is a function argument: `json_each((product.metadata->'specs'->'finishes'))` (`json/json_dyn_nested_list_membership`).

`IS NOT NULL` binds more tightly than `->` on every tested version, 2.0.0 too: `product.metadata->'labels' IS NOT NULL` is read as `product.metadata->('labels' IS NOT NULL)` and fails ("No function matches ... json_extract(JSON, BOOLEAN)"). So the access tested by the guard of [Missing keys and JSON null](#missing-keys-and-json-null) is always parenthesized: `CASE WHEN (product.metadata->'labels') IS NOT NULL THEN ...`.

Parenthesising every access would also be correct. The rule keeps the bare form where the cases before v0.4.0 expect it, because that text is not wrong. PostgreSQL, MySQL and SQLite read all of these forms correctly, and need no parentheses.

A comprehension over a JSON array on DuckDB casts the array to `VARCHAR[]` and unnests it as a native list: `UNNEST(CAST(doc->'labels' AS VARCHAR[])) AS _t(l)`. The cast gives each element as text without its quotes, on every tested version. `json_each(x) AS l` names the row, a struct, so `l = 'x'` fails, and `UNNEST(doc->>'labels')` fails because `->>` gives text (`json/json_list_exists`, `json/json_array_exists`).

## Double literals

A CEL double literal is written in SQL from the shortest digits that read back as the same double, with a point or with an exponent depending on its magnitude:

1. **Digits.** Take the decimal with the fewest significant digits that reads back as the double, and of those the one closest to it. These are the digits of Go's `strconv.FormatFloat(x, 'e', -1, 64)`, .NET's `x.ToString("R", CultureInfo.InvariantCulture)` (.NET Core 3.0 and later) and Python's `repr(x)`. Java's `Double.toString` is not quite this: it never gives a single digit, and where the shortest is one digit it gives the closest two, which can differ (`Double.MIN_VALUE` is `4.9E-324`, where the rule gives `5e-324`).
2. **With a point** if the value is zero or its magnitude is at least 1e-4 and less than 1e15: the digits in positional notation, with a point and at least one digit after it. A whole number ends in `.0`.
3. **With an exponent** otherwise: d₁, then, if there is more than one digit, a point and the rest; then a lower-case `e`; then the exponent in decimal, with a minus sign if it is negative and no plus sign or leading zeros.
4. A negative value, `-0.0` included, begins with a minus sign.

| CEL | SQL |
|---|---|
| `2.0`, `-1.0`, `0.0`, `-0.0` | `2.0`, `-1.0`, `0.0`, `-0.0` |
| `1.5`, `14.5`, `50000.50` | `1.5`, `14.5`, `50000.5` |
| `100000.0`, `1e6`, `1.0e7` | `100000.0`, `1000000.0`, `10000000.0` |
| `123456789.5`, `999999999999999.0` | `123456789.5`, `999999999999999.0` |
| `0.0001` | `0.0001` |
| `1e15`, `10000000000000000.0`, `1E21`, `1e+22` | `1e15`, `1e16`, `1e21`, `1e22` |
| `-15000000000000000.0` | `-1.5e16` |
| `0.00001`, `0.00009999` | `1e-5`, `9.999e-5` |
| `1.7976931348623157e308`, `5e-324` | `1.7976931348623157e308`, `5e-324` |

The same text is written on every dialect, wherever the literal is, and however the CEL source spells the number. It is never a bare integer (`2`) and never a cast. A bound parameter carries its own type and is unaffected, provided the port binds a double as a floating-point value: a whole-number double bound as an integer divides as an integer on SQLite.

Written as an integer, the literal changes the result wherever the other operand is an integer in SQL:

- **Integer division.** On PostgreSQL and SQLite, `/` between two integers truncates toward zero: `7 / 4` is 1 and `-3 / 2` is -1, where `7.0 / 4.0` is 1.75 and `-3.0 / 2.0` is -1.5. On SQLite a JSON number that is a whole number is an integer, whatever its CEL type, so `((json_extract(x, '$.k')) + 0) / 2` truncates too. MySQL's `/` and DuckDB's `/` (1.4.5, 1.5.6 and 2.0.0) give a fraction for two integers, so on those two engines either text selects the same rows. CEL's `/` of two ints is integer division, written by [Integer division](#integer-division); the double literal keeps the division of doubles.
- **Overflow.** On PostgreSQL and DuckDB a literal such as `100000` is a 32-bit integer, and `100000 * 100000` fails ("integer out of range"; "Overflow in multiplication of INT32").

In CEL a double cannot be divided by or multiplied with an int, so `age / 2.0` fails to compile; the cases divide a double column, a JSON number, or another literal.

**A literal with a point is a decimal on some engines.** On MySQL (8.0, 8.4), DuckDB (1.4.5, 1.5.6, 2.0.0) and Spark (by its documentation) a number with a point and no exponent is an exact DECIMAL: `1.5` is `DECIMAL(2,1)`. With an exponent it is `DOUBLE`. PostgreSQL reads both forms as `numeric`, which holds every finite double; SQLite reads both as `REAL`, and BigQuery as `FLOAT64` (by its documentation). Against a double column, or a JSON number in the form of [JSON numbers](#json-numbers), which is a double on MySQL and DuckDB, a decimal becomes a double and the form makes no difference. Where two literals meet, the arithmetic is decimal and differs from CEL's:

- **Overflow on DuckDB.** A product of decimals whose widths fit in 64 bits is computed in 64 bits, and fails when the digits of the factors together do not fit: `123456789.5 * 123456789.5` and `100000.0 * 100000.0 * 100000.0` fail ("Overflow in multiplication of DECIMAL(18)"), and so does a product whose digits after the point exceed 38 ("Needed scale 40 ... Max scale is 38").
- **Lost digits on MySQL.** A product of decimals keeps at most 30 digits after the point.
- **Exact arithmetic.** `0.1 + 0.2 = 0.3` is true with decimals, and false with doubles, as in CEL. On PostgreSQL this holds in either form.

The suite accepts these to keep ordinary literals readable, and implementations write the form above anyway. `operators/double_literal_product_with_fraction` excepts DuckDB from its rows for this reason. The limit 1e15 keeps a literal with a point short: below it there are at most 15 digits before the point, so a literal of magnitude 1 or more is at most `DECIMAL(17,x)` on DuckDB and fits in 64 bits (`999999999999999.0` is `DECIMAL(16,1)`, and `999999999999999.0 * 10.0` succeeds). From 1e15 up, where `10000000000000000.0` would be `DECIMAL(18,1)` and its square fails on DuckDB, and below 1e-4, where products of a few small decimals run out of digits after the point, the exponent makes the literal a DOUBLE (`operators/double_literal_product_large`, `operators/double_literal_product_small`). No limit avoids the overflow entirely: two literals as ordinary as `123456789.5` overflow, because what overflows is the count of digits of all the factors together.

See the cases whose ids begin `operators/double_literal`, `json/json_number_divided_by_whole_double`, `json/json_array_objects_number_divided_by_whole_double` and `json/json_number_times_large_double`. Up to v0.9.0 the suite left open where an exponent began; no expectation of an earlier case changed when v0.10.0 fixed it.

## JSON numbers

A JSON value whose CEL type is a number, such as a value of a `map<string,int>` variable, is extracted as text and must be made a number before SQL uses it. It is written the same way wherever it appears, whether it is compared with a literal, compared with another expression, or an operand of arithmetic:

| Dialect | Form |
|---|---|
| postgresql | `(x->>'k')::numeric` |
| mysql | `(x->>'$.k') + 0` |
| sqlite | `(json_extract(x, '$.k')) + 0` |
| duckdb | `(x->>'k')::DOUBLE` |
| bigquery | `CAST(JSON_VALUE(x, '$.k') AS FLOAT64)` |
| spark | `(get_json_object(x, '$.k')) + 0` |
| opensearch | `(x.k)` |

Membership of a JSON number in a literal list of numbers is written the same way: `(x->>'$.k') + 0 MEMBER OF(JSON_ARRAY(1, 5))` on MySQL, where `x->>'$.k' MEMBER OF(...)` compares the text `"1"` with the numbers and selects nothing, and `(x->>'k')::numeric = ANY(ARRAY[1, 5])` on PostgreSQL, which has no `=` for text and integer (`json/json_int_in_list`).

Uncast, the text fails on PostgreSQL in arithmetic (`x->>'k' + 1` is `x->>('k' + 1)`) and against a column (`integer = text`), and on DuckDB and BigQuery in arithmetic. BigQuery has no `::` cast. See `json/json_int_comparison`, `json/json_int_arithmetic` and `json/json_int_compared_with_expression`.

As an operand of `*`, `/`, `%` or unary minus the form is written in parentheses, on every dialect: `((x->>'k')::numeric) * 1.5`, `((x->>'$.k') + 0) * 1.5`. Without them MySQL, SQLite and Spark read `(x->>'$.k') + 0 * 1.5` as the value plus 0.

**A JSON int in integer division and in `timestamp()`.** A value whose CEL type is `int`, such as a value of a `map<string,int>` variable, that is an operand of `/` or `%` with an int, or in the argument of `timestamp()`, at any depth of the arithmetic that forms the operand or the argument, is cast to the dialect's integer type in place of the form above, so that the division truncates ([Integer division](#integer-division)):

| Dialect | Form |
|---|---|
| postgresql | `CAST(x->>'k' AS BIGINT)` |
| mysql | `CAST(x->>'$.k' AS SIGNED)` |
| sqlite | `CAST(json_extract(x, '$.k') AS INTEGER)` |
| duckdb | `CAST(x->>'k' AS BIGINT)` |
| bigquery | `CAST(JSON_VALUE(x, '$.k') AS INT64)` |
| spark | `CAST(get_json_object(x, '$.k') AS BIGINT)` |
| opensearch | `(x.k)`, a `long` already |

`string_int_map.one / 2` is `CAST(string_int_map->>'one' AS BIGINT) / 2`, and `(string_int_map.one - 4) / 2` is `(CAST(string_int_map->>'one' AS BIGINT) - 4) / 2`. A cast is one term and takes no parentheses of its own; OpenSearch's form keeps them, `((string_int_map.one)) / 2`. The numeric form is wrong there on four dialects: PostgreSQL's `numeric` divides exactly, `1 / 2` being 0.5 (16, 17); DuckDB's `//` of a `DOUBLE` is not truncated (1.4.5, 1.5.6, 2.0.0); Spark's `div` rejects a `DOUBLE` without ANSI mode ("the left and right operands of the binary operator have incompatible types", 3.5.3 and 4.3.0); and BigQuery's `DIV` takes no `FLOAT64` (GoogleSQL mathematical functions). MySQL's `DIV` and SQLite's `/` happen to give the right quotient of the numeric form; they are cast too, so that the rule is one. Elsewhere, compared with a number or an operand of `+`, `-` or `*`, the value keeps the numeric form above, which is exact for the ints the fixtures hold (`json/json_int_divided`, `json/json_int_divided_negative`).

In the argument of `timestamp()` the cast is for BigQuery, whose `TIMESTAMP_SECONDS` takes an `INT64` and no `FLOAT64` (GoogleSQL timestamp functions): `timestamp(string_int_map.one)` is `TIMESTAMP_SECONDS(CAST(JSON_VALUE(string_int_map, '$.one') AS INT64))`, and on Spark `CAST(CAST(get_json_object(string_int_map, '$.one') AS BIGINT) AS TIMESTAMP)`. The numeric form ran on the other engines, `to_timestamp(numeric)` on PostgreSQL and DuckDB and Spark's `CAST(DOUBLE AS TIMESTAMP)` with and without ANSI mode reading whole seconds, and the cast is written there too, so that the rule is one (`json/json_int_timestamp`, `json/json_int_in_timestamp`). Before v0.21.0 no case divided a JSON int or took `timestamp()` of one.

The rule is the same for a JSON value whose CEL type is `dyn`, such as a field of a JSON column or of an element of a JSON list, when it is compared with a number or is an operand of arithmetic with one: the other operand says that it is a number. A field of the iteration variable of a comprehension over a list of objects (see [JSON lists](#json-lists)) is converted like any other, with the iteration variable in place of the column: `(i->>'qty')::numeric` over `jsonb_array_elements`, `(i.value->>'$.qty') + 0` over `JSON_TABLE`, `(json_extract(i.value, '$.qty')) + 0` over `json_each`, `(i->>'qty')::DOUBLE` over `UNNEST(CAST(... AS JSON[]))`, `CAST(JSON_VALUE(i, '$.qty') AS FLOAT64)`, `(get_json_object(i, '$.qty')) + 0`. Uncast, `i->>'qty' > 5` fails on PostgreSQL ("operator does not exist: text > integer") and DuckDB. See the cases whose ids contain `objects_number`.

In CEL a JSON number of type `dyn` is a `double`, as in CEL's conversion of JSON (`google.protobuf.Value`). CEL compares it with an int, so `i.qty > 5` holds for 10, but has no arithmetic between it and an int: `i.qty * 2` fails, and the cases write `i.qty * 1.5`.

## JSON uints

A value of a `map<string,uint>` variable is a JSON number whose CEL type is `uint`, and may be as large as 2^64 - 1, which no signed 64-bit integer holds. The forms of [JSON numbers](#json-numbers) lose it: a `DOUBLE` rounds 2^63 + 1 to 2^63, so that `(string_uint_map->>'$.big') + 0 = 9223372036854775809` selected rows 2 and 4 on MySQL (8.0 and 8.4), and the cast of a JSON int to `BIGINT` fails above 2^63 - 1. So a JSON uint is cast to an exact type wherever it is, compared or an operand of arithmetic:

| Dialect | Form | `a / b` |
|---|---|---|
| postgresql | `CAST(x->>'k' AS NUMERIC)` | `DIV(a, b)` |
| mysql | `CAST(x->>'$.k' AS UNSIGNED)` | `a DIV b` |
| duckdb | `CAST(x->>'k' AS UBIGINT)` | `a // b` |
| bigquery | `CAST(JSON_VALUE(x, '$.k') AS NUMERIC)` | `DIV(a, b)` |
| spark | `CAST(get_json_object(x, '$.k') AS DECIMAL(20, 0))` | fails |
| sqlite, opensearch | fails | fails |

- **Division.** PostgreSQL's `DIV` of two `NUMERIC`s truncates toward zero (16 and 17), and so do MySQL's `DIV` of `UNSIGNED` (8.0 and 8.4) and DuckDB's `//` of `UBIGINT` (1.4.5, 1.5.6, 2.0.0); BigQuery's `DIV` takes `NUMERIC` (GoogleSQL mathematical functions). Spark's `div` of a `DECIMAL` is a `BIGINT`, which wraps around above 2^63 - 1 with and without ANSI mode (`CAST('18446744073709551615' AS DECIMAL(20, 0)) div 1` is -1, 3.5.3), so a division of a JSON uint fails on Spark with `unsupported-dialect-feature`. The divisor follows [Integer division](#integer-division): a literal `0u` fails with `invalid-arguments`, and any other divisor that is not a literal is `NULLIF(d, 0)`.
- **`%`** is `MOD(a, b)` on the five dialects that have a form, exact for every uint, Spark's `DECIMAL(20, 0)` included (3.5.3 and 4.3.0, with and without ANSI mode).
- **SQLite and OpenSearch.** SQLite's `json_extract` gives a `REAL` for an integer above 2^63 - 1 (3.51), and OpenSearch's SQL plugin does not read an `unsigned_long` field ("can't resolve Symbol", 3.5.0), so a JSON uint fails on both with `unsupported-dialect-feature`, whatever its value.
- **A uint literal** is its digits. On BigQuery, whose `INT64` literal stops at 2^63 - 1, a larger one is a `NUMERIC` literal: `NUMERIC '9223372036854775809'` (GoogleSQL lexical structure).

**Through arithmetic.** A JSON uint keeps its exact type through `+`, `-` and `*` before a division or `%`: `(string_uint_map.big - 1u) / 2u` is `DIV(CAST(string_uint_map->>'big' AS NUMERIC) - 1, 2)` on PostgreSQL and `(CAST(string_uint_map->>'$.big' AS UNSIGNED) - 1) DIV 2` on MySQL, exact for 2^63 - 1, which a `DOUBLE` rounds to 2^63 (`json/json_uint_difference_divided`, `json/json_uint_difference_modulo`). A sum that overflows 2^64 - 1 fails in CEL, and fails the whole query on MySQL and DuckDB; the cases use subtraction, which overflows no row.

The cases are those beginning `json/json_uint`. Before v0.22.0 no environment declared a uint. Not covered: a uint column, a uint parameter, and a JSON int above 2^53, which the numeric form of [JSON numbers](#json-numbers) rounds on MySQL, DuckDB, BigQuery and Spark.

## JSON lists

A list held in JSON is read the same way however its CEL type is known: as a `list<string>` value of a `map` variable (`doc.labels`), as a repeated JSON column (`product.tags`), or as a `dyn` value reached through a JSON column (`product.metadata.labels`, `product.metadata.specs.finishes`).

- **Every step of the path is read as JSON**, the last one too: `->` on PostgreSQL and DuckDB, `->` with one path on MySQL, `json_extract` on SQLite, `JSON_QUERY` on BigQuery, `get_json_object` on Spark. Text from `->>` is not a list, and `= ANY(...)` or `UNNEST(...)` of it fails.
- **On SQLite and Spark a path of several steps is one path**, as on MySQL: `json_extract(product.metadata, '$.specs.finishes')`, `json_type(product.metadata, '$.specs.color')`, `get_json_object(product.metadata, '$.specs.color')`, and over an element `json_extract(i.value, '$.sku.code')`, `get_json_object(i, '$.sku.code')`. Nested, `json_extract(json_extract(x, '$.a'), '$.b')` and `get_json_object(get_json_object(x, '$.a'), '$.b')`, the inner call gives a JSON string as its text, and the outer one reads that text as JSON: where `a` is the string `'{"b": "y"}'` the nested read was `y`, and the nested JSON type of `'{"b": null}'` was `null`, where CEL fails on a field of a string (SQLite 3.51; Spark 3.5.3 and 4.3.0, with and without ANSI mode). One path is NULL there, as a missing key is. PostgreSQL's and DuckDB's `->` on a JSON string, MySQL's one path and BigQuery's `JSON_QUERY`, which keeps a string a JSON string, find nothing under a string (16 and 17; 1.4.5, 1.5.6 and 2.0.0; 8.0 and 8.4) and keep their forms. Row 3 and row 6 of `product` hold such strings under `attributes.memo` (`json/json_null_nested_under_string`, `json/json_nested_access_under_string`). An index is a step of the one path already, `json_extract(doc, '$.labels[0]')`. Before v0.26.0 the SQLite and Spark texts nested; `json/json_nested_access`, `json/json_nested_access_right_of_and`, `json/json_dyn_nested_list_membership`, `json/json_dyn_nested_list_membership_json_column`, `json/json_dyn_nested_list_membership_negated`, `json/json_dyn_nested_list_size`, `json/json_array_objects_nested_path`, `json/json_dyn_list_objects_nested_path`, `json/json_null_nested_not_equals`, `json/json_null_nested_equals_negated` and `json/json_null_nested_not_equals_negated` changed, with the same rows.
- **Elements compared with a string are taken as text**, by membership (`json/json_list_membership`) and by a comprehension (`json/json_list_exists`), in the forms those cases give. That holds when the schema gives no element type (`json/json_array_untyped_membership`), because the value sought says what the elements are compared as. A JSON element taken as JSON and compared with a string fails on PostgreSQL and DuckDB, both of which read the string as JSON.
- **Elements that are objects are JSON values**, and a field of the iteration variable is read from them as from a column. `has()` on a path under it is written as `has()` on a column (`json/json_has_nested_field`), with the iteration variable in place of the column: `jsonb_extract_path(i, 'sku', 'code') IS NOT NULL` over `jsonb_array_elements` (`json/json_array_objects_has_nested`). On MySQL the `JSON_TABLE` column is `JSON`, since a `TEXT` column is NULL for an object; on DuckDB the array is cast to `JSON[]`. This holds however the list is reached: a `dyn` list under a JSON column, whose type says nothing of its elements, is read the same way as soon as a field of an element is read (`json/json_dyn_list_objects_exists`, `json/json_dyn_list_objects_has_nested`). The list itself is read as for elements taken as text: on MySQL `JSON_TABLE(x->>'$.k', ...)`, as in `json/json_dyn_list_exists`, which `JSON_TABLE` parses as JSON.

On PostgreSQL the functions follow the column, as `json/json_has_field_json_column` does: `json_array_elements_text` and `json_array_elements` for a `json` column, and the `jsonb_` functions for a `jsonb` one; a `jsonb_` function does not take `json` ("function jsonb_array_elements_text(json) does not exist"). On a `json` column `has()` on a path is a chain of `->`, `p->'sku'->'code' IS NOT NULL`, since `json` has no `jsonb_extract_path` and no `?`. The cases whose ids end in `_json_column` check this.

**An index** into a list held in JSON is a step of the path, read as text as a field is: `doc.labels[0]` is `doc->'labels'->>0` on PostgreSQL, `doc->>'$.labels[0]'` on MySQL, `json_extract(doc, '$.labels[0]')` on SQLite, `(doc->'labels'->>0)` on DuckDB, a chain and so in parentheses ([JSON access on DuckDB](#json-access-on-duckdb)), `JSON_VALUE(doc, '$.labels[0]')` on BigQuery and `get_json_object(doc, '$.labels[0]')` on Spark (`json/json_list_index`). The Go library wrote `doc->>'labels'[1]`, which subscripts the text `'labels'` and does not parse on PostgreSQL (16 and 17). The same form is used inside a comprehension: `x != doc->'labels'->>0` (`comprehensions/exists_not_equals_json_list_index`). An index past the end or a missing key is NULL on every dialect, as CEL fails there. OpenSearch has no list index.

**An element compared with a value.** An index into a JSON list whose type says nothing of its elements, such as an element of a `dyn` variable (`ranks[0]`) or of a repeated JSON field with no `element_type` (`product.keywords[0]`), is taken as the value it is compared with says, as membership in such a list is: compared with a string it is text, `labels->>0 = 'x'`, and compared with a number it is made a number in the form of [JSON numbers](#json-numbers), `(ranks->>0)::numeric > 2` on PostgreSQL, `(ranks->>'$[0]') + 0 > 2` on MySQL, `CAST(JSON_VALUE(ranks, '$[0]') AS FLOAT64) > 2` on BigQuery. An element of a list whose element type is declared, such as a `map<string,list<int>>` value (`nums_doc.nums[0]`), is a number of that type, written the same way, and cast to the integer type as an operand of `/` or `%`: `CAST(nums_doc->'nums'->>0 AS BIGINT) / 2`. On DuckDB a chain in parentheses serves the cast as well, `(nums_doc->'nums'->>0)::DOUBLE`, and is parenthesised inside `CAST(...)`, as a chain that is a function argument is. Read as a native array, `ranks[1] = 5` fails on PostgreSQL ("operator does not exist: jsonb = integer") and selects nothing on DuckDB. The cases are `json/json_dyn_variable_list_index_equals_number`, `json/json_dyn_variable_list_index_greater`, `json/json_dyn_variable_list_index_equals_string`, `json/json_untyped_list_index_equals_string`, `json/json_typed_int_list_index` and `json/json_typed_int_list_index_divided`.

**A JSON list that is a variable.** A `dyn` variable that holds a list is read as a list under a key is, with the column in place of the path: `'z' = ANY(ARRAY(SELECT jsonb_array_elements_text(labels)))` on PostgreSQL, `JSON_OVERLAPS(JSON_ARRAY('z'), labels)` on MySQL, `EXISTS (SELECT 1 FROM json_each(labels) WHERE value = 'z')` on SQLite, `'z' IN UNNEST(JSON_VALUE_ARRAY(labels))` on BigQuery, `array_contains(from_json(labels, 'ARRAY<STRING>'), 'z')` on Spark, guarded below a `NOT` as any JSON list is (`json/json_dyn_variable_membership`, `json/json_dyn_variable_membership_negated`). A comprehension ranges over it as over any JSON list, `jsonb_array_elements_text(labels)` on PostgreSQL, `UNNEST(CAST(labels AS VARCHAR[]))` on DuckDB (`json/json_dyn_variable_filter_index_concat_column`, `json/json_dyn_variable_map_index_concat_column`). The libraries wrote `'z' = ANY(labels)` and `UNNEST(labels)`, the forms of a native array, which fail on PostgreSQL.

**JSON lists of numbers.** A JSON list whose element type is declared a number (`map<string,list<int>>`, `map<string,list<double>>`, or a repeated JSON column whose schema gives `element_type: bigint` or `double precision`) is read, for membership and for a concatenation, as a native array of that type on the dialects that have one, as a JSON list of strings is read as a native array of text:

| Dialect | `list<int>` | `list<double>` |
|---|---|---|
| postgresql | `CAST(ARRAY(SELECT jsonb_array_elements_text(x)) AS BIGINT[])` | `... AS DOUBLE PRECISION[])` |
| duckdb | `CAST(x AS BIGINT[])` | `CAST(x AS DOUBLE[])` |
| bigquery | `ARRAY(SELECT CAST(e AS INT64) FROM UNNEST(JSON_VALUE_ARRAY(x)) AS e)` | `... CAST(e AS FLOAT64) ...` |
| spark | `from_json(x, 'ARRAY<BIGINT>')` | `from_json(x, 'ARRAY<DOUBLE>')` |

MySQL keeps JSON arrays, whose `JSON_OVERLAPS` and `JSON_MERGE_PRESERVE` compare and join JSON numbers as numbers, and SQLite's `json_each` gives each as a number. So `1 in nums_doc.nums` is `1 = ANY(CAST(ARRAY(SELECT jsonb_array_elements_text(nums_doc->'nums')) AS BIGINT[]))` on PostgreSQL, where the libraries compared the int with the text of each element ("operator does not exist: integer = text"), and `size(nums_doc.nums + [4])` is `CARDINALITY(CASE WHEN nums_doc->'nums' IS NOT NULL THEN CAST(...) || ARRAY[4] END)`. Before v0.23.0 the libraries refused a concatenation with a JSON list of numbers on PostgreSQL, DuckDB, BigQuery and Spark; no case covered it. A repeated JSON column is read the same way, with the column in place of the path: `size(product.codes + [1])`, `codes` declared `bigint`, is `CARDINALITY(CASE WHEN product.codes IS NOT NULL THEN CAST(ARRAY(SELECT jsonb_array_elements_text(product.codes)) AS BIGINT[]) || ARRAY[1] END)` on PostgreSQL and `array_length(CAST(product.codes AS BIGINT[]) || [1])` on DuckDB (`json/json_typed_int_repeated_list_concatenation_size`, `json/json_typed_int_repeated_list_concatenation_membership_negated`). A JSON list whose element type is not declared, a `dyn` variable or a repeated JSON column whose schema gives no `element_type` (`product.keywords`, `product.aliases`), has no type for a native array, and its concatenation fails with `unsupported-dialect-feature` on PostgreSQL, DuckDB, BigQuery and Spark; MySQL joins it as any JSON array, and SQLite and OpenSearch have no concatenation of lists (`json/json_untyped_list_concatenation`, `json/json_untyped_repeated_list_concatenation`, `json/json_untyped_repeated_list_concatenation_membership`). A library read such a column as text and wrote a native array of text, which its elements need not be. Before v0.24.0 the suite refused the concatenation for a `dyn` variable only; no case pinned the form of a repeated column without an element type, and no repeated JSON column of the fixtures held numbers. The cases are `json/json_typed_int_list_membership`, `json/json_typed_int_list_membership_negated`, `json/json_int_list_concatenation_size`, `json/json_int_list_concatenation_membership_negated`, `json/json_double_list_concatenation_membership` and those named above.

**Membership in a concatenation with a JSON list** is guarded below a `NOT` on DuckDB and BigQuery, where `= ANY` and `IN UNNEST` of the NULL concatenation are false ([NULL lists in a concatenation](#null-lists-in-a-concatenation); `json/json_list_concatenation_membership`, `json/json_list_concatenation_membership_negated`).

**An iteration variable with the name of a variable.** Inside a comprehension the iteration variable hides a variable of the environment with the same name, a JSON variable too, as in CEL: in `string_list.exists(doc, doc == "a")` `doc` is the element, `doc = 'a'`, and after the comprehension it is the JSON column again (`json/loop_variable_shadows_json_variable`, `json/loop_variable_shadows_json_variable_outside`). A list read outside an inner comprehension is read in the scope around it: in `["x", "q"].exists(page, doc.labels.exists(doc, doc == page))` the inner list is the JSON column's, `JSON_TABLE(doc->>'$.labels', ...)` on MySQL, where a library wrote `doc.value->>'$.labels'`, the inner element (`json/loop_variable_shadows_json_variable_nested`). On PostgreSQL `jsonb_array_elements_text` and `jsonb_array_elements` name their column `value`, and the alias `AS page` names only the row: `page` in the predicate found the column `page` of the outer row, and `page = 'x'` failed ("invalid input syntax for type json", 16 and 17). So on PostgreSQL, where the iteration variable of a comprehension over a JSON list has the name of a variable of the environment, the alias names the column too: `jsonb_array_elements_text(doc->'labels') AS page(page)` (`json/loop_variable_shadows_json_variable_in_range`). That holds for every variable of the environment, of any type, whether or not the condition uses it anywhere else: `doc.labels.exists(age, age == "x")` is `... AS age(age) WHERE age = 'x'`, where `AS age` compared the int column `age` with `'x'` and failed ("invalid input syntax for type bigint", 16 and 17), and a library named the column only for a variable the condition used (`json/loop_variable_shadows_unused_variable`, `json/loop_variable_shadows_variable_used_outside`). Elsewhere the forms are unchanged: `UNNEST(l) AS x` of a native array names its column after the alias, and the other dialects qualify the element or name it in `_t(x)`.

**An iteration variable with the name of an outer one.** In CEL the iteration variable of an inner comprehension hides an outer iteration variable of the same name, as it hides a variable of the environment: in `["outer"].exists(x, labels.exists(x, x == "z"))` the `x` of the predicate is the element of `labels`. The outer iteration variable is a name the inner one collides with, so on PostgreSQL an inner range over a JSON list names its column, `jsonb_array_elements_text(labels) AS x(x)`; with `AS x` alone `x` was the outer element, `'outer'`, and the condition selected nothing (16 and 17). The other dialects name the inner element in the inner scope, `json_each(labels) AS x` and `x.value`, `UNNEST(...) AS _t(x)`, an inner lambda `x -> ...` on Spark, and the innermost name wins there (MySQL 8.0 and 8.4, SQLite, DuckDB 1.4.5, 1.5.6 and 2.0.0, Spark 3.5.3 and 4.3.0). The cases are `json/nested_loop_variable_reused_exists`, `json/nested_loop_variable_reused_all`, `json/nested_loop_variable_reused_filter` and `json/nested_loop_variable_reused_map`. Before v0.24.0 no case reused the name of an outer iteration variable.

**Names that differ only in case.** PostgreSQL folds an unquoted name to lower case, so names CEL tells apart may be one name in SQL. The names an alias collides with, a variable of the environment and an outer iteration variable, are compared with the iteration variable without regard to ASCII case (`A` to `Z` against `a` to `z`, nothing else). In `["outer"].exists(X, labels.exists(x, x == "z"))` the column of the outer range `UNNEST(ARRAY['outer']) AS X` is `x` to PostgreSQL, and with `AS x` alone the inner predicate found it and selected nothing; the inner range is `jsonb_array_elements_text(labels) AS x(x)` (`json/nested_loop_variable_reused_case`). In `labels.exists(AGE, AGE == "x")` the iteration variable folds to the name of the int column `age`, and `AS AGE` alone failed ("invalid input syntax for type bigint"); it is `AS AGE(AGE)` (`json/loop_variable_shadows_variable_case`; 16 and 17). The SQL keeps the CEL spelling of each name. CEL's scoping itself stays case-sensitive: `X` and `x` are two variables. The other dialects qualify the element or name it in the inner scope, and their forms are unchanged. Before v0.25.0 the names were compared exactly.

**Two names that differ only in case, both read.** An alias that names its column too is not enough where CEL reads both names inside the inner comprehension: in `["x"].exists(Y, doc.labels.exists(y, y == Y))` PostgreSQL's `AS y(y)` hides the outer `Y`, and `y = Y` compared the inner element with itself, selecting row 3, whose labels are `[xx, "x y"]`, where CEL is false (16 and 17). SQLite resolves table aliases, and DuckDB and Spark column and lambda names, without regard to case, and their forms did the same (SQLite 3.51; DuckDB 1.4.5, 1.5.6 and 2.0.0; Spark 3.5.3 and 4.3.0, with and without ANSI mode); so does BigQuery, by its documentation. So on every dialect, where the iteration variable of a comprehension equals, ignoring ASCII case and not exactly, a name that is referenced inside that comprehension, its predicate or transform and any comprehension within them, its SQL name is the first *free* generated name: the CEL name followed by `_1`, `_2` and so on, `y_1` for `y`. A name referenced there is an outer iteration variable or a variable of the environment; one that is equal exactly cannot be, since CEL hides it. A generated name is free when it equals, ignoring ASCII case, no variable of the environment, by its CEL name or its column name, no iteration variable anywhere in the expression and no name generated before it: in `["x"].exists(Y, ["q"].exists(y_1, doc.labels.exists(y, y == Y)))` the inner `y` is `y_2`. The scheme is that of the accumulator of `filter()` on Spark ([Comprehensions on Spark](#comprehensions-on-spark)). A generated name longer than the dialect's limit for an identifier has its base truncated to leave room for the suffix: on PostgreSQL, whose limit is 63 bytes (NAMEDATALEN - 1), the 62-character `label_whose_name_is_sixty_two_characters_long_beside_its_upper` becomes its first 61 characters followed by `_1`, where the whole name and `_1`, 64 characters, would be refused by a port's check of the name, or truncated by PostgreSQL with a notice, so that `x_1` and `x_2` of a long `x` would become one name (`json/loop_variable_case_long_name`). A CEL identifier is ASCII, so the base is cut at a character, and a shortened name must still be free, else the next suffix is tried on the base shortened for it. The limits are PostgreSQL's 63 bytes, MySQL's 256 characters for an alias (MySQL Reference Manual, Identifier Length Limits; 8.0 and 8.4 took longer ones) and BigQuery's 300 characters for a column name (GoogleSQL); SQLite, DuckDB and Spark have none (SQLite 3.51, DuckDB 1.4.5, 1.5.6 and 2.0.0 and Spark 3.5.3 and 4.3.0 took names of 1,000 characters). No generated name in the cases reaches a limit but PostgreSQL's; [Limits](#limits), "Identifier length", says which limit an iteration variable meets, and what happens to a CEL name past it. Before v0.27.0 the suite did not say how a generated name meets a limit. **Column names.** A variable of the environment is written with its column name, which a port's option for column names (`WithColumnAliases` in Go) may make differ from its CEL name. The name an iteration variable is compared with is then the column name, ignoring ASCII case and exactly too: in `labels.exists(usr_name, usr_name == name)` CEL sees two names, but where `name` is written `usr_name` they are one name in SQL, and the iteration variable is renamed, `usr_name_1`. In the `aliased` environment, where `nick` is written `name`, `labels.exists(name, name == "x" && nick == "Alice")` renames the element (`json/loop_variable_column_alias_referenced`), and so does `labels.exists(NAME, NAME == "x" && nick == "Alice")` (`json/loop_variable_column_alias_case_referenced`). A column name is taken for a generated name too, whether its variable is read or not: there `name_1` is the column of `alt`, and the element is `name_2`; where `alt` is read beside it, `name_2 IS NOT DISTINCT FROM name_1` compares the element with that column, and an element named `name_1` hid the column and selected row 3 too (PostgreSQL 16 and 17; `json/loop_variable_column_alias_generated_name_taken`). Where the iteration variable equals a column name whose variable is not read inside the comprehension, nothing is renamed, and on PostgreSQL a range over a JSON list names its column, as for a variable of that name: `labels.exists(name, name == "x")` is `jsonb_array_elements_text(labels) AS name(name) WHERE name = 'x'`, where `AS name` alone compared the column `name` of the row with `'x'` and selected nothing (16 and 17; `json/loop_variable_shadows_column_alias`). Before v0.28.0 the case format had no option for column names, and no case covered them. The generated name replaces the CEL name everywhere the inner element is written, in its alias and in the predicate, and the outer names are kept. A free name collides with nothing, so on PostgreSQL its range takes the form of a name that does not collide, `jsonb_array_elements_text(doc->'labels') AS y_1`, with no column list (`json/nested_loop_variable_case_referenced`, `json/nested_loop_variable_case_generated_name_taken`). A variable of the environment is such a name too: `labels.exists(AGE, AGE == "x" || age > 40)` with `AS AGE(AGE)` read the element for `age`, and failed on PostgreSQL ("operator does not exist: text > integer") and DuckDB ("Cannot compare values of type VARCHAR and type INTEGER_LITERAL"), and Spark's lambda failed with ANSI mode and selected row 1 alone without it; the element is `AGE_1` (`json/loop_variable_case_variable_referenced`). MySQL, whose table aliases are case-sensitive on the server the suite runs (`lower_case_table_names` 0, 8.0 and 8.4), and SQLite, which qualifies the element beside a column, `AGE.value`, selected the right rows with the CEL names, and are renamed as well: MySQL folds aliases on a server with `lower_case_table_names` 1 or 2, and one rule serves every dialect. Where the names are not both read, as in `json/nested_loop_variable_reused_case` and `json/loop_variable_shadows_variable_case`, the forms above are unchanged. Before v0.26.0 the suite did not cover two such names both read inside the inner comprehension.

Not covered: membership of a number in a JSON list whose element type is not declared, and a fractional JSON number on Spark with ANSI mode, where `'2.5' + 0`, the form of [JSON numbers](#json-numbers), fails (CAST_INVALID_INPUT, 3.5.3 with `spark.sql.ansi.enabled`); the fixtures' JSON numbers compared that way are whole.

**`size()`** of a list held in JSON is the length of the JSON array, with the list read as JSON as membership reads it, every step with `->` and on DuckDB a chain in parentheses:

| Dialect | `size(product.metadata.labels)` |
|---|---|
| postgresql | `jsonb_array_length(product.metadata->'labels')`, `json_array_length` for a `json` column |
| mysql | `JSON_LENGTH(product.metadata->'$.labels')` |
| sqlite | `json_array_length(json_extract(product.metadata, '$.labels'))` |
| duckdb | `json_array_length(product.metadata->'labels')` |
| bigquery | `ARRAY_LENGTH(JSON_QUERY_ARRAY(JSON_QUERY(product.metadata, '$.labels')))` |
| spark | `array_size(from_json(get_json_object(product.metadata, '$.labels'), 'ARRAY<STRING>'))` |

This holds for a `dyn` value under a JSON column as for a `list<T>` value of a `map` variable (`json/json_list_size`, `json/json_dyn_list_size_zero`, `json/json_dyn_nested_list_size`, `json/json_dyn_list_size_json_column`, `json/json_dyn_list_objects_size`). In CEL `size()` of a `dyn` value is the size of whatever the value is when the expression runs: the length of a string, of a list, or the number of keys of a map. The suite takes a `dyn` value under `size()` to be a list, as membership and comprehensions over a `dyn` value do, and does not cover a JSON string or object there. Telling them apart would take a `CASE` on the JSON type, on every dialect, around a value that is a list wherever `size()` of it is meant. Read as text, as a string is, the value gives the length of its JSON text: `CHAR_LENGTH(product.metadata->>'$.labels')` is 2 for `[]`, so `size(product.metadata.labels) == 0` selected nothing. A missing list has no length: see [Missing keys and JSON null](#missing-keys-and-json-null). OpenSearch has no array length, and `size()` of a list held in JSON fails there with `unsupported-dialect-feature`. Before v0.14.0 no case covered a `dyn` list.

## A JSON value in a list

On a row whose JSON column lacks the key, CEL fails on `page.title`, and so on `page.title in [...]`: the SQL must give NULL there, so that `!` of it selects nothing either (see [`rows`](#rows)). `NULL = ANY(...)` and `NULL IN (SELECT ...)` are NULL on PostgreSQL, SQLite and DuckDB. On MySQL a column is wrapped in `JSON_ARRAY` (`basic/in_list`), and `JSON_ARRAY(NULL)` is `[null]`, which overlaps no list of strings, so `JSON_OVERLAPS` is false there and its `NOT` true. That is right for a column, whose NULL is CEL's `null` and is in no such list, and wrong for a missing key. So on MySQL a JSON value in a list is `v MEMBER OF(list)`, which is NULL when `v` is, with `v` read as text as a comparison with a string reads it: `page->>'$.title' MEMBER OF(JSON_ARRAY('home', 'test'))`, and negated `NOT (page->>'$.title' MEMBER OF(JSON_ARRAY('home', 'about')))`, which selects row 17 only on 8.0 and 8.4 (`json/json_in_list`, `json/json_not_in_list`). Before v0.12.1 both cases expected the `JSON_OVERLAPS` form, and `json/json_not_in_list` excepted MySQL from its rows.

## Missing keys and JSON null

A key that a JSON value lacks is an error in CEL (`page.title` on a row whose `page` has no title), and the SQL must not select the row ([`rows`](#rows)). A key whose value is JSON null is not missing: in CEL it is `null`, a value, and `null == "Acme"` is false, `null != "Acme"` true and `null in ["Acme"]` false. `has()` of such a key is true, as CEL's `has()` of a key of a map is, at any depth and however the key is reached ([JSON key chains](#json-key-chains), "`has()` of a JSON null"). `has()` whose parent is not an object fails, as a missing key does, and neither `has()` nor `!has()` selects the row ([JSON key chains](#json-key-chains), "`has()` where CEL fails"). In SQL both are most often NULL. Up to v0.12.1 the expected text relied on NULL and FALSE selecting the same rows, which holds only in some places.

**Where FALSE and NULL select the same rows.** A condition is at the *top* when nothing but `AND` and `OR` stands between it and the top of the `WHERE` clause, or of the `WHERE` of a comprehension's subquery (`EXISTS (SELECT 1 ... WHERE p)`). A row is selected only where the condition is TRUE, and `AND` and `OR` never turn FALSE or NULL into TRUE, so at the top a form may give FALSE where CEL fails, and NULL where CEL gives false. Everywhere else, under `NOT`, as the condition of a `CASE`, as a value in a select list and so on, a condition must be TRUE, FALSE and NULL exactly where CEL gives true, false and an error. The forms of the sections above are written as they are at the top, so that the common query keeps its plain and indexable SQL; the rules below say what changes elsewhere. They apply to every dialect but OpenSearch, which has its own section.

**A list read from a JSON key.** A list one or more keys into a JSON value (`doc.labels`, `product.metadata.labels`, `product.metadata.specs.finishes`) is NULL where the key is missing. Membership in it and `exists()` over it (`= ANY(ARRAY(SELECT ...))`, `EXISTS (...)`, `(SELECT COUNT(*) ...) > 0`) are false over the no rows a NULL list gives, and `all()` (`NOT EXISTS (...)`, `(SELECT COUNT(*) ...) = 0`) true. So:

- Away from the top, membership and `exists()` are guarded: `CASE WHEN <list> IS NOT NULL THEN <form> END`, with `<list>` the list read as the form reads it, `product.metadata->'labels'` on PostgreSQL, `json_extract(product.metadata, '$.labels')` on SQLite, `product.metadata->'$.labels'` on MySQL. Its negation is then NULL where the list is missing: `NOT (CASE WHEN product.metadata->'labels' IS NOT NULL THEN 'new' = ANY(ARRAY(SELECT jsonb_array_elements_text(product.metadata->'labels'))) END)` (`json/json_dyn_list_membership_negated`, `json/json_dyn_nested_list_membership_negated`, `json/json_dyn_list_exists_negated`). MySQL's membership, `JSON_OVERLAPS(JSON_ARRAY(x), list)`, is already NULL for a NULL list and is not guarded; its `exists()`, a `COUNT(*)`, is.
- `all()` is guarded wherever it is, the top included: `CASE WHEN product.metadata->'labels' IS NOT NULL THEN NOT EXISTS (...) END` (`json/json_dyn_list_all`).
- `size()` of such a list takes no `COALESCE`: the length of an empty JSON array is 0, and `COALESCE(jsonb_array_length(x), 0)`, the form for a native array (whose `ARRAY_LENGTH` is NULL when empty), makes a missing list 0, so that `size(doc.labels) == 0` selected every row without labels (`json/json_list_size_zero`, `json/json_list_size`). Its negation is then NULL too, with no guard (`json/json_dyn_list_size_negated`).
- A JSON value tested for membership in such a list may itself be missing, and a NULL value against an empty list, or against a missing one, is false on PostgreSQL (`NULL = ANY('{}')`), SQLite and DuckDB (`EXISTS (... WHERE value = NULL)`). Away from the top the guard tests both: `CASE WHEN page->>'title' IS NOT NULL AND doc->'labels' IS NOT NULL THEN ... END`. On MySQL it is `v MEMBER OF(list)`, as in [A JSON value in a list](#a-json-value-in-a-list), which is NULL if either is (`json/json_value_in_json_list_negated`).
- So is a JSON value tested against an empty literal list, which [Empty lists](#empty-lists) writes `FALSE`: away from the top it is `CASE WHEN <value> IS NOT NULL THEN FALSE END` (`json/json_value_not_in_empty_list`).

A list column of a native list type is guarded in the same places, where its form is not already NULL for a NULL list: see [NULL list columns](#null-list-columns). A repeated field of a row-typed variable, of a native list type or held in JSON, is guarded as a list column is ([NULL list columns](#null-list-columns)); `product.notes` and `product.sizes` are NULL on rows 4 to 7 of the fixtures.

**Elements that lack a field.** In CEL, `exists()` is true if the predicate is true of an element, an error if it is not but fails on one, and false otherwise; `all()` is false if the predicate is false of an element, an error if it is not but fails on one, and true otherwise. A predicate that reads a field of an element of a list of objects is NULL where the element lacks the field. `EXISTS (... WHERE p)` passes over such an element, which is right at the top only; `NOT EXISTS (... WHERE NOT (p))`, the form of `all()`, counts it as true, which is wrong everywhere. SQL's own `IN` with a subquery is CEL's rule: `x IN (SELECT ...)` is TRUE if a row equals `x`, NULL if none does and one is NULL, and FALSE otherwise, FALSE over no rows. So, over a list of objects whose predicate reads a field of the element:

- `exists()` away from the top is `TRUE IN (SELECT p FROM <elements> AS v)`, inside the guard of a list that may be NULL: `NOT (CASE WHEN product.items IS NOT NULL THEN TRUE IN (SELECT (i->>'qty')::numeric > 5 FROM jsonb_array_elements(product.items) AS i) END)` (`json/json_array_objects_exists_negated_missing_field`, `json/json_array_objects_exists_negated`). At the top it keeps the `EXISTS` form.
- `all()`, wherever it is, is `FALSE NOT IN (SELECT p FROM <elements> AS v)` (`json/json_array_objects_all_missing_field`).
- `exists_one()` fails in CEL if the predicate fails on any element, even where it is true of another. `(SELECT COUNT(*) ... WHERE p) = 1` passes over an element on which `p` is NULL, and is wrong at the top too: row 6 of `product` has one item over 5 and one with no `qty`. So, wherever it is, it is `(SELECT CASE WHEN COUNT(*) = COUNT(p) THEN COUNT(CASE WHEN p THEN 1 END) = 1 END FROM <elements> AS v)`, NULL unless `p` is not NULL on every element, and false over no elements (`json/json_array_objects_exists_one`, `json/json_array_objects_exists_one_negated`). `p` is written twice, and its parameters bound twice. It is a scalar subquery, not an `IN`, and MySQL runs it as written.

The source of the elements is as in [JSON lists](#json-lists): `jsonb_array_elements(...) AS i`, `JSON_TABLE(...) AS i`, `json_each(...) AS i`, `UNNEST(CAST(... AS JSON[])) AS _t(i)`. On MySQL and SQLite the comparison is 1, 0 or NULL, and `TRUE` is 1. Over a list that may be NULL, a list read from a JSON key or a repeated field of a row-typed variable (`product.items`, `product.parts`), the form is guarded as above, `CASE WHEN product.items IS NOT NULL THEN FALSE NOT IN (...) END`, in the same places as over a list of scalars: `all()` everywhere, `exists()` and `exists_one()` away from the top (`json/json_dyn_list_objects_exists_negated`, `json/json_array_objects_all_missing_field`, `json/json_array_objects_exists_one_negated`). At the top `exists()` keeps its `EXISTS` form and `exists_one()` its scalar subquery, unguarded, which is false over a NULL list (`json/json_array_objects_exists_one`). `p` is then not at the top, and a comparison in it follows the next rule. `exists()`, `all()` and `exists_one()` over a list of scalars keep their forms; an element that is NULL or JSON null is CEL's `null`, and is compared as in [NULL columns](#null-columns). Except where the predicate compares the element with a `dyn` value: that comparison takes the form for two values that can be null (below), NULL where the value is missing, and the predicate is NULL where CEL fails as a predicate that reads a field of an element is. So over a list of scalars too, `exists()` away from the top is `TRUE IN (SELECT p ...)` and `all()`, wherever it is, `FALSE NOT IN (SELECT p ...)`, each inside the guard of a list that may be NULL and, on MySQL, bare there: `!product.tags.exists(t, t == product.metadata.brand)` and `product.tags.all(t, t != product.metadata.brand)` selected row 7, whose tags are `[null, toys]` and whose metadata has no brand, where CEL fails (`json/json_null_element_vs_value_exists_negated`, `json/json_null_element_vs_value_all`; PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite 3.51, DuckDB 1.4.5, 1.5.6 and 2.0.0). `exists_one()` takes the scalar subquery above by the same rule, NULL unless the predicate is not NULL on every element, and away from the top inside the guard of a list that may be NULL: `!product.tags.exists_one(t, t != product.metadata.brand)` with `(SELECT COUNT(*) ... WHERE p) = 1` selected row 7, where CEL fails (`json/json_null_exists_one_element_vs_dyn_value`, `json/json_null_exists_one_element_vs_dyn_value_negated`; PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite 3.51, DuckDB 1.4.5, 1.5.6 and 2.0.0). Before v0.27.0 no case covered it. Spark's `exists()` and `forall()` are three-valued already. Before v0.26.0 no case compared an element of a list of scalars with a `dyn` value. Before v0.16.0 no case covered `exists_one()` over a list of objects or over a list read from a JSON key; over such a list it is guarded as `exists()` is (`json/json_dyn_list_exists_one_negated`).

**MySQL.** MySQL 8.0 and 8.4 make a semijoin of an `IN` subquery that is a conjunct of the `WHERE` once `NOT` has been pushed through `AND`, `OR` and `NOT`, and over a `JSON_TABLE` of a column of the outer row the semijoin selects no row. `NOT (FALSE NOT IN (SELECT (i.value->>'$.qty') + 0 < 10 FROM JSON_TABLE(product.items, ...) AS i))` is `FALSE IN (...)` to the optimizer and selects nothing where row 1 is right; so do `TRUE IN (...)` at the top, `TRUE IN (...) IS TRUE` and `FALSE NOT IN (...) IS FALSE`. Compared with `TRUE` the subquery is a value and runs as written. So on MySQL the forms above are written `(<form>) = TRUE`, `NOT ((FALSE NOT IN (SELECT ...)) = TRUE)`, except in three places, where they are written bare:

- `FALSE NOT IN (...)` at the top;
- `TRUE IN (...)` as the operand of a `NOT` that is at the top: `NOT (TRUE IN (...))`;
- either inside the `CASE` of a list guard: `NOT (CASE WHEN ... IS NOT NULL THEN FALSE NOT IN (...) END)` (`json/json_dyn_list_objects_all_negated`, `json/json_dyn_list_objects_exists_negated`, `json/json_array_objects_all_negated`).

Every list of objects in the fixtures may be NULL, a list read from a JSON key or a repeated JSON field, so in every case the subquery stands inside the `CASE` of its guard and is bare, under `NOT`, `OR`, `IS TRUE`, a comparison with `TRUE` or `FALSE` and the condition of a conditional alike: `(CASE WHEN product.items IS NOT NULL THEN TRUE IN (...) END) != TRUE` (`json/json_array_objects_exists_not_equals_true`). The comparison with `TRUE` is for a list of objects that cannot be NULL, which no case covers. Before v0.22.1 the repeated fields `product.items` and `product.parts` were not guarded, and the cases over them asserted the comparison with `TRUE`.

There the subquery stays a `NOT IN` conjunct, which MySQL runs as an antijoin, or stands under `OR` or inside a `CASE`, where it makes no semijoin. Everywhere else it is compared with `TRUE`, also where the bare form happens to select the right rows: under a `NOT` that is not at the top, `NOT (product.name = 'Thing' OR (FALSE NOT IN (...)) = TRUE)`; as the operand of `IS TRUE` or `IS FALSE`, `(TRUE IN (...)) = TRUE IS TRUE`; and as the condition of a conditional. The other dialects write the bare form everywhere. Before v0.14.0 the suite asserted only the three bare places; from v0.14.0 to v0.22.0 the `json/json_array_objects_` cases asserted these comparisons over an unguarded `product.items`.

**JSON null.** A value whose CEL type is `dyn`, a field of a JSON column (`product.metadata.brand`) or of a `dyn` variable (`tree.a.b`, however its keys are read: [JSON key chains](#json-key-chains)), a field of an element of a JSON list (`v.color`), or an element of a JSON list whose type says nothing of its elements, read by an index (`slots[0]`, `slots` a `dyn` variable), may be JSON null. `->>`, `json_extract` and `JSON_VALUE` give SQL NULL for it, so `==` and `in` give NULL where CEL gives false, and `!=` NULL where CEL gives true. So, before the comparison, the value's JSON type is tested:

- `==` and `in` away from the top: `CASE WHEN <JSON type> = 'null' THEN FALSE ELSE <comparison> END` (`json/json_field_equals_negated_null`, `json/json_field_equals_negated_null_json_column`, `json/json_field_not_in_list_null`).
- `!=` wherever it is, the top included: `CASE WHEN <JSON type> = 'null' THEN TRUE ELSE <comparison> END` (`json/json_field_not_equals_null`).

| Dialect | `<JSON type> = 'null'` |
|---|---|
| postgresql | `jsonb_typeof(x->'k') = 'null'`, `json_typeof` for a `json` column |
| mysql | `JSON_TYPE(x->'$.k') = 'NULL'` |
| sqlite | `json_type(x, '$.k') = 'null'` |
| duckdb | `json_type(x->'k') = 'NULL'` |

The value is read as JSON, with `->` for its last step, as `has()` reads it; a missing key gives a NULL type, the `ELSE` and so NULL. On SQLite `json_type` takes the path of the read, the one path of every step: `json_type(v.value, '$.color')`. A field of an element is tested the same way with the iteration variable in place of the column: `CASE WHEN jsonb_typeof(v->'color') = 'null' THEN FALSE ELSE v->>'color' = 'red' END` (`json/json_dyn_list_objects_exists_negated_json_column`). An index is a step of the path like a key: `slots[0] != "x"` is `CASE WHEN jsonb_typeof(slots->0) = 'null' THEN TRUE ELSE slots->>0 != 'x' END`, `JSON_TYPE(slots->'$[0]') = 'NULL'` on MySQL, `json_type(slots, '$[0]') = 'null'` on SQLite and `json_type(slots->0) = 'NULL'` on DuckDB. A JSON null element is CEL's `null`, so `slots[0] != "x"` is true of `[null]`, where `slots->>0 != 'x'` was NULL; an index past the end, like a missing list, has a NULL type and makes the comparison NULL, as CEL fails there. `IS DISTINCT FROM` is no answer: it is true for a missing list. The cases are `json/json_dyn_variable_list_index_null_element_not_equals`, `json/json_dyn_variable_list_index_null_element_equals_negated` and `json/json_dyn_variable_list_index_null_element_out_of_range`; before v0.24.0 no JSON list of the fixtures indexed by a case held a JSON null. On DuckDB the comparison in the `ELSE` is not at the start of a condition and its access is parenthesized ([JSON access on DuckDB](#json-access-on-duckdb)). MySQL's `->>` gives the text `null` for a JSON null, which compares as CEL does except with the string `"null"`; it is tested the same way, so that the forms agree and are right for every string. At the top `==` keeps its form, and on MySQL `product.metadata->>'$.brand' = 'null'` selects a JSON null (`json/json_field_equals_text_null`; see [Tested engines](#tested-engines)). The rule is for `dyn` values only: a value of a `map<K,V>` variable such as `page.title` has the type `V`, and the fixtures hold no JSON null there.

**A value several keys deep** is tested the same way, read as JSON with every step: `product.metadata.specs.color != "red"` is `CASE WHEN jsonb_typeof(product.metadata->'specs'->'color') = 'null' THEN TRUE ELSE product.metadata->'specs'->>'color' != 'red' END`, with `JSON_TYPE(product.metadata->'$.specs.color')` on MySQL, `json_type(product.metadata, '$.specs.color')` on SQLite, `json_type((product.metadata->'specs'->'color'))` on DuckDB, `JSON_TYPE(JSON_QUERY(JSON_QUERY(product.metadata, '$.specs'), '$.color'))` on BigQuery and `is_variant_null(variant_get(parse_json(product.metadata), '$.specs.color'))` on Spark. A missing key at any step, the last or one before it, gives a NULL type, the `ELSE` and NULL. Row 5 of `product` holds JSON null under `specs.color`, and `product.metadata->'specs'->>'color' != 'red'` missed it (`json/json_null_nested_not_equals`, `json/json_null_nested_equals_negated`, `json/json_null_nested_not_equals_negated`). Before v0.25.0 no case tested a JSON null more than one key deep, and a library tested only a key one step from the column.

**Two values that can be null.** The test above is for a value compared with a constant. A *value that can be null* is a `dyn` value as above, which may also be missing, or a column, a variable of the environment or a column of a row-typed variable, whose SQL NULL is CEL's `null` and which is never missing ([NULL columns](#null-columns)). Where both operands of `==` or `!=` are values that can be null, and one of them is a `dyn` value, CEL fails if either is missing; otherwise, if either is null, `null == null` is true and `null == "x"` false; otherwise the values are compared. With `Na` and `Nb` the *null tests* of the two operands, the forms are, wherever the comparison is, the top included:

- `a == b`: `CASE WHEN Na OR Nb THEN Na AND Nb ELSE a = b END`
- `a != b`: `CASE WHEN Na OR Nb THEN NOT (Na AND Nb) ELSE a != b END`

The null test of a `dyn` value is TRUE where it is JSON null, FALSE where it is another value and NULL where it is missing; that of a column is `c IS NULL`. So a null beside a missing key gives `TRUE AND NULL`, NULL, in the `THEN`, and a value beside a missing key takes the `ELSE`, whose comparison is NULL. The `ELSE` compares with the plain operators, never with `IS DISTINCT FROM` or `<=>`: no operand is null there, and one may be missing, where `IS DISTINCT FROM` is true. At the top `==` takes the form too, since a plain `a = b` is NULL for two nulls, where CEL is true.

| Dialect | null test of a `dyn` value, `product.pair.a` |
|---|---|
| postgresql | `jsonb_typeof(product.pair->'a') = 'null'`, `json_typeof` for a `json` column |
| mysql | `JSON_TYPE(product.pair->'$.a') = 'NULL'` |
| sqlite | `json_type(product.pair, '$.a') = 'null'` |
| duckdb | `json_type(product.pair->'a') = 'NULL'` |
| bigquery | `JSON_TYPE(JSON_QUERY(product.pair, '$.a')) = 'null'` |
| spark | `schema_of_variant(variant_get(parse_json(product.pair), '$.a')) = 'VOID'` |

These are the JSON type tests above, and on every dialect but Spark they are NULL for a missing key already. Spark's `is_variant_null()` is false there, which beside a constant takes the `ELSE` and gives NULL, but here made a JSON null beside a missing key `FALSE AND TRUE`, false, and its `!=` true. `schema_of_variant()` of a JSON null is `VOID` and of a missing key NULL (4.3.0; like `variant_get`, it needs Spark 4.0). So `product.pair.a != product.slug` is, on PostgreSQL:

```sql
CASE WHEN jsonb_typeof(product.pair->'a') = 'null' OR product.slug IS NULL THEN NOT (jsonb_typeof(product.pair->'a') = 'null' AND product.slug IS NULL) ELSE product.pair->>'a' != product.slug END
```

On DuckDB the `dyn` value in the `ELSE` is parenthesized, `(product.pair->>'a') != product.slug`, as there beside a constant. A field of an element of a JSON list of objects is a `dyn` value, tested with the iteration variable in place of the column: in `product.attributes.variants.exists(v, v.color == product.slug)` the predicate is `CASE WHEN json_typeof(v->'color') = 'null' OR product.slug IS NULL THEN json_typeof(v->'color') = 'null' AND product.slug IS NULL ELSE v->>'color' = product.slug END`, inside `EXISTS (...)` at the top and `TRUE IN (...)` below it, as in [Elements that lack a field](#missing-keys-and-json-null). `product.pair` holds two keys that are each JSON null, missing or a value on rows 1 to 7, and `product.slug` is NULL on rows 4 to 7. The constant form, `CASE WHEN <JSON type> = 'null' THEN TRUE ELSE a != b END`, was true for two JSON nulls, where CEL's `null != null` is false, true for a JSON null beside a missing key, where CEL fails, and NULL for a value beside a JSON null, where CEL is true; and a plain `==` at the top missed two nulls. The cases are `json/json_null_two_values_not_equals`, `json/json_null_two_values_equals`, `json/json_null_two_values_equals_negated`, `json/json_null_two_values_equals_conditional` (two `dyn` values), `json/json_null_value_column_not_equals`, `json/json_null_value_column_equals`, `json/json_null_value_column_equals_negated` (a `dyn` value and a column), `json/json_null_jsonb_json_not_equals`, `json/json_null_jsonb_json_equals` (a `jsonb` and a `json` column), `json/json_null_element_field_column_exists`, `json/json_null_element_field_column_exists_negated`, `json/json_null_element_field_column_not_equals_exists` and `json/json_null_element_field_json_exists_negated` (a field of an element). Two columns keep the forms of [NULL columns](#null-columns).

**Beside an operand that may fail.** An operand that is not null in CEL but may fail, a value of a `map<K,V>` variable (`page.title`), arithmetic, a function call or an index, is NULL only where CEL fails. Beside a `dyn` value the null branch is then taken only where it is not NULL: `CASE WHEN <JSON type> = 'null' AND e IS NOT NULL THEN TRUE ELSE <comparison> END` for `!=`, and `FALSE` for `==` away from the top, where `==` at the top keeps its form; `e` is written twice. `slots[0] != page.title` is `CASE WHEN jsonb_typeof(slots->0) = 'null' AND page->>'title' IS NOT NULL THEN TRUE ELSE slots->>0 != page->>'title' END`: the constant form was true on row 2 of `people`, whose element is JSON null and whose page has no title, where CEL fails (`json/json_null_value_missing_key_not_equals`, `json/json_null_value_missing_key_equals_negated`). Spark keeps `is_variant_null()` here, since the `ELSE` is NULL for a missing key.

The iteration variable of a comprehension over a list of scalars is a value that can be null, and compared with a `dyn` value takes the form for two values that can be null (`json/json_null_element_vs_value_exists_negated`, `json/json_null_element_vs_value_all`, `json/json_null_filter_element_vs_dyn_value`); away from the top the comprehension takes the forms of [Elements that lack a field](#missing-keys-and-json-null). Not covered: membership of a `dyn` value in a list that holds a column. Before v0.25.0 the suite stated the JSON null test for a constant only, no case compared a `dyn` value with anything but a constant, and the fixtures had no `product.pair`.

**BigQuery and Spark** are not run by the self-check. Their text follows the same rules, written by analogy from their documentation and checked as text only, except Spark's comprehensions, which were run on Spark 3.5.3 and take their own forms ([Comprehensions on Spark](#comprehensions-on-spark)):

- `has()` is `JSON_QUERY(x, '$.k') IS NOT NULL` on BigQuery and `array_contains(json_object_keys(x), 'k')` on Spark ([`has()` on BigQuery and Spark](#has-on-bigquery-and-spark)).
- The list guard tests the list as the form reads it: `JSON_QUERY(x, '$.k') IS NOT NULL` on BigQuery, whose `x IN UNNEST(NULL)` is false; `get_json_object(x, '$.k') IS NOT NULL` on Spark, around `exists_one()` over a list of scalars (`size(filter(...)) = 1`) only. Spark's `exists()` and `forall()` are NULL for a NULL array and need no guard, nor does its membership, `array_contains`, which is NULL when the array or the value is NULL (Spark SQL built-in functions); but see [NULL columns](#null-columns) for a list holding a null.
- `exists()` and `all()` over a list of objects are `TRUE IN (SELECT p FROM UNNEST(JSON_QUERY_ARRAY(...)) AS v)` and `FALSE NOT IN (...)` on BigQuery. On Spark they are `exists(from_json(..., 'ARRAY<STRING>'), v -> p)` and `forall(...)`, whose three-valued results are those of `TRUE IN` and `FALSE NOT IN`, and `exists_one()` is `CASE WHEN forall(..., v -> (p) IS NOT NULL) THEN size(filter(..., v -> p)) = 1 END` ([Comprehensions on Spark](#comprehensions-on-spark)).
- The JSON null test is `JSON_TYPE(JSON_QUERY(x, '$.k')) = 'null'` on BigQuery, which assumes a `JSON` column, since `JSON_TYPE` takes `JSON`. On Spark it is `is_variant_null(variant_get(parse_json(x), '$.k'))` (Spark 4.0 or later), which is true for a JSON null and false, not NULL, for a missing key: the `CASE` then takes the `ELSE`, which is NULL there. For an element of a list it is `variant_get(parse_json(v), '$.color')`.
- `size()` of a JSON list is `array_size(from_json(...))` without `COALESCE` on Spark too. `array_size(NULL)` is NULL whatever the settings. `size(NULL)`, written before v0.20.0, is NULL with ANSI mode, the default from Spark 4.0, and -1 with `spark.sql.legacy.sizeOfNull`, which is no size CEL gives but is less than every one: `NOT (size(...) = 0)` selected rows 3 and 6 of `product`, which have no labels (`json/json_dyn_list_size_negated`; [NULL list columns](#null-list-columns)).

**OpenSearch** cannot tell a missing list from an empty one, both having no values, nor a JSON null from a missing key ([`has()`](#has)). So `!` of membership or `exists()` over a list read from a JSON key, `all()`, and `==` or `in` of a `dyn` value away from the top, or its `!=`, fail with `unsupported-dialect-feature` there, and so does `==` of two values that can be null at the top, which must select two JSON nulls (`json/json_null_two_values_equals`). A value of a `map<K,V>` variable is indexed, and `!(page.title in [])` is pushed down to `page.title IS NOT NULL`.

Before v0.13.0 the suite did not state these rules. Two cases changed: `json/json_list_size` lost its `COALESCE` on PostgreSQL, MySQL, SQLite, DuckDB and Spark, and `json/json_array_objects_exists_negated` became `NOT (TRUE IN (...))` on every dialect but OpenSearch. Both old texts selected the right rows only because of the data or a guard in the CEL.

## `has()` on BigQuery and Spark

`has()` on a field of a JSON value is true for a key whose value is JSON null ([Missing keys and JSON null](#missing-keys-and-json-null)), and the test must tell such a key from a missing one. `JSON_VALUE(x, '$.k') IS NOT NULL` and `get_json_object(x, '$.k') IS NOT NULL` do not: both give SQL NULL for a JSON null.

| Dialect | `has(x.k)` | `has(x.a.b)` |
|---|---|---|
| bigquery | `JSON_QUERY(x, '$.k') IS NOT NULL` | `JSON_QUERY(x, '$.a.b') IS NOT NULL` |
| spark | `array_contains(json_object_keys(x), 'k')` | ``map_contains_key(from_json(x, 'STRUCT<`a`: MAP<STRING, STRING>>').`a`, 'b')`` |

- **BigQuery.** On a `JSON` value `JSON_QUERY` gives the JSON value `null` for a JSON null, which is not SQL NULL, and SQL NULL for a missing key; on a JSON-formatted `STRING` it gives SQL NULL for both (GoogleSQL JSON functions, `JSON_QUERY`: `JSON_QUERY(JSON '{"a": null}', "$.a")` is JSON `'null'`, `"$.b"` SQL NULL). The form assumes a `JSON` column, as the JSON null test does below, and as the list guard does already. `JSON_KEYS` would also serve, but it lists the keys of nested objects too, by path.
- **Spark.** `json_object_keys` gives the keys of the outermost object, a key whose value is null among them, and NULL when its argument is not an object or is NULL. On Spark 3.5.3, over the rows of the `product` table, `array_contains(json_object_keys(product.metadata), 'brand')` selects rows 1, 2 and 4, and its `NOT` rows 3 and 5. For a path, the test is on the parent, the object that the keys before the last one reach. Before v0.33.0 the parent was read with `get_json_object`, `array_contains(json_object_keys(get_json_object(x, '$.a')), 'b')`, which gives an object as its JSON text but a string without its quotes, so that a parent that is the string `{"b":null}` was read as an object and the test was true, where CEL fails (row 7 of `people`, row 6 of `product`; `key_chains/has_field_field`). From v0.33.0 the parent is read with `from_json` from the value at the root of the path, with a schema that types each key before the last as a struct field and the parent as a map: `has(x.a.c.d)` is ``map_contains_key(from_json(x, 'STRUCT<`a`: STRUCT<`c`: MAP<STRING, STRING>>>').`a`.`c`, 'd')``. A map of strings takes any JSON value, an object or a list as its text; a parent that is not an object, a missing one, a parent under a key that is not an object, and a NULL column make the struct field, and so the test, NULL, with and without ANSI mode (3.5.3 and 4.3.0). Every key is in backquotes, in the schema and in the accessor, so that no key is read as a keyword. After a list index the root is the element, read with `get_json_object` of the path up to the index, and parsed by itself: `has(tree.rows[0].a.b)` is ``CASE WHEN get_json_object(tree, '$.rows[0].a') IS NOT NULL THEN map_contains_key(from_json(get_json_object(tree, '$.rows[0]'), 'STRUCT<`a`: MAP<STRING, STRING>>').`a`, 'b') END`` (`key_chains/after_index_has`, `key_chains/after_index_not_array_has`). The element is an object, whose JSON text `get_json_object` gives as it is, or the test is NULL: `get_json_object` reads a path through the parsed JSON, so `$.rows[0].a` is NULL where `rows` is not a list, where element 0 is not an object, a string whose text is one included, and where it has no `a` or `a` is JSON null; if `a` is not an object, the `MAP` does not parse and the test is NULL too. Other elements of the list are not parsed, so an element that is not an object, as in `[{"a":{"b":null}}, 5]`, does not hide element 0 (3.5.3 and 4.3.0, ANSI on and off). The first draft of v0.33.0 parsed the whole list as ``ARRAY<STRUCT<`a`: MAP<STRING, STRING>>>``, which is NULL for such a list. The test needs a key between the index and the last one: no form is given for `has(tree.rows[0].b)`, whose parent is the element itself, and no case has one. Under a comprehension the iteration variable is the root: ``i -> map_contains_key(from_json(i, 'STRUCT<`sku`: MAP<STRING, STRING>>').`sku`, 'code')``. `variant_get(parse_json(x), '$.a.b') IS NOT NULL` would also tell the cases apart, but needs Spark 4.0.

`!has()` is `NOT` of the form on Spark, whose form is NULL wherever CEL fails, and `NOT` of the guarded form on BigQuery ([JSON key chains](#json-key-chains), "`has()` where CEL fails"; `json/json_has_field_negated`). Under a comprehension over a list of objects the iteration variable takes the place of the column, as on the other dialects ([JSON lists](#json-lists)): `JSON_QUERY(i, '$.sku.code') IS NOT NULL` over `UNNEST(JSON_QUERY_ARRAY(...)) AS i`, and ``exists(from_json(..., 'ARRAY<STRING>'), i -> map_contains_key(from_json(i, 'STRUCT<`sku`: MAP<STRING, STRING>>').`sku`, 'code'))`` on Spark (`json/json_array_objects_has_nested` and the other `_has_nested` cases). The Spark text of `json/json_has_nested_field`, the four `_has_nested` cases and the six `key_chains/has_` cases changed in v0.33.0, with the same rows. Before v0.17.0 `json/json_has_field` expected the `JSON_VALUE` and `get_json_object` forms, and the other `has()` cases did not assert BigQuery or Spark.

## JSON key chains

A key of a JSON value is read as a field, `tree.a`, or by index with a string literal, `tree["a"]`, and the two are one step. An index whose operand is a JSON value (a `map` or `dyn` variable, a JSON column of a row-typed variable, or a value reached from either) and whose index is a string literal is the field of that name. A **key chain** is a run of such steps, fields and indexes in any mix: `tree["a"]["b"]`, `tree.a["b"]`, `tree["a"].b`, `tree["a"].c.d`, `product.metadata["specs"].color`. A key chain gives exactly the SQL of the field chain with the same keys, `tree.a.b`, on every dialect and wherever it stands:

- compared with `==`, and with `!=` or under a negation, with the JSON null test of [Missing keys and JSON null](#missing-keys-and-json-null);
- compared with a number, made a number as in [JSON numbers](#json-numbers);
- under `has()`, with `size()`, in membership, as the range of a comprehension and before a list index, as in [JSON lists](#json-lists);
- as the operand of a string function.

So a chain is one JSON path: `tree->'a'->>'b'` on PostgreSQL, `tree->>'$.a.b'` on MySQL, `json_extract(tree, '$.a.b')` on SQLite, `(tree->'a'->>'b')` on DuckDB, `JSON_VALUE(JSON_QUERY(tree, '$.a'), '$.b')` on BigQuery, `get_json_object(tree, '$.a.b')` on Spark and `tree.a.b` on OpenSearch. A function that depends on the type of the column follows the column at the root of the chain, as for a field chain: on PostgreSQL `json_typeof`, `json_array_length` and `json_array_elements_text`, and `->` in place of `jsonb_extract_path` under `has()`, for a `json` column, and the `jsonb` functions for a `jsonb` column and for a variable.

The libraries wrote other SQL for a chain with an index in it, and each form is wrong on an engine:

- `tree->>'a'->'b'`: `->>` gives text, and PostgreSQL has no `->` for text ("operator does not exist: text -> unknown", 16 and 17).
- `tree->'$.a'->>'$.b'`: MySQL allows `->` and `->>` only after a column, and refuses the second (8.0 and 8.4).
- Nested `json_extract` or `get_json_object` calls on SQLite and Spark, which find a key under a string holding JSON text ([JSON lists](#json-lists)), or a second step left bare, `json_extract(tree, '$.a').b`, which does not parse (SQLite 3.51; `tree->>'a'.b` on PostgreSQL neither).
- The string key taken for a list index: `tree->>0`.
- `jsonb_typeof` of a `json` column ("function jsonb_typeof(json) does not exist", PostgreSQL 16 and 17).
- A comparison with a number left uncast, `tree->'a'->>'n' > 4` ("operator does not exist: text > integer").

A field chain must itself read a list with `->` at every step, the last one too: `"q" in tree.a.labels` is `'q' = ANY(ARRAY(SELECT jsonb_array_elements_text(tree->'a'->'labels')))` on PostgreSQL, where a library wrote `tree->'a'->>'labels'`, and failed ("function jsonb_array_elements_text(text) does not exist", 16 and 17; `key_chains/in_field_field`).

In CEL the argument of `has()` ends in a field: `has(tree.a["b"])` does not compile ("invalid argument to has() macro"), and `has(tree["a"].b)` is `has()` of the path `a.b`.

**`has()` of a JSON null.** `has()` of a chain tests whether its last key is present in the object that the rest of the chain reaches, as CEL's `has()` of a key of a map does. A key whose value is JSON null is present, so `has()` is true of it, at any depth and however the chain is written; a key that is absent is false. The forms are those of `json/json_has_field`, `json/json_has_nested_field` and `json/json_has_field_json_column`, and of [`has()` on BigQuery and Spark](#has-on-bigquery-and-spark), each of which tells a JSON null from a missing key:

| Dialect | `has(tree["a"].b)` |
|---|---|
| postgresql | `jsonb_extract_path(tree, 'a', 'b') IS NOT NULL`; on a `json` column `x->'a'->'b' IS NOT NULL`; `x->'k' IS NOT NULL` for one key, on either |
| mysql | `JSON_CONTAINS_PATH(tree, 'one', '$.a.b')` |
| sqlite | `json_type(tree, '$.a.b') IS NOT NULL` |
| duckdb | `json_exists(tree, '$.a.b')` |
| bigquery | `JSON_QUERY(tree, '$.a.b') IS NOT NULL` |
| spark | ``map_contains_key(from_json(tree, 'STRUCT<`a`: MAP<STRING, STRING>>').`a`, 'b')`` |

`jsonb_extract_path` and `->` give the JSON value null for a JSON null, which is not SQL NULL, and SQLite's `json_type` gives `'null'`. BigQuery's form assumes a `JSON` column, as [`has()` on BigQuery and Spark](#has-on-bigquery-and-spark) says. OpenSearch does not index a JSON null and cannot tell one from a missing key, so `has()` of a JSON key fails there with `unsupported-dialect-feature` ([OpenSearch](#opensearch), `has()`). `tree` in `people` and `product.tree` and `product.tree_json` hold the same objects: a JSON null under `a.b` on row 3 and no `a.b` on row 4; a JSON null under `a.c.d` on row 2 and no `d` under the object `a.c` on row 3. 

**`has()` where CEL fails.** `has(e.f)` tests a key of `e` when `e` is a map, and is an error for any other value, a number, a string, a list or null (cel-spec, `doc/langdef.md`, Field Selection: "In all other cases, `has(e.f)` evaluates to an error"). Reaching `e` may fail first: in `has(tree.a.b)`, `tree.a` is an ordinary selection, an error where `tree` lacks `a` or is null. So `has(tree.a.b)` is true where `a` is an object that holds `b`, JSON null included, false where `a` is an object without `b`, and an error where `a` is missing, a number, a string (even one whose text is JSON, `"{\"b\":null}"`) or JSON null, and where the column is NULL. In `has(tree.a)` the parent is `tree` itself, and a NULL column is the error. As for any condition ([Missing keys and JSON null](#missing-keys-and-json-null), "Where FALSE and NULL select the same rows"), the SQL must select no row where CEL fails, whether the condition is `has()` or `!has()`.

cel-go does this only with the option `cel.EnableErrorOnBadPresenceTest(true)`; by default it gives false for `has()` of a key of a number, a string or null, and still fails where `a` is missing or the column is null. cel-python 0.5.0 gives false in every one of these cases, a missing `a` too. The suite follows the language definition, as cel-go does with the option (cel-go v0.33.4, on the values of the fixtures).

At the top a FALSE selects no row as a NULL does, and `has()` keeps its forms above: each is FALSE or NULL wherever CEL fails (PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite 3.51, DuckDB 1.4.5, 1.5.6 and 2.0.0). Away from the top, under `NOT` and everywhere else a condition must be NULL where CEL fails, the form is guarded by a test that the parent is an object, and is NULL where it is not:

```sql
CASE WHEN <JSON type of the parent> = 'object' THEN <has() form> END
```

| Dialect | `!has(tree.a.b)` |
|---|---|
| postgresql | `NOT (CASE WHEN jsonb_typeof(tree->'a') = 'object' THEN jsonb_extract_path(tree, 'a', 'b') IS NOT NULL END)`, `json_typeof` and `x->'a'->'b' IS NOT NULL` for a `json` column |
| mysql | `NOT (CASE WHEN JSON_TYPE(tree->'$.a') = 'OBJECT' THEN JSON_CONTAINS_PATH(tree, 'one', '$.a.b') END)` |
| sqlite | `NOT (CASE WHEN json_type(tree, '$.a') = 'object' THEN json_type(tree, '$.a.b') IS NOT NULL END)` |
| duckdb | `NOT (CASE WHEN json_type(tree->'a') = 'OBJECT' THEN json_exists(tree, '$.a.b') END)` |
| bigquery | `NOT (CASE WHEN JSON_TYPE(JSON_QUERY(tree, '$.a')) = 'object' THEN JSON_QUERY(tree, '$.a.b') IS NOT NULL END)` |
| spark | ``NOT map_contains_key(from_json(tree, 'STRUCT<`a`: MAP<STRING, STRING>>').`a`, 'b')`` |

The parent is read as the JSON null test reads a value ([Missing keys and JSON null](#missing-keys-and-json-null), "JSON null"), with every step as JSON and, on DuckDB, a chain of two steps or more in parentheses, `json_type((tree->'a'->'c'))`; a missing parent, a NULL column and a parent of another type give NULL or another type, and the `CASE` NULL. For one key the parent is the column or variable itself: `jsonb_typeof(tree)` on PostgreSQL, `JSON_TYPE(tree)` on MySQL and BigQuery, and `json_type(tree)` on SQLite and DuckDB. On PostgreSQL the test of one key is `x->'k' IS NOT NULL`, on `jsonb` as on `json`, at the top and under the guard: `x ? 'k'` is true where `x` is a list that holds the string `k` or is the string `k` itself, and a JSON column or `dyn` variable may hold any JSON value, so it selects rows where CEL fails (rows 9 and 10 of `people`, `["a"]` and `"a"`; `key_chains/has_one_key`). `x->'k'` is NULL there, and the JSON value `null` for a key whose value is null. Before v0.33.0 the form was `x ? 'k'` (`json/json_has_field`, `json/key_reserved_word_has`). Spark's form is NULL wherever the parent is not an object already ([`has()` on BigQuery and Spark](#has-on-bigquery-and-spark)), and takes no guard. Without the guard, `NOT jsonb_extract_path(tree, 'a', 'b') IS NOT NULL` selected rows 5 to 8 of `people`, whose `a` is missing, the number 5, the string `{"b":null}` and JSON null, on PostgreSQL, MySQL, SQLite and DuckDB, and on PostgreSQL and SQLite also every row whose `tree` is NULL; `NOT product.tree_json->'a' IS NOT NULL` selected row 7 of `product`, whose column is NULL. Under a comprehension the iteration variable is the root: `product.items.exists(i, !has(i["sku"].code))` is `EXISTS (... WHERE NOT (CASE WHEN jsonb_typeof(i->'sku') = 'object' THEN jsonb_extract_path(i, 'sku', 'code') IS NOT NULL END))`, where the unguarded form selected rows 4 and 6, whose items lack `sku`. The guard does not test that the column itself is an object when the path has more than one key: a parent that is an object is reached only through objects. The cases are `key_chains/has_field_field`, `has_one_key`, `not_has_field_field`, `not_has_index_field`, `not_has_deep`, `not_has_one_key`, `not_has_one_key_json_column`, `not_has_schema_field_field`, `not_has_schema_json_column_field_field`, `loop_not_has_index_field`, `after_index_not_has` and `paren_not_has`. `json/json_has_field_negated` takes the guard from v0.33.0, with the same rows. Before v0.33.0 the suite did not cover a row where `has()` fails, and `!has()` was `NOT` of the form at the top.

**Chains on loop elements.** The iteration variable of a comprehension over a JSON list of objects is a JSON value, as a field of it already is ([JSON lists](#json-lists), "Elements that are objects"), and a chain of keys from it is a key chain like one from a column: `v["k"]`, `i["sku"].code` and `v["a"].b` give exactly the SQL of `v.k`, `i.sku.code` and `v.a.b`, with the iteration variable in place of the column, in every context above, under `exists()`, `all()`, `exists_one()` and `filter()`, over a repeated JSON field whose elements are JSON (`product.items`, `product.parts`), over a `dyn` list under a JSON column (`product.metadata.variants`) and over a list in a `dyn` variable (`tree.rows`). Go wrote `v[1]` for `v["k"]`, and Python `i->>'sku' ? 'code'` for `has(i["sku"].code)`. An iteration variable that ranges over a list of strings is not a JSON value, even where it has the name of one: in `string_list.exists(tree, tree == "a")` and `tree["a"]["labels"].exists(tree, tree == "p")` the element is compared as text ([JSON lists](#json-lists), "An iteration variable with the name of a variable"). No case uses `map()` over a list of objects, and none is added.

**A chain after a list index.** A list index is a step of the path like a key ([JSON lists](#json-lists), "An index"), kept as JSON where more steps follow, and the keys after it continue the one path: `tree.rows[0].a.b`, `tree["rows"][0]["a"]["b"]` and `product.metadata["variants"][0].color` are

| Dialect | `tree.rows[0].a.b == "r"` |
|---|---|
| postgresql | `tree->'rows'->0->'a'->>'b' = 'r'` |
| mysql | `CASE WHEN JSON_TYPE(tree->'$.rows') = 'ARRAY' THEN tree->>'$.rows[0].a.b' END = 'r'` |
| sqlite | `json_extract(tree, '$.rows[0].a.b') = 'r'` |
| duckdb | `(tree->'rows'->0->'a'->>'b') = 'r'` |
| bigquery | `JSON_VALUE(tree, '$.rows[0].a.b') = 'r'` |
| spark | `get_json_object(tree, '$.rows[0].a.b') = 'r'` |

On BigQuery a path with an index in it is one path, as `JSON_VALUE(doc, '$.labels[0]')` is, and the JSON reads of the null test and of a list are `JSON_QUERY(tree, '$.rows[0].a.b')`. The same holds in every context above, and for a second index after the keys, `tree.rows[0].a.labels[0]`. An index past the end is NULL, as CEL fails there, and the JSON null test is NULL too (`key_chains/after_index_out_of_range_not_equals`). No rule of the suite covers a negative literal index into a JSON list, and no case has one. Go and .NET wrote `tree->'rows'->>0.a.b`, which PostgreSQL does not parse ("trailing junk after numeric literal", 17). OpenSearch has no list index, and fails with `unsupported-dialect-feature`.

An index reads only a list. Where the value at the index's place is not a list, CEL fails, an object whose key is the text `"0"` included (an `int` index into a map finds no key), and the SQL must be NULL:

- On PostgreSQL `has()` of such a path is a chain of `->`, `tree->'rows'->0->'a'->'b' IS NOT NULL`, as on a `json` column; `->` with an integer reads only an array. `jsonb_extract_path(tree, 'rows', '0', 'a', 'b')` reads `'0'` as a key of an object, and selects `{"rows":{"0":{"a":{"b":null}}}}` (16 and 17).
- MySQL reads `[0]` of a value that is not an array as the value itself (MySQL reference manual, "The JSON Data Type", searching and modifying JSON values), so `tree->>'$.rows[0].a.b'` is `r` in `{"rows":{"a":{"b":"r"}}}` (8.0 and 8.4). Each read of a path in which a list index has more steps after it is made only where each list it indexes is an array: `CASE WHEN JSON_TYPE(tree->'$.rows') = 'ARRAY' THEN tree->>'$.rows[0].a.b' END = 'r'`. That holds for every read: the value, the JSON of the null test, `JSON_CONTAINS_PATH` of `has()`, `JSON_LENGTH`, and the list of `in` and `exists()`. In the guard of `has()` away from the top the test joins the test of the parent: `NOT (CASE WHEN JSON_TYPE(tree->'$.rows') = 'ARRAY' AND JSON_TYPE(tree->'$.rows[0].a') = 'OBJECT' THEN JSON_CONTAINS_PATH(tree, 'one', '$.rows[0].a.b') END)`. A list index that is the last step keeps the form of [JSON lists](#json-lists), "An index", with no test. Not covered: there too MySQL reads `[0]` of a value that is not an array as the value, so `doc->>'$.labels[0]'` is `x` where `labels` is the string `x` and CEL fails; no row holds such a value.
- SQLite's `$.rows[0]`, DuckDB's `->0` and `json_exists(..., '$.rows[0]...')`, and Spark's `get_json_object` read neither object as a list and find nothing (SQLite 3.51; DuckDB 1.4.5, 1.5.6 and 2.0.0; Spark 3.5.3 and 4.3.0). BigQuery's JSONPath is not verified.

The cases are `key_chains/after_index_not_array_equals`, `after_index_not_array_not_equals`, `after_index_not_array_has` and `after_index_not_array_not_has`, on `tree.cells` of `people`: a list of objects on rows 1, 2 and 8, whose element 1 on row 8 is a number, and on rows 6 and 7 the objects `{"a":{"b":"r"}}` and `{"0":{"a":{"b":"r"}}}`.


**Parentheses** carry no meaning in CEL, and a chain in parentheses gives exactly the SQL of the chain without them, in every context: `(t.doc)["a"]["b"]`, `(t.doc.a)["b"]`, `((tree)["a"]).b`, `(t.doc).a.b` and `(tree.a).b` are `t.doc.a.b` and `tree.a.b`, and `has((tree.a).b)` is `has(tree.a.b)`. CEL's grammar keeps no node for them: cel-go parses `(tree.a).b` and `((tree)["a"]).b` to the trees of `tree.a.b` and `tree["a"].b`, and counts no depth for them ([Limits](#limits), "Depth and length"). The cases guard ports with a parser of their own.

**Keys that are not plain names.** A JSON key is a *plain name* when it is not empty, holds only the ASCII letters, the digits and `_`, and does not start with a digit, as a field name must ([Reserved words](#reserved-words)). A key that is not a plain name, `page["a b"]`, `page["a-b"]`, `page[""]` or `page["1a"]`, fails with `invalid-field-name` on every dialect, at any step of a chain (`tree.a["b c"]`). OpenSearch writes a key bare, as a segment of a dotted path, which cannot hold such a key. The other dialects could quote it inside a string or a path, but every library refused it, and the suite keeps one rule for every dialect. A key read as a field is a plain name already, by CEL's grammar of identifiers. A plain key is not checked against a list of reserved words, except on OpenSearch ([Reserved words](#reserved-words), "JSON keys").

**Depth.** Each step of a chain, a field or an index, is one level of depth, as any node of the syntax tree is ([Limits](#limits), "Depth and length").

The cases are in `cases/key_chains.yaml`:

| Where the chain stands | Cases |
|---|---|
| `==` | `key_chains/index_index_equals`, `field_index_equals`, `index_field_equals`, `index_field_field_equals`, and on a `jsonb` column `schema_index_index_equals`, `schema_index_field_equals`, `schema_field_index_equals`, `schema_index_field_field_equals` |
| `!=` and a negated `==`, with the JSON null test | `index_index_not_equals`, `field_index_not_equals`, `index_field_equals_negated`; on a `jsonb` column `schema_index_index_not_equals`, `schema_field_index_equals_negated`, `schema_index_not_equals`; on a `json` column `schema_json_column_index_index_not_equals`, `schema_json_column_index_field_equals_negated`, `schema_json_column_index_not_equals` |
| compared with a number | `index_index_number`, `schema_field_index_number`, `schema_index_number` |
| `has()` | `has_index_field`, `has_field_index_field`, `has_schema_index_field`, `has_schema_metadata_index_field`, `has_schema_json_column_index_field`, `has_schema_json_column_index_index_field` |
| `size()` | `size_index_index`, `size_schema_index_field`, `size_schema_json_column_index_index` |
| membership | `in_field_field`, `in_index_index`, `in_index_field_negated`, `in_schema_index_field`, `in_schema_json_column_field_index` |
| the range of `exists()` or `all()` | `exists_index_index`, `all_field_index`, `exists_schema_index_index`, `exists_schema_index_objects` |
| before a list index | `list_index_index_index`, `list_index_schema_index_field` |
| a string function | `starts_with_index_index` |
| a key that is not a plain name | `key_not_plain_space`, `key_not_plain_hyphen`, `key_not_plain_empty`, `key_not_plain_leading_digit`, `key_not_plain_in_chain` |
| `has()` where CEL fails | `has_field_field`, `has_one_key`, `not_has_field_field`, `not_has_index_field`, `not_has_deep`, `not_has_one_key`, `not_has_one_key_json_column`, `not_has_schema_field_field`, `not_has_schema_json_column_field_field` |
| on a loop element | `loop_index_equals`, `loop_index_equals_json_column`, `loop_index_exists_negated_json_column`, `loop_index_not_equals_column`, `loop_has_index_field`, `loop_has_index_field_json_column`, `loop_has_dyn_index_field`, `loop_not_has_index_field`, `loop_index_number`, `loop_all_index_number`, `loop_exists_one_index_number`, `loop_filter_index_number`, `loop_index_index_equals`, `loop_dyn_index_field_equals`, `loop_tree_field_field_equals`, `loop_tree_index_index_equals`, `loop_tree_in_field_field`, `loop_tree_in_index_index`, `loop_tree_size_field_field`, `loop_tree_size_index_index`, `loop_starts_with_field`, `loop_starts_with_index`, `loop_variable_shadows_tree_scalars`, `loop_variable_shadows_tree_in_range` |
| after a list index | those beginning `after_index_` |
| in parentheses | those beginning `paren_` |

The OpenSearch text of each is that of the field chain, and fails where the field chain fails: the JSON null test, `has()`, `size()`, membership, `all()`, `exists_one()` and a list index. A string function of a field of a nested element fails there with `unsupported-dialect-feature`, as [Comprehensions](#comprehensions) says for any `exists()` over a list of objects (`key_chains/loop_starts_with_field`, `key_chains/loop_starts_with_index`). Before v0.32.0 the one key read by index in a case was one step on a `map` variable (`json/key_reserved_word_select_index`), the suite did not say what a chain with an index in it is, and the libraries wrote the forms above for some chains and contexts.

## Comparisons with true and false

`x == true`, `x == false`, `x != true` and `x != false` depend on what a NULL `x` means.

- **A boolean column** (or a variable) that is NULL is CEL's `null`, and `null == false` is false and `null != true` true ([`rows`](#rows)). `IS TRUE`, `IS FALSE`, `IS NOT TRUE` and `IS NOT FALSE` give exactly that, wherever they are: `adult IS NOT TRUE` selects row 24, whose `adult` is NULL (`basic/is_not_true`, `basic/not_is_false`).
- **Any other boolean expression**, a comparison, a function, a comprehension, a conditional, is NULL only where CEL fails, and the result must be NULL there too. `IS` gives a value for NULL: `NOT (e IS FALSE)` and `e IS NOT TRUE` are true where CEL fails. So `e != true` and `e != false` are `(e) != TRUE` and `(e) != FALSE`, wherever they are (`basic/comparison_not_equals_true`, `json/json_array_objects_exists_not_equals_true`, `json/json_array_objects_all_not_equals_false`), and `e == true` and `e == false` are `(e) = TRUE` and `(e) = FALSE` away from the top (`basic/comparison_equals_false_negated`, `json/json_array_objects_exists_equals_false_negated`). At the top, where FALSE and NULL select the same rows ([Missing keys and JSON null](#missing-keys-and-json-null)), `==` keeps `e IS TRUE` and `e IS FALSE` (`casts/cast_bool`, `json/json_array_objects_exists_equals_true`, `json/json_array_objects_all_equals_false`).

`e` is in parentheses: PostgreSQL's comparison operators do not associate, and `age > 30 = FALSE` is a syntax error there. On MySQL an `exists()` or `all()` over a list of objects is first compared with `TRUE`, as anywhere it is not bare, `((TRUE IN (...)) = TRUE) != TRUE`, and is bare inside the guard of a list that may be NULL, `(CASE WHEN product.items IS NOT NULL THEN TRUE IN (...) END) != TRUE` ([Missing keys and JSON null](#missing-keys-and-json-null), MySQL). On DuckDB the comparison is the whole of the parenthesised group, and a JSON access in it needs no parentheses of its own ([JSON access on DuckDB](#json-access-on-duckdb)). On OpenSearch the literal is lower case, as for a boolean column, and `!` of `(e) = false` takes the inverse operator, `(e) != false`; the comparison runs as a script, which gives NULL for a missing field, and does not select it ([Booleans](#booleans)).

A value of type `dyn` read from JSON, which may be JSON null or missing, is not covered. Before v0.16.0 the suite had no case of `!=` with a boolean literal and an operand that is not a column, nor of `==` away from the top.

## NULL columns

A column that is NULL is CEL's `null` ([`rows`](#rows)), and so is an element of a list of scalars that is NULL, or JSON null. In CEL `null == "a"` is false, `null != "a"` true and `null in ["a"]` false: values of different types are unequal. SQL's `=`, `!=` and `IN` give NULL for a NULL operand. Row 29 of `people` has a NULL `name` and `age`; row 7 of `product` has the labels `[null, "new"]`.

The rule mirrors the one for a JSON null ([Missing keys and JSON null](#missing-keys-and-json-null)): where FALSE and NULL select the same rows, at the top, `==` and `in` keep their forms; `!=` gives NULL where CEL gives true, and is changed wherever it is. So is `==` of two such values, neither a literal nor a parameter: at the top a plain `=` is NULL for two NULLs, where CEL's `null == null` is true. It applies when an operand of `==`, `!=` or `in` is a value whose NULL is CEL's null, a **column** (a variable of the environment, or a column of a row-typed variable such as `product.name`) or the iteration variable of a comprehension over a list of scalars (an **element**), and the other operand is a literal, a parameter, or another such value:

| Dialect | `x != v`, wherever it is | `x == v`, below the top; wherever it is when `v` is a column or an element |
|---|---|---|
| postgresql, duckdb, bigquery | `x IS DISTINCT FROM v` | `x IS NOT DISTINCT FROM v` |
| mysql, spark | `NOT (x <=> v)` | `x <=> v` |
| sqlite | `x IS NOT v` | `x IS v` |
| opensearch | `NOT x = v` | see below |

- **`in` a literal list**, below the top, is `CASE WHEN x IS NULL THEN FALSE ELSE <membership> END` (`basic/in_list_negated`). MySQL's `JSON_OVERLAPS(JSON_ARRAY(x), ...)` is already false for a NULL `x`, and stays as it is.
- **OpenSearch.** `NOT x = v` is a `must_not` query, which selects a document with no value, as CEL's `null != v` is true (`basic/inequality_string_null`). Under a negation `x = v` and `NOT x = v` are each other's negation, as `x = true` and `NOT x = true` are for a boolean column ([Booleans](#booleans)); the inverse operator, `x != v`, does not select a missing field, which is right only for a JSON value, on which CEL fails (`basic/equality_string_negated`). The negation of `x IN (a, b)` is `NOT x = a AND NOT x = b`. In the condition of a conditional, which runs as a script, `x = v` is NULL for a missing field, and `x == v` is `x IS NOT NULL AND x = v` (`basic/ternary_null_column`). The other operand is a literal or a parameter: two columns compared fail with `unsupported-dialect-feature`, since a missing field on either side cannot be told from a value (`basic/inequality_two_null_columns`, `basic/equality_two_null_columns_negated`; see below).
- **Elements.** In a comprehension over a list of scalars, `x != v` in the predicate is null-safe wherever it is, and `x == v` where the predicate is not at the top, as under the `NOT` of `all()`: `NOT EXISTS (SELECT 1 FROM ... AS l WHERE NOT (l IS NOT DISTINCT FROM 'new'))` (`json/json_dyn_list_exists_not_equals_null_element`, `json/json_dyn_list_all_equals_null_element`). In the `WHERE` of `exists()` at the top, `l = 'new'` keeps its form: a NULL element is passed over, which is CEL's false. Beside a column or another element `==` is null-safe there too, and in the `WHERE` of the count of `exists_one()` and of `filter()`: `product.tags.exists(t, t == product.slug)` is `EXISTS (SELECT 1 FROM jsonb_array_elements_text(product.tags) AS t WHERE t IS NOT DISTINCT FROM product.slug)` on PostgreSQL, which selects row 7 of `product`, whose tags are `[null, toys]` and whose slug is NULL; `t = product.slug` missed it on every engine and on Spark (`json/json_null_element_equals_column_exists`, `json/json_null_filter_element_equals_column`), and so did `l = t` for two null elements (`json/json_null_two_elements_equal_exists`). On MySQL such a case excepts its rows: a `JSON_TABLE` column compared with a string column of the fixtures fails on their collation ([Tested engines](#tested-engines)), and with the default collation on both sides the expected text selects row 7 (8.0 and 8.4). On Spark `exists()` is NULL where the predicate is NULL on an element and true on none, so there `x == v` is null-safe in the predicate of every `exists()` that is not at the top, and in every lambda inside it: `NOT exists(string_list, x -> x <=> 'a')` (`comprehensions/exists_negated`, `comprehensions/exists_conditional`, `json/json_dyn_list_exists_negated`). Beside an operand that can fail in CEL, such as arithmetic, a concatenation or a key of a map variable, the comparison there, and `!=` everywhere, is NULL where that operand fails; an operand whose NULL is CEL's `null`, such as a column, is compared with `<=>` alone ([Comprehensions on Spark](#comprehensions-on-spark)).
- **Membership in a list holding a null.** `= ANY`, `IN UNNEST` and `array_contains` are NULL for a list that holds a NULL and not the value. Below the top, inside the guard of a list read from a JSON key, the membership is `COALESCE(<form>, FALSE)` on PostgreSQL, BigQuery and Spark, and Spark's `array_contains`, which needs no guard of its own, is guarded for this: `NOT (CASE WHEN get_json_object(x, '$.labels') IS NOT NULL THEN COALESCE(array_contains(...), FALSE) END)` (`json/json_dyn_list_membership_null_element_negated`, `json/json_dyn_list_membership_negated`, `json/json_dyn_nested_list_membership_negated`, `json/json_value_in_json_list_negated`). MySQL's `JSON_OVERLAPS` and `MEMBER OF` are false for a JSON null element, and the `EXISTS` forms of SQLite and DuckDB pass over it. The value sought there is a literal or a JSON value, which the guard tests; a column that is NULL sought in a list holding a null (`null in [null]` is true) is not covered.
- **`size()`** counts a JSON null element on every dialect (`json/json_dyn_list_size_greater`).

The forms do not depend on whether a column can be NULL, which a port does not know: `age != 20` is `age IS DISTINCT FROM 20` (`basic/inequality_int`). An operand that is any other expression, such as `size(name)` or a value of a `map<K,V>` variable, is NULL only where CEL fails, and keeps the plain operators. A column compared with a `dyn` value, which may be JSON null or missing, takes the form of [Missing keys and JSON null](#missing-keys-and-json-null) for two values that can be null. A boolean column compared with `true` or `false` has its own forms, which are null-safe already ([Comparisons with true and false](#comparisons-with-true-and-false)). `x == null` is `x IS NULL`, as before. Two columns are compared by the forms of the table: row 29 of `people` has neither a name nor a mark, CEL's `null != null` is false, and `name IS DISTINCT FROM mark` passes over it, where rows 7 to 28, which have a name and no mark, are selected (`basic/inequality_two_null_columns`, `basic/equality_two_null_columns_negated`). `==` of two columns is null-safe at the top too: `name == mark` is `name IS NOT DISTINCT FROM mark`, which selects row 29, where `name = mark` selected nothing (PostgreSQL 16 and 17, MySQL 8.0 and 8.4, SQLite 3.51, DuckDB 1.4.5, 1.5.6 and 2.0.0, Spark 3.5.3 and 4.3.0; `basic/equality_two_null_columns`). A column compared with a literal or a parameter keeps `=` at the top, as an element does. Before v0.27.0 `==` of two columns, of a column and an element, and of two elements kept `=` at the top; `comprehensions/exists_literal_list`, `json/loop_variable_shadows_json_variable_nested`, `json/nested_loop_variable_case_referenced` and `json/nested_loop_variable_case_generated_name_taken` changed on every dialect but OpenSearch, with the same rows. On OpenSearch a comparison of two fields by `==` or `!=` has no form: `NOT name = mark` selected row 29, which has neither field (3.5.0), and `name = mark` misses two missing fields, CEL's `null == null`. So where both operands of `==` or `!=` are columns, conversion fails there with `unsupported-dialect-feature`, wherever the comparison is. An operand that is any other expression is not a column: `timestamp(updated_at) == updated_at` is `updated_at = updated_at` (`timestamps/compare_timestamp_of_timestamp`), since CEL fails on `timestamp(null)`. Before v0.26.0 the two cases did not assert OpenSearch. Not covered: a native list column holding a NULL element, which the fixtures cannot hold; and an expression compared with a column, such as `t + "x" == name` or `size(name) == age`, below the top or as the predicate of a strict Spark `filter()`. The expression is NULL only where CEL fails, and keeps the plain operators, but the column's NULL is CEL's null: on row 29 of `people`, whose `name` is NULL, `t + 'x' = name` is NULL where CEL's `"ax" == null` is false, so `!(t + "x" == name)` inside a comprehension, whose `NOT` of NULL is NULL, passes over a row CEL selects, and `aggregate()` on Spark is NULL where CEL keeps going. At the top FALSE and NULL select the same rows, and the plain form is right there. Before v0.25.0 no case compared a NULL column with another column.

Before v0.16.0 the suite had no NULL string or int column. `basic/inequality_int`, `parameterized/multiple_string_params`, `operators/not_and_operand_of_and` and `json/json_array_objects_exists_negated` changed `!=` of a column; `basic/ternary`, `basic/ternary_comparison`, `json/json_array_objects_all_negated_disjunction` and `json/json_array_objects_exists_negated_disjunction` changed `==` of a column below the top; `comprehensions/all`, `comprehensions/filter`, `comprehensions/filter_size`, `comprehensions/filter_then_exists`, `comprehensions/nested_exists`, `comprehensions/nesting_at_limit`, `comprehensions/all_literal_list_string_column`, `json/json_array_all` and `json/json_dyn_list_all` changed `!=` of an element; and the three membership cases above gained `COALESCE`.

## NULL list columns

A column of list type that is NULL is CEL's `null`, as any NULL column is ([`rows`](#rows)), and CEL fails on every operation on it: `size()`, an index, membership, and every comprehension. Row 28 of `people` has a NULL `string_list`, `tags` and `scores`. The SQL must give NULL there wherever FALSE and NULL do not select the same rows, by the rule of [Missing keys and JSON null](#missing-keys-and-json-null) for a list read from a JSON key:

- **`size()`** is the length of the list with no `COALESCE(..., 0)`: `CARDINALITY(string_list)` on PostgreSQL, which is 0 for an empty array where `ARRAY_LENGTH(a, 1)` is NULL, `JSON_LENGTH(string_list)` on MySQL, `json_array_length(string_list)` on SQLite, `array_length(string_list)` on DuckDB, `ARRAY_LENGTH(string_list)` on BigQuery and `array_size(string_list)` on Spark (`arrays/size_list_zero`). `COALESCE` made a NULL list 0, so that `size(string_list) == 0` selected row 28. Spark's `size()` is -1 for a NULL array unless ANSI mode is on or `spark.sql.legacy.sizeOfNull` is false (3.5.3, and 4.3.0 with `spark.sql.ansi.enabled` off), so `size(string_list) < 1` selected row 28 (`arrays/size_list_less_than_one`), and `size()` of a split of a NULL string or of a list read from a missing JSON key was -1 too (`strings/split_limit_size_null`, `json/json_dyn_list_size_negated`). `array_size()` is NULL for a NULL array whatever the settings (3.5.3 and 4.3.0, with and without ANSI mode; Spark 3.3 and later), and is the length of every list on Spark: a column, a list in JSON, a split, and `filter()` or `transform()` of a list, which is NULL for a NULL array (`comprehensions/filter_size_null_list`). Before v0.20.0 the suite wrote `size(...)` on Spark.
- **`size()` of `map()` or `filter()`** of a list that may be NULL is guarded on PostgreSQL, MySQL, SQLite and DuckDB, wherever it is: `CASE WHEN string_list IS NOT NULL THEN COALESCE(ARRAY_LENGTH(ARRAY(SELECT x FROM UNNEST(string_list) AS x WHERE ...), 1), 0) END`, the form for a list that is not NULL inside the guard. The subquery over a NULL list gives no rows, so the mapped or filtered list is empty and its length 0, and `size(string_list.filter(x, x != "bad")) == 0` selected row 28 (`comprehensions/filter_size_zero_null_list`, `comprehensions/map_size_zero_null_list`, `comprehensions/filter_size`). Dropping the `COALESCE` does not serve: the length of an empty array is 0 for `CARDINALITY`, `JSON_LENGTH` and `json_array_length`, as for a list that is not NULL. Spark's `array_size(filter(...))` and `array_size(transform(...))` are NULL for a NULL array, and are not guarded. Before v0.20.0 the size had no guard.

  The guard tests the list as the comprehension reads it, whatever the list is, and does not depend on how its type is known:

  | List | Guard on PostgreSQL |
  |---|---|
  | a list column, `string_list` | `string_list IS NOT NULL` |
  | a repeated JSON column of a row-typed variable, `product.notes` | `product.notes IS NOT NULL` |
  | a list read from a JSON key, `product.metadata.labels` | `product.metadata->'labels' IS NOT NULL` |
  | a split, `name.split(" ")` | `regexp_split_to_array(name, '***=' \|\| ' ') IS NOT NULL` |

  On the other dialects the list is written as their comprehension reads it, and a list read from a JSON key is tested as in [Missing keys and JSON null](#missing-keys-and-json-null): `product.metadata->'$.labels' IS NOT NULL` on MySQL, `json_extract(product.metadata, '$.labels') IS NOT NULL` on SQLite, `(product.metadata->'labels') IS NOT NULL` on DuckDB. `size(product.notes.filter(n, n != "x")) == 0` selected rows 4 to 7 of `product`, whose `notes` are NULL (`json/json_repeated_list_filter_size_zero_null`, `json/json_repeated_list_map_size_zero_null`); `size(product.metadata.labels.filter(l, l != "x")) == 0` rows 3 and 6, which have no labels (`json/json_dyn_list_filter_size_zero`); and `size(name.split(" ").filter(w, w != "a")) == 0` row 29, whose name is NULL (PostgreSQL 16 and 17, DuckDB 1.4.5, 1.5.6 and 2.0.0; `strings/split_filter_size_zero_null`). BigQuery stores no NULL array, and a list column is not guarded there; but a JSON value and a split may be NULL, `UNNEST` of NULL gives no rows, and they are guarded as on the other dialects: `CASE WHEN product.notes IS NOT NULL THEN ARRAY_LENGTH(ARRAY(SELECT ...)) END`, `CASE WHEN JSON_QUERY(product.metadata, '$.labels') IS NOT NULL THEN ...`, `CASE WHEN SPLIT(name, ' ') IS NOT NULL THEN ...`. A `filter()` or `map()` in a branch of a conditional is guarded in its branch (`comprehensions/filter_size_in_conditional_branch`).
- **`size()` of a computed list.** `size(c ? a : b)` is the conditional of the two sizes, `CASE c WHEN TRUE THEN size(a) WHEN FALSE THEN size(b) END`, each size written as on its own, so that a NULL list in a branch gives NULL and no `COALESCE` turns it into 0 (`arrays/size_conditional`). `size(a + b)` is the length of the concatenation with no `COALESCE`: `CARDINALITY(CASE WHEN string_list IS NOT NULL AND tags IS NOT NULL THEN string_list || tags END)` on PostgreSQL, whose concatenation is guarded as in [NULL lists in a concatenation](#null-lists-in-a-concatenation), `JSON_LENGTH(JSON_MERGE_PRESERVE(string_list, tags))` on MySQL, `array_length(string_list || tags)` on DuckDB, `ARRAY_LENGTH(string_list || tags)` on BigQuery and `array_size(string_list || tags)` on Spark; `COALESCE(ARRAY_LENGTH(string_list || tags, 1), 0)` made row 28, whose lists are both NULL, 0 (PostgreSQL 16 and 17; `arrays/size_concatenation`). On SQLite a concatenation fails ([Lists on SQLite](#lists-on-sqlite)). `size([])` is `0`, on every dialect, OpenSearch included: `size([]) == 0` is `0 = 0` (`arrays/size_empty_list`), where an empty array has no type on PostgreSQL ([Empty lists](#empty-lists)). A concatenation of a NULL list and one that is not NULL is in [NULL lists in a concatenation](#null-lists-in-a-concatenation).
- **An index** is NULL for a NULL list on every dialect, as for an index past the end (`arrays/list_var_index`).
- **`all()`** is guarded wherever it is, the top included: `CASE WHEN string_list IS NOT NULL THEN NOT EXISTS (...) END`, and on MySQL `CASE WHEN string_list IS NOT NULL THEN (SELECT COUNT(*) ...) = 0 END` (`comprehensions/all`, `comprehensions/all_int_list`). `NOT EXISTS` is true over the no rows a NULL list gives. Spark's `forall()` is NULL for a NULL array, and is not guarded ([Comprehensions on Spark](#comprehensions-on-spark)).
- **`exists()` and `exists_one()`** away from the top are guarded: `NOT (CASE WHEN string_list IS NOT NULL THEN EXISTS (...) END)` (`comprehensions/exists_negated`, `comprehensions/exists_one_negated`), and the condition of a conditional too (`comprehensions/exists_conditional`). At the top they keep their forms. On Spark `exists()` and `exists_one()`, `array_size(filter(...)) = 1`, are NULL for a NULL array and are not guarded ([Comprehensions on Spark](#comprehensions-on-spark)).
- **A comprehension over `map()` or `filter()`** of a list that may be NULL is guarded as a comprehension over that list is: `all()` wherever it is, `exists()` and `exists_one()` away from the top, by `CASE WHEN T(r) THEN ... END` with `r` the list the `map()` or `filter()` reads ([NULL lists in a concatenation](#null-lists-in-a-concatenation)). The subquery of `map()` over a NULL list gives no rows, so the mapped list is empty, `all()` of it true and `exists()` false: `labels.map(x, x).all(y, y == "x")` selected every row whose `labels` is NULL, on every engine, and is `CASE WHEN labels IS NOT NULL THEN NOT EXISTS (SELECT 1 FROM UNNEST(ARRAY(SELECT x FROM jsonb_array_elements_text(labels) AS x)) AS y WHERE NOT (y IS NOT DISTINCT FROM 'x')) END` on PostgreSQL (`json/json_dyn_variable_map_all_null_list`, `json/json_dyn_variable_map_exists_negated_null_list`, `json/json_dyn_variable_map_filter_exists_negated_null_list`, `comprehensions/map_all_null_list`). `exists_one()` is guarded the same way away from the top, `NOT (CASE WHEN labels IS NOT NULL THEN (SELECT COUNT(*) FROM UNNEST(ARRAY(SELECT x FROM jsonb_array_elements_text(labels) AS x)) AS y WHERE y = 'x') = 1 END)`, where `NOT (0 = 1)` selected every row whose list is NULL (`json/json_dyn_variable_map_exists_one_negated_null_list`, `json/json_dyn_variable_map_filter_exists_one_negated_null_list`, `comprehensions/map_exists_one_negated_null_list`); at the top its count over the empty mapped list is 0, FALSE, and it keeps its form (`json/json_dyn_variable_map_exists_one_null_list`). Before v0.25.0 no case covered `exists_one()` over `map()` or `filter()` of a NULL list. BigQuery's list column is not guarded, as above. Spark's `transform()`, `filter()`, `exists()` and `forall()` of a NULL array are NULL, and are not guarded.
- **Membership** away from the top is guarded where its form is not already NULL for a NULL list: on SQLite, whose `x IN (SELECT value FROM json_each(NULL))` is false, and on DuckDB, whose `x = ANY(NULL)` is false (1.4.5, 1.5.6 and 2.0.0): `NOT (CASE WHEN string_list IS NOT NULL THEN 'a' = ANY(string_list) END)`. PostgreSQL's `= ANY`, MySQL's `JSON_OVERLAPS` and Spark's `array_contains` are NULL for a NULL list, and are not guarded (`arrays/in_list_column_negated`).

The guard tests the column itself, `string_list IS NOT NULL`. On MySQL and SQLite, where a list column is JSON text, that is the same test. BigQuery stores no NULL array: a NULL written to an `ARRAY` column is read back as an empty array (GoogleSQL data types, array type), so on BigQuery a list column is never guarded and its forms are unchanged. OpenSearch cannot tell a NULL list from an empty one, both having no values, so `!` of `exists()` over a list column fails there with `unsupported-dialect-feature` (`comprehensions/exists_negated`), as it does over a list read from a JSON key.

The rule covers every list that may be NULL, however its type is known: a variable declared as a list (`list<T>` in the `default` environment), and a repeated field of a row-typed variable, of a native list type (`product.sizes`, `TEXT[]` on PostgreSQL) or held in JSON (`product.notes`), each with the guards above: `all()` everywhere, `exists()` away from the top, membership away from the top where its form is not NULL for a NULL list, and `size()` of `map()` or `filter()`. For a repeated JSON field that includes membership on PostgreSQL, whose `= ANY(ARRAY(SELECT jsonb_array_elements_text(NULL)))` is false, and on BigQuery, whose `IN UNNEST(JSON_VALUE_ARRAY(NULL))` is false; a native list field is not guarded on BigQuery, as a list column is not (`comprehensions/schema_list_filter_size_null`, `comprehensions/schema_list_all_null`, `comprehensions/schema_list_exists_negated_null`, `arrays/schema_list_membership_negated_null`, `json/json_repeated_list_all_null`, `json/json_repeated_list_exists_negated_null`, `json/json_repeated_list_membership_negated_null`). Before v0.22.0 the suite guarded a variable only, and for a repeated field `size()` of `map()` or `filter()` only; the Go library guarded a variable only, and the Python, Java and .NET libraries guarded schema fields too. The cases do not yet cover membership in `map()` or `filter()` of a NULL list, such as `"a" in string_list.map(x, x)`, which sees an empty list where CEL fails on the dialects other than Spark, nor membership in a repeated JSON field that holds a JSON null. Before v0.24.0 they did not cover a comprehension over `map()` or `filter()` of a NULL list either. Before v0.21.0 no repeated JSON column of the `product` table was NULL: `product.notes` is NULL on every row but the first three, and is a column of the `product` environment's schema.

Before v0.16.0 the suite did not say what a NULL list column is, and no row held one. `arrays/size_list`, `arrays/size_list_comparison` and `json/json_int_compared_with_expression` lost their `COALESCE` on PostgreSQL, MySQL, SQLite, DuckDB and Spark, with `ARRAY_LENGTH(..., 1)` becoming `CARDINALITY` on PostgreSQL; `comprehensions/all`, `comprehensions/all_int_list`, `comprehensions/exists_negated` and `comprehensions/exists_conditional` became guarded on every dialect but BigQuery and OpenSearch, and `comprehensions/exists_negated` fails on OpenSearch.

## NULL lists in a concatenation

CEL fails on `a + b` where either list is `null`, and the concatenation must then be NULL. MySQL's `JSON_MERGE_PRESERVE`, DuckDB's `||` (1.4.5, 1.5.6, 2.0.0), BigQuery's `||` (by its documentation) and Spark's `||` (3.5.3, 4.3.0) are NULL for a NULL operand. PostgreSQL's `||` takes a NULL array as an empty one, `ARRAY['a'] || NULL::text[]` being `{a}` (16 and 17), so `size(string_list + ["x"]) == 1` selected row 28, whose `string_list` is NULL. And `map()` or `filter()` of a NULL list is not NULL on most dialects: its subquery gives no rows, so `ARRAY(SELECT ...)` is an empty array on PostgreSQL, DuckDB and BigQuery, and on MySQL `JSON_ARRAYAGG` over no rows is NULL for an empty list as well as for a NULL one.

**The NULL test of a list.** `T(l)` is a condition that is TRUE where the list `l` is not NULL in CEL and NULL or FALSE where it is:

| `l` | `T(l)` |
|---|---|
| a literal list | none |
| a list column, a repeated field of a row-typed variable, a list read from a JSON key, a split | `<l> IS NOT NULL`, with `l` as the comprehension reads it ([NULL list columns](#null-list-columns)); none for a list column on BigQuery, which stores no NULL array |
| `map()` or `filter()` of `r` | `T(r)` |
| `a + b` | `T(a) AND T(b)`, leaving out an operand with none |
| `c ? a : b` | `c IS NOT NULL` when neither branch has a test; otherwise `CASE c WHEN TRUE THEN T(a) WHEN FALSE THEN T(b) END`, with `TRUE` for a branch that has none |

A branch that is itself a conditional has the test of a conditional, so the test nests as the conditionals do: `CASE adult WHEN TRUE THEN CASE age > 30 WHEN TRUE THEN string_list IS NOT NULL WHEN FALSE THEN tags IS NOT NULL END WHEN FALSE THEN string_list IS NOT NULL END` (`arrays/size_concatenation_nested_conditional`). The conditional is tested per branch, as Spark's failure test is ([Comprehensions on Spark](#comprehensions-on-spark)), because its SQL is not NULL where a branch is a `map()` or `filter()` of a NULL list.

**Where it is used.**

- **A concatenation on PostgreSQL** is `CASE WHEN T(a) AND T(b) THEN a || b END`, with the operands that have no test left out, and written as it is when neither has one: `CARDINALITY(CASE WHEN string_list IS NOT NULL THEN string_list || ARRAY['x'] END) = 1` (`arrays/size_concatenation_null_list`, `arrays/concatenation_null_list_membership`), `CASE WHEN CASE adult WHEN TRUE THEN string_list IS NOT NULL WHEN FALSE THEN tags IS NOT NULL END THEN (CASE adult ... END) || ARRAY['x'] END` (`arrays/size_concatenation_conditional`), and `1 = ANY(ARRAY[1] || ARRAY[2, 3])` with two literals.
- **A `map()` or `filter()` that is an operand of `+`**, or a branch of a conditional that is one, is guarded in place on MySQL and DuckDB, `CASE WHEN T(r) THEN <form> END`, and on MySQL its form is `COALESCE((SELECT JSON_ARRAYAGG(...) ...), JSON_ARRAY())`, so that an empty result is `[]` and not NULL (`comprehensions/map_concatenation_membership_null_list`, `comprehensions/filter_concatenation_size_null_list`, `arrays/size_concatenation_conditional_filter_branch`). On PostgreSQL the guard of the concatenation tests `T(r)`; on BigQuery a `map()` or `filter()` of a list column needs no test. Spark's `transform()` and `filter()` of a NULL array are NULL.
- **`size()` of `map()` or `filter()`** is guarded by `CASE WHEN T(r) THEN ... END`, `r` the list it reads, as in [NULL list columns](#null-list-columns), and that holds for a computed list: over a conditional, `CASE WHEN CASE adult WHEN TRUE THEN string_list IS NOT NULL WHEN FALSE THEN tags IS NOT NULL END THEN ... END`, and on BigQuery `CASE WHEN adult IS NOT NULL THEN ... END` (`comprehensions/filter_size_over_conditional`); over a concatenation, `CASE WHEN string_list IS NOT NULL THEN ... END`, with the concatenation inside written as anywhere else (`comprehensions/filter_size_over_concatenation`). Without it `UNNEST` of a NULL conditional gave no rows and a size of 0, which selected row 24, whose `adult` is NULL, and row 28.

- **Membership in a concatenation away from the top** is guarded on DuckDB and BigQuery, `NOT (CASE WHEN T(a) AND T(b) THEN v = ANY(a || b) END)`, `NOT (CASE WHEN ... THEN v IN UNNEST(a || b) END)`: `= ANY` and `IN UNNEST` of a NULL list are false, and their `NOT` selected the rows where CEL fails. PostgreSQL's guarded concatenation, MySQL's `JSON_MERGE_PRESERVE` and Spark's `||` are NULL for a NULL operand, and so is the membership (`arrays/concatenation_nested_conditional_membership_negated`, `json/json_list_concatenation_membership_negated`, `json/json_int_list_concatenation_membership_negated`). Before v0.23.0 BigQuery was not covered, and some libraries did not guard it.

**An empty literal list** as an operand of `+` is left out, on every dialect: `l + []` and `[] + l` are `l`. PostgreSQL cannot type `ARRAY[]`, and `string_list || ARRAY[]` fails ("cannot determine type of empty array", 16 and 17). With the concatenation gone SQLite needs none, and `size(string_list + [])` is `json_array_length(string_list)` there (`arrays/size_concatenation_empty_list`, `arrays/concatenation_empty_list_membership`). `[] + []` is `[]`. An empty list that is a branch of a conditional cannot be left out. Its NULL test is none, `TRUE` in the test of the conditional, and on PostgreSQL it is `'{}'`, an untyped literal that takes the array type of the other branches of the `CASE`, since `ARRAY[]` has none; MySQL's `JSON_ARRAY()`, DuckDB's and BigQuery's `[]` and Spark's `array()` are typed by the other branches (`arrays/size_concatenation_nested_conditional_empty_branch`). A conditional whose branches are all empty lists is not covered.

Before v0.22.0 the suite did not cover a concatenation with a NULL list, and `arrays/size_concatenation` and `operators/list_concat_columns_in` expected `string_list || tags` and `tags || string_list` on PostgreSQL; their rows are the same, row 28's two lists being both NULL. Not covered: membership in a `map()` or `filter()` of a NULL list away from a concatenation, on the dialects other than Spark. A comprehension over one is guarded by `T(r)` ([NULL list columns](#null-list-columns)).

## Lists of lists

A list whose elements are lists (`matrix`, `list<list<string>>`, or the result of `map()` with a list for each element) has as its size the number of inner lists. On PostgreSQL such a list is a two-dimensional array, whose inner lists all have one length, and `CARDINALITY` counts every element: 4 for `[[a, b], [c, d]]` (16 and 17). So on PostgreSQL `size()` of a list of lists is `COALESCE(ARRAY_LENGTH(x, 1), CARDINALITY(x))`: `ARRAY_LENGTH(x, 1)`, the length of the first dimension, is NULL for an empty array, whose `CARDINALITY` is 0, and both are NULL for a NULL array, on which CEL fails (`arrays/size_list_of_lists_column`, `arrays/size_list_of_lists_column_empty`). `size()` of `map()` keeps its form, `COALESCE(ARRAY_LENGTH(ARRAY(...), 1), 0)` inside the guard, which is already the first dimension (`comprehensions/map_to_lists_size`). A flat list keeps `CARDINALITY`. MySQL's `JSON_LENGTH`, SQLite's `json_array_length`, DuckDB's `array_length` of a `VARCHAR[][]` (1.4.5, 1.5.6, 2.0.0) and Spark's `array_size` count the outer list. BigQuery has no array of arrays (GoogleSQL data types), and a list of lists fails there with `unsupported-dialect-feature`.

An index into a literal list of lists is `(ARRAY[ARRAY['a']])[1][1]` on PostgreSQL, both subscripts after one pair of parentheses: `(ARRAY[ARRAY['a']])[1]` of a two-dimensional array is NULL (16, 17; `arrays/list_of_lists_index_concat_column`). Not covered: an index into a list of lists column, membership in one and a comprehension over one, which on PostgreSQL `UNNEST` flattens to its strings; a list of lists whose inner lists differ in length, which a PostgreSQL array cannot hold.

## Negation as an operand

`!x` that is an operand of a comparison is in parentheses: `active == !adult` is `active = (NOT adult)`, and `active != !adult` is `active != (NOT adult)`. `NOT` binds less tightly than a comparison in SQL, and `active = NOT adult` is a syntax error on MySQL (8.0 and 8.4) and Spark (3.5.3 and 4.3.0), as is `b <=> NOT adult` on Spark; PostgreSQL, SQLite and DuckDB read it. On OpenSearch the negation of a boolean column is `adult = false` ([Booleans](#booleans)), and as an operand it is in parentheses, `active = (adult = false)`, which runs on the current engine (3.5.0). In a Spark comprehension a negation is a call for the failure test, `CASE WHEN (NOT adult) IS NOT NULL THEN b <=> (NOT adult) END` ([Comprehensions on Spark](#comprehensions-on-spark)). The other operand is an expression, so `!=` keeps its plain form ([NULL columns](#null-columns)). The cases are `operators/not_operand_of_equals`, `operators/not_operand_of_not_equals` and `comprehensions/exists_negated_element_vs_not`.

## Conditionals

`c ? a : b` is `CASE c WHEN TRUE THEN a WHEN FALSE THEN b END`, wherever it is: `(name == "a" ? "a" : "b") == "a"` is `(CASE name = 'a' WHEN TRUE THEN 'a' WHEN FALSE THEN 'b' END) = 'a'` (`basic/ternary_comparison`), and `!(age > 30 ? adult : active)` is `NOT (CASE age > 30 WHEN TRUE THEN adult WHEN FALSE THEN active END)` (`operators/not_conditional`).

CEL fails where the condition fails, and where it is `null`. The condition of a `CASE` is not at the top ([Missing keys and JSON null](#missing-keys-and-json-null)), so it is NULL exactly there, and the conditional must then be NULL too. `CASE WHEN c THEN a ELSE b END` takes the `ELSE` for a NULL `c`: `(adult ? "y" : "n") == "n"` selected row 24, whose `adult` is NULL, and `(page.title == "home" ? 1 : 0) == 0` every row without a title (`basic/ternary_null_condition`, `json/json_ternary_missing_key`). The simple `CASE` compares `c` with `TRUE` and with `FALSE`, and a NULL `c` equals neither. It writes `c` once, where `CASE WHEN c THEN a WHEN NOT c THEN b END` would write it twice, binding its parameters twice and negating it by the rules for `NOT`, which on OpenSearch fail for most conditions ([Negation](#negation)).

The form does not depend on whether `c` can be NULL: that depends on which columns may be NULL, which a port does not know. `c` is written as any condition below the top: a `dyn` JSON value compared with `==` is tested for JSON null first, `CASE CASE WHEN jsonb_typeof(product.metadata->'brand') = 'null' THEN FALSE ELSE product.metadata->>'brand' = 'Acme' END WHEN TRUE THEN 1 WHEN FALSE THEN 0 END` (`json/json_ternary_json_null`); on DuckDB a single-step JSON access in it is parenthesized, `CASE (page->>'title') = 'home' WHEN ...` ([JSON access on DuckDB](#json-access-on-duckdb)); on MySQL an `exists()` or `all()` over a list of objects in it is compared with `TRUE` (`json/json_array_objects_all_conditional`). `TRUE` and `FALSE` are written so on every dialect, OpenSearch included. On MySQL and SQLite a condition is 1 or 0, which equal `TRUE` and `FALSE`.

On OpenSearch the `CASE` runs as a script, in which a comparison with a missing field is NULL, and so is `adult = true`, the form of a boolean column ([Booleans](#booleans)), for a missing `adult`: `(CASE page.title = 'home' WHEN TRUE THEN 1 WHEN FALSE THEN 0 END) = 0` selects rows 3 and 17 on 3.5.0. An `exists()` over a list held in a field is a query on a multi-valued or nested field ([Comprehensions](#comprehensions)) and has no value in a script: `(CASE string_list = 'b' WHEN TRUE THEN 1 WHEN FALSE THEN 0 END) = 1` sees one value of the field and selects nothing, and `nested()` there gives "Failed to serialize expression". So such an `exists()` as the condition of a conditional, or as an operand of a comparison, fails with `unsupported-dialect-feature` (`comprehensions/exists_conditional`, `json/json_array_objects_exists_conditional`, `json/json_array_objects_exists_equals_true`).

**Branch types on OpenSearch.** The branches of a `CASE` must have one type there ("All result types of CASE clause must be the same, but found [LONG, INTEGER]"). An int column or arithmetic on one is a `LONG`, and an integer literal an `INTEGER`. So on OpenSearch an integer literal that is a branch of a conditional whose other branch is not an integer literal is written `CAST(n AS LONG)`, and a bound one `CAST(? AS LONG)`: `(age > 30 ? age : 100) > 40` is `(CASE age > 30 WHEN TRUE THEN age WHEN FALSE THEN CAST(100 AS LONG) END) > 40` (`operators/conditional_int_column_and_literal`). Two integer literals are both `INTEGER`, and stay as they are (`json/json_ternary_missing_key`). A function whose result is an `INTEGER` there, such as `LOCATE`, is not covered.

Before v0.14.0 the suite expected `CASE WHEN c THEN a ELSE b END`. `basic/ternary`, `basic/ternary_comparison` and `operators/not_conditional` changed; no name or age in the fixtures is NULL, and their rows are the same.

## Lists on SQLite

SQLite has no array type; a list is JSON text. It also has no function that joins two JSON arrays, and `||` joins their text: `json_array(1) || json_array(2, 3)` is `[1][2,3]`, which is not JSON. So on SQLite the concatenation of two lists, `a + b`, must fail with `unsupported-dialect-feature` (`operators/list_concat_in`, `operators/list_concat_literals_membership`, `operators/list_concat_columns_in`). Before v0.5.0 these cases did not assert SQLite.

## Empty lists

Membership in an empty literal list, `x in []`, is false whatever `x` is, and so is `exists()` over one, whatever the predicate. Each is written as the literal `false` is, wherever it appears: `FALSE`, and `1 = 0` on OpenSearch (see [Constant conditions](#constant-conditions)). Negated it is written as `!false` is: `NOT FALSE`, and `1 = 1` on OpenSearch (`arrays/in_empty_list`, `arrays/not_in_empty_list`, `comprehensions/exists_empty_list`).

The forms used for a list that is not empty fail or mislead on an empty one. PostgreSQL cannot type an empty array: `name = ANY(ARRAY[])` and `UNNEST(ARRAY[])` fail ("cannot determine type of empty array"), and the cast that would fix it, `ARRAY[]::text[]`, needs the type of the elements, which a port without a type checker does not know. On OpenSearch `name IN ()` runs on the legacy engine and selects every row. MySQL, SQLite and DuckDB (1.4.5, 1.5.6, 2.0.0) run their usual forms over an empty list correctly, but the constant is simpler and the same everywhere.

`map()` and `filter()` of an empty literal list are the empty list, and what is done with them is written as for `[]`: `"a" in [].map(x, x + "!")` and `[].filter(x, x != "a").exists(y, y == name)` are `FALSE` (`comprehensions/map_empty_list_membership`, `comprehensions/filter_empty_list_exists`); the subqueries fail on PostgreSQL as above, and on DuckDB 2.0.0 ("Conversion Error").

A JSON value that may be missing, tested against an empty list away from the top of the condition, is not the constant: see [Missing keys and JSON null](#missing-keys-and-json-null). That holds for a field of the iteration variable of a comprehension too, whose predicate is not at the top under `TRUE IN (...)`: `!product.items.exists(i, i.qty in [])` is `NOT (CASE WHEN product.items IS NOT NULL THEN TRUE IN (SELECT CASE WHEN jsonb_typeof(i->'qty') = 'null' THEN FALSE ELSE CASE WHEN i->>'qty' IS NOT NULL THEN FALSE END END FROM jsonb_array_elements(product.items) AS i) END)`, the list guard, the JSON null test of a `dyn` value and then the guard of the value (`json/json_array_objects_field_in_empty_list_negated`). The constant cannot be written before the iteration variable is known: `FALSE` made `exists()` false on an item with no `qty`.

`all()` over an empty literal list is true whatever the predicate, and is written as the literal `true` is: `TRUE`, and `1 = 1` on OpenSearch. `exists_one()` over one is false, written as `exists()` over one is. `size()` of `map()` or `filter()` of one is `0`, as `size([])` is ([NULL list columns](#null-list-columns)): `size([].map(x, x + "!")) == 0` is `0 = 0`, on every dialect.

**Names come first.** The constant is written only after the comprehension's iteration variables have passed the rules for a name: the dialect's limit for an alias, the characters of a plain name, and its list of [Reserved words](#reserved-words) ([Limits](#limits), "Identifier length"). So `[].exists(user, true)` fails with `invalid-field-name` on PostgreSQL and Spark, where `user` is reserved, as `[1, 2].exists(user, true)` does, though its SQL would hold no name: whether an expression converts does not depend on whether its list is empty. The cases are `comprehensions/empty_list_exists_reserved_loop_variable`, `comprehensions/empty_list_all_reserved_loop_variable` and `comprehensions/empty_list_map_reserved_loop_variable` (`user`, PostgreSQL and Spark), and `comprehensions/empty_list_exists_one_loop_variable_past_postgresql_limit` and `comprehensions/empty_list_filter_loop_variable_past_postgresql_limit` (64 characters, PostgreSQL); each converts on the other dialects, to the constant. Before v0.30.0 no case covered `all()` or `exists_one()` over an empty list, or a name that fails over one, and libraries often wrote the constant before they checked the name: three of the five converted `[].exists(user, true)` and `[].all(user, false)` on PostgreSQL and Spark, though every library's lists held `user` there. One library wrote `size()` of `map()` or `filter()` of an empty list as a subquery over a typed empty array.

## Rewriting regular expressions

A CEL pattern is RE2. It is passed to the engine as it is written, with one exception: on PostgreSQL the Perl class escapes take their POSIX forms, `\d` `[[:digit:]]`, `\D` `[^[:digit:]]`, `\w` `[[:alnum:]_]`, `\W` `[^[:alnum:]_]`, `\s` `[[:space:]]`, `\S` `[^[:space:]]` and `\b` `\y` (`regex/digit_class`, `regex/word_class`, `regex/word_boundary`). A leading `(?i)` is handled as in `regex/case_insensitive_flag`, and OpenSearch wraps the pattern ([OpenSearch](#regular-expressions)).

A non-capturing group `(?:...)` is passed unchanged on every dialect: PostgreSQL's ARE, MySQL's ICU, RE2 (DuckDB, BigQuery) and Java (Spark, OpenSearch) all read it (PostgreSQL 16 and 17, MySQL 8.0 and 8.4, DuckDB 1.4.5, 1.5.6 and 2.0.0). `(?:ab)+` is `name ~ '(?:ab)+'` on PostgreSQL (`regex/non_capturing_group_quantified`).

PostgreSQL's rewrite applies only where the text is a class escape. The pattern is read from left to right, and three things are copied as they stand:

- **An escape** other than a class escape, a backslash and the character after it: `\\d` is a backslash and then `d`, and stays `\\d`.
- **A bracket expression**, from `[` to the `]` that closes it, where a `]` right after the `[` or after `[^` is a member, and so is a class such as `[:alpha:]`. A class escape inside one is read by every engine, PostgreSQL's ARE included, and is not rewritten: `[\d-]` stays `[\d-]`, where `[[[:digit:]]-]` is a set of `[` and the digits followed by the text `]-`, and does not match `5` (PostgreSQL 16 and 17; `regex/class_escape_in_bracket_expression`).
- **Quoted text**, from `\Q` to `\E` or the end of the pattern.

Before v0.17.0 the libraries replaced every `(?:` in the text with `(` on PostgreSQL, MySQL, DuckDB and BigQuery, and every class escape on PostgreSQL. That changed patterns in which the text is not a group or a class escape: `[(?:]` is the set of `(`, `?` and `:`, and became `[(]` (`regex/group_opening_in_bracket_expression`); `\(?:` is an optional `(` and then `:`, and became `\(` (`regex/escaped_parenthesis_before_question_colon`); and `[\d-]` became `[[[:digit:]]-]`.

**Patterns that are refused.** A pattern whose group is quantified and holds a quantifier, such as `(a+)+` or `(?:a+)+`, can backtrack catastrophically on engines that backtrack, and conversion must fail with `invalid-regex` on every dialect that has regular expressions (`regex/nested_quantifier_in_non_capturing_group`). The `?` of `(?:` and of `(?i)` opens a group and is not a quantifier: `(?:ab)+` holds none and converts (`regex/non_capturing_group_quantified`). Before v0.17.0 no case covered either, and the Go, Java and .NET libraries refused `(?:ab)+`, and the Python library refused it on Spark. [Regular expression safety](#regular-expression-safety) gives every rule of the check.

## Regular expression safety

A CEL pattern is RE2, which matches in time linear in the length of the string. The engines of PostgreSQL, MySQL (ICU), Spark and OpenSearch (both Java) backtrack, and a pattern that RE2 matches at once can take time exponential in the length of the string there. So a pattern that is a literal is checked when it is converted, and a pattern the check refuses fails with `invalid-regex`, on every dialect that has regular expressions unless a rule below names dialects. The check does not depend on the engine the dialect runs on, except where a rule says so, so that a pattern is refused or accepted alike on PostgreSQL and on DuckDB. A pattern that is not a literal cannot be checked, and is passed as it is (`regex/pattern_from_column`). SQLite has no regular expressions, and on it either failure may come first.

**Reading the pattern.** The structural checks below read the pattern with each bracket expression and each escape as one ordinary character. A bracket expression runs from `[` to the `]` that closes it, as in [Rewriting regular expressions](#rewriting-regular-expressions): a `]` right after the `[` or after `[^` is a member, and so are a class such as `[:alpha:]` and an escaped character. An escape is a backslash and the character after it, with its braces for `\p{Greek}` and `\x{41}`. So a `(`, `)`, `|` or quantifier in a bracket expression or after a backslash is a character to match and not syntax: `([)*a]+)+b` is `([…]+)+b`, and `(\)+)+` is `(x+)+`, both nested quantifiers (`regex/nested_quantifier_hidden_by_bracket_expression`, `regex/nested_quantifier_after_escaped_parenthesis`). Read as syntax, the `)` in either would close the group early and hide the outer quantifier.

The pattern is refused if any of these holds:

1. **Quoted text.** It holds `\Q` anywhere, in a bracket expression too (`regex/quoted_text`). The engines do not all read quoted text, and an empty `\Q\E` read as one character hides a quantifier that follows it: `(a+)\Q\E+b` is `(a+)+b`.
2. **A nested quantifier.** A group followed by a quantifier, `*`, `+`, `?` or a count, holds a quantifier at any depth: `(a+)+`, `(a+a)+b`, `(?:a+)+` (`regex/nested_quantifier`, `regex/nested_quantifier_not_last`). The `?` of `(?:` or `(?i)` opens a group and is no quantifier: `(?:ab)+` converts.
3. **A repeated alternation.** A group that holds `|`, at its own level or in a group at any depth inside it, is followed by `*`, `+`, `{n,}` or `{n,m}`: `(a|b)+`, `(a|(aa))+b`, `(a|b){2,}`, `(a|b){1,3}` (`regex/quantified_alternation`, `regex/quantified_alternation_in_nested_group`, `regex/alternation_repeated_at_least`, `regex/alternation_repeated_range`). Each repetition can take either branch, and a run that both match is split in every way. `(a|b){3}` and `(a|b)?` repeat a bounded number of times and convert (`regex/alternation_repeated_exactly`, `regex/alternation_optional`), and so does a `|` outside every group, or in a group that is not repeated.
4. **A count that is not one everywhere.** Only `{n}`, `{n,}` and `{n,m}`, with `n` and `m` ASCII digits, no white space and no leading zero on a number of more than one digit, are counts. A brace that holds digits, commas and white space, at least one digit, and either white space or such a leading zero, `a{01}`, `a{1, }`, `a{ 3}`, is refused on every dialect: RE2 reads it as text, and the other engines as a count or as an error (`regex/count_with_leading_zero`, `regex/count_with_space`). Any other brace, `{x}`, `{red,blue}`, `{,2}`, `{2,x}` or a `{` with no `}`, is text in RE2, and is refused where the engine reads it otherwise:

   | Dialect | A brace that opens no count |
   |---|---|
   | duckdb, bigquery | accepted: RE2 reads it as text |
   | postgresql | accepted before a character other than a digit, `a{x}`, which the ARE reads as text; refused before a digit, `a{2,x}` ("invalid repetition count(s)") |
   | mysql, spark, opensearch | refused: ICU and Java read every `{` as a count ("Incorrect description of a {min,max} interval"; "Illegal repetition") |

   (`regex/brace_text_not_a_count`, `regex/brace_count_not_well_formed`.) A brace in a bracket expression or after a backslash, `\{` or `\p{L}`, is not read here.
5. **An inline flag group other than a leading `(?i)`.** A flag group, `(?flags)` or `(?flags:...)`, whose flags hold `x`, extended mode, or white space, is refused anywhere: Java and PostgreSQL ignore white space in the pattern in extended mode, which RE2 does not have, and Java skips the white space once `x` is on (`regex/extended_mode_flag`, `regex/space_in_flag_group`). A flag group that sets a flag other than `i`, such as `(?s)`, `(?m)` or `(?-i)`, is refused (`regex/inline_flag_other_than_i`). A standalone flag group, `(?i)`, is accepted only at the very start of the pattern: after an atom RE2 lets a quantifier that follows the group apply to the atom, so that `(a+)(?i)+b` is `(a+)+b`, and PostgreSQL, MySQL and Java reject the pattern (`regex/inline_flag_after_start`). A leading `(?i)` is translated as in `regex/case_insensitive_flag`.
6. **A construct RE2 does not have.** Lookahead `(?=...)` and `(?!...)`, lookbehind `(?<=...)` and `(?<!...)`, a backreference such as `\1`, and a named group written `(?P<name>...)` (`regex/lookahead`, `regex/lookbehind`, `regex/backreference`, `regex/named_group`).
7. **A limit.** The pattern has more than 500 characters, more than 20 groups, counting every `(` that opens a group, `(?:` among them, or groups nested more than 10 deep (`regex/pattern_too_long`, `regex/too_many_groups`, `regex/nesting_too_deep`; `regex/pattern_at_length_limit` and `regex/groups_and_nesting_at_limit` are at the limits and convert). The patterns of the cases are ASCII, in which a port that counts bytes or UTF-16 units counts the same. The kind is `invalid-regex`, not `limit-exceeded`, which is for the limits of [Limits](#limits).
8. **A bracket expression the engine reads as more than a set.** On MySQL, Spark and OpenSearch, a bracket expression that holds a `[` other than an escaped `\[`, or the two characters `&&`, is refused. In RE2 and PostgreSQL's ARE such a `[` is a member of the set, and `&&` two members; ICU and Java read `[` as the start of a nested class and `&&` as intersection. `^[[(]` matches a string that begins with `[` or `(` in RE2, and fails to compile in ICU and Java ("unclosed bracket expression"; "Unclosed character class"); `[[:alpha:]]` is a letter in RE2, PostgreSQL and ICU, and in Java the set of `:`, `a`, `l`, `p` and `h`, so that `^[[:alpha:]]` selects `:)` on Spark 3.5.3; `[a&&b]` matches `a` in RE2 and nothing in ICU and Java (MySQL 8.4, Spark 3.5.3). The rule refuses a POSIX class on MySQL too, where ICU reads it as RE2 does, so that the three dialects have one rule (`regex/bracket_in_bracket_expression`, `regex/posix_class_in_bracket_expression`, `regex/intersection_in_bracket_expression`). With these refused, every bracket expression of a pattern that passes ends where RE2 ends it, on every engine. `^[\[(]` converts on every dialect (`regex/escaped_bracket_in_bracket_expression`).
9. **Not RE2.** The pattern does not compile as RE2 (Go's `regexp/syntax`), whatever the engine of the dialect. `([a[b]c)]+)+b` is `([…]+)+b` in ICU and Java, the union of `a`, `[b]` and `c)` repeated inside a repeated group; RE2 ends the set at the first `]`, and so reads an unbalanced parenthesis (`regex/nested_quantifier_hidden_by_nested_class`). It is refused on every dialect: on MySQL, Spark and OpenSearch by rule 8 as well.

Before v0.18.0 the suite stated rule 2 only, with two cases. The libraries applied rules 1 to 7 and 9 already, with these exceptions at the time of writing: the Java, .NET, Python and Rust libraries accepted `regex/backreference`, and all but the Go library accepted `regex/nested_quantifier_hidden_by_nested_class` on some dialect. No library applied rule 8. Not covered: a scoped flag group after the start, `a(?i:b)`, which PostgreSQL's ARE does not read; a named group written `(?<name>...)`; set difference, `--`, in ICU.

## OpenSearch

The SQL plugin of OpenSearch differs from the other engines in ways that decide the expected text. Each rule below was settled by running the forms on OpenSearch 3.5.0 with the fixtures; quoted errors are the plugin's. Where a CEL expression has no form that selects the rows CEL selects, conversion must fail with `unsupported-dialect-feature`, as list concatenation does on SQLite. Before v0.11.0 the cases recorded these differences in `rows.except`; from v0.11.0 none does.

**The current engine.** The plugin has a current engine, and falls back to a legacy engine for a query the current engine cannot plan. The expected text runs on the current engine. `conformance opensearch` asks the plugin to explain each query (`POST /_plugins/_sql/_explain`), whose answer from the current engine has its plan under `root`, and prints `LEGACY ENGINE` before the ids of any other. `IS TRUE`, `IS NOT TRUE`, `IS FALSE`, `nested(path, condition)` and `EXISTS (SELECT * FROM parent.field AS x WHERE ...)` run on the legacy engine only, which fails on some of them: `CAST(0 AS BOOLEAN) IS FALSE` gives "SQLIntegerExpr cannot be cast to SQLIdentifierExpr".

### Negation

`NOT c` is a `must_not` query: it selects every document that `c` does not match, including one whose field is missing or null. It means `c IS NOT TRUE`, where SQL's `NOT` gives NULL for a NULL operand and selects nothing: `NOT page.title = 'test'` selects every row but row 17, those with no title too, and `NOT adult = true` selects row 24, whose `adult` is NULL. A comparison does not select a missing field: `page.title != 'test'` selects rows 1 and 3 only.

So where the other dialects write `NOT c`, OpenSearch pushes the negation down to the leaves of `c`:

- `NOT (a AND b)` is `NOT a OR NOT b`, `NOT (a OR b)` is `NOT a AND NOT b`, and `NOT NOT a` is `a`, each `NOT` then pushed further. A disjunction that is an operand of `AND` is written in parentheses: `!(age >= 18 && page.title == "home") && name != "Bob"` is `(age < 18 OR page.title != 'home') AND name != 'Bob'` (`operators/not_and_pushed_down`, `operators/not_or_pushed_down`, `operators/not_and_operand_of_and`, `operators/not_of_not`).
- A comparison takes the inverse operator: `=` and `!=`, `<` and `>=`, `>` and `<=` (`json/json_access_negated`: `page.title != 'test'`). `==` and `!=` of a column are the exception: `x = v` and `NOT x = v` are each other's negation ([NULL columns](#null-columns)). So does a function compared with a value: a function of a missing field is NULL, which no comparison selects. `LOCATE('o', page.title) != 1` selects rows 1, 3 and 17, and `(page.title REGEXP p) = 1` negated is `(page.title REGEXP p) != 1` (`strings/starts_with_negated`, `strings/contains_negated`, `regex/matches_negated`).
- `x IN (a, b)` is `x != a AND x != b`: `NOT IN` is a `must_not` and selects a missing `x` (`json/json_not_in_list`).
- `x IS NULL` and `x IS NOT NULL` are each other's negation (`basic/not_is_null`, `basic/not_is_not_null`).
- A boolean column `b`, and the comparisons with `true` and `false`, are negated as in [Booleans](#booleans) (`basic/not_is_not_true`, `basic/not_is_false`).
- A boolean literal that is a condition is negated as the other literal, as in [Constant conditions](#constant-conditions).
- `!` of `exists()` over a list of scalars fails. `NOT string_list = 'a'` is a `must_not`, which selects a document with no values; that may hold an empty list, whose `exists()` is false in CEL, or a NULL one, on which CEL fails, and OpenSearch does not tell them apart ([NULL list columns](#null-list-columns)). Before v0.16.0 it was `NOT string_list = 'a'` (`comprehensions/exists_negated`).
- `!` of membership in a value of a `map<K,V>` variable and an empty list is `x IS NOT NULL`: CEL fails on a missing `x`, and the value is indexed (`json/json_value_not_in_empty_list`). See [Missing keys and JSON null](#missing-keys-and-json-null) for what fails because a missing list cannot be told from an empty one, or a JSON null from a missing key.
- Any other operand of `!` fails with `unsupported-dialect-feature`: a conditional (`operators/not_conditional`), an `exists()` over a literal list or a list of objects (see [Comprehensions](#comprehensions)), a cast, and so on.

### Booleans

| Other dialects | OpenSearch |
|---|---|
| `x IS TRUE` | `x = true` |
| `x IS FALSE` | `x = false` |
| `x IS NOT TRUE` | `NOT x = true` |
| `x IS NOT FALSE` | `NOT x = false` |
| `NOT x`, `x` a boolean column | `x = false` |

`IS TRUE`, `IS NOT TRUE` and `IS FALSE` run on the legacy engine only (`casts/cast_bool` fails there). `NOT x = true` is the one place the `must_not` of `NOT` is wanted: like `IS NOT TRUE` it selects a NULL `x` (`basic/is_not_true` selects row 24), and the legacy engine runs `IS NOT TRUE` as that same `must_not` query. `NOT adult` must not select row 24 (`basic/not`), and `adult = false` does not. Under a negation, `IS TRUE` and `IS NOT TRUE` are each other's negation, and so are `IS FALSE` and `IS NOT FALSE`. See `parameterized/boolean_true_inline` and `casts/cast_bool`.

The table is for a boolean column. A condition that is not a column, compared with `true` or `false`, is `(e) = false`, `(e) != true` and so on, as on the other dialects, with the inverse operator under a negation ([Comparisons with true and false](#comparisons-with-true-and-false)).

### Constant conditions

The plugin drops a boolean literal that is a condition. `WHERE false` selects every row, and so does `WHERE true`; `age > 40 AND FALSE` selects row 3, as `age > 40` does; and `FALSE OR age > 40` falls back to the legacy engine, which fails ("inner bool query clause cannot be null"). A comparison of two constants is planned as any other comparison: `1 = 0` selects nothing, `1 = 1` everything, and `1 = 0 OR age > 40` selects row 3, all on the current engine.

So on OpenSearch a boolean literal that is a condition, as the whole condition or as an operand of `AND`, `OR` or `!`, is `1 = 0` for `false` and `1 = 1` for `true`, and its negation is the other (`basic/literal_false_in_condition`). So is a condition that is constant by the rule of [Empty lists](#empty-lists). A literal that is an operand of a comparison is not a condition and is written as it is: `adult = true`.

### Comprehensions

`EXISTS (SELECT * FROM parent.field AS x WHERE ...)` runs only on the legacy engine, which rejects it over a multi-valued field ("Unsupported subquery"; with a table alias, "failed to find nested object"), when the qualifier is the index name or its alias ("Unsupported place to use nested field under parent: product"), and over a nested field inside an object ("nested object under path [metadata] is not of nested type"). The plugin has no `FROM` over a literal list. Only `exists()` is translated, in the three shapes below. `all()`, `exists_one()`, `map()`, `filter()`, a comprehension inside another, and `exists()` of any other shape fail with `unsupported-dialect-feature`.

**Over a list of scalars.** A list of scalars, as a `list<T>` column or a list in JSON, is a multi-valued field. A comparison of a multi-valued field with a constant matches a document if any value matches, which is what `exists()` means. So an `exists()` whose predicate is one comparison of the element with a constant, by `==`, `<`, `<=`, `>` or `>=`, is that comparison with the field in place of the element: `string_list.exists(x, x == "good")` is `string_list = 'good'` (`comprehensions/exists`, `json/json_list_exists`, `json/json_dyn_list_exists`, `json/json_array_untyped_exists`). The field is written on the left, and a CEL comparison with the element on the right is mirrored (`5 < x` is `x > 5`): with the constant on the left the comparison runs as a script, which sees one value of the field, the smallest, and `'good' = string_list` selects nothing (`comprehensions/exists_constant_left`, `comprehensions/exists_constant_left_less_than`). Every other predicate fails:

- `!=` runs as a script: `string_list != 'a'` does not select row 1, `['a', 'b']`.
- A predicate that uses a column or another variable runs as a script: `scores > 86 + 0 * age` selects nothing, where `scores > 86` selects row 1, `[90, 85]` (`comprehensions/exists_outer_column`). A comprehension inside another is such a predicate (`comprehensions/nested_exists`, `comprehensions/nesting_at_limit`).
- Two comparisons joined by `&&` may each match a different value: `scores > 86 AND scores < 89` selects row 1.
- `startsWith()` and the other string functions: `LIKE` ignores case, and `LOCATE` runs as a script (`json/json_array_exists`).

**Over a literal list.** `exists()` is the `OR` of the predicate with each element in place of the iteration variable, in parentheses: `[17, 45].exists(a, a == age)` is `(17 = age OR 45 = age)`, and `["5_", "Al"].exists(p, name.startsWith(p))` is `(LOCATE('5_', name) = 1 OR LOCATE('Al', name) = 1)` (`comprehensions/exists_literal_list`, `comprehensions/exists_starts_with_element`). Each element is a literal there, so the predicate is translated as any condition is, and fails if that does.

**Over a list of objects.** A JSON list of objects is a `nested` field (see [Tested engines](#tested-engines)). An `exists()` whose predicate is one comparison of a field of the element with a constant, by `==`, `<`, `<=`, `>` or `>=`, is that comparison of `nested(<list>.<field>, <list>)`, written on the left: `product.items.exists(i, i.qty > 5)` is `(nested(product.items.qty, product.items)) > 5`, a JSON number written as in [JSON numbers](#json-numbers), and `product.metadata.variants.exists(v, v.color == "red")` is `nested(product.metadata.variants.color, product.metadata.variants) = 'red'`. The second argument names the nested field; without it the plugin takes the parent of the field to be the nested field, which fails for a field more than one step down ("nested object under path [items.sku] is not of nested type"). The path to the field is the whole path from the column, however many steps it has on either side of the nested field: `product.items.exists(i, i.sku.code == "A1")` is `nested(product.items.sku.code, product.items) = 'A1'`, and `product.metadata.variants.exists(v, v.sku.code == "A1")` is `nested(product.metadata.variants.sku.code, product.metadata.variants) = 'A1'` (`json/json_array_objects_nested_path`, `json/json_dyn_list_objects_nested_path`). Every other predicate fails:

- `!=`, and a constant on the left: "Failed to serialize expression".
- Arithmetic on the field, outside `nested()` ("Failed to serialize expression") or inside it ("Illegal nested field name") (`json/json_array_objects_number_arithmetic` and the other `_number_arithmetic` and `_divided_by_whole_double` cases).
- `has()` on a field of the element: `IS NOT NULL` of `nested()` does not serialize, and see [`has()`](#has) (the `_has_nested` cases).
- String functions: `LOCATE` of `nested()` does not serialize, and `LIKE` ignores case.
- Two or more comparisons: `nested(f) = x AND nested(g) = y` may match two different elements. `nested(product.metadata.variants.color, ...) = 'blue' AND nested(product.metadata.variants.qty, ...) < 5` selects row 1, whose blue variant has 10. `nested(path, condition)`, which keeps to one element, runs on the legacy engine only.

`!` of an `exists()` over a list of objects fails too: the `must_not` selects a document with an element that lacks the field, where CEL's `exists()` fails (`NOT nested(product.items.qty, product.items) > 5` selects row 4, whose only item has no `qty`) (`json/json_array_objects_exists_negated`). So does `!` of an `exists()` over a literal list that is not empty. The three shapes are conditions, run as queries: an `exists()` over a list of scalars or of objects that is a value, the condition of a conditional or an operand of a comparison, fails ([Conditionals](#conditionals)).

### `has()`

OpenSearch does not index a JSON null, so a key whose value is null cannot be told from a missing key: `IS NOT NULL` is false for both, and so is every other test. In CEL `has()` is true of a key whose value is null. So `has()` on a field of a JSON or map column fails with `unsupported-dialect-feature` on OpenSearch, whether or not the data holds a null (`json/json_has_field`, `json/json_has_nested_field`, `json/json_has_field_json_column`, `json/json_has_field_negated`).

### Regular expressions

`REGEXP` is Java's `Pattern.matches`: it matches the whole string, where CEL's `matches()` matches any part of it. `(name REGEXP 'a+') = 1` selects only rows 11 and 12, whose name is `a`. So the pattern `p` is written inside `[\s\S]*(?:p)[\s\S]*`:

```sql
(name REGEXP '[\\s\\S]*(?:a+)[\\s\\S]*') = 1
```

- `[\s\S]` is any character, a line break included; `.` is not, and `.*` would miss `a` in row 10, `a\nb`.
- The group keeps an alternation inside it: `a|z` is `[\s\S]*(?:a|z)[\s\S]*`.
- `^` and `$` in `p` keep their meaning, since `[\s\S]*` can match nothing: `[\s\S]*(?:^b$)[\s\S]*` selects row 13 only.
- An inline flag applies to the rest of the group: `(?i)^alice$` is `[\s\S]*(?:(?i)^alice$)[\s\S]*`, passed unchanged as on Spark (`regex/case_insensitive_flag`).
- In the SQL literal each backslash is doubled, as in the translated pattern itself: `\\s`, `\\d`.
- A pattern that is not a literal is wrapped with `CONCAT`: `(name REGEXP CONCAT('[\\s\\S]*(?:', pattern, ')[\\s\\S]*')) = 1` (`regex/pattern_from_column`).

This holds for every pattern, including those that select the same rows either way. See the cases in `cases/regex.yaml` and `escaping/regex_*`.

### Strings

**`LIKE` ignores case**, on a `keyword` too: `name LIKE 'a%'` selects Alice. So no expected text uses `LIKE`:

| CEL | OpenSearch |
|---|---|
| `s.startsWith(p)` | `LOCATE(p, s) = 1` |
| `s.endsWith(q)` | `LOCATE(REVERSE(q), REVERSE(s)) = 1` |
| `s.contains(q)` | `LOCATE(q, s) > 0` |

`LOCATE` compares exactly (`LOCATE('alice', name) > 0` selects nothing) and takes its argument as it is, so `%`, `_` and `\` need only the escaping of the string literal: `name.startsWith("50%")` is `LOCATE('50%', name) = 1`. `LOCATE('', s)` is 1, as CEL's `startsWith("")` is true. See `strings/starts_with`, `strings/ends_with` and `escaping/starts_with_*`.

**`LENGTH` counts bytes.** `LENGTH(name) = 3` does not select row 22, `zoë`, and there is no `CHAR_LENGTH` or `CHARACTER_LENGTH` ("unsupported method: CHAR_LENGTH"). So `size()` of a string fails with `unsupported-dialect-feature`, and so does `lastIndexOf()`, with or without an offset, which needs the length of the string. `SUBSTRING`, `POSITION`, `LOCATE`, `REVERSE` and `RIGHT` count characters: `SUBSTRING(name, 3, 1) = 'ë'` selects row 22.

**`SUBSTRING` takes `INTEGER` positions**, and a CEL int is a `LONG` ("substring function expected {[STRING,INTEGER],[STRING,INTEGER,INTEGER]}, but got [STRING,LONG]"). As on PostgreSQL ([`SUBSTRING` arguments](#substring-arguments)), a bound that is not an integer literal is written `CAST(x AS INT)`. In `indexOf` with an offset that is not a literal, the offset is `CAST(offset AS INT)` in the sum as well, since the branches of a `CASE` must have one type ("All result types of CASE clause must be the same, but found [LONG, INTEGER]"):

```sql
CASE WHEN POSITION('e' IN SUBSTRING(name, CAST(age - 30 AS INT) + 1)) > 0
  THEN POSITION('e' IN SUBSTRING(name, CAST(age - 30 AS INT) + 1)) + CAST(age - 30 AS INT) - 1
  ELSE -1 END
```

A negative position counts from the end of the string (`SUBSTRING(name, -1) = 'b'` selects Bob), and one before its start fails the whole query (`StringIndexOutOfBoundsException`). `strings/index_of_offset_expression` keeps the offset from being negative on every row.

**`format()`** fails with `unsupported-dialect-feature`: the plugin has no `FORMAT` or other function that applies `%d` or `%f` (`strings/format`).

### Arithmetic and time

**Unary minus** of anything but a number literal does not parse ("err find condition class com.alibaba.druid.sql.ast.expr.SQLUnaryExpr"), not even `-age`. It is written `0 - x`, with `x` in parentheses if it is more than one term: `-created_at.getMonth()` is `0 - (EXTRACT(MONTH FROM created_at) - 1)` (`timestamps/timestamp_getMonth_negated`). A negative number literal is written as it is: `age > -1`.

**A date and an interval.** There is no `+` or `-` between a `DATE`, `TIME` or `TIMESTAMP` and an `INTERVAL` ("+ function expected {[BYTE,BYTE],...}, but got [DATE,INTERVAL]"). `x + interval` is `DATE_ADD(x, INTERVAL n UNIT)` and `x - interval` is `DATE_SUB(x, INTERVAL n UNIT)`, as for a timestamp and a duration: `DATE_ADD(birthday, INTERVAL 1 MONTH)` (`timestamps/date_plus_interval`). A time is cast back from the `TIMESTAMP` that `DATE_ADD` gives: `CAST(DATE_ADD(fixed_time, INTERVAL 1 HOUR) AS TIME)` ([Intervals](#intervals)).

## Comprehensions on Spark

On Spark a comprehension is a higher-order function whose lambda takes the iteration variable, by its CEL name:

| CEL | Spark |
|---|---|
| `l.exists(x, p)` | `exists(L, x -> p)` |
| `l.all(x, p)` | `forall(L, x -> p)` |
| `l.exists_one(x, p)` | `array_size(filter(L, x -> p)) = 1` |
| `l.exists_one(x, p)`, `p` can be NULL where CEL fails (below) | `CASE WHEN forall(L, x -> (p) IS NOT NULL) THEN array_size(filter(L, x -> p)) = 1 END` |
| `l.map(x, e)` | `transform(L, x -> e)` |
| `l.filter(x, p)` | `filter(L, x -> p)` |
| `l.filter(x, p)`, `p` can be NULL where CEL fails (below) | `aggregate(L, ..., (__result__, x) -> CASE p WHEN TRUE THEN ... END)` |

`L` is the list as membership reads it: a column (`string_list`), a literal (`array(17, 45)`), a list in JSON (`from_json(get_json_object(doc, '$.labels'), 'ARRAY<STRING>')`, `from_json(product.items, 'ARRAY<STRING>')`), or the result of another comprehension (`exists(transform(string_list, x -> concat(x, '!')), y -> y = 'good!')`). The predicate is written as on the other dialects, with the iteration variable in place of the column (`(get_json_object(i, '$.qty')) + 0 > 5`); a lambda sees the outer row and the variables of the lambdas around it, so `exists(scores, s -> s < age * 3)` and `exists(string_list, x -> exists(string_list, y -> NOT (x <=> y)))` run as written. `size()` of `map()` or `filter()` is `array_size(...)` without `COALESCE`, as for any list (`comprehensions/filter_size`, [NULL list columns](#null-list-columns)). A comprehension is in parentheses where a subquery was: `NOT (CASE WHEN forall(...) ... END)`; `exists()`, `forall()` and `size(...) = 1` need none of their own, and `!` of them is `NOT exists(...)`.

The subquery the suite expected before v0.19.0, `EXISTS (SELECT 1 FROM EXPLODE(string_list) AS x WHERE x = 'good')`, does not run: `AS x` names the table that `EXPLODE` gives, not its column, and the column is `col` ("A column or function parameter with name `x` cannot be resolved. Did you mean one of the following? [`col`]"), and a subquery over `EXPLODE` of a column of the outer row is not allowed either ("A column or function parameter with name `string_list` cannot be resolved", `comprehensions/nested_exists`).

**NULL.** Spark's `exists()` is three-valued (`spark.sql.legacy.followThreeValuedLogicInArrayExists`, true by default): true if the predicate is true of an element, NULL if it is not but is NULL on one, and false otherwise, false over an empty array. `forall()` is false if the predicate is false of an element, NULL if it is not but is NULL on one, and true otherwise, true over an empty array. These are CEL's `exists()` and `all()`, with NULL for CEL's error, and the same as `TRUE IN (SELECT p ...)` and `FALSE NOT IN (SELECT p ...)` ([Missing keys and JSON null](#missing-keys-and-json-null)), so on Spark those forms are `exists()` and `forall()`, wherever they are. `exists()`, `forall()`, `filter()` and `transform()` of a NULL array are NULL, which is CEL's error on a null list, and on a list read from a missing JSON key, which `from_json` gives as NULL. So neither needs the list guard of [Missing keys and JSON null](#missing-keys-and-json-null) or of [NULL list columns](#null-list-columns): `!string_list.exists(x, x == "a")` is `NOT exists(string_list, x -> x <=> 'a')`, and `string_list.all(x, x != "bad")` is `forall(string_list, x -> NOT (x <=> 'bad'))`.

Two things follow:

- **The predicate of `exists()` away from the top is not at the top.** `EXISTS (... WHERE p)` passes over an element on which `p` is NULL, and `exists()` does not: there it is NULL where the predicate is NULL on an element and true on none. So, by the rule for elements of [NULL columns](#null-columns), `x == v` in the predicate is `x <=> v` when the `exists()` is not at the top (`comprehensions/exists_negated`, `comprehensions/exists_conditional`, `json/json_dyn_list_exists_negated`). At the top it keeps `x = v` where `v` is a literal or a parameter. Where `v` is a column or an element, `x == v` is `x <=> v` wherever it is, the top included, as on every dialect ([NULL columns](#null-columns)): `[17, 45].exists(a, a == age)` is `exists(array(17, 45), a -> a <=> age)`, and `product.tags.exists(t, t == product.slug)` with `t = product.slug` did not select row 7 of `product`, whose tags are `[null, toys]` and whose slug is NULL, where CEL's `null == null` is true (3.5.3 and 4.3.0, with and without ANSI mode; `comprehensions/exists_literal_list`, `json/json_null_element_equals_column_exists`, `json/json_null_two_elements_equal_exists`). Before v0.27.0 it kept `x = v` at the top beside a column or an element too. The predicate of `forall()` is never at the top, as under the `NOT` of `NOT EXISTS`. `x != v` is `NOT (x <=> v)` wherever it is, the top included, as on every dialect.

  - **Which comparisons.** The rule is for a comparison by `==` or `!=` with an element on one side: the iteration variable of any comprehension around the comparison, not only the nearest. It holds in the predicate of an `exists()` away from the top and of every `forall()`, and in every lambda inside one, since an `exists()` or `forall()` there is not at the top either. In `(labels.exists(x, tags.exists(t, x == "zzz")) ? 1 : 0) == 0`, the outer element compared inside the inner lambda is `x <=> 'zzz'`: with `x = 'zzz'`, row 7 of `product`, whose labels are `[null, "new"]`, was not selected, where CEL's `null == "zzz"` is false (`json/json_dyn_list_nested_exists_outer_element_conditional`). So it is for two elements, `t <=> x`, where CEL's `null == null` is true (`json/json_dyn_list_nested_exists_two_elements_conditional`), and for `!=` under a `forall()` inside an `exists()`, `NOT (t <=> x)` (`json/json_dyn_list_exists_all_outer_element_conditional`). An element that is itself a list is compared the same way: `![["a", "b"], ["x"]].exists(l, l == string_list)` is `NOT exists(array(array('a', 'b'), array('x')), l -> l <=> string_list)`, which selects row 28, whose `string_list` is NULL, CEL's `["x"] == null` being false (`comprehensions/exists_negated_list_elements`).
  - **The other operand.** The other operand `e` is compared with `<=>` where its SQL NULL is CEL's `null`, and the comparison is NULL where `e` fails in CEL. The two are told apart by the *failure test* `F(e)` of `e`, a condition that is TRUE where CEL evaluates `e` without error and NULL where it fails. It is defined by the form of `e` in the CEL expression, not by the data:

    | `e` | `F(e)` |
    |---|---|
    | a literal (`null` included), a parameter, a variable of the environment (a column), a field of a row-typed variable (`product.name`), or the iteration variable of any comprehension around the comparison (an element) | none: `e` does not fail, and its NULL is CEL's `null` |
| a field of an element that is a row, `r.name` over a list of rows | `r IS NOT NULL`: CEL fails on a field of a null row, and a NULL field of a row that is present is CEL's `null` |
    | a conditional `c ? a : b` | `c IS NOT NULL` when neither branch has a test; otherwise `CASE c WHEN TRUE THEN F(a) WHEN FALSE THEN F(b) END`, with `TRUE` for a branch that has none |
    | anything else: arithmetic, a concatenation, a function or method call (`size()`, `lowerAscii()`, a cast, an accessor), an index, a key of a `map<K,V>` variable (`page.title`), a field of a JSON value (`product.metadata.brand`) | `e IS NOT NULL`, where `e` is its SQL |

    `c` and `e` are written as elsewhere. The comparison is `x <=> e` and `NOT (x <=> e)` when `e` has no test, and otherwise `CASE WHEN F(e) THEN x <=> e END` and `CASE WHEN F(e) THEN NOT (x <=> e) END`, with what `F(e)` writes written again in the comparison and its parameters bound again. A conditional takes its condition's NULL, which is always CEL's error, as CEL fails on a `null` condition; a branch that is a column, which may be CEL's `null`, is not tested. So `!["a"].exists(x, x == (adult ? name : "x"))` is `NOT exists(array('a'), x -> CASE WHEN adult IS NOT NULL THEN x <=> (CASE adult WHEN TRUE THEN name WHEN FALSE THEN 'x' END) END)`: row 29, whose `adult` is true and `name` NULL, is selected, CEL's `"a" == null` being false, and row 24, whose `adult` is NULL, is not, as CEL fails there (`comprehensions/exists_negated_element_vs_conditional`, `comprehensions/exists_negated_element_vs_conditional_null_condition`). `e IS NOT NULL` for a whole conditional dropped row 29, and `<=>` with no test selected row 24 (3.5.3 and 4.3.0, with and without ANSI mode). Of the rest, each fails in CEL where its SQL is NULL, given an operand that is `null` or a missing key: `null + "!"`, `null * 2`, `size(null)` and `page.title` on a page without a title fail, and their SQL is NULL there. With `x <=> get_json_object(page, '$.title')`, `!string_list.exists(x, x == page.title)` selected rows 15 and 16, whose page has no title and whose lists are not empty, where CEL fails (`comprehensions/exists_negated_element_vs_missing_key`, `comprehensions/exists_negated_element_vs_missing_key_arithmetic`). `!=` is tested wherever it is: at the top `string_list.exists(x, x != page.title)` with `NOT (x <=> ...)` selected rows 15 and 16 too (`comprehensions/exists_not_equals_missing_key`), and with `x != e` a NULL element made `exists()` NULL where CEL's is true (`json/json_dyn_list_exists_not_equals_expression`). At the top `x == e` keeps `x = e`, except beside a column or an element, which is `x <=> e` there too (above). Over a list of rows, `!recs.exists(r, ["a"].exists(x, x == r.name))` is `NOT exists(recs, r -> exists(array('a'), x -> CASE WHEN r IS NOT NULL THEN x <=> r.name END))`: with `x <=> r.name` alone a row whose `recs` is `[NULL]` was selected, and with `r.name IS NOT NULL` as the test one whose `recs` is `[{name: NULL}]` was not (3.5.3 and 4.3.0, with and without ANSI mode; `comprehensions/exists_negated_row_list_null_row`). **Binding twice.** What `F(e)` writes is written again in the comparison, and in the parameterized conversion its parameters are bound again: `CASE WHEN concat(name, ?) IS NOT NULL THEN x <=> concat(name, ?) END`, with the values `["!", "!"]` (`parameterized/spark_failure_test_binds_twice`). A Spark lambda cannot name a value once, and the suite accepts the second binding, as it does for `exists_one()` over a list of objects. One kind of operand is misjudged by the table, and no case covers it: an index of a list that holds a null, whose NULL may be CEL's `null`. A field of a JSON value, and an index of a JSON list whose type says nothing of its elements, may be JSON null, which is CEL's `null`; from v0.25.0 an element compared with one is compared by the rule of [Missing keys and JSON null](#missing-keys-and-json-null) for two values that can be null, which is null-correct by itself and takes neither `<=>` nor a failure test. `json/json_null_filter_element_vs_dyn_value` covers an element beside such a value inside `filter()`, and `json/json_null_element_vs_value_exists_negated` and `json/json_null_element_vs_value_all` inside `exists()` and `forall()`.

  Before v0.20.0 the suite applied `<=>` only beside a literal, a parameter or a column. v0.20.0 applied it beside any expression, untested, and `json/json_dyn_list_exists_negated_concat` and `json/json_dyn_list_nested_exists_negated_concat` expected `l <=> concat(product.name, '!')` and `x <=> concat(y, '!')`; from v0.21.0 they are tested, with the same rows (no product's name is NULL). Before v0.21.0 no case compared an element of an outer comprehension inside an inner lambda, an element that is a list, or an element with `!=` beside an expression. The other dialects compare an element with an expression by `=` and `!=` inside `EXISTS (... WHERE ...)`, which passes over a predicate that is NULL because `e` fails and over a NULL element beside `!=`; and two elements by `=` at the top of the subquery, which passes over two NULLs. Those cases assert Spark only, and the gaps are not covered on the other dialects.
- **`exists_one()` counts with `filter()`**, which keeps an element where the predicate is true and drops it where it is false or NULL. Over a list of scalars whose predicate cannot be NULL where CEL fails (below), that is CEL's count, since a NULL element compared with a value by `==` is CEL's false; and `array_size()` of the `filter()` of a NULL array is NULL, so `exists_one()` needs no list guard: `NOT (array_size(filter(string_list, x -> x = 'unique')) = 1)` (`comprehensions/exists_one_negated`, `json/json_dyn_list_exists_one_negated`). Before v0.20.0 it was `size(...)`, which is -1 for a NULL array unless ANSI mode is on, and away from the top it kept the list guard, `NOT (CASE WHEN string_list IS NOT NULL THEN size(filter(string_list, x -> x = 'unique')) = 1 END)`. Over a list of objects whose predicate reads a field, CEL fails where the predicate fails on any element, so the count is taken only where `forall(L, x -> (p) IS NOT NULL)` is true, wherever it is: `CASE WHEN forall(from_json(product.items, 'ARRAY<STRING>'), i -> ((get_json_object(i, '$.qty')) + 0 > 5) IS NOT NULL) THEN array_size(filter(from_json(product.items, 'ARRAY<STRING>'), i -> (get_json_object(i, '$.qty')) + 0 > 5)) = 1 END` (`json/json_array_objects_exists_one`). The `forall()` is NULL for a NULL array, and so is the `CASE`. `p` is written twice, as on the other dialects. The same holds for every predicate that can be NULL where CEL fails, by the rule for `filter()` below, since `filter()` is what counts: beside a `dyn` value, whose two-values form is NULL where the value is missing, `product.tags.exists_one(t, t != product.metadata.brand)` is `CASE WHEN forall(from_json(product.tags, 'ARRAY<STRING>'), t -> (CASE WHEN t IS NULL OR ... END) IS NOT NULL) THEN array_size(filter(...)) = 1 END`, and its `!` with the plain count selected row 7 of `product`, whose tags are `[null, toys]` and whose metadata has no brand (4.3.0, with and without ANSI mode; `json/json_null_exists_one_element_vs_dyn_value`, `json/json_null_exists_one_element_vs_dyn_value_negated`); and beside a column compared by `>`, which CEL fails on when the column is null, `![10, 20, 30].exists_one(x, x > age)` with the plain count selected row 29 of `people`, whose age is NULL (3.5.3 and 4.3.0, with and without ANSI mode; `comprehensions/exists_one_literal_list`, `comprehensions/exists_one_literal_list_negated`). The other dialects count with `COUNT(*) ... WHERE p`, which passes over a NULL predicate, and take the scalar subquery of [Missing keys and JSON null](#missing-keys-and-json-null) only beside a `dyn` value and over a list of objects; the rest is not covered there. Before v0.27.0 the guard was for a predicate that reads a field of an element of a list of objects, and `comprehensions/exists_one_literal_list` was `array_size(filter(array(10, 20, 30), x -> x > age)) = 1`, with the same rows.

**`filter()` whose predicate can fail.** `filter()` drops an element on which the predicate is NULL, where CEL's `filter()` fails: `size(string_list.filter(x, x != page.title)) == 0` with the failure test alone selected rows 15 and 16, whose page has no title, the filtered list being empty (3.5.3 and 4.3.0, with and without ANSI mode; `comprehensions/filter_not_equals_missing_key`). So wherever the predicate can be NULL where CEL fails, as defined below, `l.filter(x, p)` is one pass of `aggregate()`:

```
aggregate(L, CAST(array() AS ARRAY<T>), (__result__, x) -> CASE p WHEN TRUE THEN concat(__result__, array(x)) WHEN FALSE THEN __result__ END)
```

`T` is the Spark type of an element of `L`: `STRING` for a list of strings and for a list read from JSON with `from_json(..., 'ARRAY<STRING>')` whose element type is declared, `BIGINT` for a list of ints. The accumulator keeps the elements on which `p` is true and passes over those on which it is false; where `p` is NULL the `CASE` is NULL, and so is every step after it, `concat()` of a NULL array being NULL. The result is NULL for a NULL `L` as well. `array()` alone has no element type, and the cast gives the start the type of the result. The accumulator is named `__result__`, the name CEL's macros gave theirs, which a CEL expression does not give a variable. `L` and `p` are each written once, so `filter()` of `filter()` grows with the depth of the nesting (`comprehensions/filter_nested_not_equals_missing_key`), and a predicate that reads a field of an object is written the same way (`json/json_array_objects_filter_size`). All three were run on 3.5.3 and 4.3.0, with and without ANSI mode. The forms of [Missing keys and JSON null](#missing-keys-and-json-null) that are NULL where CEL fails are a predicate that can fail too, though they take no failure test: the comparison of an element with a `dyn` value, `CASE WHEN <x is null> OR <v is null> THEN ... END` for two values that can be null, and a `dyn` value beside an operand that may fail, `CASE WHEN <JSON type> = 'null' AND e IS NOT NULL THEN ... END`. With `filter(L, x -> p)` `size(product.tags.filter(t, t != product.metadata.brand)) == 0` selected row 7, whose tags are `[null, toys]` and whose metadata has no brand, and `size(string_list.filter(x, slots[0] != page.title)) == 0` rows 15 and 16, whose page has no title and whose lists are not empty (4.3.0, with and without ANSI mode; 3.5.3 with the null test written without the variant functions); both are `aggregate()` (`json/json_null_filter_element_vs_dyn_value`, `json/json_null_filter_value_vs_missing_key`). An element that is JSON null beside a value that may fail has its failure test already, `CASE WHEN F(e) THEN NOT (x <=> e) END`, and is `aggregate()` by the rule above (`json/json_dyn_variable_filter_null_element_missing_key`). Before v0.26.0 the suite did not say that these forms make a predicate that can fail. A `filter()` whose predicate cannot be NULL where CEL fails keeps `filter(L, x -> p)`. The other dialects pass over the NULL predicate in their subquery; that gap is not covered.

**A predicate that can be NULL where CEL fails.** Plain `filter(L, x -> p)` is kept only where `p` is never NULL where CEL fails. That is decided by the form of `p` in the CEL expression, not by the data, and holds where `p` is built only of:

- a boolean literal;
- `==` or `!=` whose two operands are each a literal (`null` included), a parameter, a column (a variable of the environment, or a field of a row-typed variable such as `product.slug`) or an element (the iteration variable of any comprehension around it). CEL's `==` and `!=` never fail on these, and their SQL is NULL only where CEL is false, `x = 'a'` for a NULL element, or never, `NOT (x <=> 'a')`, `x <=> product.slug` ([NULL columns](#null-columns)). A boolean column compared with `true` or `false` is one of these, `adult IS TRUE` ([Comparisons with true and false](#comparisons-with-true-and-false));
- `!`, `&&` and `||` of such predicates. SQL's `AND` and `OR` of them are NULL only where CEL's `&&` and `||` are false or true with a NULL operand that CEL gives as false.

Everything else can be NULL where CEL fails, and takes `aggregate()`:

- a boolean column or element alone, NULL where it is null, as CEL fails on a null predicate as on a null condition: `size(["a"].filter(x, adult))` with `filter()` was 0 on row 24 of `people`, whose `adult` is NULL (`comprehensions/filter_bool_column_predicate`);
- `<`, `<=`, `>` and `>=` of an element or a column, which CEL fails on beside a null: `size(product.tags.filter(t, t > "s")) == 1` with `filter()` dropped the null of row 7's `[null, toys]` and selected it (`json/json_null_filter_element_ordering`);
- an operand that may fail, a value of a `map<K,V>` variable, a field of a JSON value, arithmetic, a concatenation, an index, a function or method call, whether or not the predicate reads the element: `size(string_list.filter(x, page.title == "home")) == 0` with `filter()` selected rows 15 and 16 of `people`, whose page has no title (`comprehensions/filter_missing_key_not_element`);
- every form of [Missing keys and JSON null](#missing-keys-and-json-null) for a `dyn` value, the JSON null test beside a constant, `CASE WHEN <JSON type> = 'null' THEN TRUE ELSE ... END`, which is NULL for a missing key, as well as the two forms named above: `size(product.tags.filter(t, product.metadata.brand != "Acme")) == 0` with `filter()` selected row 7, whose metadata has no brand (`json/json_null_filter_constant_missing_key`);
- a predicate with a failure test, one that reads a field of an element of a list of objects, membership, a conditional and a comprehension.

The rule errs toward `aggregate()`, which selects what `filter()` selects wherever no element's predicate is NULL. It decides the count of `exists_one()` too (above), and the filter of a three-argument `map()`, which no case covers. A predicate written null-safe by [NULL columns](#null-columns), such as `t <=> product.slug`, is never NULL and keeps `filter()` (`json/json_null_filter_element_equals_column`). The other dialects pass over a NULL predicate in their subquery, and the cases above assert Spark only. All were run on 3.5.3 and 4.3.0, with and without ANSI mode; the JSON null test, `is_variant_null()`, needs Spark 4.0, and on 3.5.3 `json/json_null_filter_constant_missing_key` was run with it written without the variant functions, with the same rows. Before v0.27.0 only a predicate with a failure test, one that read a field of an element of a list of objects, and the two forms of [Missing keys and JSON null](#missing-keys-and-json-null) named above took `aggregate()`; no case had a predicate of the other kinds, and no case's text changed.

**The start value when `T` is not known.** Where the schema says nothing of the elements of `L`, a `dyn` variable such as `labels`, a `dyn` list under a JSON column, or a repeated JSON column with no `element_type`, the start is `slice(L, 1, 0)`: none of the elements of `L` from the first, an empty array of the type of `L`, whatever that is, and NULL for a NULL `L`. `L` is then written twice. `size(labels.filter(x, x != page.title))` is `array_size(aggregate(from_json(labels, 'ARRAY<STRING>'), slice(from_json(labels, 'ARRAY<STRING>'), 1, 0), (__result__, x) -> ...))` (`json/json_dyn_variable_filter_not_equals_missing_key`; 3.5.3 and 4.3.0, with and without ANSI mode). Where `T` is known, by a list column, a literal list or a declared element type, the start stays `CAST(array() AS ARRAY<T>)`, and the cases that have it are unchanged.

**The name of the accumulator.** The accumulator is a parameter of the lambda, and hides any column or variable of the same name in `p`. It is named `__result__`, or, where that name is taken, the first of `__result_1__`, `__result_2__`, ... that is not: not the iteration variable, and not an identifier that the SQL of `L` or `p` references, a column, a field of a row (`product.__result__`) or the parameter of a lambda around the `aggregate()`. A parameter that a lambda inside `L` or `p` binds for itself is not taken: the accumulator of an inner `aggregate()` is a name of its own lambda only, and `filter()` of `filter()` keeps `__result__` for both (`comprehensions/filter_nested_not_equals_missing_key`). A CEL expression cannot name its iteration variable `__result__`: cel-go refuses it ("iteration variable overwrites accumulator variable"). But a column may have that name: in `size(product.tags.filter(t, t != product.__result__[0]))` the predicate reads `product.__result__`, and the accumulator is `__result_1__`, `(__result_1__, t) -> CASE ... WHEN TRUE THEN concat(__result_1__, array(t)) WHEN FALSE THEN __result_1__ END` (`json/filter_accumulator_name_taken`; 3.5.3 and 4.3.0, with and without ANSI mode). Where no identifier has the name, it is `__result__`, and the cases that have it are unchanged. A column whose SQL name differs from its CEL name, by a port's option for column names, is the name the SQL references; the case format has no such option, and no case covers it. Before v0.24.0 the name was always `__result__`.

**Names are compared without regard to case.** Spark resolves the parameters of a lambda, and columns, without regard to case (`spark.sql.caseSensitive` is false by default), so `__RESULT__` is the name `__result__` there, though CEL tells the two apart. A name is taken if it equals the candidate when ASCII letters are compared without regard to case. With the iteration variable `__RESULT__` the lambda `(__result__, __RESULT__)` failed ("The lambda function has duplicate arguments"), and beside the column `people.__RESULT__` the parameter `__result__` hid the column, `get(__RESULT__, 0)` read the accumulator, and the condition selected nothing; the accumulator is `__result_1__` in both (`comprehensions/filter_accumulator_iteration_variable_case`, `comprehensions/filter_accumulator_name_taken_case`; 3.5.3 and 4.3.0, with and without ANSI mode). CEL's own scoping is unchanged and case-sensitive. Before v0.25.0 the names were compared exactly, and the fixtures had no column `__RESULT__`.

Before v0.23.0 such a `filter()` was `CASE WHEN forall(L, x -> (p) IS NOT NULL) THEN filter(L, x -> p) END`, as `exists_one()` over a list of objects still is. It writes `L` and `p` twice, and a `filter()` of it writes the inner one four times, doubling at each level. `comprehensions/filter_not_equals_missing_key` changed its Spark text, with the same Spark rows.

Every Spark text of a comprehension with `rows` was run on Spark 3.5.3 (`apache/spark:3.5.3`, session time zone UTC, tables built from `fixtures/datasets.yaml` with lists as `ARRAY` and JSON as `STRING`), with and without `spark.sql.ansi.enabled`, and selects the ids of its case. Three cases also test a JSON null with `is_variant_null`, which needs Spark 4.0 ([Missing keys and JSON null](#missing-keys-and-json-null)); they were run with that test written as `get_json_object(v, '$.k') IS NULL AND array_contains(json_object_keys(v), 'k')` (`json/json_dyn_list_objects_exists_negated`, `json/json_dyn_list_objects_exists_negated_json_column`, `json/json_array_objects_field_in_empty_list_negated`). The cases added and changed in v0.27.0 were run the same way, on 3.5.3 and 4.3.0, with and without ANSI mode, and select the ids of their case, or of CEL for those with no rows; those that test a JSON null with the variant functions select them on 4.3.0, and on 3.5.3 with the test written without them. The cases added in v0.25.0 were run on Spark 3.5.3 and 4.3.0 (`apache/spark:4.3.0-scala`), with and without ANSI mode; those that test a JSON null with `is_variant_null` or `schema_of_variant` select the ids of their case on 4.3.0, and fail on 3.5.3, which has neither function.

Before v0.19.0 every comprehension on Spark was a subquery over `EXPLODE`: `EXISTS (...)`, `NOT EXISTS (... WHERE NOT (p))`, `(SELECT COUNT(*) ...) = 1`, `(SELECT collect_list(...) ...)`, `TRUE IN (SELECT p ...)`, `FALSE NOT IN (SELECT p ...)` and the scalar subquery of `exists_one()` over a list of objects, guarded as on the other dialects. Its Spark text changed in these 73 cases, whose rows, where they have any, are the same: `comprehensions/all`, `comprehensions/all_int_list`, `comprehensions/all_literal_list_string_column`, `comprehensions/exists`, `comprehensions/exists_conditional`, `comprehensions/exists_constant_left`, `comprehensions/exists_constant_left_less_than`, `comprehensions/exists_literal_list`, `comprehensions/exists_negated`, `comprehensions/exists_one`, `comprehensions/exists_one_literal_list`, `comprehensions/exists_one_negated`, `comprehensions/exists_outer_column`, `comprehensions/exists_starts_with_element`, `comprehensions/filter`, `comprehensions/filter_size`, `comprehensions/filter_then_exists`, `comprehensions/map_then_exists`, `comprehensions/map_transform`, `comprehensions/map_transform_membership`, `comprehensions/nested_exists`, `comprehensions/nesting_at_limit`, `json/json_array_all`, `json/json_array_exists`, `json/json_array_objects_all_conditional`, `json/json_array_objects_all_disjunction`, `json/json_array_objects_all_equals_false`, `json/json_array_objects_all_missing_field`, `json/json_array_objects_all_negated`, `json/json_array_objects_all_negated_conjunction`, `json/json_array_objects_all_negated_disjunction`, `json/json_array_objects_all_not_equals_false`, `json/json_array_objects_exists_conditional`, `json/json_array_objects_exists_equals_false_negated`, `json/json_array_objects_exists_equals_true`, `json/json_array_objects_exists_negated`, `json/json_array_objects_exists_negated_conjunction`, `json/json_array_objects_exists_negated_disjunction`, `json/json_array_objects_exists_negated_in_disjunction`, `json/json_array_objects_exists_negated_missing_field`, `json/json_array_objects_exists_not_equals_true`, `json/json_array_objects_exists_one`, `json/json_array_objects_exists_one_negated`, `json/json_array_objects_field_in_empty_list_negated`, `json/json_array_objects_has_nested`, `json/json_array_objects_has_nested_json_column`, `json/json_array_objects_nested_path`, `json/json_array_objects_number_arithmetic`, `json/json_array_objects_number_arithmetic_json_column`, `json/json_array_objects_number_comparison`, `json/json_array_objects_number_comparison_json_column`, `json/json_array_objects_number_divided_by_whole_double`, `json/json_array_untyped_exists`, `json/json_dyn_list_all`, `json/json_dyn_list_all_equals_null_element`, `json/json_dyn_list_exists`, `json/json_dyn_list_exists_json_column`, `json/json_dyn_list_exists_negated`, `json/json_dyn_list_exists_not_equals_null_element`, `json/json_dyn_list_exists_one_negated`, `json/json_dyn_list_objects_all_negated`, `json/json_dyn_list_objects_exists`, `json/json_dyn_list_objects_exists_json_column`, `json/json_dyn_list_objects_exists_negated`, `json/json_dyn_list_objects_exists_negated_json_column`, `json/json_dyn_list_objects_has_nested`, `json/json_dyn_list_objects_has_nested_json_column`, `json/json_dyn_list_objects_nested_path`, `json/json_dyn_list_objects_number_arithmetic`, `json/json_dyn_list_objects_number_arithmetic_json_column`, `json/json_dyn_list_objects_number_comparison`, `json/json_dyn_list_objects_number_comparison_json_column`, `json/json_list_exists`. Each names the change in its note.

## Limits

**Depth and length.** By default a port converts an expression nested at most 100 deep, and writes at most 50,000 characters of SQL, the defaults of the Go library. The depth is the depth of CEL's syntax tree, in which parentheses make no node: `((age)) > 1` is as deep as `age > 1`, and a port that counts the brackets of the text does not count them toward this limit. An expression nested deeper, or whose SQL would be longer, fails with `limit-exceeded` on every dialect, and must never crash the port or exhaust its stack. How depth is counted may differ between ports, whether a conditional or a call counts as one level or two, so the cases keep wide margins and do not pin the boundary:

- Nested 40 deep, arithmetic (`limits/nested_arithmetic_converts`), conditionals (`limits/nested_conditionals_converts`) and conditionals of lists (`limits/nested_list_conditionals_converts`) convert. A branch that is a conditional is written as it stands, `CASE c WHEN TRUE THEN CASE ... END WHEN FALSE THEN ... END`. SQLite's parser refuses `CASE` nested 20 deep or more ("parser stack overflow", 3.51, whose parser stack holds 100 entries by default), so the two conditional cases except SQLite from their rows; the text is still checked there. On OpenSearch a `CASE` runs as a script, which reads only the first value of a list field, `'b' IN (CASE age > 1 WHEN TRUE THEN string_list WHEN FALSE THEN tags END)` selecting nothing though row 1's `string_list` is `[a, b]` (3.5.0), so membership in a conditional of lists fails there with `unsupported-dialect-feature`, at any depth.
- Nested 200 deep, the same three shapes fail with `limit-exceeded` (`limits/nested_arithmetic_over_limit`, `limits/nested_conditionals_over_limit`, `limits/nested_list_conditionals_over_limit`). 200 is under the parser recursion limit of 250 in cel-go and cel-java, so the expressions compile and the limit is cel2sql's. A port that refuses bracket nesting before it parses, as a guard for its parser's stack, does so only beyond 150 pairs, so that 120 redundant pairs convert; it fails these cases with `limit-exceeded` as well.
- Parentheses make no node of their own: an operand in 40 pairs of them is the operand (`limits/nested_parentheses_converts`), and so is an operand in 120 pairs, more than the depth limit, which must convert on every dialect (`limits/redundant_parentheses_beyond_depth_converts`). 120 is under the parser recursion limit of 250 of cel-go and cel-java, both of which parse it, and under 150, at which a port may refuse brackets before it parses (below). In 500 pairs, beyond the parser limit of 250, the expression must fail on every dialect, and never crash; since the CEL parser may be what refuses it, the case gives no kind (`limits/nested_parentheses_too_deep`). Before v0.24.0 the suite did not say whether parentheses count, and a library counted them.
- A condition whose SQL is over 70,000 characters fails with `limit-exceeded` (`limits/output_length_exceeded`). The limit is on the SQL written: a port that checks the length before it writes each term lets a long last term through. In the parameterized conversion the long literal is bound, and the SQL is short; the length of each bound string or bytes value counts toward the limit there, so that both conversions fail alike. Before v0.23.1 SPEC did not say how bound values count.

**Steps of a chain.** Each step of a chain of fields or indexes, `tree.a.b.c` or `tree["a"]["b"]`, is one node of the syntax tree, a select or an index, and is one level of depth, as any other node is. A port that writes a chain as one JSON path ([JSON key chains](#json-key-chains)) still counts each of its steps. Along such a chain the depth is counted in nodes: the root of the expression is at depth 1, each node is one deeper than its parent, and an expression converts when no node is deeper than 100. An index is a call in CEL's syntax tree, and counts one level, as a select does; so does the `==` above the chain. So `tree.a.a.a == "x"`, with *k* keys in place of three, is *k* + 2 deep: the `==`, the *k* steps and the variable `tree` (by index, the literal `"a"` of the innermost index is a leaf beside `tree`, at the same depth). 98 keys are 100 deep and convert, and 99 keys are 101 deep and fail with `limit-exceeded`, read as fields or by index. A list index in the chain, `tree.rows[0].a`, is a step like any other, one call node whose literal `0` is a leaf beside its operand. These edges are pinned, unlike those above, since a chain under `==` has no node that ports count differently:

| Case | Keys | Depth | Result |
|---|---|---|---|
| `limits/key_chain_field_at_depth_limit` | 98, as fields | 100 | converts, to the SQL of a field chain |
| `limits/key_chain_index_at_depth_limit` | 98, by index | 100 | converts, to the same SQL |
| `limits/key_chain_field_past_depth_limit` | 99, as fields | 101 | `limit-exceeded` |
| `limits/key_chain_index_past_depth_limit` | 99, by index | 101 | `limit-exceeded` |
| `limits/key_chain_field_over_limit` | 200, as fields | 202 | `limit-exceeded` |
| `limits/key_chain_index_over_limit` | 200, by index | 202 | `limit-exceeded` |
| `limits/key_chain_has_over_limit` | 200, under `has()` | 201 | `limit-exceeded`, OpenSearch not asserted |
| `limits/key_chain_after_index_at_depth_limit` | `rows`, the list index `[0]` and 96 fields | 100 | converts; OpenSearch has no list index |
| `limits/key_chain_after_index_past_depth_limit` | `rows`, `[0]` and 97 fields | 101 | `limit-exceeded`, OpenSearch not asserted |

No row holds a path 98 keys deep, so the two cases that convert select nothing, and their rows check only that the SQL runs; OpenSearch's index maps only the keys its documents hold, and refuses the path ("can't resolve Symbol", 3.5.0), so they except it from their rows. `has()` is the chain itself, whose last step is the test, so `has()` over *k* keys is *k* + 1 deep. On OpenSearch `has()` of a JSON key fails at any depth with `unsupported-dialect-feature`, and either failure may come first. 200 keys by index and 200 fields both compile in cel-go, under its parser's recursion limit of 250. Before v0.32.0 the suite did not say whether a step of a chain counts, and some libraries did not count the steps of a field chain, or of a chain of indexes, and converted a chain of any length.

A port may let its caller change these limits; the cases use the defaults. Before v0.23.0 the limits other than for comprehensions were each library's own, and no case covered them.

**Identifier length.** An iteration variable is written as a table alias (`AS x`), a column alias of a derived table (`_t(x)`) or a lambda variable (`x -> ...`), never as a column of a table. So the limit on its length, and on a name generated for it, is the dialect's limit for an alias: 63 bytes on PostgreSQL (NAMEDATALEN - 1), 256 characters on MySQL (MySQL Reference Manual, Identifier Length Limits), 300 on BigQuery, and none on SQLite, DuckDB and Spark ([JSON lists](#json-lists), "Two names that differ only in case, both read"). MySQL's limit of 64 characters for a column or a table does not apply to it: `string_list.exists(x, x == "b")` with an `x` of 100 characters converts on MySQL and selects row 1 (8.0 and 8.4; `comprehensions/loop_variable_past_mysql_column_limit`), and so does the renamed element of `json/loop_variable_case_past_spark_128`, of 152 characters, past 128, which a library took for the limit on Spark, where it is kept whole too (3.5.3 and 4.3.0). An iteration variable whose CEL name is itself past the dialect's limit fails with `invalid-field-name`: on PostgreSQL in those two cases, since PostgreSQL would truncate the name with a notice, and two names alike in their first 63 bytes would become one. A name generated for it has its base truncated instead, as above. The CEL name is checked where the comprehension binds it, against that limit and the rules for a field name (a plain name that is not a reserved word of the dialect), whether or not the body reads it and whether or not the dialect's SQL writes it, so that whether an expression converts never depends on how its body is written. `[1, 2].exists(x, true)` with an `x` of 64 characters fails on PostgreSQL though the predicate never reads `x` (`comprehensions/unread_loop_variable_past_postgresql_limit`; with `map()`, `comprehensions/unread_loop_variable_past_postgresql_limit_map`). With `x` named `user`, a reserved word on PostgreSQL and Spark, it fails on both (`comprehensions/unread_loop_variable_reserved_keyword`; with `all()`, `comprehensions/unread_loop_variable_reserved_keyword_all`). Named `score`, a reserved word on OpenSearch alone, a loop variable fails there though OpenSearch's SQL for `exists()` over a list of scalars, `string_list = 'b'`, holds no name (`comprehensions/reserved_word_score_loop_variable`). Named `month`, which is on no dialect's list, it converts on every dialect (`comprehensions/unread_loop_variable_reserved_on_opensearch`, whose expectation v0.30.0 corrected: before, it failed on Spark and OpenSearch, whose lists in the libraries held `month`). The limits are pinned at their edges, with a loop variable the predicate reads: 63 characters convert on PostgreSQL and 64 fail (`comprehensions/loop_variable_at_postgresql_limit`, `comprehensions/loop_variable_past_postgresql_limit`), 256 convert on MySQL and 257 fail (`comprehensions/loop_variable_at_mysql_alias_limit`, `comprehensions/loop_variable_past_mysql_alias_limit`), and 300 convert on BigQuery and 301 fail (`comprehensions/loop_variable_at_bigquery_alias_limit`, `comprehensions/loop_variable_past_bigquery_alias_limit`). MySQL 8.0 and 8.4 run a table alias past 256 characters without an error or a warning; the limit is the one MySQL documents, and the suite keeps it. A field or a column meets the dialect's limit for a column name instead, among them 64 characters on MySQL ("Column names", below): the limit for an alias is for the names a port invents or takes from an iteration variable. Before v0.28.0 the suite did not say which limit an iteration variable meets, and a library refused one past 64 characters on MySQL, the limit for a column, and took 128 characters for the limit on Spark. Before v0.29.0 the suite did not say whether a loop variable that the body never reads is checked; two libraries did not check one against their lists of reserved words, and another did not check one on OpenSearch, whose SQL did not write it. The check comes before an empty literal list is folded to a constant: `[].exists(user, true)` fails where `[1].exists(user, true)` does ([Empty lists](#empty-lists)). Before v0.30.0 the suite did not say whether a name is checked over an empty list. The reserved words are those of [Reserved words](#reserved-words); before v0.30.0 the suite named no list, and each library kept its own.

**Column names.** A field name ([Reserved words](#reserved-words): the SQL name of a variable's column, after column aliases, or the name of a field of a row-typed variable) is written bare as the name of a column, so it meets the dialect's limit for the name of a column, which is not its limit for an alias (above):

| Dialect | Longest column name | Source, and what was checked |
|---|---|---|
| PostgreSQL | 63 bytes | NAMEDATALEN - 1 (PostgreSQL manual, "Identifiers and Key Words"). A longer name is truncated to 63 bytes with a notice, in `CREATE TABLE` and in a query alike, so two names alike in their first 63 bytes are one column (16 and 17). |
| MySQL | 64 characters | MySQL Reference Manual, "Identifier Length Limits". A longer name is refused ("Identifier name ... is too long", 8.0 and 8.4). |
| SQLite | none | SQLite documents no limit on the length of a name ("Limits In SQLite"). A column of 5,000 characters is created and read (3.51). |
| DuckDB | none | DuckDB documents none. A column of 5,000 characters is created and read (1.4.5, 1.5.6 and 2.0.0). |
| BigQuery | 300 characters | GoogleSQL for BigQuery, "Column names". Checked as text only. |
| Spark | none | The Spark SQL Reference documents none. A column of 1,000 characters is created and read, in a temporary view and in a parquet table (3.5.3 and 4.3.0). A Hive metastore holds a column name of at most 767 characters in its Hive-compatible form; Spark keeps a table with longer names in its own form, with a warning, and reads it. |
| OpenSearch | 50,000 characters | `index.mapping.field_name_length.limit`, whose default is 50,000 on 3.5.0, is the longest name of a field of a mapping, counted for each segment of a path; OpenSearch's JSON parser refuses a longer key too ("Name length (50001) exceeds the maximum allowed (50000, ...)"). A condition on such a field is longer than the default limit on the SQL written ("Depth and length", above), so no case pins it. |

A field name longer than its dialect's limit fails with `invalid-field-name` on that dialect, and one at the limit converts. A plain name is ASCII, so bytes and characters agree. The limits are pinned at their edges in the `long-names` environment, whose variables are int columns of `people` with names of 63, 64, 65, 300 and 301 characters; each case compares the column with 2 and selects row 2 wherever it converts:

| Case | Length | Fails on |
|---|---|---|
| `limits/column_name_63_characters` | 63 | none |
| `limits/column_name_64_characters` | 64 | PostgreSQL |
| `limits/column_name_65_characters` | 65 | PostgreSQL, MySQL |
| `limits/column_name_300_characters` | 300 | PostgreSQL, MySQL |
| `limits/column_name_301_characters` | 301 | PostgreSQL, MySQL, BigQuery |

The fixtures' DDL leaves out of an engine's table a column whose name is longer than that engine allows, so the last four columns are absent on PostgreSQL and the last three on MySQL; no case reads them there. A JSON key is not a field name, and meets no limit for a column ([Reserved words](#reserved-words), "JSON keys"). Before v0.31.0 the suite published no limit for a column name, and the libraries' limits differed: Go's were 63 on PostgreSQL and 64 on MySQL, with none on BigQuery; Java's and .NET's 63, 64, 300 on BigQuery and 128 on Spark; Python and Rust refused a name of more than 63 characters on every dialect but OpenSearch.

**Comprehensions.** By default a port converts at most three comprehensions nested inside each other. Each level is a correlated subquery. With four or more, conversion must fail with `limit-exceeded` on every dialect (`comprehensions/nesting_at_limit`, `comprehensions/nesting_over_limit`). OpenSearch translates no comprehension inside another (see [Comprehensions](#comprehensions)), so there either failure may come first, and `comprehensions/nesting_over_limit` does not assert it. A port may let its caller change the limit; the cases use the default.

## Tested engines

The suite checks itself: continuous integration runs the SQL text of every case with `rows` on each engine below, and compares the result with the ids of the same case.

| Engine | Versions |
|---|---|
| PostgreSQL | 16, 17 |
| MySQL | 8.0, 8.4 |
| SQLite | the version on the CI image; 3.45 or later |
| DuckDB | 1.4.5, 1.5.6, 2.0.0 |
| OpenSearch | 3.5.0, single node, security plugin disabled |

An expectation must hold on every version listed.

**Choosing a version in a runner.** A runner that starts an engine itself, in a container or otherwise, uses the versions above by default, and should let each be overridden with an environment variable named `CEL2SQL_CONFORMANCE_<ENGINE>_VERSION`, with `<ENGINE>` the engine name in upper case: `CEL2SQL_CONFORMANCE_POSTGRESQL_VERSION=17`, `CEL2SQL_CONFORMANCE_MYSQL_VERSION=8.4`, `CEL2SQL_CONFORMANCE_DUCKDB_VERSION=1.5.6`, `CEL2SQL_CONFORMANCE_OPENSEARCH_VERSION=3.5.0`. The value is the image tag or release the runner would otherwise pin. A runner that runs one version at a time runs them in turn, or leaves the others to CI. Some need a minimum version that the table implies but does not test:

- **Spark 4.1.** A SQL `TIME`, in the `sql-datetime` environment, has a type on Spark from 4.1 ([Intervals](#intervals), Times). Spark is not run by the self-check; the comprehension forms were run on Spark 3.5.3 ([Comprehensions on Spark](#comprehensions-on-spark)), and the other Spark text assumes 4.0 or later where it says so.
- **Spark 3.3.** The length of a list is `array_size()`, from Spark 3.3 ([NULL list columns](#null-list-columns)).
- **Spark 3.4.** A list index is `get(L, i)`, from Spark 3.4 ([Computed list indexes](#computed-list-indexes)).
- **PostgreSQL 14.** `getMilliseconds` is `FLOOR(EXTRACT(MILLISECONDS FROM x)) % 1000`. From 14 `EXTRACT` returns `numeric`, which has `%`; in 13 and earlier it returns `double precision`, and `%` on it is an error ("operator does not exist: double precision % integer").

DuckDB has no `LENGTH` for `BLOB` on any tested version; `size()` of bytes is `octet_length` there. DuckDB is listed three times because 2.0 changed the language: the `~` operator matches the whole string before 2.0 and any part of it from 2.0, and `UNNEST(list) AS x` names a struct before 2.0 and the element from 2.0, and `->`/`->>` bind more loosely than an operator to their left before 2.0. The suite expects the forms that mean the same on both sides, `regexp_matches(...)`, `UNNEST(list) AS _t(x)` and a parenthesised JSON access (see [JSON access on DuckDB](#json-access-on-duckdb)). The DuckDB drivers for Java, .NET and Python were still on 1.x when this was written.

What the fixtures assume, and a port's SQL may too:

- **Time zone.** The session is UTC, and a MySQL `DATETIME` or SQLite text timestamp holds UTC. A column of MySQL's `TIMESTAMP` type, which MySQL converts to and from the session time zone, is read as the instant it holds only in a UTC session: with `SET time_zone = '+02:00'` `logged_at`, a `TIMESTAMP(6)` holding 10:00 UTC on row 1, reads as 12:00, and `timestamps/session_timestamp_compare_int` and `timestamps/session_timestamp_getHours` select nothing (8.0 and 8.4), where a `DATETIME` column and `TIMESTAMP '1970-01-01 00:00:00' + INTERVAL n SECOND` do not move. A port cannot tell a `TIMESTAMP` column from a `DATETIME` one, and `CONVERT_TZ` of one would move the other, so the suite requires the UTC session and does not normalise. Spark's `from_utc_timestamp` assumes a UTC session too ([Timestamp accessors](#timestamp-accessors)).
- **String comparison is exact.** CEL compares strings character by character. MySQL's default collation ignores case and accents, so the fixtures declare every MySQL string column `utf8mb4_0900_as_cs`. With the default collation `name = 'a'`, `LIKE` and `REGEXP` would also match `A`, and no SQL that cel2sql could reasonably emit prevents it. The converse holds too: a pattern with `(?i)` ignores case only if the SQL says so, so on MySQL it is `REGEXP_LIKE(x, pattern, 'i')` (`regex/case_insensitive_flag`).
- **MySQL collation of JSON_TABLE columns.** A column that `JSON_TABLE` returns has the connection's default collation, not the fixtures' `utf8mb4_0900_as_cs`. Comparing one with a string column of the fixtures fails on 8.0 and 8.4 ("Illegal mix of collations"). The cases where an element of a list meets a string column (`comprehensions/all_literal_list_string_column`, `comprehensions/exists_starts_with_element`) therefore except MySQL from their rows; with the default collation on both sides their expected text selects the right rows.
- **OpenSearch mappings.** Each dataset is an index of the same name with a strict mapping, generated by `conformance ddl`. A `string` is a `keyword`, so `=` and `LIKE` compare the whole value; an `int` is a `long`, a `double` a `double`, a `bool` a `boolean`, `bytes` are `binary`. A `timestamp` is a `date` in the default format; a `date`, `time` or `datetime` is a `date` whose only format is `strict_date`, `strict_hour_minute_second` or `strict_date_hour_minute_second`, which the SQL plugin reads as `DATE`, `TIME` and `TIMESTAMP`. A list of scalars is a multi-valued field of the element type. A list of lists is a multi-valued `keyword`, flattened, and a `session_timestamp` a `date`; neither is read by a case there. A map or JSON column is an `object` whose properties are the keys any row has, addressed by dot path (`page.title`, `product.metadata.specs.color`); a JSON array of objects anywhere in it is `nested`. A JSON number is a `double`, as in CEL, a `map<string,int>` value a `long`, and a `map<string,uint>` value an `unsigned_long`, which the SQL plugin does not read ([JSON uints](#json-uints)). A key has one type in the mapping, so a row whose value cannot take it, a number or a string where other rows hold an object, gives the document another value, the one under the row's `opensearch` key in `fixtures/datasets.yaml`: rows 6 and 7 of `people` and row 6 of `product` index `tree` (and `tree_json`) as `{}`, where `a` is 5 or the string `{"b":null}` on the other engines, row 8 of `people` as `{"a":null}`, without its list `cells` of an object and a number, and rows 9 and 10 index no `tree`, where it is the list `["a"]` and the string `"a"`. An override is checked by `validate`, and `ddl` writes no fixture while one replaces a column that is not JSON. The cases that read those rows fail on OpenSearch or select the same rows either way. The runner raises `script.context.filter.max_compilations_rate`: the plugin runs each condition it cannot turn into a query as a new script, and the default limit, 75 every five minutes, is less than the cases need.
- **MySQL time zone conversion.** A timestamp accessor with a zone is written `CONVERT_TZ(x, '+00:00', zone)` on MySQL. That is right only because the column holds UTC, and it needs the time zone tables to resolve a zone name. The official container image loads them; a server without them returns NULL, so the condition selects nothing.

Known differences from CEL that the suite records and does not hide:

- **JSON null on MySQL.** `->>` gives the text `null` for a JSON null, so at the top of a condition, where `==` keeps its form ([Missing keys and JSON null](#missing-keys-and-json-null)), `product.metadata->>'$.brand' = 'null'` selects row 4, whose brand is JSON null; in CEL `null == "null"` is false. `product.metadata->'$.brand' = 'null'`, which compares a JSON null with a JSON string, is false there on 8.0 and 8.4, but would change every comparison of a JSON value on MySQL. `json/json_field_equals_text_null` excepts MySQL from its rows for this reason.
- **A JSON value of another type.** A `dyn` JSON value compared with a string is read as text, and compared with a number is made a number ([JSON numbers](#json-numbers)). In CEL values of different types are unequal, so `product.metadata.delta == "3"` is false where `delta` is the number 3; its text equals `'3'` on PostgreSQL, MySQL and DuckDB, which select the row, and on OpenSearch, where `delta` is a `double`, the query fails ("= function expected ..., but got [DOUBLE,STRING]"). SQLite's `json_extract` gives the integer 3, which equals no text. Compared with a number, a value that is a JSON string is cast, which selects `"3"` where CEL does not, and fails the query on PostgreSQL for a string that is not a number. A right form would test the JSON type of each value compared. `json/json_number_equals_string` excepts the engines from its rows.
- **SQLite `LIKE`** ignores the case of ASCII letters, so `startsWith` and `endsWith` do too. `strings/starts_with` excepts SQLite from its rows for this reason.
- **Milliseconds on SQLite and OpenSearch.** Both keep a timestamp to the millisecond, and compare `2024-06-01T12:00:00.2504Z` as equal to `2024-06-01T12:00:00.250Z` ([Timestamp comparisons on SQLite](#timestamp-comparisons-on-sqlite)). `timestamps/compare_finer_than_millisecond_stored` excepts both from its rows.
- **Fractions of a second.** Two rows of the dataset have a fraction of a second in `created_at`, and the timestamp accessor cases use them: row 23 a whole number of milliseconds, row 26 not (250.4). No case yet runs `int(timestamp)` on them: CEL truncates, while the SQL expected on PostgreSQL and DuckDB rounds, and on MySQL keeps the fraction. See `casts/cast_int_epoch`.
- **`string(timestamp)`** gives a different string on every engine, none of them CEL's. See `casts/cast_string_from_timestamp`.
- **Instants before 1970 from a number.** `FROM_UNIXTIME(n)` is NULL for a negative `n` on OpenSearch (3.5.0), where CEL's `timestamp(-1)` is 1969-12-31T23:59:59Z. `timestamps/timestamp_of_negative_int_getFullYear` excepts OpenSearch from its rows ([Timestamps from numbers](#timestamps-from-numbers)).
- **Zones written as an offset.** CEL also accepts a zone such as `+09:00`. No case uses one yet, because the SQL the implementations emit passes it through unchanged: PostgreSQL reads `AT TIME ZONE '+09:00'` with the sign reversed (10:00 UTC becomes hour 1, not 19), and DuckDB rejects it as an unknown zone. MySQL's `CONVERT_TZ` accepts it.
- **OpenSearch.** The SQL plugin differs from the other engines in its `NOT`, `LIKE`, `LENGTH`, `REGEXP` and lists, and does not index a JSON null. [OpenSearch](#opensearch) gives the forms the expected text uses, and what must fail. Two differences remain: Java's `(?i)` folds ASCII letters only, and its `$` also matches before a line break that ends the string, where RE2's does not (Alice followed by a line break matches `e$` there). Spark shares both. No row of the fixtures tells them apart.
- **Accessors on Spark.** The cases for `getMilliseconds` mark Spark `unsupported`: Spark's documentation lists no millisecond field for `EXTRACT`, and nothing can be run there to settle the right form. `getSeconds` is `second()`, as above; before v0.3.0 two cases expected `EXTRACT(SECOND ...)` on Spark, which is wrong for any timestamp with a fraction.

## Gaps

A port keeps a file, `conformance/gaps.yaml`, listing the cases it is known to fail:

```yaml
- id: durations/timestamp_minus_negative_duration
  dialects: [duckdb]
  reason: INTERVAL -30 MINUTE is a parser error on DuckDB.
  issue: https://github.com/SPANDigital/cel2sql/issues/000
```

`dialects` is optional; without it the gap covers every dialect.

A runner must:

- **Fail** when a case fails and is not listed.
- **Fail** when a case is listed and passes. A gap that has been closed is removed from the file in the same change that closes it.
- Report every listed case as an expected failure, not as a pass.

A gap is for a difference in behaviour. It is not for a missing capability, which `requires` already covers, and not for a dialect the port does not implement.

## Versions

The suite is released with tags `vMAJOR.MINOR.PATCH`.

- **Patch**: corrections to notes and documentation.
- **Minor**: new cases, new groups, new optional fields. A runner written for an earlier minor version keeps working, but may need new entries in `gaps.yaml`.
- **Major**: a change a runner must be updated for.

A port records what it has copied in `conformance/VERSION`: a release tag, or a full commit hash when it tracks an unreleased commit.

A runner ignores fields it does not know, so that a suite one minor version newer than the runner can still be read.

A case's expected output changes only when the old expectation was wrong. A change in what cel2sql should produce is a new case with a new id.

## Reserved words

A **field name** is the SQL name of a variable's column, after column aliases ([Environments](#environments)), or the name of a field of a row-typed variable. An **iteration variable** is the CEL name a comprehension binds, checked where it is bound ([Limits](#limits), "Identifier length"). cel2sql writes both bare, never quoted, so quoting cannot rescue a reserved word. A field name or an iteration variable that is on its dialect's list below, ignoring ASCII case, fails with `invalid-field-name` on that dialect. A word that is not on the list must be accepted, unless another rule refuses it: the characters of a plain name, or a limit on length. A port must not refuse a word because it is on another dialect's list, or on a list of its own.

Names a port generates (`_t`, `__result__`, `x_1`) are none of the words.

**JSON keys.** A key of a JSON value is not a field name, and is not checked against these lists. That holds for a key of a JSON or map column (`page.update`, or `page["update"]` by index), for each key of a path of several (`product.metadata.specs.lateral`), for a key under `has()`, and for a key of an element that a comprehension reaches. Six dialects write each key as data inside a quoted string: a key of the path in PostgreSQL's and DuckDB's `->`/`->>` operators and PostgreSQL's `?` and `jsonb_extract_path`, and a JSON path, `'$.update'`, in MySQL's `->>` and `JSON_CONTAINS_PATH`, SQLite's `json_extract` and `json_type`, DuckDB's `json_exists`, BigQuery's `JSON_VALUE` and `JSON_QUERY` and Spark's `get_json_object` (and the string that `json_object_keys` is compared with). No word is reserved there, so a key converts whatever it is: `page.update == "now"` is `page->>'$.update' = 'now'` on MySQL and `json_extract(page, '$.update') = 'now'` on SQLite, where `update` is reserved, and selects row 2 (8.0, 8.4 and 3.51). OpenSearch alone writes a key bare, as a segment of a dotted path, `page.update` and `product.metadata.specs.lateral`, which its grammar reads as identifiers. So on OpenSearch a key that is on its list fails with `invalid-field-name`, as a field name does: `page.score` and `page.select` run only on the plugin's legacy engine (3.5.0). The cases:

| Case | CEL | Key on the list of | Fails on |
|---|---|---|---|
| `json/key_reserved_word_update` | `page.update == "now"` | MySQL, SQLite | none |
| `json/key_reserved_word_select_index` | `page["select"] == "yes"` | every dialect | OpenSearch |
| `json/key_reserved_word_score` | `page.score == "high"` | OpenSearch | OpenSearch |
| `json/key_reserved_word_qualify` | `page.qualify == "low"` | MySQL, DuckDB, BigQuery | none |
| `json/key_reserved_word_has` | `has(product.metadata.update)` | MySQL, SQLite | OpenSearch, with `unsupported-dialect-feature`, as for any key ([OpenSearch](#opensearch), `has()`) |
| `json/key_reserved_word_nested` | `product.metadata.specs.lateral == "no"` | PostgreSQL, MySQL, DuckDB, BigQuery, Spark | none |

A key that is not a plain name fails with `invalid-field-name` on every dialect ([JSON key chains](#json-key-chains), "Keys that are not plain names"); before v0.32.0 the suite did not say what a port does with one. Before v0.31.0 SPEC said only that these rules do not cover a JSON key, and no case had a reserved word as a key. Every library refused some keys: all five a key read by index, `page["select"]`, on every SQL dialect, and Go and Rust a key read as a field too, against the dialect's list (`page.update` on MySQL and SQLite).

Each list comes from the engine's own documentation of its reserved words, at the versions the suite tests ([Tested engines](#tested-engines)), except SQLite's and OpenSearch's, which document none and are derived from the engine, as their sections say. Each was checked on the engines. On PostgreSQL, MySQL and DuckDB, every listed word fails, on at least one tested version, as the alias of the suite's SQL for `exists()` or as a column in a `WHERE`, and no word off the list fails. On OpenSearch the same holds for a field. On SQLite the list is the set the engine refuses, so the same holds there by construction. Spark accepts more than its list, as its section says. A list changes only in a minor version of the suite.

The cases pin a few words on which the libraries disagreed (the notes give each library's refusals):

| Word | On the list of | Cases |
|---|---|---|
| `system_user` | PostgreSQL | `comprehensions/reserved_word_system_user_loop_variable` |
| `qualify` | MySQL, DuckDB, BigQuery | `comprehensions/reserved_word_qualify_loop_variable` |
| `lateral` | PostgreSQL, MySQL, DuckDB, BigQuery, Spark | `comprehensions/reserved_word_lateral_loop_variable` |
| `update` | MySQL, SQLite | `comprehensions/reserved_word_update_loop_variable` |
| `score` | OpenSearch | `comprehensions/reserved_word_score_loop_variable`, `basic/field_named_score` |
| `hour` | none | `comprehensions/reserved_word_hour_loop_variable`, `basic/field_named_hour` |
| `month` | none | `comprehensions/unread_loop_variable_reserved_on_opensearch` |
| `user` | PostgreSQL, Spark | `comprehensions/unread_loop_variable_reserved_keyword` and others |

The fields are columns of `people` in the `keywords` environment. A word on PostgreSQL's, MySQL's, SQLite's or DuckDB's list cannot be a column of the fixtures, whose SQL writes names bare too, so those words are pinned as loop variables.

Before v0.30.0 the suite named no list. Each library kept its own, and the lists differed from each other and from the engines. Among other things, every library let `system_user` and `lateral` through on PostgreSQL and `score` on OpenSearch, and refused `month`, `hour` and `year` on Spark and OpenSearch, where the engines read them as names.

### PostgreSQL

The words marked *reserved* or *reserved (can be function or type)* in the PostgreSQL column of the manual's Appendix C, "SQL Key Words": those whose `catcode` in `pg_get_keywords()` is `R` or `T`, the same on 16 and 17. PostgreSQL takes neither kind as a table alias or a bare column. The columns of the appendix for the SQL standards do not count. 101 words.

```text
all analyse analyze and any array as asc asymmetric authorization binary both case cast check
collate collation column concurrently constraint create cross current_catalog current_date
current_role current_schema current_time current_timestamp current_user default deferrable desc
distinct do else end except false fetch for foreign freeze from full grant group having ilike in
initially inner intersect into is isnull join lateral leading left like limit localtime
localtimestamp natural not notnull null offset on only or order outer overlaps placing primary
references returning right select session_user similar some symmetric system_user table tablesample
then to trailing true union unique user using variadic verbose when where window with
```

### MySQL

The words marked (R) in the MySQL 8.4 Reference Manual, "Keywords and Reserved Words", which are those with `RESERVED = 1` in `INFORMATION_SCHEMA.KEYWORDS` on 8.4, and the two more that 8.0 reserves, `master_bind` and `master_ssl_verify_server_cert`. 8.4 reserves `qualify` and `tablesample`, which 8.0 takes as names. The list is the union, so that a name it lets through runs on both. 264 words.

```text
accessible add all alter analyze and as asc asensitive before between bigint binary blob both by
call cascade case change char character check collate column condition constraint continue convert
create cross cube cume_dist current_date current_time current_timestamp current_user cursor database
databases day_hour day_microsecond day_minute day_second dec decimal declare default delayed delete
dense_rank desc describe deterministic distinct distinctrow div double drop dual each else elseif
empty enclosed escaped except exists exit explain false fetch first_value float float4 float8 for
force foreign from fulltext function generated get grant group grouping groups having high_priority
hour_microsecond hour_minute hour_second if ignore in index infile inner inout insensitive insert
int int1 int2 int3 int4 int8 integer intersect interval into io_after_gtids io_before_gtids is
iterate join json_table key keys kill lag last_value lateral lead leading leave left like limit
linear lines load localtime localtimestamp lock long longblob longtext loop low_priority master_bind
master_ssl_verify_server_cert match maxvalue mediumblob mediumint mediumtext middleint
minute_microsecond minute_second mod modifies natural no_write_to_binlog not nth_value ntile null
numeric of on optimize optimizer_costs option optionally or order out outer outfile over partition
percent_rank precision primary procedure purge qualify range rank read read_write reads real
recursive references regexp release rename repeat replace require resignal restrict return revoke
right rlike row row_number rows schema schemas second_microsecond select sensitive separator set
show signal smallint spatial specific sql sql_big_result sql_calc_found_rows sql_small_result
sqlexception sqlstate sqlwarning ssl starting stored straight_join system table tablesample
terminated then tinyblob tinyint tinytext to trailing trigger true undo union unique unlock unsigned
update usage use using utc_date utc_time utc_timestamp values varbinary varchar varcharacter varying
virtual when where while window with write xor year_month zerofill
```

### SQLite

The keywords SQLite itself refuses as a bare name. SQLite documents 147 keywords ("SQLite Keywords", the words `sqlite3_keyword_name()` gives) and marks none as reserved; its parser takes most of them as names where it can tell. The list is derived from the engine: on SQLite 3.51.0, each documented keyword was tried as a table alias, `EXISTS (SELECT 1 FROM json_each(json_array('a', 'b')) AS w WHERE w.value = 'b')`, and as a column, `SELECT id FROM t WHERE w = 'b'` on a table with a column named `w`, and the list holds those that fail in either form. 59 fail in both; `current_date`, `current_time`, `current_timestamp` and `null` fail as an alias only, and are refused as a column too, where they would be read as the value and not the column. The 84 other keywords, such as `key`, `action`, `replace` and `plan`, must be accepted. 63 words.

```text
add all alter and as autoincrement between case cast check collate commit constraint create
current_date current_time current_timestamp default deferrable delete distinct drop else escape
except exists foreign from group having in index insert intersect into is isnull join limit not
nothing notnull null on or order primary raise references returning select set table then to
transaction union unique update using values when where
```

### DuckDB

The words of `duckdb_keywords()` whose `keyword_category` is `reserved` (75), and the 30 of category `type_function` that DuckDB takes neither as an alias nor as a column: every one but `columns`, `generated`, `map`, `struct`, `try_cast` and `tuple`. They are the same on 1.4.5, 1.5.6 and 2.0.0. A `type_function` word such as `left` or `join` is a syntax error in `AS _t(left)`, as it is on PostgreSQL, whose grammar DuckDB's comes from. 105 words.

```text
all analyse analyze and anti any array as asc asof asymmetric at authorization binary both by case
cast check collate collation column concurrently constraint create cross default deferrable desc
describe distinct do else end except false fetch for foreign freeze from full glob group having
ilike in initially inner intersect into is isnull join lambda lateral leading left like limit
natural not notnull null offset on only or order outer overlaps pivot pivot_longer pivot_wider
placing positional primary qualify references returning right select semi show similar some
summarize symmetric table tablesample then to trailing true union unique unpack unpivot using
variadic verbose when where window with
```

### BigQuery

The reserved keywords of GoogleSQL for BigQuery, "Lexical structure and syntax", as published in December 2026. 97 words.

```text
all and any array as asc assert_rows_modified at between by case cast collate contains create cross
cube current default define desc distinct else end enum escape except exclude exists extract false
fetch following for from full graph_table group grouping groups hash having if ignore in inner
intersect interval into is join lateral left like limit lookup merge natural new no not null nulls
of on or order outer over partition preceding proto qualify range recursive respect right rollup
rows select set some struct tablesample then to treat true unbounded union unnest using when where
window with within
```

### Spark

The words that the Spark SQL Reference, "ANSI Compliance", "SQL Keywords", marks reserved in ANSI mode: those `sql_keywords()` reports as reserved with `spark.sql.ansi.enabled` and `spark.sql.ansi.enforceReservedKeywords` set, on 4.3.0 or 3.5.3. 4.3.0 adds ten and drops `percentile_cont` and `percentile_disc`. Spark refuses these words only when `spark.sql.ansi.enforceReservedKeywords` is true. By default, with ANSI mode on or off, it takes them as names where its parser can tell: `user -> TRUE` and `lateral -> lateral = 'b'` run as lambdas (3.5.3 and 4.3.0). The list is kept so that the SQL runs whatever the session's settings. 83 words.

```text
all and any as authorization both call case cast check collate collation collations column
constraint create cross current_date current_path current_schema current_time current_timestamp
current_user distinct else end escape except execute false fetch filter for foreign from full grant
group having in inner intersect into is join lateral leading left localtime natural not null offset
on only or order outer overlaps percentile_cont percentile_disc primary recursive references right
select session_user some sql table then time to trailing union unique unknown user using when where
with within
```

### OpenSearch

OpenSearch publishes no list. These are the keywords of the SQL plugin's grammar at 3.5.0.0 (`OpenSearchSQLLexer.g4`) that its `ident` rule does not admit, neither under `keywordsCanBeId` nor as a function name (`scalarFunctionName`). On 3.5.0 each of them, as a field in `WHERE w = 'b'`, fails on the current engine, and the plugin then runs the query on its legacy engine, which the suite does not rely on ([OpenSearch](#opensearch)). Every other keyword is read as a field by the current engine. Function names are not on the list: `month`, `day`, `date`, `left` and `first` are fields there. 163 words.

```text
all allow_leading_wildcard analyze_wildcard analyzer and as asc auto_generate_synonyms_phrase_query
between boolean boost by case case_insensitive cast columns cross cutoff_frequency date_histogram
day_hour day_microsecond day_minute day_second default_field default_operator delete dense_rank desc
describe distinct div double else enable_position_increments end escape exclude exists
extended_stats extract false fields filter flags float from fuzziness fuzzy_max_expansions
fuzzy_prefix_length fuzzy_rewrite fuzzy_transpositions geo_bounding_box geo_cell geo_distance
geo_distance_range geo_intersects geo_polygon get_format group having highlight histogram
hour_microsecond hour_minute hour_second in in_terms include inner int integer interval is join
lenient like limit long low_freq_operator match match_bool_prefix match_phrase match_phrase_prefix
match_query matchphrase matchphrasequery matchquery max_determinized_states max_expansions
minimum_should_match minus minute_microsecond minute_second missing multi_match multimatch
multimatchquery natural not null nulls offset on operator or order outer over partition percentile
percentile_approx percentiles phrase_slop position post_tags pre_tags prefix_length query
query_string quote_analyzer quote_field_suffix range rank regexp regexp_query reverse_nested rewrite
row_number score score_query scorequery second_microsecond select show simple_query_string slop
stats std stddev stddev_pop stddev_samp string tables term terms then tie_breaker time_zone
timestampadd timestampdiff tophits true union using var_pop var_samp variance when where
wildcard_query wildcardquery year_month zero_terms_query
```
