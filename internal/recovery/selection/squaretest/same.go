package squaretest

import (
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Same is selection.Select of in, and wants it to be the same as the one here in every field.
func Same(t testing.TB, in selection.Input) selection.Decision {
	t.Helper()
	got, want := selection.Select(in), Select(in)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Select gives %d slots and %v,\nand slot by slot it is %d slots and %v", len(got.Cut), got.Blocks, len(want.Cut), want.Blocks)
	}
	return got
}
