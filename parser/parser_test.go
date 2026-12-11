package parser

import (
	"testing"

	"github.com/marzeq/qk/tokeniser"
)

func TestSyntaxErrorAtEOFDoesNotPanic(t *testing.T) {
	for _, source := range []string{
		"let main() {\n  if true {",
		"let main() {\n  let value = if true { 1 } else { 2",
	} {
		t.Run(source, func(t *testing.T) {
			tokens, err := tokeniser.NewTokeniser(source, "test.qk").Tokenise()
			if err != nil {
				t.Fatal(err)
			}
			_, err = NewParser(tokens).Parse()
			if err == nil {
				t.Fatal("expected a syntax error")
			}
		})
	}
}

func parseTestRoot(t *testing.T, source string) *RootNode {
	t.Helper()
	tokens, err := tokeniser.NewTokeniser(source, "test.qk").Tokenise()
	if err != nil {
		t.Fatal(err)
	}
	root, err := NewParser(tokens).Parse()
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestComptimeTypeParametersAndOwnerCaptures(t *testing.T) {
	root := parseTestRoot(t, `
let Box($T: type) = struct {
  value: T,
  let get(self): T = self.value
  let keep(self, $U: type, value: U): U = value
}
let Size($T: type) = sizeof(T)
let identity($T: type, value: T): T = value
let make_box($T: type, value: T): Box(T) = Box(T).{ value=value }
let ([]$T: Eq).contains(self, value: T): bool = self[0] == value
`)
	if len(root.Body) != 5 {
		t.Fatalf("got %d declarations", len(root.Body))
	}
	box := root.Body[0].(*TypeAliasNode)
	if len(box.ParameterizedParameters) != 1 || box.ParameterizedParameters[0].Name != "T" {
		t.Fatalf("unexpected type constructor parameters: %#v", box.ParameterizedParameters)
	}
	size := root.Body[1].(*FunctionDefNode)
	if len(size.ParameterizedParameters) != 1 || len(size.Args) != 0 {
		t.Fatalf("unexpected type-level function: %#v", size)
	}
	identity := root.Body[2].(*FunctionDefNode)
	if len(identity.ParameterizedParameters) != 1 || len(identity.Args) != 1 {
		t.Fatalf("unexpected function parameters: %#v, args=%d", identity.ParameterizedParameters, len(identity.Args))
	}
	methods := box.Type.(*StructTypeNode).Methods
	if len(methods) != 2 || methods[0].MethodOwnerType == nil || methods[1].MethodOwnerType == nil {
		t.Fatalf("unexpected lexical methods: %#v", methods)
	}
	constrained := root.Body[4].(*FunctionDefNode)
	if len(constrained.ParameterizedParameters) != 1 || constrained.ParameterizedParameters[0].Constraint == nil {
		t.Fatalf("missing captured constraint: %#v", constrained.ParameterizedParameters)
	}
}

func TestDirectTypeConstructors(t *testing.T) {
	root := parseTestRoot(t, `
let Pair = struct { left: i32, right: i32 }
let Choice = enum { First, Second }
let Byte = u8
let UserId = distinct(u64)
let Box(T: type): type = struct { value: T }
`)
	if _, ok := root.Body[0].(*TypeAliasNode); !ok {
		t.Fatalf("direct struct constructor parsed as %T", root.Body[0])
	}
	if _, ok := root.Body[1].(*TypeAliasNode); !ok {
		t.Fatalf("direct enum constructor parsed as %T", root.Body[1])
	}
	if alias, ok := root.Body[2].(*TypeAliasNode); !ok || !alias.Transparent {
		t.Fatalf("primitive alias parsed as %#v", root.Body[2])
	}
	if alias, ok := root.Body[3].(*TypeAliasNode); !ok || alias.Transparent {
		t.Fatalf("distinct constructor parsed as %#v", root.Body[3])
	}
	function, ok := root.Body[4].(*FunctionDefNode)
	if !ok {
		t.Fatalf("type factory parsed as %T", root.Body[4])
	}
	if _, ok := function.Body.(*TypeValueExprNode); !ok {
		t.Fatalf("type factory result parsed as %T", function.Body)
	}
}

func TestLegacyTypeConstructorPrefixIsRejected(t *testing.T) {
	for _, source := range []string{
		"let Record = type struct { value: i32 }",
		"let Byte = type alias u8",
	} {
		tokens, err := tokeniser.NewTokeniser(source, "test.qk").Tokenise()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := NewParser(tokens).Parse(); err == nil {
			t.Fatalf("accepted legacy constructor %q", source)
		}
	}
}

func TestParenthesizedParameterizedNominalMethodOwnerRejected(t *testing.T) {
	tokens, err := tokeniser.NewTokeniser("let (Box($T)).get(self): T = self.value", "test.qk").Tokenise()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewParser(tokens).Parse(); err == nil {
		t.Fatal("accepted an external method on a parameterized nominal type")
	}
}

func TestNamedMethodOwnerRequiresLexicalDeclaration(t *testing.T) {
	for _, source := range []string{
		"let Counter.get(self): i32 = 1",
		"let Box($).get(self): i32 = 1",
	} {
		tokens, err := tokeniser.NewTokeniser(source, "test.qk").Tokenise()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := NewParser(tokens).Parse(); err == nil {
			t.Fatalf("accepted external named method %q", source)
		}
	}
}

func TestBareTypeParameterParsesAsFunction(t *testing.T) {
	tokens, err := tokeniser.NewTokeniser("let Box(T: type): type = struct { value: T }", "test.qk").Tokenise()
	if err != nil {
		t.Fatal(err)
	}
	root, err := NewParser(tokens).Parse()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := root.Body[0].(*FunctionDefNode); !ok {
		t.Fatalf("bare type parameter parsed as %T", root.Body[0])
	}
}

func TestCompileTimeExpressionPrefix(t *testing.T) {
	root := parseTestRoot(t, `let x = $(3 + 4)
let y = 1 + $double(2)
let mut z = $5
`)
	first := root.Body[0].(*DeclarationNode)
	if !first.Comptime {
		t.Fatal("immutable binding with a compile-time initializer should be compile-time")
	}
	if _, ok := first.Value.(*CompileTimeExpressionNode); !ok {
		t.Fatalf("unexpected initializer: %T", first.Value)
	}
	second := root.Body[1].(*DeclarationNode)
	if second.Comptime {
		t.Fatal("a nested compile-time expression should not change the containing binding")
	}
	if _, ok := second.Value.(*BinaryOpNode).Operand2.(*CompileTimeExpressionNode); !ok {
		t.Fatalf("unexpected nested operand: %T", second.Value.(*BinaryOpNode).Operand2)
	}
	if root.Body[2].(*DeclarationNode).Comptime {
		t.Fatal("mutable binding should keep runtime storage")
	}
	tokens, err := tokeniser.NewTokeniser("let $old = 1", "test.qk").Tokenise()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewParser(tokens).Parse(); err == nil {
		t.Fatal("expected old binding prefix to be rejected")
	}
}
