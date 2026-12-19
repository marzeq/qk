package sema

import (
	"strings"
	"testing"

	"github.com/marzeq/qk/parser"
	"github.com/marzeq/qk/tokeniser"
	"github.com/marzeq/qk/types"
)

func TestParenthesizedNominalMethodOwnerRequiresLexicalDeclaration(t *testing.T) {
	const source = "module main\nlet Counter = struct { value: i32 }\nlet (Counter).get(self): i32 = self.value\n"
	tokens, err := tokeniser.NewTokeniser(source, "test.qk").Tokenise()
	if err != nil {
		t.Fatal(err)
	}
	root, err := parser.NewParser(tokens).Parse()
	if err != nil {
		t.Fatal(err)
	}
	analyser := NewAnalyser()
	analyser.AnalyseModule(root, "main", false)
	if len(analyser.Errors()) == 0 {
		t.Fatal("accepted external nominal method")
	}
}

func TestCompilerImplDeclarationsAreReservedForCoreNamespace(t *testing.T) {
	for _, module := range []string{"core", "core.extra", "main"} {
		t.Run(module, func(t *testing.T) {
			source := "module " + module + "\nlet supplied(value: i32): i32 @compiler_impl\n"
			tokens, err := tokeniser.NewTokeniser(source, "compiler_impl.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			root, err := parser.NewParser(tokens).Parse()
			if err != nil {
				t.Fatal(err)
			}
			analyser := NewAnalyser()
			analyser.AnalyseModule(root, module, false)
			if errs := analyser.Errors(); len(errs) != 0 {
				t.Fatal(errs)
			}
			attributor := analyser.NewAttributor()
			attributor.AttributeModule(root)
			if errs := attributor.Errors(); len(errs) != 0 {
				t.Fatal(errs)
			}
			validator := analyser.NewValidator()
			validator.ValidateModule(root)
			if got := len(validator.Errors()); (got == 0) != (module != "main") {
				t.Fatalf("validation errors for %s: %v", module, validator.Errors())
			}
			if warnings := validator.Warnings(); len(warnings) != 0 {
				t.Fatalf("compiler supplied declaration warned about parameters: %v", warnings)
			}
		})
	}
}

func TestRecursiveExpressionBodyInfersReturnFromIfBranch(t *testing.T) {
	const source = `module main
let fib(n: usz) =
  if n <= 1 { n }
  else { fib(n - 1) + fib(n - 2) }
let main() { let result: usz = fib(8) }
`
	tokens, err := tokeniser.NewTokeniser(source, "recursive_return.qk").Tokenise()
	if err != nil {
		t.Fatal(err)
	}
	root, err := parser.NewParser(tokens).Parse()
	if err != nil {
		t.Fatal(err)
	}
	analyser := NewAnalyser()
	analyser.AnalyseModule(root, "main", false)
	if errs := analyser.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	attributor := analyser.NewAttributor()
	attributor.AttributeModule(root)
	if errs := attributor.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	fib := root.Body[1].(*parser.FunctionDefNode)
	if got := fib.Symbol.Signature.ReturnType; !got.Equals(types.PrimitiveUsz) {
		t.Fatalf("inferred return type = %v, want usz", got)
	}
	validator := analyser.NewValidator()
	validator.ValidateModule(root)
	if errs := validator.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
}

func TestIntegerCoercionsFollowTarget(t *testing.T) {
	for _, tc := range []struct {
		triple, source string
		valid          bool
	}{
		{"i386-linux", "let x: isz = 300\nlet y: i32 = x", true},
		{"x86_64-linux", "let x: isz = 300\nlet y: i32 = x", false},
		{"i386-linux", "let x: i64 = 300\nlet y: isz = x", false},
		{"x86_64-linux", "let x: i64 = 300\nlet y: isz = x", true},
		{"x86_64-linux", "let x: isz = 300\nlet y: i8 = x", false},
		{"x86_64-linux", "let x: i32 = -1\nlet y: usz = x", false},
		{"i386-linux", "let x: isz = 2147483648", false},
		{"x86_64-linux", "let x: isz = 2147483648", true},
		{"x86_64-linux", "let x: i32 = 16777217\nlet y: f32 = x", false},
		{"x86_64-linux", "let x: f32 = 16777217", false},
		{"x86_64-linux", "let x: f32 = 16777216", true},
	} {
		t.Run(tc.triple+"/"+tc.source, func(t *testing.T) {
			tokens, err := tokeniser.NewTokeniser("module main\nlet main() {\n"+tc.source+"\n}\n", "test.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			root, err := parser.NewParser(tokens).Parse()
			if err != nil {
				t.Fatal(err)
			}
			a := NewAnalyser()
			a.SetTarget(tc.triple)
			a.AnalyseModule(root, "main", false)
			if len(a.Errors()) != 0 {
				t.Fatal(a.Errors())
			}
			attr := a.NewAttributor()
			attr.AttributeModule(root)
			if len(attr.Errors()) != 0 {
				t.Fatal(attr.Errors())
			}
			v := a.NewValidator()
			v.ValidateModule(root)
			if (len(v.Errors()) == 0) != tc.valid {
				t.Fatalf("errors: %v", v.Errors())
			}
		})
	}
}

func TestPointerCoercionsPreservePointee(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"different pointees", "let mut x: i8 = 7\nlet p: *mut i8 = x.&mut\nlet q: *mut i64 = p\nq.* = 42", false},
		{"explicit cast", "let mut x: i8 = 7\nlet p: *mut i8 = x.&mut\nlet q: *mut i64 = p.(*mut i64)", true},
		{"erase pointee", "let mut x: i8 = 7\nlet p: *mut void = x.&mut", true},
		{"recover pointee", "let mut x: i8 = 7\nlet p: *mut void = x.&mut\nlet q: *mut i8 = p", false},
		{"explicit recovery", "let mut x: i8 = 7\nlet p: *mut void = x.&mut\nlet q: *mut i8 = p.(*mut i8)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tokens, err := tokeniser.NewTokeniser("module main\nlet main() {\n"+tc.body+"\n}\n", "test.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			root, err := parser.NewParser(tokens).Parse()
			if err != nil {
				t.Fatal(err)
			}
			a := NewAnalyser()
			a.AnalyseModule(root, "main", false)
			if len(a.Errors()) != 0 {
				t.Fatal(a.Errors())
			}
			attr := a.NewAttributor()
			attr.AttributeModule(root)
			if len(attr.Errors()) != 0 {
				t.Fatal(attr.Errors())
			}
			v := a.NewValidator()
			v.ValidateModule(root)
			if (len(v.Errors()) == 0) != tc.valid {
				t.Fatalf("errors: %v", v.Errors())
			}
		})
	}
}

func TestOrderingRejectsIncompatibleNumericTypes(t *testing.T) {
	for _, op := range []string{"<", "<=", ">", ">="} {
		t.Run(op, func(t *testing.T) {
			source := "module main\nlet main() {\nlet a: i64 = -1\nlet b: u64 = 1\nlet c = a " + op + " b\nlet _ = c\n}\n"
			tokens, err := tokeniser.NewTokeniser(source, "ordering.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			root, err := parser.NewParser(tokens).Parse()
			if err != nil {
				t.Fatal(err)
			}
			a := NewAnalyser()
			a.AnalyseModule(root, "main", false)
			if len(a.Errors()) != 0 {
				t.Fatal(a.Errors())
			}
			attr := a.NewAttributor()
			attr.AttributeModule(root)
			if len(attr.Errors()) != 0 {
				t.Fatal(attr.Errors())
			}
			v := a.NewValidator()
			v.ValidateModule(root)
			if len(v.Errors()) != 1 || !strings.Contains(v.Errors()[0].Error(), "incompatible types for comparison: i64 and u64") {
				t.Fatalf("unexpected diagnostics: %v", v.Errors())
			}
		})
	}
}

func TestIntegerLiteralPromotionUsesTargetWidth(t *testing.T) {
	for _, tc := range []struct {
		bits    int
		typed   types.Type
		literal string
		want    types.Type
	}{
		{32, types.PrimitiveIsz, "2147483648", types.PrimitiveI64},
		{64, types.PrimitiveIsz, "2147483648", types.PrimitiveIsz},
		{32, types.PrimitiveUsz, "4294967296", types.PrimitiveU64},
		{64, types.PrimitiveUsz, "4294967296", types.PrimitiveUsz},
		{64, types.PrimitiveU8, "-1", types.PrimitiveI16},
	} {
		typed := &parser.IdentifierNode{Type: tc.typed}
		literal := &parser.IntegerLiteralNode{Value: tc.literal, Type: types.UntypedInt{}}
		for _, operands := range [][2]parser.ExpressionNode{{typed, literal}, {literal, typed}} {
			if got := promoteNumericOperands(operands[0], operands[1], tc.bits); !got.Equals(tc.want) {
				t.Errorf("%v and %s on %d-bit target: got %v, want %v", tc.typed, tc.literal, tc.bits, got, tc.want)
			}
		}
	}
}

func TestStructEqualityIsRejected(t *testing.T) {
	for _, tc := range []struct {
		name, expression string
		reject           bool
	}{
		{"equal", "a == b", true},
		{"not equal", "a != b", true},
		{"pointer equal", "a.& == b.&", false},
		{"field equal", "a.x == b.x", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "module main\nlet Point = struct { x: i32 }\nlet main() {\nlet a = Point.{x = 1}\nlet b = Point.{x = 1}\nlet result = " + tc.expression + "\nlet _ = result\n}\n"
			tokens, err := tokeniser.NewTokeniser(source, "struct_equality.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			root, err := parser.NewParser(tokens).Parse()
			if err != nil {
				t.Fatal(err)
			}
			analyser := NewAnalyser()
			analyser.AnalyseModule(root, "main", false)
			if len(analyser.Errors()) != 0 {
				t.Fatal(analyser.Errors())
			}
			attributor := analyser.NewAttributor()
			attributor.AttributeModule(root)
			if len(attributor.Errors()) != 0 {
				t.Fatal(attributor.Errors())
			}
			validator := analyser.NewValidator()
			validator.ValidateModule(root)
			if tc.reject {
				if len(validator.Errors()) != 1 || !strings.Contains(validator.Errors()[0].Error(), "struct values cannot be compared for equality") {
					t.Fatalf("unexpected errors: %v", validator.Errors())
				}
			} else if len(validator.Errors()) != 0 {
				t.Fatalf("unexpected errors: %v", validator.Errors())
			}
		})
	}
}

func TestArrayEqualityIsRejected(t *testing.T) {
	for _, tc := range []struct {
		name, expression string
		reject           bool
	}{
		{"equal", "a == b", true},
		{"not equal", "a != b", true},
		{"pointer equal", "a.& == b.&", false},
		{"element equal", "a[0] == b[0]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "module main\nlet main() {\nlet a: [2]i32 = [1, 2]\nlet b: [2]i32 = [1, 2]\nlet result = " + tc.expression + "\nlet _ = result\n}\n"
			tokens, err := tokeniser.NewTokeniser(source, "array_equality.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			root, err := parser.NewParser(tokens).Parse()
			if err != nil {
				t.Fatal(err)
			}
			analyser := NewAnalyser()
			analyser.AnalyseModule(root, "main", false)
			if len(analyser.Errors()) != 0 {
				t.Fatal(analyser.Errors())
			}
			attributor := analyser.NewAttributor()
			attributor.AttributeModule(root)
			if len(attributor.Errors()) != 0 {
				t.Fatal(attributor.Errors())
			}
			validator := analyser.NewValidator()
			validator.ValidateModule(root)
			if tc.reject {
				if len(validator.Errors()) != 1 || !strings.Contains(validator.Errors()[0].Error(), "array values cannot be compared for equality") {
					t.Fatalf("unexpected errors: %v", validator.Errors())
				}
			} else if len(validator.Errors()) != 0 {
				t.Fatalf("unexpected errors: %v", validator.Errors())
			}
		})
	}
}

func TestSliceEqualityIsRejected(t *testing.T) {
	for _, tc := range []struct {
		name, expression string
		reject           bool
	}{
		{"equal", "a == b", true},
		{"not equal", "a != b", true},
		{"pointer equal", "a.& == b.&", false},
		{"element equal", "a[0] == b[0]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "module main\nlet main() {\nlet a: []i32 = [1, 2]\nlet b: []i32 = [1, 2]\nlet result = " + tc.expression + "\nlet _ = result\n}\n"
			tokens, err := tokeniser.NewTokeniser(source, "slice_equality.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			root, err := parser.NewParser(tokens).Parse()
			if err != nil {
				t.Fatal(err)
			}
			analyser := NewAnalyser()
			analyser.AnalyseModule(root, "main", false)
			if len(analyser.Errors()) != 0 {
				t.Fatal(analyser.Errors())
			}
			attributor := analyser.NewAttributor()
			attributor.AttributeModule(root)
			if len(attributor.Errors()) != 0 {
				t.Fatal(attributor.Errors())
			}
			validator := analyser.NewValidator()
			validator.ValidateModule(root)
			if tc.reject {
				if len(validator.Errors()) != 1 || !strings.Contains(validator.Errors()[0].Error(), "slice values cannot be compared for equality") {
					t.Fatalf("unexpected errors: %v", validator.Errors())
				}
			} else if len(validator.Errors()) != 0 {
				t.Fatalf("unexpected errors: %v", validator.Errors())
			}
		})
	}
}

func TestUntaggedUnionEqualityIsRejected(t *testing.T) {
	for _, tc := range []struct {
		name, expression string
		reject           bool
	}{
		{"equal", "a == b", true},
		{"not equal", "a != b", true},
		{"pointer equal", "a.& == b.&", false},
		{"field equal", "a.value == b.value", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "module main\nlet Bits = union { value: i32, other: u32 }\nlet main() {\nlet a = Bits.{value = 1}\nlet b = Bits.{value = 1}\nlet result = " + tc.expression + "\nlet _ = result\n}\n"
			tokens, err := tokeniser.NewTokeniser(source, "untagged_equality.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			root, err := parser.NewParser(tokens).Parse()
			if err != nil {
				t.Fatal(err)
			}
			analyser := NewAnalyser()
			analyser.AnalyseModule(root, "main", false)
			if len(analyser.Errors()) != 0 {
				t.Fatal(analyser.Errors())
			}
			attributor := analyser.NewAttributor()
			attributor.AttributeModule(root)
			if len(attributor.Errors()) != 0 {
				t.Fatal(attributor.Errors())
			}
			validator := analyser.NewValidator()
			validator.ValidateModule(root)
			if tc.reject {
				if len(validator.Errors()) != 1 || !strings.Contains(validator.Errors()[0].Error(), "untagged union values cannot be compared for equality") {
					t.Fatalf("unexpected errors: %v", validator.Errors())
				}
			} else if len(validator.Errors()) != 0 {
				t.Fatalf("unexpected errors: %v", validator.Errors())
			}
		})
	}
}

func TestTraitPointerEqualityIsRejectedExceptNil(t *testing.T) {
	for _, tc := range []struct {
		name, expression string
		reject           bool
	}{
		{"equal", "a == b", true}, {"not equal", "a != b", true},
		{"equal nil", "a == nil", false}, {"nil not equal", "nil != a", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "module main\nlet T = trait { let value(self): i32 }\nlet compare(a: *dyn T, b: *dyn T): bool = " + tc.expression + "\nlet main() {}\n"
			tokens, err := tokeniser.NewTokeniser(source, "trait_equality.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			root, err := parser.NewParser(tokens).Parse()
			if err != nil {
				t.Fatal(err)
			}
			analyser := NewAnalyser()
			analyser.AnalyseModule(root, "main", false)
			if len(analyser.Errors()) != 0 {
				t.Fatal(analyser.Errors())
			}
			attributor := analyser.NewAttributor()
			attributor.AttributeModule(root)
			if len(attributor.Errors()) != 0 {
				t.Fatal(attributor.Errors())
			}
			validator := analyser.NewValidator()
			validator.ValidateModule(root)
			if tc.reject {
				if len(validator.Errors()) != 1 || !strings.Contains(validator.Errors()[0].Error(), "dynamic trait pointers cannot be compared for equality except with nil") {
					t.Fatalf("unexpected errors: %v", validator.Errors())
				}
			} else if len(validator.Errors()) != 0 {
				t.Fatalf("unexpected errors: %v", validator.Errors())
			}
		})
	}
}
