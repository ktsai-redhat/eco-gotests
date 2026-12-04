package rdscorecommon

import "testing"

// TestParseCPUListForAlignment pins the parseCPUList behaviour the NUMA alignment check relies
// on: sysfs cpulists arrive with a trailing newline and mix ranges with single CPUs.
func TestParseCPUListForAlignment(t *testing.T) {
	cpus, err := parseCPUList("0-2,8,12-13")
	if err != nil {
		t.Fatalf("parseCPUList returned %v", err)
	}

	if expected := 6; len(cpus) != expected {
		t.Errorf("parseCPUList expanded to %v, expected %d cpus", cpus, expected)
	}

	if _, err := parseCPUList("4-5"); err != nil {
		t.Errorf("parseCPUList on a plain range returned %v", err)
	}
}

func TestIsCPUSubset(t *testing.T) {
	zone := []int{0, 1, 2, 3}

	for _, testCase := range []struct {
		name     string
		subset   []int
		expected bool
	}{
		{name: "aligned", subset: []int{1, 2}, expected: true},
		{name: "exact match", subset: []int{0, 1, 2, 3}, expected: true},
		{name: "spans zones", subset: []int{3, 4}, expected: false},
		{name: "wholly outside", subset: []int{8}, expected: false},
		{name: "empty is not aligned", subset: []int{}, expected: false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if got := isCPUSubset(testCase.subset, zone); got != testCase.expected {
				t.Errorf("isCPUSubset(%v, %v) = %t, expected %t",
					testCase.subset, zone, got, testCase.expected)
			}
		})
	}
}

func TestFormatCPUSet(t *testing.T) {
	// Sorted numerically, not lexically: 2 must come before 10.
	input := []int{10, 2, 1}

	if got, expected := formatCPUSet(input), "1,2,10"; got != expected {
		t.Errorf("formatCPUSet() = %q, expected %q", got, expected)
	}

	// The caller's slice must not be reordered, it is reused for the alignment comparison.
	if input[0] != 10 {
		t.Errorf("formatCPUSet() mutated its argument: %v", input)
	}

	if got := formatCPUSet(nil); got != "" {
		t.Errorf("formatCPUSet(nil) = %q, expected %q", got, "")
	}
}
