package engine

import "testing"

func TestRegisterBounds(t *testing.T) {
	for _, tc := range []struct {
		index, width, size int
		want               bool
	}{
		{0, 0, 0, true},
		{0, 1, 0, false},
		{1, 0, 1, true},
		{1, 1, 1, false},
		{2, 1, 3, true},
		{2, 2, 3, false},
		{-1, 0, 3, false},
		{0, -1, 3, false},
	} {
		if got := validRegisterRange(tc.index, tc.width, tc.size); got != tc.want {
			t.Errorf("validRegisterRange(%d, %d, %d) = %t, want %t", tc.index, tc.width, tc.size, got, tc.want)
		}
	}
	if !validRegisterSet(3, 0, 2) || validRegisterSet(3, 0, 3) {
		t.Fatal("validRegisterSet boundary mismatch")
	}
}
