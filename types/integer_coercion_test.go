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
