package mcp

import (
	"strings"
	"testing"
)

func TestToolDefinitions(t *testing.T) {
	if len(Tools) != 6 {
		t.Fatalf("expected 6 tools, got %d", len(Tools))
	}
	names := make(map[string]bool)
	for _, tool := range Tools {
		names[tool.Name] = true
	}
	expected := []string{
		"get_active_tab",
		"find_tabs_by_title",
		"focus_tab",
		"modcdp_eval",
		"eval_in_tab",
		"capture_active_tab_screenshot",
	}
	for _, exp := range expected {
		if !names[exp] {
			t.Errorf("missing expected tool: %s", exp)
		}
	}
}

func TestBuildCommandForTool(t *testing.T) {
	// 1. get_active_tab
	cmd, err := BuildCommandForTool("get_active_tab", map[string]interface{}{"browser": "main"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Browser != "main" || cmd.Method != "Mod.getActiveTab" || cmd.FallbackExpression == "" {
		t.Errorf("invalid get_active_tab cmd: %+v", cmd)
	}

	// 2. find_tabs_by_title
	cmd, err = BuildCommandForTool("find_tabs_by_title", map[string]interface{}{"title_pattern": "GitHub"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Method != "Mod.evaluate" || !strings.Contains(cmd.Params["expression"].(string), "GitHub") {
		t.Errorf("invalid find_tabs_by_title cmd: %+v", cmd)
	}

	// 3. focus_tab
	cmd, err = BuildCommandForTool("focus_tab", map[string]interface{}{"tab_id": 42})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(cmd.Params["expression"].(string), "chrome.tabs.get(42)") {
		t.Errorf("invalid focus_tab cmd: %+v", cmd)
	}

	// 4. modcdp_eval
	cmd, err = BuildCommandForTool("modcdp_eval", map[string]interface{}{"expression": "chrome.runtime.id"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Params["expression"] != "chrome.runtime.id" {
		t.Errorf("invalid modcdp_eval cmd: %+v", cmd)
	}

	// 5. eval_in_tab
	cmd, err = BuildCommandForTool("eval_in_tab", map[string]interface{}{"tab_id": 10, "expression": "document.title"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(cmd.Params["expression"].(string), "tabId: 10") {
		t.Errorf("invalid eval_in_tab cmd: %+v", cmd)
	}

	// 6. capture_active_tab_screenshot (without tab_id)
	cmd, err = BuildCommandForTool("capture_active_tab_screenshot", map[string]interface{}{"format": "png"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(cmd.Params["expression"].(string), "captureVisibleTab(null") {
		t.Errorf("invalid capture_active_tab_screenshot cmd: %+v", cmd)
	}

	// 6b. capture_active_tab_screenshot (with tab_id)
	cmd, err = BuildCommandForTool("capture_active_tab_screenshot", map[string]interface{}{"tab_id": 20, "format": "jpeg"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(cmd.Params["expression"].(string), "chrome.tabs.update(20") {
		t.Errorf("invalid capture_active_tab_screenshot with tab_id cmd: %+v", cmd)
	}

	// Unsupported tool
	_, err = BuildCommandForTool("invalid_tool", nil)
	if err == nil {
		t.Errorf("expected error for invalid_tool")
	}

	// Missing title_pattern
	_, err = BuildCommandForTool("find_tabs_by_title", map[string]interface{}{})
	if err == nil {
		t.Errorf("expected error for missing title_pattern")
	}

	// Missing tab_id
	_, err = BuildCommandForTool("focus_tab", map[string]interface{}{})
	if err == nil {
		t.Errorf("expected error for missing tab_id")
	}

	// Missing expression
	_, err = BuildCommandForTool("modcdp_eval", map[string]interface{}{})
	if err == nil {
		t.Errorf("expected error for missing expression")
	}

	// Missing tab_id in eval_in_tab
	_, err = BuildCommandForTool("eval_in_tab", map[string]interface{}{"expression": "foo"})
	if err == nil {
		t.Errorf("expected error for missing tab_id in eval_in_tab")
	}

	// Missing expression in eval_in_tab
	_, err = BuildCommandForTool("eval_in_tab", map[string]interface{}{"tab_id": 1})
	if err == nil {
		t.Errorf("expected error for missing expression in eval_in_tab")
	}

	// Invalid format in screenshot
	_, err = BuildCommandForTool("capture_active_tab_screenshot", map[string]interface{}{"format": "gif"})
	if err == nil {
		t.Errorf("expected error for invalid format 'gif'")
	}
}

func TestParseNumber(t *testing.T) {
	cases := []struct {
		input    interface{}
		expected int64
		hasErr   bool
	}{
		{int(42), 42, false},
		{int64(100), 100, false},
		{float64(3.0), 3, false},
		{"500", 500, false},
		{"3.14", 3, false},
		{"abc", 0, true},
		{true, 0, true},
		{nil, 0, true},
	}

	for _, c := range cases {
		val, err := parseNumber(c.input)
		if c.hasErr && err == nil {
			t.Errorf("expected error for input %v, got %d", c.input, val)
		}
		if !c.hasErr && (err != nil || val != c.expected) {
			t.Errorf("input %v: expected %d, got %d (err: %v)", c.input, c.expected, val, err)
		}
	}
}
