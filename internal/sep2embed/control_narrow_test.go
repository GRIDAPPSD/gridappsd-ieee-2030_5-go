package sep2embed

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/GRIDAPPSD/ieee-2030_5-core-go/pkg/sep2"
)

// TestNarrowRandomizeDuration drives the int32 to OneHourRange conversion
// directly, so a caller that skips ApplyControlDelta's own check still cannot
// wrap a value into the wire type.
func TestNarrowRandomizeDuration(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		in      int32
		want    sep2.OneHourRange
		wantErr bool
	}{
		{"zero", 0, 0, false},
		{"upper bound", 3600, 3600, false},
		{"lower bound", -3600, -3600, false},
		{"one past upper", 3601, 0, true},
		{"one past lower", -3601, 0, true},
		{"wraps to a valid int16 if narrowed", 65536 + 5, 0, true},
		{"max int16 is outside the bound", math.MaxInt16, 0, true},
		{"max int32", math.MaxInt32, 0, true},
		{"min int32", math.MinInt32, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := narrowRandomizeDuration(tc.in)
			if tc.wantErr {
				if !errors.Is(err, ErrDERControlRandomizeDurationOutOfRange) {
					t.Fatalf("narrowRandomizeDuration(%d) = %d, %v; want ErrDERControlRandomizeDurationOutOfRange", tc.in, got, err)
				}
				if got != 0 {
					t.Errorf("narrowRandomizeDuration(%d) returned %d alongside an error, want 0", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("narrowRandomizeDuration(%d) error = %v, want nil", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("narrowRandomizeDuration(%d) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

// TestCheckRandomizeDuration pins the shared check on its own, so removing the
// range test from it fails here and not only through a caller.
func TestCheckRandomizeDuration(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		in      int32
		wantErr bool
	}{
		{0, false},
		{3600, false},
		{-3600, false},
		{3601, true},
		{-3601, true},
		{math.MaxInt32, true},
		{math.MinInt32, true},
	} {
		err := checkRandomizeDuration(tc.in)
		if got := errors.Is(err, ErrDERControlRandomizeDurationOutOfRange); got != tc.wantErr {
			t.Errorf("checkRandomizeDuration(%d) = %v, want out-of-range=%t", tc.in, err, tc.wantErr)
		}
		if tc.wantErr && err != nil && !strings.Contains(err.Error(), "bound is -3600 to 3600 seconds") {
			t.Errorf("checkRandomizeDuration(%d) message %q lacks the bound", tc.in, err)
		}
	}
}
