package rdscorecommon

import "testing"

// TestParseNUMAZones covers the zone parsing the NUMA alignment check relies on. The CPU list
// parsing and subset comparison themselves come from k8s.io/utils/cpuset.
func TestParseNUMAZones(t *testing.T) {
	// Real topology from the customcnf pool: each zone owns two disjoint ranges because of
	// hyperthread sibling numbering, so alignment cannot be a contiguous-range test.
	output := `/sys/devices/system/node/node0/cpulist:0-127,256-383
/sys/devices/system/node/node1/cpulist:128-255,384-511
`

	zones, err := parseNUMAZones(output)
	if err != nil {
		t.Fatalf("parseNUMAZones returned %v", err)
	}

	if len(zones) != 2 {
		t.Fatalf("parseNUMAZones found %d zones, expected 2: %v", len(zones), zones)
	}

	node0, ok := zones["node0"]
	if !ok {
		t.Fatalf("parseNUMAZones did not key by zone name: %v", zones)
	}

	if expected := 256; node0.Size() != expected {
		t.Errorf("node0 has %d cpus, expected %d", node0.Size(), expected)
	}

	// A CPU from the high range must land in node0, not node1.
	if !node0.Contains(300) {
		t.Errorf("node0 should contain cpu 300, got %s", node0.String())
	}

	if zones["node1"].Contains(300) {
		t.Errorf("node1 should not contain cpu 300, got %s", zones["node1"].String())
	}
}

func TestParseNUMAZonesMalformed(t *testing.T) {
	// Blank lines and lines without a colon are skipped rather than failing the run.
	zones, err := parseNUMAZones("\nnot-a-zone-line\n\n")
	if err != nil {
		t.Fatalf("parseNUMAZones returned %v", err)
	}

	if len(zones) != 0 {
		t.Errorf("parseNUMAZones found %d zones in junk input, expected 0", len(zones))
	}

	// An unparseable cpu list is an error, not a silently empty zone.
	if _, err := parseNUMAZones("/sys/devices/system/node/node0/cpulist:0-x"); err == nil {
		t.Error("parseNUMAZones accepted an invalid cpu list, expected an error")
	}
}
