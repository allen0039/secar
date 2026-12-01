package web

import (
	"strings"
	"testing"
)

func TestConsoleAssetKeepsSecurityFixes(t *testing.T) {
	data, err := Files.ReadFile("console/app.js")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	for _, want := range []string{
		`/^\/covers\/[^/]+$/i`,
		"try {\n      payload = JSON.parse(raw);",
		"reportError(error);",
		"conditions: rule.conditions ? JSON.parse(JSON.stringify(rule.conditions)) : {}",
		"save_path: rule.save_path || \"\"",
		"const existing = state.editingPushRule?.conditions || {};",
		"save_path: state.editingPushRuleId ? (state.editingPushRule?.save_path || \"\") : \"\"",
	} {
		if !strings.Contains(source, want) {
			t.Fatalf("console asset lost expected security fix: %q", want)
		}
	}
	if strings.Contains(source, `.catch((error) => toast(`) {
		t.Fatal("a promise chain still surfaces raw errors without reportError")
	}
}
