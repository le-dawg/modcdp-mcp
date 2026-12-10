package mcp

import (
	"strings"
	"testing"
)

func TestToolDefinitions(t *testing.T) {
	if len(Tools) != 12 {
		t.Fatalf("expected 12 tools, got %d", len(Tools))
	}
	names := make(map[string]ToolDefinition)
	for _, tool := range Tools {
		names[tool.Name] = tool
	}
	expected := []string{
		"list_profiles",
		"get_active_tab",
		"find_tabs_by_title",
		"focus_tab",
		"modcdp_eval",
		"eval_in_tab",
		"capture_active_tab_screenshot",
		"open_tab",
		"navigate_tab",
		"reload_tab",
		"close_tab",
		"dom_query",
	}
	for _, exp := range expected {
		tool, ok := names[exp]
		if !ok {
			t.Errorf("missing expected tool: %s", exp)
			continue
		}
		if exp == "list_profiles" {
			continue
		}
		props, _ := tool.InputSchema["properties"].(map[string]interface{})
		pProp, hasProfile := props["profile"].(map[string]interface{})
		if !hasProfile {
			t.Errorf("tool %s missing 'profile' property in schema", exp)
		} else if _, hasEnum := pProp["enum"]; hasEnum {
			t.Errorf("tool %s 'profile' property must not have enum restriction", exp)
		}
		if bProp, hasBrowser := props["browser"].(map[string]interface{}); hasBrowser {
			if _, hasEnum := bProp["enum"]; hasEnum {
				t.Errorf("tool %s 'browser' property must not have enum restriction", exp)
			}
		} else {
			t.Errorf("tool %s missing backward-compatible 'browser' property in schema", exp)
		}
	}

	// Verify specific schema details for eval_in_tab, dom_query, and close_tab
	evalProps := names["eval_in_tab"].InputSchema["properties"].(map[string]interface{})
	if worldProp, ok := evalProps["world"].(map[string]interface{}); !ok || worldProp["default"] != "ISOLATED" {
		t.Errorf("eval_in_tab missing world default ISOLATED: %v", evalProps["world"])
	}
	if reqFields, ok := names["eval_in_tab"].InputSchema["required"].([]string); !ok || len(reqFields) != 1 || reqFields[0] != "tab_id" {
		t.Errorf("eval_in_tab required fields should be [tab_id] so 'code' alias passes schema validation, got %v", names["eval_in_tab"].InputSchema["required"])
	}
	domProps := names["dom_query"].InputSchema["properties"].(map[string]interface{})
	if _, hasAttr := domProps["attribute"]; !hasAttr {
		t.Errorf("dom_query missing 'attribute' property in schema")
	}
	if _, hasAttrName := domProps["attribute_name"]; !hasAttrName {
		t.Errorf("dom_query missing 'attribute_name' property in schema")
	}
	closeProps := names["close_tab"].InputSchema["properties"].(map[string]interface{})
	if _, hasTabIDs := closeProps["tab_ids"]; !hasTabIDs {
		t.Errorf("close_tab missing 'tab_ids' property in schema")
	}
}

func TestBuildCommandForTool(t *testing.T) {
	// 1. list_profiles
	cmd, err := BuildCommandForTool("list_profiles", nil)
	if err != nil {
		t.Fatalf("list_profiles unexpected error: %v", err)
	}
	if cmd.Action != "list_profiles" {
		t.Errorf("expected Action=list_profiles, got %+v", cmd)
	}

	// 2. get_active_tab with profile precedence over browser
	cmd, err = BuildCommandForTool("get_active_tab", map[string]interface{}{
		"profile": "Dabbido AIR",
		"browser": "main",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Browser != "Dabbido AIR" || cmd.Method != "Mod.getActiveTab" || cmd.FallbackExpression == "" {
		t.Errorf("invalid get_active_tab cmd: %+v", cmd)
	}

	// 3. find_tabs_by_title -> Mod.findTabsByTitle
	cmd, err = BuildCommandForTool("find_tabs_by_title", map[string]interface{}{
		"title_pattern": "GitHub",
		"url_pattern":   "pull",
		"profile":       "Bewerbungen",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Method != "Mod.findTabsByTitle" || cmd.Params["title_pattern"] != "GitHub" || cmd.Params["url_pattern"] != "pull" || cmd.Browser != "Bewerbungen" || cmd.FallbackExpression == "" {
		t.Errorf("invalid find_tabs_by_title cmd: %+v", cmd)
	}

	// 4. focus_tab -> Mod.focusTab
	cmd, err = BuildCommandForTool("focus_tab", map[string]interface{}{"tab_id": 42, "profile": "edge"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Method != "Mod.focusTab" || cmd.Params["tab_id"] != int64(42) || cmd.Browser != "edge" || !strings.Contains(cmd.FallbackExpression, "chrome.tabs.get(42)") {
		t.Errorf("invalid focus_tab cmd: %+v", cmd)
	}

	// 5. modcdp_eval -> Mod.evaluate
	cmd, err = BuildCommandForTool("modcdp_eval", map[string]interface{}{"expression": "chrome.runtime.id"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Method != "Mod.evaluate" || cmd.Params["expression"] != "chrome.runtime.id" {
		t.Errorf("invalid modcdp_eval cmd: %+v", cmd)
	}

	// 6. eval_in_tab -> Mod.evalInTab (default world ISOLATED)
	cmd, err = BuildCommandForTool("eval_in_tab", map[string]interface{}{
		"tab_id":     10,
		"expression": "document.title",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Method != "Mod.evalInTab" || cmd.Params["tab_id"] != int64(10) || cmd.Params["expression"] != "document.title" || cmd.Params["world"] != "ISOLATED" || cmd.FallbackExpression == "" {
		t.Errorf("invalid eval_in_tab cmd: %+v", cmd)
	}

	// 7. capture_active_tab_screenshot -> Mod.captureActiveTabScreenshot
	cmd, err = BuildCommandForTool("capture_active_tab_screenshot", map[string]interface{}{"tab_id": 20, "format": "jpeg"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Method != "Mod.captureActiveTabScreenshot" || cmd.Params["tab_id"] != int64(20) || cmd.Params["format"] != "jpeg" || cmd.FallbackExpression == "" {
		t.Errorf("invalid capture_active_tab_screenshot cmd: %+v", cmd)
	}

	// 8. open_tab -> Mod.openTab
	cmd, err = BuildCommandForTool("open_tab", map[string]interface{}{"url": "https://example.com", "active": false})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Method != "Mod.openTab" || cmd.Params["url"] != "https://example.com" || cmd.Params["active"] != false {
		t.Errorf("invalid open_tab cmd: %+v", cmd)
	}

	// 9. navigate_tab -> Mod.navigateTab
	cmd, err = BuildCommandForTool("navigate_tab", map[string]interface{}{
		"tab_id":     55,
		"url":        "https://github.com",
		"wait_until": "complete",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Method != "Mod.navigateTab" || cmd.Params["tab_id"] != int64(55) || cmd.Params["url"] != "https://github.com" || cmd.Params["wait_until"] != "complete" {
		t.Errorf("invalid navigate_tab cmd: %+v", cmd)
	}

	// 10. reload_tab -> Mod.reloadTab
	cmd, err = BuildCommandForTool("reload_tab", map[string]interface{}{"tab_id": 55, "bypass_cache": true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Method != "Mod.reloadTab" || cmd.Params["tab_id"] != int64(55) || cmd.Params["bypass_cache"] != true {
		t.Errorf("invalid reload_tab cmd: %+v", cmd)
	}

	// 11. close_tab -> Mod.closeTab
	cmd, err = BuildCommandForTool("close_tab", map[string]interface{}{"tab_id": 55})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Method != "Mod.closeTab" || cmd.Params["tab_id"] != int64(55) {
		t.Errorf("invalid close_tab cmd: %+v", cmd)
	}

	// 12. dom_query -> Mod.domQuery
	cmd, err = BuildCommandForTool("dom_query", map[string]interface{}{
		"tab_id":   12,
		"selector": "button.submit",
		"action":   "click",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cmd.Method != "Mod.domQuery" || cmd.Params["tab_id"] != int64(12) || cmd.Params["selector"] != "button.submit" || cmd.Params["action"] != "click" {
		t.Errorf("invalid dom_query cmd: %+v", cmd)
	}

	// Validation errors
	if _, err := BuildCommandForTool("invalid_tool", nil); err == nil {
		t.Errorf("expected error for invalid_tool")
	}
	if _, err := BuildCommandForTool("find_tabs_by_title", map[string]interface{}{}); err == nil {
		t.Errorf("expected error for missing title_pattern")
	}
	if _, err := BuildCommandForTool("focus_tab", map[string]interface{}{}); err == nil {
		t.Errorf("expected error for missing tab_id")
	}
	if _, err := BuildCommandForTool("open_tab", map[string]interface{}{}); err == nil {
		t.Errorf("expected error for missing url in open_tab")
	}
	if _, err := BuildCommandForTool("navigate_tab", map[string]interface{}{"tab_id": 1}); err == nil {
		t.Errorf("expected error for missing url in navigate_tab")
	}
	if _, err := BuildCommandForTool("close_tab", map[string]interface{}{}); err == nil {
		t.Errorf("expected error for missing tab_id/tab_ids in close_tab")
	}
	if _, err := BuildCommandForTool("dom_query", map[string]interface{}{"tab_id": 1}); err == nil {
		t.Errorf("expected error for missing selector in dom_query")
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

func TestTargetResolutionPrecedence(t *testing.T) {
	cases := []struct {
		name     string
		args     map[string]interface{}
		expected string
	}{
		{"default any", nil, "any"},
		{"browser only", map[string]interface{}{"browser": "dev"}, "dev"},
		{"profile only", map[string]interface{}{"profile": "0x"}, "0x"},
		{"profile wins over browser", map[string]interface{}{"profile": "Dabbido AIR", "browser": "main"}, "Dabbido AIR"},
		{"browser wins when profile is any", map[string]interface{}{"profile": "any", "browser": "main"}, "main"},
		{"browser wins when profile is empty", map[string]interface{}{"profile": "", "browser": "edge"}, "edge"},
		{"explicit profile any with no browser", map[string]interface{}{"profile": "any"}, "any"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, err := BuildCommandForTool("get_active_tab", tc.args)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cmd.Browser != tc.expected {
				t.Errorf("got Browser=%q, want %q", cmd.Browser, tc.expected)
			}
		})
	}
}

func TestExtendedToolParametersAndValidation(t *testing.T) {
	// eval_in_tab world validation and code alias
	cmd, err := BuildCommandForTool("eval_in_tab", map[string]interface{}{
		"tab_id": 10,
		"code":   "window.location.href",
		"world":  "MAIN",
	})
	if err != nil {
		t.Fatalf("eval_in_tab with code+MAIN unexpected error: %v", err)
	}
	if cmd.Params["expression"] != "window.location.href" || cmd.Params["world"] != "MAIN" {
		t.Errorf("unexpected eval_in_tab params: %+v", cmd.Params)
	}
	if _, err := BuildCommandForTool("eval_in_tab", map[string]interface{}{
		"tab_id":     10,
		"expression": "1+1",
		"world":      "PAGE",
	}); err == nil {
		t.Errorf("expected error for invalid eval_in_tab world")
	}

	// dom_query attribute -> attribute_name mapping, attribute_name precedence, defaults, and validation
	cmd, err = BuildCommandForTool("dom_query", map[string]interface{}{
		"tab_id":    5,
		"selector":  "a.primary",
		"action":    "attribute",
		"attribute": "href",
		"limit":     10,
	})
	if err != nil {
		t.Fatalf("dom_query attribute unexpected error: %v", err)
	}
	if cmd.Params["attribute_name"] != "href" || cmd.Params["limit"] != int64(10) {
		t.Errorf("unexpected dom_query params with attribute alias: %+v", cmd.Params)
	}

	cmd, err = BuildCommandForTool("dom_query", map[string]interface{}{
		"tab_id":         5,
		"selector":       "input#email",
		"action":         "value",
		"attribute":      "ignored",
		"attribute_name": "data-test",
		"value":          "user@example.com",
		"timeout_ms":     2500,
	})
	if err != nil {
		t.Fatalf("dom_query attribute_name unexpected error: %v", err)
	}
	if cmd.Params["attribute_name"] != "data-test" || cmd.Params["value"] != "user@example.com" || cmd.Params["timeout_ms"] != int64(2500) {
		t.Errorf("unexpected dom_query params: %+v", cmd.Params)
	}

	cmd, err = BuildCommandForTool("dom_query", map[string]interface{}{
		"tab_id":   5,
		"selector": "div.item",
	})
	if err != nil {
		t.Fatalf("dom_query default action unexpected error: %v", err)
	}
	if cmd.Params["action"] != "query_all" {
		t.Errorf("expected default dom_query action=query_all, got %+v", cmd.Params)
	}

	if _, err := BuildCommandForTool("dom_query", map[string]interface{}{
		"tab_id":   5,
		"selector": "div",
		"action":   "destroy",
	}); err == nil {
		t.Errorf("expected error for invalid dom_query action")
	}
	if _, err := BuildCommandForTool("dom_query", map[string]interface{}{
		"tab_id":   5,
		"selector": "div",
		"limit":    0,
	}); err == nil {
		t.Errorf("expected error for non-positive dom_query limit")
	}

	// open_tab with window_id
	cmd, err = BuildCommandForTool("open_tab", map[string]interface{}{
		"url":       "https://example.org",
		"window_id": 77,
	})
	if err != nil {
		t.Fatalf("open_tab unexpected error: %v", err)
	}
	if cmd.Params["window_id"] != int64(77) || cmd.Params["active"] != true {
		t.Errorf("unexpected open_tab params: %+v", cmd.Params)
	}

	// navigate_tab validation & buffered TimeoutMs
	cmd, err = BuildCommandForTool("navigate_tab", map[string]interface{}{
		"tab_id": 9,
		"url":    "https://example.com",
	})
	if err != nil {
		t.Fatalf("navigate_tab default unexpected error: %v", err)
	}
	if cmd.Params["wait_until"] != "complete" || cmd.TimeoutMs != 17000 {
		t.Errorf("expected default navigate_tab wait_until=complete and TimeoutMs=17000, got %+v", cmd)
	}

	cmd, err = BuildCommandForTool("navigate_tab", map[string]interface{}{
		"tab_id":     9,
		"url":        "https://example.com",
		"timeout_ms": 8000,
	})
	if err != nil {
		t.Fatalf("navigate_tab unexpected error: %v", err)
	}
	if cmd.Params["wait_until"] != "complete" || cmd.Params["timeout_ms"] != int64(8000) || cmd.TimeoutMs != 10000 {
		t.Errorf("unexpected navigate_tab params/timeout: %+v", cmd)
	}
	if _, err := BuildCommandForTool("navigate_tab", map[string]interface{}{
		"tab_id":     9,
		"url":        "https://example.com",
		"wait_until": "networkidle",
	}); err == nil {
		t.Errorf("expected error for invalid wait_until")
	}

	// dom_query buffered TimeoutMs when timeout_ms provided
	cmd, err = BuildCommandForTool("dom_query", map[string]interface{}{
		"tab_id":     12,
		"selector":   ".async-ready",
		"action":     "wait",
		"timeout_ms": 14000,
	})
	if err != nil {
		t.Fatalf("dom_query wait unexpected error: %v", err)
	}
	if cmd.TimeoutMs != 16000 {
		t.Errorf("expected dom_query TimeoutMs=16000, got %d", cmd.TimeoutMs)
	}

	// close_tab with tab_ids
	cmd, err = BuildCommandForTool("close_tab", map[string]interface{}{
		"tab_ids": []interface{}{float64(11), int64(22), "33"},
	})
	if err != nil {
		t.Fatalf("close_tab tab_ids unexpected error: %v", err)
	}
	ids, ok := cmd.Params["tab_ids"].([]int64)
	if !ok || len(ids) != 3 || ids[0] != 11 || ids[1] != 22 || ids[2] != 33 {
		t.Errorf("unexpected close_tab tab_ids: %#v", cmd.Params["tab_ids"])
	}
	if _, err := BuildCommandForTool("close_tab", map[string]interface{}{
		"tab_ids": []interface{}{},
	}); err == nil {
		t.Errorf("expected error for empty tab_ids in close_tab")
	}
}
