package exitcode

import "testing"

func TestWorst(t *testing.T) {
	tests := []struct {
		in   []int
		want int
	}{
		{nil, OK},
		{[]int{OK, CheckFailed}, CheckFailed},
		{[]int{CheckFailed, Transport, OK}, Transport},
		{[]int{Transport, Internal}, Internal},
		{[]int{Internal, Usage}, Usage},
	}
	for _, tt := range tests {
		if got := Worst(tt.in...); got != tt.want {
			t.Errorf("Worst(%v) = %d, want %d", tt.in, got, tt.want)
		}
	}
}
