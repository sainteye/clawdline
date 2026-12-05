package receipt

import "testing"

func TestIsNilHandlesUntypedAndTypedNilPointers(t *testing.T) {
	var untyped any
	if !IsNil(untyped) {
		t.Fatal("IsNil(nil) = false, want true")
	}
	var typedNil *struct{}
	if !IsNil(typedNil) {
		t.Fatal("IsNil(typed nil pointer) = false, want true")
	}
	nonNil := &struct{}{}
	if IsNil(nonNil) {
		t.Fatal("IsNil(non-nil pointer) = true, want false")
	}
	if IsNil(42) {
		t.Fatal("IsNil(int) = true, want false")
	}
}
