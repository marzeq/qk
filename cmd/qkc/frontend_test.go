package main

import (
	"strconv"
	"strings"
	"testing"

	"github.com/marzeq/qk/ir"
	"github.com/marzeq/qk/loader"
	"github.com/marzeq/qk/parser"
	"github.com/marzeq/qk/tokeniser"
)

func TestConditionalImportsKeepMountedModuleIdentity(t *testing.T) {
	const source = `module main
$if true {
  import vendor.first
} else {
  import vendor.second
}
let main() {}
`
	tokens, err := tokeniser.NewTokeniser(source, "conditional_imports.qk").Tokenise()
	if err != nil {
		t.Fatal(err)
	}
	root, err := parser.NewParser(tokens).Parse()
	if err != nil {
		t.Fatal(err)
	}
	header := sourceHeader(root)
	if len(header.Imports) != 2 || header.Imports[0] != "vendor.first" || header.Imports[1] != "vendor.second" {
		t.Fatalf("conditional imports missing from dependency graph: %v", header.Imports)
	}
	resolveRootImports(root, map[string]string{"vendor.first": "first", "vendor.second": "second"})
	var resolved []string
	walkImports(root.Body, func(node *parser.ImportNode) {
		resolved = append(resolved, node.ResolvedModules...)
	})
	if len(resolved) != 2 || resolved[0] != "first" || resolved[1] != "second" {
		t.Fatalf("conditional imports lost semantic module identity: %v", resolved)
	}
}

func TestUserStdModuleReportsReservedName(t *testing.T) {
	for _, module := range []string{"std", "std.user"} {
		for _, noStdlib := range []bool{false, true} {
			t.Run(module+"/nostdlib="+strconv.FormatBool(noStdlib), func(t *testing.T) {
				const path = "user_std.qk"
				source := "module " + module + "\nlet main() {}\n"
				_, err := runFrontend(
					&Args{mainModule: ".", noStdlib: noStdlib}, loader.StageConfig{},
					map[string]string{path: source}, map[string]string{path: "."},
					map[string]bool{path: false}, map[string]map[string]string{".": {}},
				)
				if err == nil || !strings.Contains(err.Error(), "reserved for compiler-trusted standard-library sources") {
					t.Fatalf("expected reserved module name error, got %v", err)
				}
			})
		}
	}
}

func TestUserCoreModuleReportsReservedName(t *testing.T) {
	for _, module := range []string{"core", "core.user"} {
		for _, noStdlib := range []bool{false, true} {
			t.Run(module+"/nostdlib="+strconv.FormatBool(noStdlib), func(t *testing.T) {
				const path = "user_core.qk"
				source := "module " + module + "\npub let answer(): i32 = 1\n"
				_, err := runFrontend(
					&Args{mainModule: ".", noStdlib: noStdlib}, loader.StageConfig{},
					map[string]string{path: source}, map[string]string{path: "."},
					map[string]bool{path: false}, map[string]map[string]string{".": {}},
				)
				if err == nil || !strings.Contains(err.Error(), "module \""+module+"\" is reserved for compiler core source") {
					t.Fatalf("expected reserved core module error, got %v", err)
				}
			})
		}
	}
}

func TestUnselectedConditionalImportDoesNotNeedToResolve(t *testing.T) {
	const path = "unselected_import.qk"
	const source = `module main
$if false {
  import missing
  let broken: i32 = "a"
}
let main() {}
`
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestSelectedConditionalImportMustResolve(t *testing.T) {
	const path = "selected_import.qk"
	const source = "module main\n$if true { import missing }\nlet main() {}\n"
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}},
	)
	if err == nil || !strings.Contains(err.Error(), "unknown package \"missing\"") {
		t.Fatalf("expected selected import error, got %v", err)
	}
}

func TestUnselectedConditionalDependencyIsNotCompiled(t *testing.T) {
	const mainPath = "conditional_dependency.qk"
	const badPath = "bad_dependency.qk"
	const mainSource = `module main
$if false { import bad }
let main() {}
`
	const badSource = `module bad
import main
let broken: i32 = "a"
`
	frontend, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{mainPath: mainSource, badPath: badSource},
		map[string]string{mainPath: ".", badPath: "bad"},
		map[string]bool{mainPath: false, badPath: false},
		map[string]map[string]string{".": {}, "bad": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if frontend.modules["bad"] != nil {
		t.Fatal("inactive conditional dependency was compiled")
	}
}

func TestSelectedConditionalDependencyIsCompiled(t *testing.T) {
	const mainPath = "selected_dependency.qk"
	const dependencyPath = "dependency.qk"
	const mainSource = `module main
$if true { import dependency }
let main() { _ = dependency.value }
`
	const dependencySource = `module dependency
pub let value: i32 = 7
`
	frontend, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{mainPath: mainSource, dependencyPath: dependencySource},
		map[string]string{mainPath: ".", dependencyPath: "dependency"},
		map[string]bool{mainPath: false, dependencyPath: false},
		map[string]map[string]string{".": {}, "dependency": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if frontend.modules["dependency"] == nil {
		t.Fatal("selected conditional dependency was not compiled")
	}
}

func TestSelectedWhenGlobalUsesConstantInitializer(t *testing.T) {
	const path = "selected_global.qk"
	const source = `module main
import core.build
pub let Selected: i32 =
  $if core.build.os == .Linux { 17 }
  else { 20 }
let main() {}
`
	frontend, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{TargetTriple: "x86_64-unknown-linux-gnu"},
		map[string]string{path: source},
		map[string]string{path: "."},
		map[string]bool{path: false},
		map[string]map[string]string{".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}

	module := frontend.irModules["."]
	if module == nil {
		t.Fatal("main IR module was not generated")
	}
	if module.Initializer != "" {
		t.Fatalf("constant selected global generated module initializer %q", module.Initializer)
	}
	if len(module.Globals) != 1 {
		t.Fatalf("generated %d globals, want 1", len(module.Globals))
	}
	global := module.Globals[0]
	if global.Mutable {
		t.Fatal("constant selected global was emitted as mutable")
	}
	if global.Value.Kind != ir.OperandIntConst || global.Value.IntValue != "17" {
		t.Fatalf("selected global initializer is %#v, want integer constant 17", global.Value)
	}
}

func TestCompileTimeSlicesUseMutableAndConstantBacking(t *testing.T) {
	const path = "compile_time_slices.qk"
	const source = `module main
let immutable(): []i32 {
  let values: []i32 = [10, 20]
  return values
}
let mutable(): []mut i32 {
  let values: []mut i32 = [1, 2]
  return values
}
let main() {
  let xs = $immutable()
  let mut ys = $mutable()
  let text: str = $"hello"
  ys[1] = xs[0]
  _ = text[1]
}
`
	frontend, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
	module := frontend.irModules["."]
	var writable, readonly int
	for _, global := range module.Globals {
		if !strings.HasPrefix(global.Name, "__qk_ct_slice_") {
			continue
		}
		if global.Value.Kind != ir.OperandArrayConst {
			t.Fatalf("backing %s is not an array constant", global.Name)
		}
		if global.Mutable {
			writable++
		} else {
			readonly++
		}
	}
	if writable != 1 || readonly != 2 {
		t.Fatalf("got %d writable and %d read-only backing arrays", writable, readonly)
	}
	output := buildLLVMModule(module, ".", true, "")
	if !strings.Contains(output, "global [2 x i32]") || !strings.Contains(output, "constant [2 x i32]") || !strings.Contains(output, "constant [5 x i8]") {
		t.Fatalf("LLVM backing mutability or contents missing:\n%s", output)
	}
}

func TestInferredFloatIfBranchLowersAsFloat(t *testing.T) {
	const path = "float_if.qk"
	const source = `module main
let choose(condition: bool, other: f32): f32 {
  let value = if condition { 0 } else { other }
  return value
}
let main() { _ = choose(true, 1.5) }
`
	frontend, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{},
		map[string]string{path: source},
		map[string]string{path: "."},
		map[string]bool{path: false},
		map[string]map[string]string{".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
	output := buildLLVMModule(frontend.irModules["."], ".", true, "")
	if strings.Contains(output, "store float 0, ") {
		t.Fatal("integer constant emitted for a float branch")
	}
	if !strings.Contains(output, "store float 0x0000000000000000, ") {
		t.Fatal("float zero branch missing from LLVM output")
	}
}

func TestValueFunctionReturningFromEveryIfBranch(t *testing.T) {
	const path = "returning_if.qk"
	const source = `module main
let choose(value: u8): u8 {
  if value == 0 {
    return 1
  } else if value == 1 {
    return 2
  } else {
    return 3
  }
}
let main() { _ = choose(0) }
`
	frontend, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
	_ = buildLLVMModule(frontend.irModules["."], ".", true, "")
}

func TestDirectTypeConstructorsAndFactory(t *testing.T) {
	const path = "type_values.qk"
	const source = `module main
let Pair = struct { left: i32, right: i32 }
let Byte = u8
let UserId = distinct(u64) {
  let raw(self): u64 = self.(u64)
  let from(raw: u64): UserId = raw.(UserId)
}

let Box(T: type): type = struct { value: T }
let LaterBox = Box(Later)
let Later = struct { value: i32 }
let make_number(): i32 = 3
let RuntimeResult = make_number()
let NumberTag(T: type): type = distinct(T) {
  let raw(self): T = self.(T)
}
let Tagged($T: type) = distinct(T) {
  let raw(self): T = self.(T)
}
let main() {
  let pair: Pair = .{ left=1, right=2 }
  let box: Box(i32) = .{ value=pair.left }
  let later: LaterBox = .{ value=.{ value=pair.right } }
  let user: UserId = 7.(UserId)
  let raw: u64 = user.raw()
  let made: UserId = UserId.from(raw)
  let tagged: Tagged(i32) = 8.(Tagged(i32))
  let tagged_raw: i32 = tagged.raw()
  let function_tag: NumberTag(u8) = 9.(NumberTag(u8))
  let function_raw: u8 = function_tag.raw()
  _ = made
  _ = later
  _ = RuntimeResult
  _ = tagged_raw
  _ = function_tag
  _ = function_raw
}
`
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{},
		map[string]string{path: source},
		map[string]string{path: "."},
		map[string]bool{path: false},
		map[string]map[string]string{".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestCoreTypesSatisfiesUsesStructuralMethods(t *testing.T) {
	const path = "type_satisfies.qk"
	const source = `module main
import core.types
let HasValue = trait { let value(self): i32 }
let Record = struct {
  number: i32,
  let value(self): i32 = self.number
}

let Empty = struct {}
let HasDefault = trait { let answer(self): i32 = 7 }
let check(T: type): bool = core.types.satisfies(T, HasValue)
let Positive: bool = $check(Record)
let Negative: bool = $core.types.satisfies(Empty, HasValue)
let Default: bool = $core.types.satisfies(Empty, HasDefault)
$if core.types.satisfies(Record, HasValue) {
  let Selected = struct { ok: bool }
} else {
  $compiler_error("Record must satisfy HasValue")
}
let main() {}
`
	frontend, err := runFrontend(&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."}, map[string]bool{path: false},
		map[string]map[string]string{".": {}})
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]string{"Positive": "true", "Negative": "false", "Default": "true"}
	for _, node := range frontend.modules["."].Root.Body {
		declaration, ok := node.(*parser.DeclarationNode)
		if !ok {
			continue
		}
		want, ok := results[declaration.Name]
		if !ok {
			continue
		}
		literal, ok := declaration.Value.(*parser.BoolLiteralNode)
		if !ok || literal.Value != want {
			t.Fatalf("%s = %#v, want %s", declaration.Name, declaration.Value, want)
		}
		delete(results, declaration.Name)
	}
	if len(results) != 0 {
		t.Fatalf("missing compile-time results: %#v", results)
	}
}

func TestCoreTypesSatisfiesImportedPrivateWitness(t *testing.T) {
	sources := map[string]string{
		"model/model.qk": `module model
pub let Record = struct {
  number: i32,
  let value(self): i32 = self.number
}
`,
		"main.qk": `module main
import core.types
import model
let HasValue = trait { let value(self): i32 }
let Supported: bool = $core.types.satisfies(model.Record, HasValue)
let main() {}
`,
	}
	packages := map[string]string{"model/model.qk": "model", "main.qk": "."}
	trusted := map[string]bool{"model/model.qk": false, "main.qk": false}
	frontend, err := runFrontend(&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		sources, packages, trusted, map[string]map[string]string{"model": {}, ".": {}})
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range frontend.modules["."].Root.Body {
		if declaration, ok := node.(*parser.DeclarationNode); ok && declaration.Name == "Supported" {
			literal, ok := declaration.Value.(*parser.BoolLiteralNode)
			if !ok || literal.Value != "true" {
				t.Fatalf("imported private witness produced %#v", declaration.Value)
			}
			return
		}
	}
	t.Fatal("missing Supported declaration")
}

func TestLexicalStructMethods(t *testing.T) {
	const path = "lexical_methods.qk"
	const source = `module main
let Counter = struct {
  value: i32
  let get(self): i32 = self.value
  let clone(self): Self = self
}

let Box(T: type): type = struct {
  value: T
  let get(self): T = self.value
  let clone(self): Self = self
}
let State = enum {
  On, Off
  let is_on(self): bool = self == State.On
}
let Bits = flags(u8) {
  First, Second
  let nonzero(self): bool = self != Bits.First
}
let Choice = union {
  number: i32
  let get(self): i32 = self.number
}
let main() {
  let counter: Counter = .{ value=3 }
  let boxed: Box(i32) = .{ value=4 }
  let a: i32 = counter.get()
  let b: i32 = boxed.get()
  let c: Counter = counter.clone()
  let d: Box(i32) = boxed.clone()
  let on: bool = State.On.is_on()
  let bits: bool = Bits.Second.nonzero()
  let choice: Choice = .{ number=5 }
  let number: i32 = choice.get()
}
`
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestUnusedTypeBindingRejectsUnsupportedValueParameter(t *testing.T) {
	const path = "unused_type_binding.qk"
	const source = `module main
let Unused($T: type, $N: f64) = struct { value: T }
let main() {}
`
	_, err := runFrontend(&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}})
	if err == nil || !strings.Contains(err.Error(), "retained compile-time parameters currently require a scalar bool or integer type") ||
		!strings.Contains(err.Error(), path+":2:") {
		t.Fatalf("expected a declaration-site error for the unused type binding, got %v", err)
	}
}

func TestStructFieldSpread(t *testing.T) {
	const path = "field_spread.qk"
	const source = `module main
import core.types
let make_fields(): []core.types.FieldSpec = [.{ name="value", field_type=i32 }]
let Simple = struct { value: i32, other: u8 }
let Mode = enum { First, Second }
let inspect_record(): bool {
  let shape = core.types.inspect(Record)
  let members = core.types.inspect(Mode)
  return shape.kind.eq("struct") && len(shape.fields) == 2 && shape.fields[0].name.eq("value") && shape.fields[0].field_type == i32 && members.kind.eq("enum") && len(members.members) == 2 && members.members[1].name.eq("Second")
}

let Inspected: bool = $inspect_record()
let copied_fields(): []core.types.FieldSpec {
  let mut builder = core.types.StructBuilder.new()
  builder.add_field("built", i64)
  return builder.fields()
}
let Record = struct {
  ...make_fields(),
  other: u8
  let get(self): i32 = self.value
}
let make_record(): type = struct { ...make_fields() }
let parameterized_fields(T: type): []core.types.FieldSpec = [.{ name="item", field_type=T }]
let ParameterizedRecord(T: type): type = struct {
  ...parameterized_fields(T),
  let get(self): T = self.item
}
let ParameterizedMethod(T: type): type = struct {
  ...make_fields(),
  item: T
  let get(self): T = self.item
}
let BuiltRecord = struct { ...copied_fields() }
let main() {
  let record: Record = .{ value=7, other=1 }
  let generated: make_record() = .{ value=8 }
  let copied: BuiltRecord = .{ built=9 }
  let parameterized: ParameterizedRecord(u16) = .{ item=11 }
  let parameterized_value: u16 = parameterized.get()
  let parameterized_method: ParameterizedMethod(u16) = .{ value=12, item=13 }
  let parameterized_result: u16 = parameterized_method.get()
  let value: i32 = record.get()
  _ = value
  _ = generated
  _ = copied
  _ = parameterized
  _ = parameterized_value
  _ = parameterized_result
}
`
	frontend, err := runFrontend(&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}})
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range frontend.modules["."].Root.Body {
		if declaration, ok := node.(*parser.DeclarationNode); ok && declaration.Name == "Inspected" {
			if value, ok := declaration.Value.(*parser.BoolLiteralNode); !ok || value.Value != "true" {
				t.Fatalf("static inspection produced %#v", declaration.Value)
			}
			return
		}
	}
	t.Fatal("missing inspected result")
}

func TestStructFieldSpreadRejectsDuplicate(t *testing.T) {
	const path = "duplicate_spread.qk"
	const source = `module main
import core.types
let fields(): []core.types.FieldSpec = [.{ name="value", field_type=i32 }]
let Record = struct { value: i32, ...fields() }
let main() {}
`
	_, err := runFrontend(&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}})
	if err == nil || !strings.Contains(err.Error(), "duplicate or empty struct field \"value\"") {
		t.Fatalf("expected duplicate spread field diagnostic, got %v", err)
	}
}

func TestCompileTimeArrayAndSlicedStringBuilder(t *testing.T) {
	const path = "compile_time_array.qk"
	const source = `module main
import core.types
let make(): type {
  let mut names: [2]str = [---; 2]
  let text = "xfield"
  names[0] = text[1:6]
  assert(names[0][0] == 'f' && (names[0][4] == 'd' || false))
  let mut builder = core.types.StructBuilder.new()
  builder.add_field(names[0], i32)
  return builder.finish()
}
let T = $make()
let main() { let row: T = .{ field=7 }; _ = row }
`
	_, err := runFrontend(&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLocalCompileTimeTypeValue(t *testing.T) {
	const path = "local_type_value.qk"
	const source = `module main
let make_type(): usz {
  let local = struct { value: i32 }
  let copy_type = local
  let sample: copy_type = .{ value=3 }
  return sizeof(local)
}
import core.types
let builder_signature(): bool {
  let mut builder = core.types.StructBuilder.new()
  builder.add_field("value", i32)
  let built = builder.finish()
  let mut copied = builder
  let more: []core.types.FieldSpec = [.{ name="extra", field_type=u8 }]
  copied.add_fields(more)
  let expanded = copied.finish()
  let mut packed = core.types.StructBuilder.new()
  packed.add_field("small", u8)
  packed.add_field("wide", u32)
  packed.set_packed(true)
  let Packed = packed.finish()
  let shape = core.types.inspect(built)
  return sizeof(built) == sizeof(i32) && expanded != built && builder.finish() == built && len(builder.fields()) == 1 && builder.fields()[0].field_type == i32 && sizeof(Packed) == 5 && shape.kind.eq("struct") && len(shape.fields) == 1 && shape.fields[0].field_type == i32
}
let field_size(): usz {
  let field: core.types.FieldSpec = .{ name="value", field_type=i32 }
  let field_type = field.field_type
  return sizeof(field_type)
}
let enum_and_flags(): bool {
  let mut choices = core.types.EnumBuilder.new()
  choices.add("First")
  choices.add("Second")
  let E = choices.finish()
  let mut masks = core.types.FlagsBuilder.new(u32)
  masks.add("Read")
  masks.add("Write")
  let F = masks.finish()
  return sizeof(E) > 0 && sizeof(F) == sizeof(u32) && choices.finish() == E
}
let union_builder(): bool {
  let mut raw = core.types.UnionBuilder.untagged()
  raw.add_field("number", i32)
  raw.add_field("byte", u8)
  let U = raw.finish()
  let mut tagged = core.types.UnionBuilder.auto_tagged()
  let payload: []core.types.FieldSpec = [.{ name="value", field_type=i32 }]
  tagged.add_variant(.{ name="Some", fields=payload })
  tagged.add_variant(.{ name="None", fields=[] })
  let A = tagged.finish()
  let mut recursive = core.types.UnionBuilder.untagged()
  let SelfUnion = recursive.self_type()
  recursive.add_field("next", *SelfUnion)
  let R = recursive.finish()
  return sizeof(U) == sizeof(i32) && sizeof(A) > 0 && tagged.finish() == A && sizeof(R) > 0
}
let recursive_builder(): bool {
  let mut builder = core.types.StructBuilder.new()
  let SelfType = builder.self_type()
  builder.add_field("next", *SelfType)
  let mut copy = builder
  copy.add_field("value", i32)
  let Recursive = builder.finish()
  let Expanded = copy.finish()
  return sizeof(Recursive) > 0 && Expanded != Recursive
}
let built_type(): type {
  let mut builder = core.types.StructBuilder.new()
  builder.add_field("value", i32)
  return builder.finish()
}
let built_for(T: type): type {
  let mut builder = core.types.StructBuilder.new()
  builder.add_field("value", T)
  return builder.finish()
}
let loop_built(): type {
  let mut builder = core.types.StructBuilder.new()
  for index in 0..2 {
    if index == 0 { builder.add_field("left", i32) }
    else { builder.add_field("right", i32) }
  }
  return builder.finish()
}
let same_shape(flag: bool): type {
  let mut builder = core.types.StructBuilder.new()
  builder.add_field("value", i32)
  return builder.finish()
}
let built_from_name(name: str): type {
  let mut builder = core.types.StructBuilder.new()
  builder.add_field(name, i32)
  return builder.finish()
}
let separate_inputs(): bool = same_shape(true) != same_shape(false)
let repeat_factory(): bool = same_shape(true) == same_shape(true)
let choose_type(T: type, pick: bool): type {
  if pick && sizeof(T) == 4 { return i32 }
  return i64
}
let same_type(): bool = i32 == i32 && i32 != u8
let inspect_static_type(value: i32): bool {
  let T = core.types.static_type(value / 0)
  return T == i32
}
let distinct_locations(): bool {
  let first = struct { value: i32 }
  let second = struct { value: i32 }
  return first != second
}
let local_distinct(): bool {
  let first = distinct(u64)
  let second = distinct(u64)
  let sample: first = 7.(first)
  return first != second && sizeof(first) == sizeof(u64) && core.types.static_type(sample) == first
}
let Computed: usz = $make_type()
let FieldSize: usz = $field_size()
let SameType: bool = $same_type()
let StaticType: bool = $inspect_static_type(7)
let DistinctLocations: bool = $distinct_locations()
let LocalDistinct: bool = $local_distinct()
let BuilderSignature: bool = $builder_signature()
let EnumAndFlags: bool = $enum_and_flags()
let UnionBuilderWorks: bool = $union_builder()
let RecursiveBuilderWorks: bool = $recursive_builder()
let SeparateInputs: bool = $separate_inputs()
let RepeatFactory: bool = $repeat_factory()
let Built = $built_type()
let Looped = $loop_built()
let Named = $built_from_name("label")
let main() {
  let value: Built = .{ value=1 }
  let another: built_type() = .{ value=2 }
  let parameterized: built_for(i32) = .{ value=3 }
  let looped: Looped = .{ left=1, right=2 }
  let named: Named = .{ label=4 }
  let direct_name: built_from_name("other") = .{ other=5 }
  let chosen: choose_type(u8, $false) = 4
  _ = value
  _ = another
  _ = parameterized
  _ = looped
  _ = named
  _ = direct_name
  _ = chosen
}
`
	frontend, err := runFrontend(&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."}, map[string]bool{path: false},
		map[string]map[string]string{".": {}})
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, node := range frontend.modules["."].Root.Body {
		declaration, ok := node.(*parser.DeclarationNode)
		if !ok || (declaration.Name != "Computed" && declaration.Name != "FieldSize" && declaration.Name != "SameType" && declaration.Name != "StaticType" && declaration.Name != "DistinctLocations" && declaration.Name != "LocalDistinct" && declaration.Name != "BuilderSignature" && declaration.Name != "EnumAndFlags" && declaration.Name != "UnionBuilderWorks" && declaration.Name != "RecursiveBuilderWorks" && declaration.Name != "SeparateInputs" && declaration.Name != "RepeatFactory") {
			continue
		}
		if declaration.Name == "SameType" || declaration.Name == "StaticType" || declaration.Name == "DistinctLocations" || declaration.Name == "LocalDistinct" || declaration.Name == "BuilderSignature" || declaration.Name == "EnumAndFlags" || declaration.Name == "UnionBuilderWorks" || declaration.Name == "RecursiveBuilderWorks" || declaration.Name == "SeparateInputs" || declaration.Name == "RepeatFactory" {
			literal, ok := declaration.Value.(*parser.BoolLiteralNode)
			if !ok || literal.Value != "true" {
				t.Fatalf("compile-time type equality produced %#v", declaration.Value)
			}
			found++
			continue
		}
		literal, ok := declaration.Value.(*parser.IntegerLiteralNode)
		if !ok || literal.Value != "4" {
			t.Fatalf("compile-time sizeof(type value) produced %#v", declaration.Value)
		}
		found++
	}
	if found != 12 {
		t.Fatalf("found %d computed declarations", found)
	}
}

func TestImportedBuilderTypeFunctionInAnnotation(t *testing.T) {
	sources := map[string]string{
		"factory/factory.qk": `module factory
import core.types
pub let make(T: type): type {
  let mut builder = core.types.StructBuilder.new()
  builder.add_field("value", T)
  return builder.finish()
}
`,
		"main.qk": `module main
import factory
let main() {
  let value: factory.make(i32) = .{ value=7 }
  let nested: factory.make(Option(i32)) = ---
  _ = value
}
`,
	}
	packages := map[string]string{"factory/factory.qk": "factory", "main.qk": "."}
	trusted := map[string]bool{"factory/factory.qk": false, "main.qk": false}
	_, err := runFrontend(&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		sources, packages, trusted, map[string]map[string]string{"factory": {}, ".": {}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRecursiveExpressionBodyInfersReturnFromIfBranch(t *testing.T) {
	const path = "recursive_return.qk"
	const source = `module main
let fib(n: usz) =
  if n <= 1 { n }
  else { fib(n - 1) + fib(n - 2) }
let main() { let result: usz = fib(8) }
`
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{},
		map[string]string{path: source},
		map[string]string{path: "."},
		map[string]bool{path: false},
		map[string]map[string]string{".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestImportedParameterizedCompileTimeBranchSelectsPerInstance(t *testing.T) {
	const helperPath = "helper/helper.qk"
	const libraryPath = "choice/choice.qk"
	const mainPath = "main.qk"
	sources := map[string]string{
		helperPath: `module helper
pub let small(size: usz): bool = size == 4
`,
		libraryPath: `module choice
import helper
pub let select($T: type, value: T): T = $if helper.small(sizeof(T)) { value } else { missing_name }
`,
		mainPath: `module main
import choice
let main() { let selected: i32 = choice.select(7) }
`,
	}
	packages := map[string]string{helperPath: "helper", libraryPath: "choice", mainPath: "."}
	trusted := map[string]bool{helperPath: false, libraryPath: false, mainPath: false}
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{}, sources, packages, trusted,
		map[string]map[string]string{"helper": {}, "choice": {}, ".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestParameterizedCompileTimeBranchCallsPureFunction(t *testing.T) {
	const path = "main.qk"
	const source = `module main
let small(size: usz): bool = size == 4
let select($T: type, value: T): T = $if small(sizeof(T)) { value } else { missing_name }
let main() { let selected: i32 = select(7) }
`
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestParameterizedCompilerAssertUsesConcreteType(t *testing.T) {
	const path = "main.qk"
	const source = `module main
let require_four($T: type, value: T): T = {
  $assert(sizeof(T) == 4, "four byte type required")
  value
}

let main() { let selected: i32 = require_four(7) }
`
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{},
		map[string]string{path: strings.Replace(source, "let selected: i32 = require_four(7)", "let selected: i64 = require_four(7)", 1)},
		map[string]string{path: "."}, map[string]bool{path: false},
		map[string]map[string]string{".": {}},
	)
	if err == nil || !strings.Contains(err.Error(), "four byte type required") {
		t.Fatalf("expected selected compiler assertion to fail, got %v", err)
	}
}

func TestAssertInsideCompileTimeFunctionCall(t *testing.T) {
	const path = "main.qk"
	for _, test := range []struct {
		name, argument, message, want string
	}{
		{"passing assertion", "2.0", ", \"x must not be zero\"", ""},
		{"failing assertion", "0.0", ", \"x must not be zero\"", "assertion x != 0 failed: x must not be zero"},
		{"failing assertion without message", "0.0", "", "assertion x != 0 failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := `module main
let foo(x: f32): f32 {
  assert(x != 0` + test.message + `)
  return 1 / x
}
let main() { let result = $foo(` + test.argument + `) }
`
			_, err := runFrontend(
				&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
				map[string]string{path: source}, map[string]string{path: "."},
				map[string]bool{path: false}, map[string]map[string]string{".": {}},
			)
			if test.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %q, got %v", test.want, err)
			}
		})
	}
}

func TestFunctionContextInferenceFollowsCalls(t *testing.T) {
	const path = "main.qk"
	const definitions = `module main
let leaf(): usz = sizeof(i32)
let relay(): usz = leaf()
`
	compile := func(source string) error {
		_, err := runFrontend(
			&Args{mainModule: ".", noStdlib: true},
			loader.StageConfig{},
			map[string]string{path: source}, map[string]string{path: "."},
			map[string]bool{path: false}, map[string]map[string]string{".": {}},
		)
		return err
	}
	if err := compile(definitions + "let Size: usz = $relay()\nlet main() { let size: usz = Size }\n"); err != nil {
		t.Fatal(err)
	}
	if err := compile(definitions + "let main() { let size: usz = relay() }\n"); err == nil || !strings.Contains(err.Error(), "runtime entry") {
		t.Fatalf("expected runtime boundary error, got %v", err)
	}
}

func TestFunctionContextInferenceAcrossModules(t *testing.T) {
	const helperPath = "helper/helper.qk"
	const mainPath = "main.qk"
	sources := map[string]string{
		helperPath: `module helper
pub let bytes(): usz = sizeof(i32)
`,
		mainPath: `module main
import helper
let relay(): usz = helper.bytes()
let main() { let size: usz = relay() }
`,
	}
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{}, sources,
		map[string]string{helperPath: "helper", mainPath: "."},
		map[string]bool{helperPath: false, mainPath: false},
		map[string]map[string]string{"helper": {}, ".": {}},
	)
	if err == nil || !strings.Contains(err.Error(), "runtime entry") {
		t.Fatalf("expected cross-module runtime boundary error, got %v", err)
	}
}

func TestSelectedParameterizedBranchInfersCompileTimeOnly(t *testing.T) {
	const path = "main.qk"
	const source = `module main
let bytes($T: type): usz = $if sizeof(T) == 4 { sizeof(T) } else { 8 }
let main() { let size: usz = bytes(i32) }
`
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}},
	)
	if err == nil || !strings.Contains(err.Error(), "runtime entry") {
		t.Fatalf("expected selected specialization to require compile-time execution, got %v", err)
	}
}

func TestRetainedCompileTimeBooleanParameter(t *testing.T) {
	const path = "main.qk"
	const source = `module main
let choose($enabled: bool, value: i32): i32 = $if enabled { value } else { -value }
let main() {
  let a: i32 = choose($true, 7)
  let b: i32 = choose($false, 7)
}
`
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestImportedRetainedCompileTimeParameter(t *testing.T) {
	const libraryPath = "choice/choice.qk"
	const mainPath = "main.qk"
	sources := map[string]string{
		libraryPath: `module choice
pub let choose($enabled: bool, value: i32): i32 = $if enabled { value } else { -value }
`,
		mainPath: `module main
import choice
let main() {
  let first: i32 = choice.choose($true, 7)
  let second: i32 = choice.choose($false, 7)
}
`,
	}
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		sources, map[string]string{libraryPath: "choice", mainPath: "."},
		map[string]bool{libraryPath: false, mainPath: false},
		map[string]map[string]string{"choice": {}, ".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestImportedTypeFunctionInAnnotation(t *testing.T) {
	const libraryPath = "types/types.qk"
	const mainPath = "main.qk"
	sources := map[string]string{
		libraryPath: `module types
pub let identity(T: type): type = T
pub let choose(T: type, enabled: bool): type = $if enabled { T } else { i64 }
`,
		mainPath: `module main
import types
let main() {
  let value: types.identity(i32) = 7
  let other: types.choose(i32, $false) = 9
}
`,
	}
	packages := map[string]string{libraryPath: "types", mainPath: "."}
	trusted := map[string]bool{libraryPath: false, mainPath: false}
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true},
		loader.StageConfig{}, sources, packages, trusted,
		map[string]map[string]string{"types": {}, ".": {}},
	)
	if err != nil {
		t.Fatal(err)
	}
}

func TestRetainedParameterRejectsRuntimeArgument(t *testing.T) {
	const path = "main.qk"
	const source = `module main
let choose($enabled: bool, value: i32): i32 = $if enabled { value } else { -value }
let run(enabled: bool): i32 = choose(enabled, 7)
let main() {}
`
	_, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{},
		map[string]string{path: source}, map[string]string{path: "."},
		map[string]bool{path: false}, map[string]map[string]string{".": {}},
	)
	if err == nil || !strings.Contains(err.Error(), "must be known at compile time") {
		t.Fatalf("expected retained parameter diagnostic, got %v", err)
	}
}

func TestExecutableIRSkipsUnreferencedSourceFunctions(t *testing.T) {
	sources := map[string]string{
		"library.qk": `module library
pub let used(): i32 = 7
pub let unused(): i32 = 9
`,
		"main.qk": `module main
import library
let main() { let value = library.used() }
`,
	}
	frontend, err := runFrontend(
		&Args{mainModule: ".", noStdlib: true, outputType: OutputExecutable},
		loader.StageConfig{}, sources,
		map[string]string{"library.qk": "library", "main.qk": "."},
		map[string]bool{"library.qk": false, "main.qk": false},
		map[string]map[string]string{"library": {}, ".": {"library": "library"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	names := functionNames(frontend.irModules["library"])
	if len(names) != 1 || !strings.Contains(names[0], "used") {
		t.Fatalf("library IR functions = %v, want only used", names)
	}
}

func TestFloatLiteralRangeDiagnostics(t *testing.T) {
	huge := strings.Repeat("9", 400) + ".0"
	large32 := strings.Repeat("9", 39) + ".0"
	max32 := "340282346638528859811704183484516925440.0"
	for _, tc := range []struct{ name, source, diagnostic string }{
		{"runtime f64", "let huge(): f64 = " + huge + "\nlet main() { let x = huge(); let _ = x }", "out of range for f64"},
		{"staged f64", "let huge(): f64 = " + huge + "\nlet main() { let x = $huge(); let _ = x }", "out of range for f64"},
		{"f32", "let main() { let x: f32 = " + large32 + "; let _ = x }", "out of range for f32"},
		{"f32 cast", "let main() { let x = " + large32 + ".(f32); let _ = x }", "out of range for f32"},
		{"untyped", "let main() { let x = " + huge + "; let _ = x }", "out of range for f64"},
		{"f32 maximum", "let main() { let x: f32 = " + max32 + "; let _ = x }", ""},
		{"f64 accepts f32 overflow", "let main() { let x: f64 = " + large32 + "; let _ = x }", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const path = "float_range.qk"
			_, err := runFrontend(&Args{mainModule: ".", noStdlib: true}, loader.StageConfig{}, map[string]string{path: "module main\n" + tc.source + "\n"}, map[string]string{path: "."}, map[string]bool{path: false}, map[string]map[string]string{".": {}})
			if tc.diagnostic == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("got %v, want diagnostic containing %q", err, tc.diagnostic)
			}
		})
	}
}
