# JSON/JSONB Support

cel2sql provides comprehensive support for PostgreSQL's JSON and JSONB data types, automatically converting CEL field access to PostgreSQL JSON path operations.

## Quick Start

```go
// Define schema with JSON/JSONB columns
userSchema := pg.Schema{
    {Name: "id", Type: "bigint"},
    {Name: "name", Type: "text"},
    {Name: "preferences", Type: "jsonb"},  // JSONB column
    {Name: "metadata", Type: "json"},      // JSON column
}

provider := pg.NewTypeProvider(map[string]pg.Schema{
    "User": userSchema,
})
schemas := provider.GetSchemas()

// CEL: Access JSON field
usr.preferences.theme == "dark"

// Generated SQL (with WithSchemas option):
sql, _ := cel2sql.Convert(ast, cel2sql.WithSchemas(schemas))
// usr.preferences->>'theme' = 'dark'
```

> **🔒 Security Note**: Single quotes in JSON field names are automatically escaped to prevent SQL injection. All field names are validated for safety.

## JSON vs JSONB

PostgreSQL has two JSON types:

| Type | Description | Performance | Use Case |
|------|-------------|-------------|----------|
| `json` | Stores exact text | Slower queries | Store exact formatting |
| `jsonb` | Binary format | Faster queries | Most use cases |

**Recommendation**: Use `jsonb` unless you need to preserve exact JSON formatting.

The `?` operator and the `jsonb_*` functions exist only for `jsonb`, and the
`json_*` functions only for `json`, so cel2sql writes different SQL for each.
A column is `json` when its schema field is JSON and nothing about it says
`jsonb` (`IsJSONB`, or `jsonb` as its type or element type); the schemas that
`pg.NewTypeProviderWithConnection` loads set this from the database.

| CEL | `jsonb` column `b` | `json` column `j` |
|-----|--------------------|-------------------|
| `has(t.b.a)` | `t.b ? 'a'` | `t.j->'a' IS NOT NULL` |
| `has(t.b.a.b)` | `jsonb_extract_path(t.b, 'a', 'b') IS NOT NULL` | `t.j->'a'->'b' IS NOT NULL` |
| `size(t.tags)` (a JSON array column) | `jsonb_array_length(t.tags)` | `json_array_length(t.tags)` |
| `"x" in t.tags` | `jsonb_array_elements_text(...)` | `json_array_elements_text(...)` |

A key whose value is JSON null counts as present in every form.

## Field Access

### Simple Field Access

```go
// CEL
usr.preferences.theme
// SQL: usr.preferences->>'theme'

// CEL with comparison
usr.preferences.theme == "dark"
// SQL: usr.preferences->>'theme' = 'dark'
```

### Nested Field Access

```go
// CEL: Access nested fields
usr.profile.settings.notifications
// SQL: usr.profile->'settings'->>'notifications'

// CEL: Comparison with nested field
usr.profile.settings.notifications == "enabled"
// SQL: usr.profile->'settings'->>'notifications' = 'enabled'
```

### Deep Nesting

cel2sql handles arbitrarily deep JSON paths:

```go
// CEL: 4+ levels of nesting
usr.metadata.config.api.version
// SQL: usr.metadata->'config'->'api'->>'version'
```

## Field Existence Checking

Use the `has()` macro to check if JSON fields exist:

```go
// Check if field exists
has(usr.preferences.theme)
// SQL: usr.preferences ? 'theme'

// Check nested field existence
has(usr.profile.settings.notifications)
// SQL: jsonb_extract_path(usr.profile, 'settings', 'notifications') IS NOT NULL

// Combine existence check with value comparison
has(usr.preferences.theme) && usr.preferences.theme == "dark"
// SQL: usr.preferences ? 'theme' AND usr.preferences->>'theme' = 'dark'
```

## Numeric Fields

JSON stores all values as text, so numeric comparisons require casting:

```go
// Schema with numeric JSON field
productSchema := pg.Schema{
    {Name: "id", Type: "bigint"},
    {Name: "metadata", Type: "jsonb"},
}

// CEL: Numeric comparison
int(product.metadata.stock) > 10
// SQL: (product.metadata->>'stock')::bigint > 10

// CEL: Decimal comparison
double(product.metadata.price) >= 99.99
// SQL: (product.metadata->>'price')::double precision >= 99.99
```

## Array Operations

### JSON Arrays

```go
// Schema with JSON array
userSchema := pg.Schema{
    {Name: "id", Type: "bigint"},
    {Name: "tags", Type: "jsonb"},  // Array of strings
}

// Check if array contains element
usr.tags.exists(tag, tag == "developer")
// SQL: EXISTS (SELECT 1 FROM jsonb_array_elements_text(usr.tags) AS tag
//              WHERE usr.tags IS NOT NULL
//              AND jsonb_typeof(usr.tags) = 'array'
//              AND tag = 'developer')
```

### Lists Inside a JSON Value

A variable declared as `map<string, list<string>>` and named to
`WithJSONVariables` holds its lists as JSON arrays inside one JSON column.
Membership and `size()` read the list as JSON, not as text:

```go
// CEL, with doc declared as map<string, list<string>>
"x" in doc.labels

// PostgreSQL: 'x' = ANY(ARRAY(SELECT jsonb_array_elements_text(doc->'labels')))
// MySQL:      JSON_OVERLAPS(JSON_ARRAY('x'), doc->'$.labels')
// SQLite:     EXISTS (SELECT 1 FROM json_each(json_extract(doc, '$.labels')) WHERE value = 'x')
// DuckDB:     EXISTS (SELECT 1 FROM json_each(doc->'labels') WHERE json_extract_string(value, '$') = 'x')
// BigQuery:   'x' IN UNNEST(JSON_VALUE_ARRAY(JSON_QUERY(doc, '$.labels')))
// Spark:      array_contains(from_json(get_json_object(doc, '$.labels'), 'ARRAY<STRING>'), 'x')

size(doc.labels) == 2
// PostgreSQL: jsonb_array_length(doc->'labels') = 2
```

A list reached through a JSON column whose CEL type is `dyn`, such as
`product.metadata.labels` or `product.metadata.specs.finishes`, is read the
same way, by membership and by a comprehension: every step of the path as JSON
and the elements as text. `size()` of such a value is the length of the JSON
array, read the same way: `jsonb_array_length(product.metadata->'labels')`
(`JSON_LENGTH(product.metadata->'$.labels')` on MySQL,
`json_array_length(json_extract(product.metadata, '$.labels'))` on SQLite). A
missing list has no length (NULL). OpenSearch has no array length and rejects
it.

```go
"new" in product.metadata.labels
// PostgreSQL: 'new' = ANY(ARRAY(SELECT jsonb_array_elements_text(product.metadata->'labels')))

product.metadata.specs.finishes.exists(f, f == "matte")
// PostgreSQL: EXISTS (SELECT 1 FROM jsonb_array_elements_text(product.metadata->'specs'->'finishes') AS f WHERE f = 'matte')
// DuckDB:     EXISTS (SELECT 1 FROM UNNEST(CAST((product.metadata->'specs'->'finishes') AS VARCHAR[])) AS _t(f) WHERE f = 'matte')
```

### Element Types

A repeated JSON column's `ElementType` says what its elements are: `text` (or
another scalar type) takes them as text, `json` or `jsonb` as JSON values.
Where the schema gives no element type, the expression decides: membership of
a string, and a comprehension that does not read fields of its variable, take
the elements as text (`jsonb_array_elements_text`, `VARCHAR[]` on DuckDB,
`JSON_VALUE_ARRAY` on BigQuery); a comprehension that reads fields of its
variable (`items.exists(i, i.price > 10)`, `has(i.sku)`) takes them as JSON. On
MySQL the `JSON_TABLE` column is `TEXT` for text and `JSON` for JSON values,
since a `TEXT` column is NULL for an object.

`has()` on a path of two or more keys below an iteration variable bound to JSON
values, or below a variable named to `WithJSONVariables`, tests the whole path
in the value, as on a column:

```go
product.items.exists(i, has(i.sku.code))
// PostgreSQL (jsonb): EXISTS (SELECT 1 FROM jsonb_array_elements(product.items) AS i WHERE jsonb_extract_path(i, 'sku', 'code') IS NOT NULL)
// PostgreSQL (json):  ... json_array_elements(product.parts) AS p WHERE p->'sku'->'code' IS NOT NULL
// MySQL:              ... JSON_TABLE(product.items, '$[*]' COLUMNS(value JSON PATH '$')) AS i WHERE JSON_CONTAINS_PATH(i.value, 'one', '$.sku.code')
// SQLite:             ... WHERE json_type(i.value, '$.sku.code') IS NOT NULL
// DuckDB:             ... WHERE json_exists(i, '$.sku.code')
```

### Array of Objects

```go
// Schema with array of JSON objects
orderSchema := pg.Schema{
    {Name: "id", Type: "bigint"},
    {Name: "items", Type: "jsonb"},  // Array of {name, price, quantity}
}

// Filter items by condition
order.items.filter(item, item.price > 10)
// SQL: ARRAY(SELECT item FROM jsonb_array_elements(order.items) AS item
//            WHERE order.items IS NOT NULL
//            AND jsonb_typeof(order.items) = 'array'
//            AND (item->>'price')::numeric > 10)
```

## Complete Example

```go
package main

import (
    "fmt"
    "log"

    "cel.dev/cel-go/cel"
    "github.com/spandigital/cel2sql/v4"
    "github.com/spandigital/cel2sql/v4/pg"
)

func main() {
    // Define schema with JSONB columns
    userSchema := pg.Schema{
        {Name: "id", Type: "bigint"},
        {Name: "email", Type: "text"},
        {Name: "preferences", Type: "jsonb"},
        {Name: "profile", Type: "jsonb"},
    }

    provider := pg.NewTypeProvider(map[string]pg.Schema{
        "User": userSchema,
    })

    env, err := cel.NewEnv(
        cel.CustomTypeProvider(provider),
        cel.Variable("usr", cel.ObjectType("User")),
    )
    if err != nil {
        log.Fatal(err)
    }

    // Get schemas for JSON/JSONB detection
    schemas := provider.GetSchemas()

    // Example 1: Simple JSON field access
    ast, _ := env.Compile(`usr.preferences.theme == "dark"`)
    sql, _ := cel2sql.Convert(ast, cel2sql.WithSchemas(schemas))
    fmt.Println(sql)
    // Output: usr.preferences->>'theme' = 'dark'

    // Example 2: Nested JSON fields
    ast, _ = env.Compile(`usr.profile.settings.language == "en"`)
    sql, _ = cel2sql.Convert(ast, cel2sql.WithSchemas(schemas))
    fmt.Println(sql)
    // Output: usr.profile->'settings'->>'language' = 'en'

    // Example 3: Field existence check
    ast, _ = env.Compile(`has(usr.preferences.theme)`)
    sql, _ = cel2sql.Convert(ast, cel2sql.WithSchemas(schemas))
    fmt.Println(sql)
    // Output: usr.preferences ? 'theme'

    // Example 4: Combined conditions
    ast, _ = env.Compile(`has(usr.preferences.theme) && usr.preferences.theme == "dark"`)
    sql, _ = cel2sql.Convert(ast, cel2sql.WithSchemas(schemas))
    fmt.Println(sql)
    // Output: usr.preferences ? 'theme' AND usr.preferences->>'theme' = 'dark'
}
```

## JSON Path Operators

cel2sql uses these PostgreSQL JSON operators:

| Operator | Description | Example |
|----------|-------------|---------|
| `->` | Get JSON object field | `data->'key'` |
| `->>` | Get JSON object field as text | `data->>'key'` |
| `?` | Does JSON contain key? | `data ? 'key'` |
| `@>` | Does JSON contain value? | `data @> '{"key":"value"}'` |

On DuckDB a single-step access that is an operand of an operator is
parenthesized, `age > 30 AND (data->>'key') = 'value'`, `'value' =
(data->>'key')`: before DuckDB 2.0 `->>` binds more loosely than an operator
to its left. It stays bare as the left operand of a comparison that is the
whole condition or the whole of a parenthesized group, `data->>'key' =
'value'`. A nested access is always parenthesized on DuckDB,
`(data->'a'->>'b') = 'value'`.

## Missing Keys and JSON Null

A key that a JSON value lacks is an error in CEL, so a row that lacks it must
not be selected. A key whose value is JSON null is not missing: CEL compares
it as `null`, so `null == "Acme"` is false and `null != "Acme"` true. In SQL
both read as NULL. At the top of the `WHERE` clause, where nothing but `AND`
and `OR` stands above a condition, FALSE and NULL select the same rows, and
the plain form is kept. Elsewhere (under `NOT`, in the condition of a ternary,
as a value) the generated SQL is NULL exactly where CEL fails (conformance
SPEC.md, "Missing keys and JSON null"):

```go
// A list read from a JSON key is NULL where the key is missing.
!("new" in product.metadata.labels)
// PostgreSQL: NOT (CASE WHEN product.metadata->'labels' IS NOT NULL
//             THEN 'new' = ANY(ARRAY(SELECT jsonb_array_elements_text(product.metadata->'labels'))) END)

// all() over such a list is guarded wherever it is.
product.metadata.labels.all(l, l != "new")
// PostgreSQL: CASE WHEN product.metadata->'labels' IS NOT NULL THEN NOT EXISTS (...) END

// Over a list of objects, an element that lacks the field makes exists()
// and all() fail, as SQL's IN with a subquery does.
!product.items.exists(i, i.qty > 5)
// PostgreSQL: NOT (TRUE IN (SELECT (i->>'qty')::numeric > 5 FROM jsonb_array_elements(product.items) AS i))
product.items.all(i, i.qty < 10)
// PostgreSQL: FALSE NOT IN (SELECT (i->>'qty')::numeric < 10 FROM jsonb_array_elements(product.items) AS i)

// A dyn value may be JSON null: != tests for it everywhere, == and in
// below the top.
product.metadata.brand != "Acme"
// PostgreSQL: CASE WHEN jsonb_typeof(product.metadata->'brand') = 'null' THEN TRUE
//             ELSE product.metadata->>'brand' != 'Acme' END
```

The JSON null test is `jsonb_typeof(x->'k') = 'null'` (`json_typeof` for a
`json` column) on PostgreSQL, `JSON_TYPE(x->'$.k') = 'NULL'` on MySQL,
`json_type(x, '$.k') = 'null'` on SQLite, `json_type(x->'k') = 'NULL'` on
DuckDB, `JSON_TYPE(JSON_QUERY(x, '$.k')) = 'null'` on BigQuery and
`is_variant_null(variant_get(parse_json(x), '$.k'))` on Spark 4.0 or later.
The size of a JSON array takes no `COALESCE`: an empty array has length 0, and
a missing one stays NULL. OpenSearch cannot tell a JSON null, which it does not
index, from a missing key, nor a missing list from an empty one, and rejects
those forms with `ErrUnsupportedDialectFeature`.

## Type Conversions

When working with JSON fields, you may need explicit type conversion:

```go
// String field (default)
usr.preferences.theme == "dark"
// SQL: usr.preferences->>'theme' = 'dark'

// Integer field
int(usr.preferences.page_size) > 20
// SQL: (usr.preferences->>'page_size')::bigint > 20

// Boolean field
bool(usr.preferences.dark_mode) == true
// SQL: (usr.preferences->>'dark_mode')::boolean IS TRUE

// Double field
double(usr.preferences.font_size) >= 14.5
// SQL: (usr.preferences->>'font_size')::double precision >= 14.5
```

## Complex Queries

### Multiple JSON Conditions

```go
// CEL: Multiple JSON field comparisons
usr.preferences.theme == "dark" &&
usr.preferences.language == "en" &&
has(usr.profile.avatar)

// Generated SQL:
// usr.preferences->>'theme' = 'dark'
// AND usr.preferences->>'language' = 'en'
// AND usr.profile ? 'avatar'
```

### Mixed JSON and Regular Fields

```go
// CEL: Combine JSON and regular column filters
usr.email.endsWith("@company.com") &&
usr.preferences.notifications == "enabled"

// Generated SQL:
// usr.email LIKE '%@company.com'
// AND usr.preferences->>'notifications' = 'enabled'
```

## Performance Tips

### 1. Use JSONB Over JSON

```go
// ✅ Preferred: JSONB is faster for queries
{Name: "data", Type: "jsonb"}

// ❌ Slower: JSON stores exact text
{Name: "data", Type: "json"}
```

### 2. Add GIN Indexes

For frequently queried JSONB columns:

```sql
-- Create GIN index for JSONB column
CREATE INDEX idx_user_preferences ON users USING GIN (preferences);

-- Index specific paths
CREATE INDEX idx_user_theme ON users ((preferences->>'theme'));
```

### 3. Existence Checks Before Comparisons

```go
// ✅ Good: Check existence first
has(usr.preferences.theme) && usr.preferences.theme == "dark"

// ❌ Less efficient: Direct comparison may fail on missing keys
usr.preferences.theme == "dark"
```

## Common Patterns

### User Preferences

```go
schema := pg.Schema{
    {Name: "id", Type: "bigint"},
    {Name: "preferences", Type: "jsonb"},
}

// Dark mode users
usr.preferences.theme == "dark"

// Language preference
usr.preferences.language == "es"

// Notification settings
bool(usr.preferences.notifications) == true
```

### Product Metadata

```go
schema := pg.Schema{
    {Name: "id", Type: "bigint"},
    {Name: "metadata", Type: "jsonb"},
}

// Products with specific attribute
product.metadata.color == "red"

// Products in stock
int(product.metadata.stock) > 0

// Products on sale
bool(product.metadata.on_sale) == true
```

### Analytics Events

```go
schema := pg.Schema{
    {Name: "id", Type: "bigint"},
    {Name: "event_data", Type: "jsonb"},
}

// Events from specific source
event.event_data.source == "mobile"

// High-value events
double(event.event_data.value) > 100.0
```

## Error Handling

Common JSON-related errors:

```go
// ❌ Wrong: Field doesn't exist in schema
usr.invalid_json_field.key == "value"
// Error: unknown field 'invalid_json_field'

// ✅ Correct: Use fields defined in schema
usr.preferences.key == "value"

// ❌ Wrong: Type mismatch
usr.preferences.count == "5"  // count is number, not string
// May work but inefficient

// ✅ Correct: Use proper type conversion
int(usr.preferences.count) == 5
```

## Security Considerations

cel2sql includes automatic security protections for JSON operations:

### Automatic Quote Escaping

Single quotes in JSON field names are automatically escaped to prevent SQL injection:

```go
// CEL expression with quote in field name
usr.preferences.user'name == "test"

// Generated SQL (safely escaped)
usr.preferences->>'user''name' = 'test'

// Malicious field names are neutralized
usr.data.field' OR '1'='1 == "value"
// Becomes: usr.data->>'field'' OR ''1''=''1' = 'value'
```

This protection is applied in all JSON operations:
- Field access (`->>`)
- Nested paths (`->`)
- Existence checks (`?`)
- Path extraction (`jsonb_extract_path()`)

### Field Name Validation

All JSON keys are validated:
- Must not be empty
- Must start with letter or underscore
- Only alphanumeric characters and underscores

A key is written inside a quoted string or JSON path, so the dialect's reserved
words and its limit on a column name do not apply to it: `page.update` and
`page["select"]` convert on every SQL dialect. OpenSearch writes a key bare, as
a segment of a dotted path, and refuses a key on its reserved-word list
(conformance SPEC.md, "Reserved words", JSON keys). The column holding the JSON
is a field name and meets the usual rules.

### Best Practices

1. **Use WithSchemas()** - Required for proper JSON detection
```go
schemas := provider.GetSchemas()
sql, err := cel2sql.Convert(ast, cel2sql.WithSchemas(schemas))
```

2. **Add context timeouts** - Protect against complex JSON operations
```go
ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
defer cancel()
sql, err := cel2sql.Convert(ast,
    cel2sql.WithContext(ctx),
    cel2sql.WithSchemas(schemas))
```

3. **Use prepared statements** - When executing the generated SQL
```go
stmt, err := db.Prepare("SELECT * FROM users WHERE " + sqlWhere)
```

4. **Validate input** - Always validate user-provided CEL expressions
```go
// Check expression complexity before compiling
if len(celExpression) > 1000 {
    return errors.New("expression too long")
}
```

For more security information, see the [Security Guide](security.md).

## See Also

- [Getting Started Guide](getting-started.md)
- [Array Comprehensions](comprehensions.md)
- [Operators Reference](operators-reference.md)
