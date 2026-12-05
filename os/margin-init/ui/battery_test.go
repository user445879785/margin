package ui

import "testing"

func TestVoltagePercent(t *testing.T) {
	for uv, want := range map[int]int{3400000: 0, 3460000: 1, 3800000: 50, 4150000: 100, 4300000: 100} {
		if got := VoltagePercent(uv); got != want {
			t.Errorf("%d µV: %d%%, want %d%%", uv, got, want)
		}
	}
}
