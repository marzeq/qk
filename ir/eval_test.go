package ir

import (
	"math"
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

func TestEvaluatorAllocaArray(t *testing.T) {
	pointerType := types.PointerType{Base: types.PrimitiveI32}
	function := NewFunction("allocate", LinkageInternal, nil)
	function.Signature = FunctionSignature{ReturnType: pointerType}
	entry := function.NewBlock("entry")
	function.Entry = entry.ID
	result := function.NewValueOfType(pointerType)
	entry.Instr = []Instr{
		AllocaArray{Dest: result, Element: types.PrimitiveI32, Count: IntConstOperand("2", types.PrimitiveUsz)},
		Return{HasValue: true, Value: ValueOperand(result, pointerType)},
	}
	evaluator := NewEvaluator(&Module{Functions: []*Function{function}})
	first, err := evaluator.Run("allocate")
	if err != nil || first.pointer == nil || len(first.pointer.root.Aggregate) != 2 {
		t.Fatalf("first allocation = %#v, %v", first, err)
	}
	second, err := evaluator.Run("allocate")
	if err != nil || second.pointer == nil || first.pointer.root == second.pointer.root {
		t.Fatalf("allocations do not have independent storage: %#v, %v", second, err)
	}
	firstElement := *first.pointer
	firstElement.path = []evalPath{{index: 0, typ: types.PrimitiveI32}}
	if err := firstElement.store(EvalInteger(big.NewInt(4), types.PrimitiveI32)); err != nil {
		t.Fatal(err)
	}
	if got := second.pointer.root.Aggregate[0].Integer; got == nil || got.Sign() != 0 {
		t.Fatal("writing one allocation changed another")
	}
}

func TestEvaluatorAllocaArrayRejectsInvalidCount(t *testing.T) {
	for _, count := range []string{"-1", "9223372036854775807"} {
		t.Run(count, func(t *testing.T) {
			pointerType := types.PointerType{Base: types.PrimitiveI32}
			function := NewFunction("allocate", LinkageInternal, nil)
			function.Signature = FunctionSignature{ReturnType: pointerType}
			entry := function.NewBlock("entry")
			function.Entry = entry.ID
			result := function.NewValueOfType(pointerType)
			entry.Instr = []Instr{
				AllocaArray{Dest: result, Element: types.PrimitiveI32, Count: IntConstOperand(count, types.PrimitiveI64)},
				Return{HasValue: true, Value: ValueOperand(result, pointerType)},
			}
			_, err := NewEvaluator(&Module{Functions: []*Function{function}}).Run("allocate")
			if err == nil || !strings.Contains(err.Error(), "compile-time allocation") {
				t.Fatalf("expected allocation diagnostic, got %v", err)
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

func TestEvaluatorFloatingRemainder(t *testing.T) {
	for _, typ := range []types.PrimitiveType{types.PrimitiveF32, types.PrimitiveF64} {
		t.Run(typ.String(), func(t *testing.T) {
			fn := NewFunction("remainder", LinkageInternal, nil)
			fn.Signature = FunctionSignature{ParamTypes: []types.Type{typ, typ}, ReturnType: typ}
			entry := fn.NewBlock("entry")
			fn.Entry = entry.ID
			leftSlot, rightSlot := fn.NewSlot(typ, "left"), fn.NewSlot(typ, "right")
			fn.AddParameter("left", typ, leftSlot)
			fn.AddParameter("right", typ, rightSlot)
			leftArg, rightArg := fn.NewValueOfType(typ), fn.NewValueOfType(typ)
			left, right, result := fn.NewValueOfType(typ), fn.NewValueOfType(typ), fn.NewValueOfType(typ)
			entry.Instr = []Instr{
				Alloca{Slot: leftSlot}, Alloca{Slot: rightSlot},
				Store{Slot: leftSlot, Value: ValueOperand(leftArg, typ)}, Store{Slot: rightSlot, Value: ValueOperand(rightArg, typ)},
				Load{Dest: left, Slot: leftSlot}, Load{Dest: right, Slot: rightSlot},
				Mod{Dest: result, Left: ValueOperand(left, typ), Right: ValueOperand(right, typ)},
				Return{HasValue: true, Value: ValueOperand(result, typ)},
			}
			e := NewEvaluator(&Module{Functions: []*Function{fn}})
			for _, tc := range []struct{ a, b, want float64 }{
				{5.5, 2, 1.5}, {-5.5, 2, -1.5}, {5.5, -2, 1.5},
				{-4, 2, math.Copysign(0, -1)}, {1, 0, math.NaN()},
				{math.Inf(1), 2, math.NaN()}, {3, math.Inf(1), 3},
			} {
				got, err := e.Run("remainder", EvalFloat(tc.a, typ), EvalFloat(tc.b, typ))
				if err != nil || got.Float == nil {
					t.Fatalf("%v %% %v: got %v, %v", tc.a, tc.b, got, err)
				}
				if math.IsNaN(tc.want) {
					if !math.IsNaN(*got.Float) {
						t.Errorf("%v %% %v = %v, want NaN", tc.a, tc.b, *got.Float)
					}
					continue
				}
				if *got.Float != tc.want || math.Signbit(*got.Float) != math.Signbit(tc.want) {
					t.Errorf("%v %% %v = %v, want %v", tc.a, tc.b, *got.Float, tc.want)
				}
			}
		})
	}
}

func TestEvaluatorFloatIntegerCastRange(t *testing.T) {
	for _, tc := range []struct {
		name, triple string
		target       types.Type
		value        float64
		valid        bool
		want         int64
	}{
		{"signed fractional minimum", "i386-linux", types.PrimitiveI8, -128.75, true, -128},
		{"unsigned negative fraction", "i386-linux", types.PrimitiveU8, -0.75, true, 0},
		{"unsigned negative", "i386-linux", types.PrimitiveU8, -1, false, 0},
		{"signed overflow", "i386-linux", types.PrimitiveI32, 4294967296, false, 0},
		{"pointer 32", "i386-linux", types.PrimitiveIsz, 2147483648, false, 0},
		{"pointer 64", "x86_64-linux", types.PrimitiveIsz, 2147483648, true, 2147483648},
		{"nan", "x86_64-linux", types.PrimitiveI32, math.NaN(), false, 0},
		{"infinity", "x86_64-linux", types.PrimitiveI32, math.Inf(1), false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fn := NewFunction("cast", LinkageInternal, nil)
			fn.Signature = FunctionSignature{ParamTypes: []types.Type{types.PrimitiveF64}, ReturnType: tc.target}
			entry := fn.NewBlock("entry")
			fn.Entry = entry.ID
			slot := fn.NewSlot(types.PrimitiveF64, "value")
			fn.AddParameter("value", types.PrimitiveF64, slot)
			arg, value, result := fn.NewValueOfType(types.PrimitiveF64), fn.NewValueOfType(types.PrimitiveF64), fn.NewValueOfType(tc.target)
			entry.Instr = []Instr{Alloca{Slot: slot}, Store{Slot: slot, Value: ValueOperand(arg, types.PrimitiveF64)}, Load{Dest: value, Slot: slot}, Cast{Dest: result, From: ValueOperand(value, types.PrimitiveF64), To: tc.target}, Return{HasValue: true, Value: ValueOperand(result, tc.target)}}
			got, err := NewEvaluatorForTarget(tc.triple, &Module{Functions: []*Function{fn}}).Run("cast", EvalFloat(tc.value, types.PrimitiveF64))
			if !tc.valid {
				if err == nil {
					t.Fatalf("got %v, want range error", got)
				}
				return
			}
			if err != nil || got.Integer == nil || got.Integer.Int64() != tc.want {
				t.Fatalf("got %v, %v; want %d", got, err, tc.want)
			}
		})
	}
}

func TestEvaluatorIntegerToFloatRounding(t *testing.T) {
	for _, tc := range []struct {
		name, integer string
		from, to      types.PrimitiveType
		want          float64
	}{
		{"u64 above midpoint", "9223372586610589697", types.PrimitiveU64, types.PrimitiveF32, float64(float32(uint64(9223372586610589697)))},
		{"u64 midpoint", "9223372586610589696", types.PrimitiveU64, types.PrimitiveF32, float64(float32(uint64(9223372586610589696)))},
		{"i64 negative", "-4611686293305294849", types.PrimitiveI64, types.PrimitiveF32, float64(float32(int64(-4611686293305294849)))},
		{"f64", "9223372586610589697", types.PrimitiveU64, types.PrimitiveF64, float64(uint64(9223372586610589697))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fn := NewFunction("cast", LinkageInternal, nil)
			fn.Signature = FunctionSignature{ParamTypes: []types.Type{tc.from}, ReturnType: tc.to}
			entry := fn.NewBlock("entry")
			fn.Entry = entry.ID
			slot := fn.NewSlot(tc.from, "value")
			fn.AddParameter("value", tc.from, slot)
			arg, value, result := fn.NewValueOfType(tc.from), fn.NewValueOfType(tc.from), fn.NewValueOfType(tc.to)
			entry.Instr = []Instr{Alloca{Slot: slot}, Store{Slot: slot, Value: ValueOperand(arg, tc.from)}, Load{Dest: value, Slot: slot}, Cast{Dest: result, From: ValueOperand(value, tc.from), To: tc.to}, Return{HasValue: true, Value: ValueOperand(result, tc.to)}}
			integer, ok := new(big.Int).SetString(tc.integer, 10)
			if !ok {
				t.Fatal("invalid integer")
			}
			got, err := NewEvaluator(&Module{Functions: []*Function{fn}}).Run("cast", EvalInteger(integer, tc.from))
			if err != nil || got.Float == nil || *got.Float != tc.want {
				t.Fatalf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestShiftCountUsesTargetWidth(t *testing.T) {
	for _, tc := range []struct {
		triple string
		typ    types.Type
		count  string
		valid  bool
	}{
		{"i386-linux", types.PrimitiveIsz, "31", true},
		{"i386-linux", types.PrimitiveIsz, "32", false},
		{"x86_64-linux", types.PrimitiveIsz, "32", true},
		{"x86_64-linux", types.PrimitiveUsz, "64", false},
		{"x86_64-linux", types.PrimitiveU8, "-1", false},
		{"x86_64-linux", types.PrimitiveU8, "18446744073709551615", false},
	} {
		count, ok := new(big.Int).SetString(tc.count, 10)
		if !ok {
			t.Fatal(tc.count)
		}
		err := NewEvaluatorForTarget(tc.triple).checkShiftCount(count, tc.typ)
		if (err == nil) != tc.valid {
			t.Errorf("%s %v shift %s: %v", tc.triple, tc.typ, tc.count, err)
		}
	}
}
