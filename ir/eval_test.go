package ir

import (
	"math/big"
	"strings"
	"testing"

	"github.com/marzeq/qk/types"
)

func TestEvaluatorRunsRegularIRCallsAndBranches(t *testing.T) {
	double := NewFunction("double", LinkageInternal, nil)
	double.Signature = FunctionSignature{ParamTypes: []types.Type{types.PrimitiveI32}, ReturnType: types.PrimitiveI32}
	doubleEntry := double.NewBlock("entry")
	double.Entry = doubleEntry.ID
	argumentSlot := double.NewSlot(types.PrimitiveI32, "value")
	double.AddParameter("value", types.PrimitiveI32, argumentSlot)
	incoming := double.NewValueOfType(types.PrimitiveI32)
	loaded := double.NewValueOfType(types.PrimitiveI32)
	result := double.NewValueOfType(types.PrimitiveI32)
	doubleEntry.Instr = []Instr{
		Alloca{Slot: argumentSlot}, Store{Slot: argumentSlot, Value: ValueOperand(incoming, types.PrimitiveI32)},
		Load{Dest: loaded, Slot: argumentSlot},
		Mul{Dest: result, Left: ValueOperand(loaded, types.PrimitiveI32), Right: IntConstOperand("2", types.PrimitiveI32)},
		Return{HasValue: true, Value: ValueOperand(result, types.PrimitiveI32)},
	}

	module := &Module{Functions: []*Function{double}}
	value, err := NewEvaluator(module).Run("double", EvalInteger(big.NewInt(21), types.PrimitiveI32))
	if err != nil {
		t.Fatal(err)
	}
	if value.Integer == nil || value.Integer.Int64() != 42 {
		t.Fatalf("got %#v", value)
	}
}

func TestEvaluatorAddressesGlobalsAndCallsFunctionPointers(t *testing.T) {
	valueType := types.PrimitiveI32
	pointerType := types.PointerType{Base: valueType, Mutable: true}
	answer := NewFunction("answer", LinkageInternal, nil)
	answer.Signature = FunctionSignature{ReturnType: valueType}
	answerBlock := answer.NewBlock("entry")
	answer.Entry = answerBlock.ID
	answerBlock.Instr = []Instr{Return{HasValue: true, Value: IntConstOperand("41", valueType)}}

	caller := NewFunction("caller", LinkageInternal, nil)
	caller.Signature = FunctionSignature{ReturnType: valueType}
	entry := caller.NewBlock("entry")
	caller.Entry = entry.ID
	globalPointer := caller.NewValueOfType(pointerType)
	current := caller.NewValueOfType(valueType)
	result := caller.NewValueOfType(valueType)
	functionType := types.PointerType{Base: types.FunctionType{ReturnType: valueType}}
	callee := FunctionConstOperand("answer", functionType)
	entry.Instr = []Instr{
		AddressOfGlobal{Dest: globalPointer, Name: "counter", Type: valueType},
		LoadPtr{Dest: current, Ptr: ValueOperand(globalPointer, pointerType)},
		Call{Dest: result, Callee: &callee, Signature: answer.Signature},
		StorePtr{Ptr: ValueOperand(globalPointer, pointerType), Value: ValueOperand(result, valueType)},
		Return{HasValue: true, Value: ValueOperand(current, valueType)},
	}
	evaluator := NewEvaluator(&Module{Functions: []*Function{answer, caller}, Globals: []Global{{Name: "counter", Type: valueType, Mutable: true, Value: IntConstOperand("1", valueType)}}})
	previous, err := evaluator.Run("caller")
	if err != nil || previous.Integer == nil || previous.Integer.Int64() != 1 {
		t.Fatalf("caller returned %#v, %v", previous, err)
	}
	if got := evaluator.Globals["counter"].Integer; got == nil || got.Int64() != 41 {
		t.Fatalf("counter = %v, want 41", got)
	}
}

func TestEvaluatorInitializesCStringGlobal(t *testing.T) {
	value := CStringConstOperand("Hi")
	evaluator := NewEvaluator(&Module{Globals: []Global{{Name: "title", Type: value.Type, Value: value}}})
	global, ok := evaluator.Globals["title"]
	if !ok || global.pointer == nil {
		t.Fatalf("C string global was not initialized: %#v", global)
	}
	storage, err := global.pointer.load()
	if err != nil {
		t.Fatal(err)
	}
	for index, want := range []int64{'H', 'i', 0} {
		if got := storage.Aggregate[index].Integer.Int64(); got != want {
			t.Fatalf("byte %d = %d, want %d", index, got, want)
		}
	}
}

func TestCompilerImplementationDispatchUsesDeclarationIdentity(t *testing.T) {
	evaluator := NewEvaluator()
	call := Call{
		Name:         "arbitrary_native_symbol__const_4",
		CompilerImpl: "core.types.StructBuilder.new",
		Signature:    FunctionSignature{ReturnType: types.PrimitiveU64},
	}
	value, handled, err := evaluator.compilerImplCall(call, nil, "test")
	if err != nil || !handled || value.builder == nil {
		t.Fatalf("declaration dispatch: value=%#v handled=%v err=%v", value, handled, err)
	}
	call.CompilerImpl = ""
	_, handled, err = evaluator.compilerImplCall(call, nil, "test")
	if err != nil || handled {
		t.Fatalf("native name dispatched without identity: handled=%v err=%v", handled, err)
	}
}

func TestEvaluatorWrapsTypedIntegerArithmetic(t *testing.T) {
	for _, test := range []struct {
		name, triple, left, right, want string
		typ                             types.Type
	}{
		{"unsigned byte", "x86_64-unknown-linux-gnu", "255", "1", "0", types.PrimitiveU8},
		{"signed byte", "x86_64-unknown-linux-gnu", "127", "1", "-128", types.PrimitiveI8},
		{"target usz", "wasm32-unknown-wasi", "4294967295", "1", "0", types.PrimitiveUsz},
	} {
		t.Run(test.name, func(t *testing.T) {
			function := NewFunction("wrap", LinkageInternal, nil)
			function.Signature = FunctionSignature{ReturnType: test.typ}
			entry := function.NewBlock("entry")
			function.Entry = entry.ID
			result := function.NewValueOfType(test.typ)
			entry.Instr = []Instr{
				Add{Dest: result, Left: IntConstOperand(test.left, test.typ), Right: IntConstOperand(test.right, test.typ)},
				Return{HasValue: true, Value: ValueOperand(result, test.typ)},
			}
			value, err := NewEvaluatorForTarget(test.triple, &Module{Functions: []*Function{function}}).Run("wrap")
			if err != nil {
				t.Fatal(err)
			}
			if value.Integer == nil || value.Integer.String() != test.want {
				t.Fatalf("got %#v, want %s", value, test.want)
			}
		})
	}
}

func TestEvaluatorRejectsOnlyExecutedUnavailableInstruction(t *testing.T) {
	function := NewFunction("choose", LinkageInternal, nil)
	function.Signature = FunctionSignature{ParamTypes: []types.Type{types.PrimitiveBool}, ReturnType: types.PrimitiveI32}
	entry := function.NewBlock("entry")
	good := function.NewBlock("good")
	bad := function.NewBlock("bad")
	function.Entry = entry.ID
	slot := function.NewSlot(types.PrimitiveBool, "condition")
	function.AddParameter("condition", types.PrimitiveBool, slot)
	incoming := function.NewValueOfType(types.PrimitiveBool)
	loaded := function.NewValueOfType(types.PrimitiveBool)
	entry.Instr = []Instr{Alloca{Slot: slot}, Store{Slot: slot, Value: ValueOperand(incoming, types.PrimitiveBool)}, Load{Dest: loaded, Slot: slot}, Branch{Cond: ValueOperand(loaded, types.PrimitiveBool), Then: good.ID, Else: bad.ID}}
	good.Instr = []Instr{Return{HasValue: true, Value: IntConstOperand("7", types.PrimitiveI32)}}
	bad.Instr = []Instr{InlineAsm{}}
	evaluator := NewEvaluator(&Module{Functions: []*Function{function}})
	value, err := evaluator.Run("choose", EvalBool(true))
	if err != nil || value.Integer.Int64() != 7 {
		t.Fatalf("selected valid path: value=%#v err=%v", value, err)
	}
	_, err = evaluator.Run("choose", EvalBool(false))
	if err == nil || !strings.Contains(err.Error(), "InlineAsm") {
		t.Fatalf("expected executed unsupported instruction, got %v", err)
	}
}

func TestEvaluatorReportsUnavailableExternalCallWhenExecuted(t *testing.T) {
	external := NewFunction("external", LinkageExternal, nil)
	external.Signature = FunctionSignature{ReturnType: types.PrimitiveI32}
	caller := NewFunction("caller", LinkageInternal, nil)
	caller.Signature = FunctionSignature{ReturnType: types.PrimitiveI32}
	entry := caller.NewBlock("entry")
	caller.Entry = entry.ID
	result := caller.NewValueOfType(types.PrimitiveI32)
	entry.Instr = []Instr{
		Call{Dest: result, Name: "external"},
		Return{HasValue: true, Value: ValueOperand(result, types.PrimitiveI32)},
	}
	_, err := NewEvaluator(&Module{Functions: []*Function{external, caller}}).Run("caller")
	if err == nil || !strings.Contains(err.Error(), "unavailable function") {
		t.Fatalf("expected unavailable external call error, got %v", err)
	}
}
