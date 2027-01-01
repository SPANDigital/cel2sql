package conformance_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/ext"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/pg"
	"github.com/spandigital/cel2sql/v4/schema"
	"github.com/spandigital/cel2sql/v4/testutil"
)

// environment is one entry of environments.yaml.
type environment struct {
	Dataset   string                   `yaml:"dataset"`
	Requires  []string                 `yaml:"requires"`
	Variables map[string]string        `yaml:"variables"`
	Functions []string                 `yaml:"functions"`
	Schemas   map[string][]schemaField `yaml:"schemas"`
	// ColumnAliases maps a variable's CEL name to the SQL name of its column.
	ColumnAliases map[string]string `yaml:"column_aliases"`
}

type schemaField struct {
	Name        string `yaml:"name"`
	Type        string `yaml:"type"`
	JSON        bool   `yaml:"json"`
	JSONB       bool   `yaml:"jsonb"`
	Repeated    bool   `yaml:"repeated"`
	ElementType string `yaml:"element_type"`
}

// builtEnv is a CEL environment and the conversion options that go with it.
type builtEnv struct {
	env  *cel.Env
	opts []cel2sql.ConvertOption
}

// Environment names this runner knows how to build. A new environment in the
// suite fails the cases that use it until it is added here.
const (
	envDefault     = "default"
	envSQLDatetime = "sql-datetime"
	envProduct     = "product"
	envUnsigned    = "unsigned"
	envRowLists    = "row-lists"
	envAliased     = "aliased"
	envKeywords    = "keywords"
	envLongNames   = "long-names"
)

// buildEnv builds the named environment.
//
//   - default, unsigned, aliased, keywords, long-names: the declared variables and functions, mapped to
//     cel-go types.
//   - sql-datetime: testutil.NewTimestampEnv, which SPEC.md names as the
//     reference declaration; the variables listed in the suite are then checked
//     against it, so the two cannot drift apart silently.
//   - product, row-lists: the declared variables, with a type provider and the
//     WithSchemas option built from the environment's schemas block. In
//     row-lists the variable is a list of rows.
//
// In every environment, each map<K,V> variable and each dyn variable is named
// to WithJSONVariables: SPEC.md makes that part of building the environment,
// because such a variable is one JSON column and its type alone does not say
// so.
//
// An environment's column_aliases map is passed as it stands to
// WithColumnAliases; everything else keeps the CEL names.
//
// stringsExt adds the CEL strings extension, for cases that require the
// strings-ext or format capability.
func buildEnv(name string, spec environment, stringsExt bool) (*builtEnv, error) {
	var built builtEnv
	var err error
	switch name {
	case envDefault, envUnsigned, envProduct, envRowLists, envAliased, envKeywords, envLongNames:
		opts, declErr := variableDecls(spec.Variables)
		if declErr != nil {
			return nil, declErr
		}
		funcs, declErr := functionDecls(spec.Functions)
		if declErr != nil {
			return nil, declErr
		}
		opts = append(opts, funcs...)
		if len(spec.Schemas) > 0 {
			schemas := buildSchemas(spec.Schemas)
			opts = append(opts, cel.CustomTypeProvider(pg.NewTypeProvider(schemas)))
			built.opts = []cel2sql.ConvertOption{cel2sql.WithSchemas(schemas)}
		}
		built.env, err = cel.NewEnv(opts...)
	case envSQLDatetime:
		var res *testutil.EnvResult
		if res, err = testutil.NewTimestampEnv(); err == nil {
			built.env, built.opts = res.Env, res.Opts
			err = checkDeclared(built.env, spec.Variables)
		}
	default:
		return nil, fmt.Errorf("environment %q is in environments.yaml but this runner does not know how to build it", name)
	}
	if err != nil {
		return nil, err
	}
	if name != envDefault && len(spec.Functions) > 0 {
		return nil, fmt.Errorf("environment %q declares functions, which this runner reads for %q only", name, envDefault)
	}
	// SPEC.md, "JSON lists": a loop variable named like any variable of the
	// environment, used elsewhere or not, collides with it.
	if len(spec.Variables) > 0 {
		names := make([]string, 0, len(spec.Variables))
		for n := range spec.Variables {
			names = append(names, n)
		}
		slices.Sort(names)
		built.opts = append(built.opts, cel2sql.WithVariables(names...))
	}
	if len(spec.ColumnAliases) > 0 {
		built.opts = append(built.opts, cel2sql.WithColumnAliases(spec.ColumnAliases))
	}
	if jsonVars := mapVariables(spec.Variables); len(jsonVars) > 0 {
		built.opts = append(built.opts, cel2sql.WithJSONVariables(jsonVars...))
	}
	if stringsExt {
		if built.env, err = built.env.Extend(ext.Strings()); err != nil {
			return nil, err
		}
	}
	return &built, nil
}

// buildSchemas turns an environment's schemas block into cel2sql schemas.
func buildSchemas(spec map[string][]schemaField) map[string]schema.Schema {
	schemas := map[string]schema.Schema{}
	for table, fields := range spec {
		fs := make([]schema.FieldSchema, 0, len(fields))
		for _, f := range fields {
			fs = append(fs, schema.FieldSchema{
				Name: f.Name, Type: f.Type, IsJSON: f.JSON, IsJSONB: f.JSONB,
				Repeated: f.Repeated, ElementType: f.ElementType,
			})
		}
		schemas[table] = schema.NewSchema(fs)
	}
	return schemas
}

func variableDecls(variables map[string]string) ([]cel.EnvOption, error) {
	opts := make([]cel.EnvOption, 0, len(variables))
	for name, typeName := range variables {
		typ, err := celType(typeName)
		if err != nil {
			return nil, fmt.Errorf("variable %s: %w", name, err)
		}
		opts = append(opts, cel.Variable(name, typ))
	}
	return opts, nil
}

// mapVariables returns the names of the variables that are JSON columns,
// sorted: each map<K,V> variable and each dyn variable (SPEC.md,
// "Environments").
func mapVariables(variables map[string]string) []string {
	var names []string
	for name, typeName := range variables {
		if typeName = strings.TrimSpace(typeName); strings.HasPrefix(typeName, "map<") || typeName == "dyn" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// functionDecls declares each function of an environment's functions list,
// written as "name(argument types) -> result type", as a global overload.
// cel2sql translates the call, so the function needs no implementation.
func functionDecls(functions []string) ([]cel.EnvOption, error) {
	opts := make([]cel.EnvOption, 0, len(functions))
	for _, decl := range functions {
		signature, resultName, ok := strings.Cut(decl, "->")
		name, argList, ok2 := strings.Cut(strings.TrimSpace(signature), "(")
		argList, ok3 := strings.CutSuffix(argList, ")")
		if !ok || !ok2 || !ok3 || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("function %q is not written as name(types) -> type", decl)
		}
		result, err := celType(resultName)
		if err != nil {
			return nil, fmt.Errorf("function %q: %w", decl, err)
		}
		var args []*cel.Type
		overload := []string{strings.TrimSpace(name)}
		for rest := strings.TrimSpace(argList); rest != ""; {
			argName, tail, more := splitTopLevel(rest)
			if !more {
				argName, tail = rest, ""
			}
			arg, err := celType(argName)
			if err != nil {
				return nil, fmt.Errorf("function %q: %w", decl, err)
			}
			args = append(args, arg)
			overload = append(overload, strings.TrimSpace(argName))
			rest = strings.TrimSpace(tail)
		}
		opts = append(opts, cel.Function(strings.TrimSpace(name), cel.Overload(strings.Join(overload, "_"), args, result)))
	}
	return opts, nil
}

// checkDeclared verifies that env declares every variable with the type the
// suite gives it.
func checkDeclared(env *cel.Env, variables map[string]string) error {
	var errs []error
	for name, typeName := range variables {
		want, err := celType(typeName)
		if err != nil {
			errs = append(errs, fmt.Errorf("variable %s: %w", name, err))
			continue
		}
		ast, iss := env.Compile(name)
		switch {
		case iss != nil && iss.Err() != nil:
			errs = append(errs, fmt.Errorf("variable %s is not declared: %w", name, iss.Err()))
		case !ast.OutputType().IsExactType(want):
			errs = append(errs, fmt.Errorf("variable %s is %s, the suite declares %s", name, ast.OutputType(), typeName))
		}
	}
	return errors.Join(errs...)
}

var scalarTypes = map[string]*cel.Type{
	"string":    cel.StringType,
	"int":       cel.IntType,
	"uint":      cel.UintType,
	"double":    cel.DoubleType,
	"bool":      cel.BoolType,
	"bytes":     cel.BytesType,
	"timestamp": cel.TimestampType,
	"duration":  cel.DurationType,
	"null":      cel.NullType,
	"dyn":       cel.DynType,
	// The SQL date and time types of the sql-datetime environment, under the
	// names sqltypes registers them with.
	"sql.date":      cel.ObjectType("DATE"),
	"sql.time":      cel.ObjectType("TIME"),
	"sql.datetime":  cel.ObjectType("DATETIME"),
	"sql.interval":  cel.ObjectType("INTERVAL"),
	"sql.date_part": cel.ObjectType("date_part"),
}

// celType maps a neutral type name from the suite to a cel-go type.
func celType(name string) (*cel.Type, error) {
	name = strings.TrimSpace(name)
	if t, ok := scalarTypes[name]; ok {
		return t, nil
	}
	inner, ok := strings.CutSuffix(name, ">")
	if !ok {
		return nil, fmt.Errorf("unknown type %q", name)
	}
	switch {
	case strings.HasPrefix(inner, "list<"):
		elem, err := celType(inner[len("list<"):])
		if err != nil {
			return nil, err
		}
		return cel.ListType(elem), nil
	case strings.HasPrefix(inner, "map<"):
		keyName, valueName, found := splitTopLevel(inner[len("map<"):])
		if !found {
			return nil, fmt.Errorf("unknown type %q", name)
		}
		key, err := celType(keyName)
		if err != nil {
			return nil, err
		}
		value, err := celType(valueName)
		if err != nil {
			return nil, err
		}
		return cel.MapType(key, value), nil
	case strings.HasPrefix(inner, "object<"):
		return cel.ObjectType(strings.TrimSpace(inner[len("object<"):])), nil
	}
	return nil, fmt.Errorf("unknown type %q", name)
}

// splitTopLevel splits "K,V" at the comma that is not inside angle brackets.
func splitTopLevel(s string) (string, string, bool) {
	depth := 0
	for i, r := range s {
		switch r {
		case '<':
			depth++
		case '>':
			depth--
		case ',':
			if depth == 0 {
				return s[:i], s[i+1:], true
			}
		}
	}
	return "", "", false
}

func needsStringsExt(requires []string) bool {
	return slices.Contains(requires, "strings-ext") || slices.Contains(requires, "format")
}

// capabilities is what this library declares it can do, each with a probe
// that proves the claim: a CEL expression in an environment that must compile
// and convert for PostgreSQL (or, for type-check, must be rejected).
// TestCapabilityClaims runs the probes, so a claim cannot outlive the feature.
var capabilities = map[string]probe{
	"regex":            {env: envDefault, cel: `name.matches("a+")`, want: "~"},
	"matches-function": {env: envDefault, cel: `matches(name, "a+")`, want: "~"},
	"format":           {env: envDefault, ext: true, cel: `"%s!".format([name]) == "a!"`, want: "FORMAT("},
	"strings-ext":      {env: envDefault, ext: true, cel: `name.lowerAscii() == "a" && name.split(",").join("-") == "a"`, want: "LOWER("},
	"native-arrays":    {env: envDefault, cel: `"a" in string_list && string_list[0] == "a"`, want: "ANY(string_list)"},
	"json":             {env: envProduct, cel: `product.metadata.brand == "Acme"`, want: "->>"},
	"object-types":     {env: envProduct, cel: `product.price > 1.0`, want: "product.price"},
	"sql-date-types":   {env: envSQLDatetime, cel: `birthday > date("2000-01-01") && scheduled_at.getMonth() == 1`, want: "birthday"},
	"type-check":       {env: envDefault, cel: `name == 1`, rejected: true},
}

type probe struct {
	env      string
	ext      bool
	cel      string
	want     string // a fragment the PostgreSQL output must contain
	rejected bool   // the expression must fail to compile
}

func TestCapabilityClaims(t *testing.T) {
	var envs map[string]environment
	readYAML(t, "environments.yaml", &envs)
	for name, p := range capabilities {
		t.Run(name, func(t *testing.T) {
			env, err := buildEnv(p.env, envs[p.env], p.ext)
			if err != nil {
				t.Fatalf("build environment %q: %v", p.env, err)
			}
			ast, iss := env.env.Compile(p.cel)
			if p.rejected {
				if iss == nil || iss.Err() == nil {
					t.Fatalf("%s compiled; the type checker should reject it", p.cel)
				}
				return
			}
			if iss != nil && iss.Err() != nil {
				t.Fatalf("compile %s: %v", p.cel, iss.Err())
			}
			got, err := cel2sql.Convert(ast, append(env.opts, cel2sql.WithDialect(postgres.New()))...)
			if err != nil {
				t.Fatalf("convert %s: %v", p.cel, err)
			}
			if !strings.Contains(got, p.want) {
				t.Fatalf("convert %s = %s, want it to contain %q", p.cel, got, p.want)
			}
		})
	}
}

func TestCELType(t *testing.T) {
	for name, want := range map[string]*cel.Type{
		"list<string>":           cel.ListType(cel.StringType),
		"map<string,int>":        cel.MapType(cel.StringType, cel.IntType),
		"map<string, list<int>>": cel.MapType(cel.StringType, cel.ListType(cel.IntType)),
		"object<product>":        cel.ObjectType("product"),
		"map<string,uint>":       cel.MapType(cel.StringType, cel.UintType),
		"list<object<rec>>":      cel.ListType(cel.ObjectType("rec")),
		"null":                   cel.NullType,
	} {
		got, err := celType(name)
		if err != nil || !got.IsExactType(want) {
			t.Errorf("celType(%q) = %v, %v; want %v", name, got, err, want)
		}
	}
	for _, name := range []string{"", "text", "list<text>", "map<string>", "list<string"} {
		if got, err := celType(name); err == nil {
			t.Errorf("celType(%q) = %v, want an error", name, got)
		}
	}
}
