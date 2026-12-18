package types

import "testing"

func TestPointerCoercion(t *testing.T) {
	ptr := func(base Type, mutable bool) PointerType { return PointerType{Base: base, Mutable: mutable} }
	for _, tc := range []struct {
		name     string
		from, to PointerType
		want     bool
	}{
		{"same", ptr(PrimitiveI8, true), ptr(PrimitiveI8, true), true},
		{"drop mutability", ptr(PrimitiveI8, true), ptr(PrimitiveI8, false), true},
		{"add mutability", ptr(PrimitiveI8, false), ptr(PrimitiveI8, true), false},
		{"different pointees", ptr(PrimitiveI8, true), ptr(PrimitiveI64, true), false},
		{"erase type", ptr(PrimitiveI8, true), ptr(PrimitiveVoid, true), true},
		{"recover type", ptr(PrimitiveVoid, true), ptr(PrimitiveI8, true), false},
		{"erase and add mutability", ptr(PrimitiveI8, false), ptr(PrimitiveVoid, true), false},
		{"nested pointer mutability", ptr(ptr(PrimitiveI8, true), true), ptr(ptr(PrimitiveI8, false), true), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.from.CanCoerceTo(tc.to); got != tc.want {
				t.Errorf("CanCoerceTo = %v, want %v", got, tc.want)
			}
			for _, bits := range []int{32, 64} {
				if got := CanCoerceForTarget(tc.from, tc.to, bits); got != tc.want {
					t.Errorf("CanCoerceForTarget(%d) = %v, want %v", bits, got, tc.want)
				}
			}
		})
	}
}
