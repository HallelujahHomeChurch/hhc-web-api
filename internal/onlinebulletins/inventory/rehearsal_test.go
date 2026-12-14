package inventory

import (
	"slices"
	"strings"
	"testing"
)

func TestRehearsal(t *testing.T) {
	hash := strings.Repeat("a", 64)
	rows := []Row{{Number: 1751, Action: "migrate", SHA256: hash}, {Number: 1738, Action: "draft", SHA256: hash}, {Number: 1730, Action: "missing", SHA256: hash}}
	evidence := []Evidence{{Number: 1751, Checksum: hash, Version: 2, Traditional: 8, Simplified: 3, Checked: true}, {Number: 1738, Checksum: hash, Version: 1, Checked: true}, {Number: 1730, Checksum: hash, Checked: true, AbsenceVerified: true}}
	first, err := Rehearse(rows, evidence)
	if err != nil {
		t.Fatal(err)
	}
	if first[0].Action != "migrate" || first[1].Action != "hold" || first[2].Action != "missing" {
		t.Fatal(first)
	}
	slices.Reverse(evidence)
	second, err := Rehearse(rows, evidence)
	if err != nil || !slices.Equal(first, second) {
		t.Fatal("unstable retry")
	}
	evidence[2].Traditional++
	third, _ := Rehearse(rows, evidence)
	if third[0].Key == first[0].Key {
		t.Fatal("reused revision key")
	}
	evidence[0].AbsenceVerified = false
	evidence[2].Checksum = strings.Repeat("b", 64)
	held, _ := Rehearse(rows, evidence)
	if held[2].Action != "hold" || held[0].Action != "hold" {
		t.Fatal("source change or unknown absence")
	}
	if _, err = Rehearse(rows, append(evidence, evidence[0])); err == nil {
		t.Fatal("duplicate evidence")
	}
}
