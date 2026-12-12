package main

import "testing"

// TestParseAudience verifies all supported CLI audience combinations.
func TestParseAudience(t *testing.T) {
	tests := []struct {
		input           string
		sendToEmployees bool
		sendToManagers  bool
		wantError       bool
	}{
		{input: "all", sendToEmployees: true, sendToManagers: true},
		{input: " managers ", sendToManagers: true},
		{input: "employees", sendToEmployees: true},
		{input: "unknown", wantError: true},
	}

	for _, tt := range tests {
		employees, managers, err := parseAudience(tt.input)
		if (err != nil) != tt.wantError {
			t.Fatalf("parseAudience(%q) error = %v, wantError=%v", tt.input, err, tt.wantError)
		}
		if employees != tt.sendToEmployees || managers != tt.sendToManagers {
			t.Fatalf("parseAudience(%q) = employees:%v managers:%v", tt.input, employees, managers)
		}
	}
}
