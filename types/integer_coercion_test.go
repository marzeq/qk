package types

import "testing"

func TestIntegerCoercionForTarget(t *testing.T) {
	for _, tc := range []struct {
		from, to PrimitiveType
		bits     int
		want     bool
	}{
		{PrimitiveIsz, PrimitiveI8, 64, false}, {PrimitiveI32, PrimitiveUsz, 64, false},
		{PrimitiveIsz, PrimitiveI32, 32, true}, {PrimitiveIsz, PrimitiveI32, 64, false},
		{PrimitiveI64, PrimitiveIsz, 32, false}, {PrimitiveI64, PrimitiveIsz, 64, true},
		{PrimitiveU64, PrimitiveUsz, 32, false}, {PrimitiveU64, PrimitiveUsz, 64, true},
		{PrimitiveUsz, PrimitiveU32, 32, true}, {PrimitiveUsz, PrimitiveU32, 64, false},
		{PrimitiveU32, PrimitiveIsz, 32, false}, {PrimitiveU32, PrimitiveIsz, 64, true},
		{PrimitiveI8, PrimitiveF32, 64, true}, {PrimitiveI32, PrimitiveF32, 64, false}, {PrimitiveI32, PrimitiveF64, 64, true}, {PrimitiveIsz, PrimitiveF64, 32, true}, {PrimitiveIsz, PrimitiveF64, 64, false},
		{PrimitiveI8, PrimitiveU64, 64, false}, {PrimitiveU8, PrimitiveI16, 32, true},
	} {
		if got := CanCoerceForTarget(tc.from, tc.to, tc.bits); got != tc.want {
			t.Errorf("%s -> %s on %d-bit target: got %v, want %v", tc.from, tc.to, tc.bits, got, tc.want)
		}
	}
}

func TestIntegerPromotionFindsCommonType(t *testing.T) {
	for _, tc := range []struct {
		a, b PrimitiveType
		bits int
		want Type
	}{
		{PrimitiveI8, PrimitiveU8, 32, PrimitiveI16},
		{PrimitiveI16, PrimitiveU16, 32, PrimitiveI32},
		{PrimitiveI32, PrimitiveU32, 32, PrimitiveI64},
		{PrimitiveIsz, PrimitiveU32, 32, PrimitiveI64},
		{PrimitiveIsz, PrimitiveU32, 64, PrimitiveIsz},
		{PrimitiveUsz, PrimitiveI32, 32, PrimitiveI64},
		{PrimitiveUsz, PrimitiveI32, 64, ErrorType{}},
		{PrimitiveI64, PrimitiveU64, 64, ErrorType{}},
		{PrimitiveIsz, PrimitiveI32, 32, PrimitiveIsz},
		{PrimitiveUsz, PrimitiveU64, 64, PrimitiveUsz},
	} {
		for _, operands := range [][2]PrimitiveType{{tc.a, tc.b}, {tc.b, tc.a}} {
			got := PromoteNumericForTarget(operands[0], operands[1], tc.bits)
			if !got.Equals(tc.want) {
				t.Errorf("%s + %s on %d-bit target: got %v, want %v", operands[0], operands[1], tc.bits, got, tc.want)
			}
		}
	}
}

func TestIntegerFloatPromotionFindsCommonType(t *testing.T) {
	for _, tc := range []struct {
		integer, floating PrimitiveType
		bits              int
		want              Type
	}{
		{PrimitiveI16, PrimitiveF32, 32, PrimitiveF32},
		{PrimitiveU16, PrimitiveF32, 64, PrimitiveF32},
		{PrimitiveI32, PrimitiveF32, 64, PrimitiveF64},
		{PrimitiveU32, PrimitiveF32, 64, PrimitiveF64},
		{PrimitiveI32, PrimitiveF64, 32, PrimitiveF64},
		{PrimitiveIsz, PrimitiveF32, 32, PrimitiveF64},
		{PrimitiveIsz, PrimitiveF32, 64, ErrorType{}},
		{PrimitiveUsz, PrimitiveF64, 32, PrimitiveF64},
		{PrimitiveUsz, PrimitiveF64, 64, ErrorType{}},
		{PrimitiveI64, PrimitiveF32, 64, ErrorType{}},
		{PrimitiveU64, PrimitiveF64, 64, ErrorType{}},
	} {
		for _, operands := range [][2]PrimitiveType{{tc.integer, tc.floating}, {tc.floating, tc.integer}} {
			got := PromoteNumericForTarget(operands[0], operands[1], tc.bits)
			if !got.Equals(tc.want) {
				t.Errorf("%s and %s on %d-bit target: got %v, want %v", operands[0], operands[1], tc.bits, got, tc.want)
			}
		}
	}
}
