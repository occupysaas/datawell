package packages

import (
	"slices"
	"testing"
)

func TestTheBestFile(t *testing.T) {
	for _, order := range [][]string{ // from the worst to the best
		{"yarl-1.25.1-py3-none-any.whl", "yarl-1.25.1-cp313-cp313-manylinux2014_x86_64.manylinux_2_17_x86_64.whl"},
		{"x-1-cp39-abi3-manylinux_2_34_x86_64.whl", "x-1-cp311-abi3-manylinux2014_x86_64.manylinux_2_17_x86_64.whl", "x-1-cp311-abi3-manylinux_2_28_x86_64.whl", "x-1-cp313-cp313-manylinux1_x86_64.whl"},
		{"x-1-py3-none-any.whl", "x-1-1-py3-none-any.whl", "x-1-12a-py3-none-any.whl", "x-1-py3-none-manylinux_2_17_x86_64.whl"},
		{"odd", "x-1-py3-none-any.whl"},
	} {
		var all []wheel
		for _, name := range order {
			all = append(all, wheel{URL: "https://example.com/a/" + name})
		}
		for range 2 {
			if best := slices.MaxFunc(all, compareWheels); best.URL != "https://example.com/a/"+order[len(order)-1] {
				t.Errorf("%s was picked from %v", best.URL, order)
			}
			slices.Reverse(all)
		}
	}
}
