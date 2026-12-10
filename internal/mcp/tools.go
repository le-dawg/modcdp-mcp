package mcp

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type ToolDefinition struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	InputSchema map[string]interface{} `json:"inputSchema"`
}

type ToolCommand struct {
	Action             string                 `json:"action"`
	Browser            string                 `json:"browser"`
	Method             string                 `json:"method,omitempty"`
	Params             map[string]interface{} `json:"params,omitempty"`
	TimeoutMs          int                    `json:"timeoutMs,omitempty"`
	FallbackExpression string                 `json:"fallbackExpression,omitempty"`
}

var validDomQueryActions = map[string]bool{
	"query_all": true,
	"text":      true,
	"html":      true,
	"attribute": true,
	"click":     true,
	"value":     true,
	"wait":      true,
}

func toolInputSchema(required []string, props map[string]interface{}) map[string]interface{} {
	merged := make(map[string]interface{}, len(props)+2)
	for k, v := range props {
		merged[k] = v
	}
	merged["profile"] = map[string]interface{}{
		"type":        "string",
		"default":     "any",
		"description": "Target profile query (profile name substring like 'Dabbido AIR', email like 'fukksta69@gmail.com', alias, browser brand 'chrome'/'edge'/'chrome-dev', or slot_id). Diacritics and case are ignored.",
	}
	merged["browser"] = map[string]interface{}{
		"type":        "string",
		"description": "Backward-compatible alias for 'profile' (accepts any profile query, slot_id, browser brand, or 'main'/'dev'/'any').",
	}
	schema := map[string]interface{}{
		"type":       "object",
		"properties": merged,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

var Tools = []ToolDefinition{
	{
		Name:        "list_profiles",
		Description: "List all connected browser profile slots (Chrome, Chrome Dev, Edge) with slot_id, instance_id, browser_brand, port_tag, profile_dir, profile_name, gaia_name, email, profile_alias, ext_version, build_hash, state, and last_activity.",
		InputSchema: map[string]interface{}{
			"type":       "object",
			"properties": map[string]interface{}{},
		},
	},
	{
		Name:        "get_active_tab",
		Description: "Get the currently focused browser tab(s) via native chrome.tabs without attaching chrome.debugger. Discovery tool: fans out across matching profiles and stamps each tab with owning profile metadata.",
		InputSchema: toolInputSchema(nil, map[string]interface{}{}),
	},
	{
		Name:        "find_tabs_by_title",
		Description: "Search open browser tabs matching a title regex/substring and optional URL pattern without attaching chrome.debugger. Discovery tool: fans out across all matching profiles and stamps each tab with owning profile metadata.",
		InputSchema: toolInputSchema([]string{"title_pattern"}, map[string]interface{}{
			"title_pattern": map[string]interface{}{
				"type":        "string",
				"description": "Regex or case-insensitive substring to match tab title.",
			},
			"url_pattern": map[string]interface{}{
				"type":        "string",
				"description": "Optional regex or substring to filter tab URL.",
			},
		}),
	},
	{
		Name:        "focus_tab",
		Description: "Bring a specific browser tab and its parent window to the visual foreground via native chrome.tabs/windows without attaching chrome.debugger.",
		InputSchema: toolInputSchema([]string{"tab_id"}, map[string]interface{}{
			"tab_id": map[string]interface{}{
				"type":        "number",
				"description": "The Chrome tab ID to bring to front.",
			},
		}),
	},
	{
		Name:        "eval_in_tab",
		Description: "Evaluate JavaScript in a tab via chrome.scripting.executeScript without attaching chrome.debugger. Defaults to 'ISOLATED' world for CSP safety.",
		InputSchema: toolInputSchema([]string{"tab_id"}, map[string]interface{}{
			"tab_id": map[string]interface{}{
				"type":        "number",
				"description": "The Chrome tab ID.",
			},
			"expression": map[string]interface{}{
				"type":        "string",
				"description": "JavaScript code or expression to run in the tab.",
			},
			"code": map[string]interface{}{
				"type":        "string",
				"description": "Optional alias for 'expression'.",
			},
			"world": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"ISOLATED", "MAIN"},
				"default":     "ISOLATED",
				"description": "Execution world: 'ISOLATED' (default, extension world bypassing page CSP) or 'MAIN' (page JS world).",
			},
		}),
	},
	{
		Name:        "dom_query",
		Description: "Inspect or interact with DOM elements in a tab using zero-eval, CSP-safe chrome.scripting.executeScript without attaching chrome.debugger.",
		InputSchema: toolInputSchema([]string{"tab_id", "selector"}, map[string]interface{}{
			"tab_id": map[string]interface{}{
				"type":        "number",
				"description": "The Chrome tab ID.",
			},
			"selector": map[string]interface{}{
				"type":        "string",
				"description": "CSS selector to query.",
			},
			"action": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"query_all", "text", "html", "attribute", "click", "value", "wait"},
				"default":     "query_all",
				"description": "DOM operation to execute.",
			},
			"attribute_name": map[string]interface{}{
				"type":        "string",
				"description": "Attribute name to read when action is 'attribute'.",
			},
			"attribute": map[string]interface{}{
				"type":        "string",
				"description": "Alias for 'attribute_name'.",
			},
			"value": map[string]interface{}{
				"type":        "string",
				"description": "Input value to set when action is 'value'.",
			},
			"limit": map[string]interface{}{
				"type":        "number",
				"default":     50,
				"description": "Maximum elements returned by 'query_all'.",
			},
			"timeout_ms": map[string]interface{}{
				"type":        "number",
				"default":     5000,
				"description": "Wait timeout in milliseconds when action is 'wait'.",
			},
		}),
	},
	{
		Name:        "open_tab",
		Description: "Open a new browser tab via native chrome.tabs.create in the target profile without attaching chrome.debugger.",
		InputSchema: toolInputSchema([]string{"url"}, map[string]interface{}{
			"url": map[string]interface{}{
				"type":        "string",
				"description": "URL to open in the new tab.",
			},
			"active": map[string]interface{}{
				"type":        "boolean",
				"default":     true,
				"description": "Whether the new tab becomes active.",
			},
			"window_id": map[string]interface{}{
				"type":        "number",
				"description": "Optional Chrome window ID to create the tab in.",
			},
		}),
	},
	{
		Name:        "navigate_tab",
		Description: "Navigate an existing tab to a URL via native chrome.tabs.update without attaching chrome.debugger.",
		InputSchema: toolInputSchema([]string{"tab_id", "url"}, map[string]interface{}{
			"tab_id": map[string]interface{}{
				"type":        "number",
				"description": "The Chrome tab ID to navigate.",
			},
			"url": map[string]interface{}{
				"type":        "string",
				"description": "Destination URL.",
			},
			"wait_until": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"loading", "complete"},
				"default":     "complete",
				"description": "Resolve immediately on 'loading' or wait until 'complete'.",
			},
			"timeout_ms": map[string]interface{}{
				"type":        "number",
				"default":     15000,
				"description": "Maximum time in milliseconds to wait when wait_until is 'complete'.",
			},
		}),
	},
	{
		Name:        "reload_tab",
		Description: "Reload a tab via native chrome.tabs.reload without attaching chrome.debugger.",
		InputSchema: toolInputSchema([]string{"tab_id"}, map[string]interface{}{
			"tab_id": map[string]interface{}{
				"type":        "number",
				"description": "The Chrome tab ID to reload.",
			},
			"bypass_cache": map[string]interface{}{
				"type":        "boolean",
				"default":     false,
				"description": "Whether to bypass browser cache on reload.",
			},
		}),
	},
	{
		Name:        "close_tab",
		Description: "Close one or more tabs via native chrome.tabs.remove without attaching chrome.debugger.",
		InputSchema: toolInputSchema(nil, map[string]interface{}{
			"tab_id": map[string]interface{}{
				"type":        "number",
				"description": "Single Chrome tab ID to close.",
			},
			"tab_ids": map[string]interface{}{
				"type":        "array",
				"items":       map[string]interface{}{"type": "number"},
				"description": "List of Chrome tab IDs to close.",
			},
		}),
	},
	{
		Name:        "capture_active_tab_screenshot",
		Description: "Capture a screenshot of a specific tab or the active visual tab via native chrome.tabs.captureVisibleTab without attaching chrome.debugger.",
		InputSchema: toolInputSchema(nil, map[string]interface{}{
			"tab_id": map[string]interface{}{
				"type":        "number",
				"description": "Optional tab ID. If omitted, captures currently active tab.",
			},
			"format": map[string]interface{}{
				"type":    "string",
				"enum":    []string{"png", "jpeg"},
				"default": "png",
			},
		}),
	},
	{
		Name:        "modcdp_eval",
		Description: "Evaluate a JavaScript expression in the extension service worker context with full access to chrome.* APIs (chrome.tabs, chrome.windows, chrome.cookies, chrome.storage). Automatically detaches chrome.debugger after 30s idle.",
		InputSchema: toolInputSchema([]string{"expression"}, map[string]interface{}{
			"expression": map[string]interface{}{
				"type":        "string",
				"description": "JavaScript expression to evaluate with chrome.* in scope.",
			},
		}),
	},
}

func parseNumber(v interface{}) (int64, error) {
	switch val := v.(type) {
	case float64:
		return int64(val), nil
	case float32:
		return int64(val), nil
	case int64:
		return val, nil
	case int:
		return int64(val), nil
	case int32:
		return int64(val), nil
	case json.Number:
		return val.Int64()
	case string:
		n, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			f, ferr := strconv.ParseFloat(val, 64)
			if ferr != nil {
				return 0, fmt.Errorf("invalid number: %v", v)
			}
			return int64(f), nil
		}
		return n, nil
	default:
		return 0, fmt.Errorf("invalid number type: %T", v)
	}
}

func resolveTargetProfile(args map[string]interface{}) string {
	target := "any"
	if b, ok := args["browser"].(string); ok {
		if trimmed := strings.TrimSpace(b); trimmed != "" {
			target = trimmed
		}
	}
	if p, ok := args["profile"].(string); ok {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			// profile takes precedence over browser unless profile is left at default "any" while browser was specified.
			if !strings.EqualFold(trimmed, "any") || target == "any" {
				target = trimmed
			}
		}
	}
	return target
}

func requireString(args map[string]interface{}, key string) (string, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return "", fmt.Errorf("missing required parameter: %s", key)
	}
	s, ok := raw.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("missing required parameter: %s", key)
	}
	return s, nil
}

func optionalString(args map[string]interface{}, key string) (string, bool, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return "", false, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", false, fmt.Errorf("invalid %s: expected string", key)
	}
	return s, true, nil
}

func requireNumber(args map[string]interface{}, key string) (int64, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return 0, fmt.Errorf("missing required parameter: %s", key)
	}
	n, err := parseNumber(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", key, err)
	}
	return n, nil
}

func optionalNumber(args map[string]interface{}, key string) (int64, bool, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return 0, false, nil
	}
	n, err := parseNumber(raw)
	if err != nil {
		return 0, false, fmt.Errorf("invalid %s: %w", key, err)
	}
	return n, true, nil
}

func optionalPositiveNumber(args map[string]interface{}, key string) (int64, bool, error) {
	n, ok, err := optionalNumber(args, key)
	if err != nil || !ok {
		return n, ok, err
	}
	if n <= 0 {
		return 0, false, fmt.Errorf("invalid %s: must be > 0", key)
	}
	return n, true, nil
}

func optionalBool(args map[string]interface{}, key string) (bool, bool, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return false, false, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, false, fmt.Errorf("invalid %s: expected boolean", key)
	}
	return b, true, nil
}

func optionalNumberSlice(args map[string]interface{}, key string) ([]int64, bool, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return nil, false, nil
	}
	switch s := raw.(type) {
	case []interface{}:
		out := make([]int64, 0, len(s))
		for _, elem := range s {
			n, err := parseNumber(elem)
			if err != nil {
				return nil, false, fmt.Errorf("invalid %s element: %w", key, err)
			}
			out = append(out, n)
		}
		return out, true, nil
	case []int64:
		out := make([]int64, len(s))
		copy(out, s)
		return out, true, nil
	case []int:
		out := make([]int64, len(s))
		for i, v := range s {
			out[i] = int64(v)
		}
		return out, true, nil
	case []float64:
		out := make([]int64, len(s))
		for i, v := range s {
			out[i] = int64(v)
		}
		return out, true, nil
	default:
		return nil, false, fmt.Errorf("invalid %s: expected array of numbers", key)
	}
}

func BuildCommandForTool(name string, args map[string]interface{}) (*ToolCommand, error) {
	if args == nil {
		args = make(map[string]interface{})
	}
	browser := resolveTargetProfile(args)

	switch name {
	case "list_profiles":
		return &ToolCommand{
			Action:  "list_profiles",
			Browser: browser,
		}, nil

	case "get_active_tab":
		return &ToolCommand{
			Action:  "send",
			Browser: browser,
			Method:  "Mod.getActiveTab",
			Params:  map[string]interface{}{},
			FallbackExpression: `(async () => {
          const [tab] = (await chrome.tabs.query({ active: true, lastFocusedWindow: true })) || [];
          if (tab) return { id: tab.id, title: tab.title, url: tab.url, windowId: tab.windowId, active: true };
          const [fallback] = (await chrome.tabs.query({ active: true })) || [];
          if (fallback) return { id: fallback.id, title: fallback.title, url: fallback.url, windowId: fallback.windowId, active: true };
          return null;
        })()`,
		}, nil

	case "find_tabs_by_title":
		titlePattern, err := requireString(args, "title_pattern")
		if err != nil {
			return nil, err
		}
		urlPattern, hasURL, err := optionalString(args, "url_pattern")
		if err != nil {
			return nil, err
		}

		params := map[string]interface{}{
			"title_pattern": titlePattern,
		}
		if hasURL && urlPattern != "" {
			params["url_pattern"] = urlPattern
		}

		jsonTitle, _ := json.Marshal(titlePattern)
		jsonURL, _ := json.Marshal(urlPattern)
		fallbackExpr := fmt.Sprintf(`(async () => {
            const tabs = await chrome.tabs.query({});
            const regex = new RegExp(%s, "i");
            const urlFilter = %s;
            return tabs
              .filter(t => regex.test(t.title || "") && (!urlFilter || (t.url || "").includes(urlFilter)))
              .map(t => ({ id: t.id, title: t.title, url: t.url, windowId: t.windowId, active: t.active }));
          })()`, string(jsonTitle), string(jsonURL))

		return &ToolCommand{
			Action:             "send",
			Browser:            browser,
			Method:             "Mod.findTabsByTitle",
			Params:             params,
			FallbackExpression: fallbackExpr,
		}, nil

	case "focus_tab":
		tabID, err := requireNumber(args, "tab_id")
		if err != nil {
			return nil, err
		}

		fallbackExpr := fmt.Sprintf(`(async () => {
            const tab = await chrome.tabs.get(%d);
            await chrome.windows.update(tab.windowId, { focused: true });
            await chrome.tabs.update(%d, { active: true });
            return { focused: true, tab_id: %d, title: tab.title, url: tab.url };
          })()`, tabID, tabID, tabID)

		return &ToolCommand{
			Action:  "send",
			Browser: browser,
			Method:  "Mod.focusTab",
			Params: map[string]interface{}{
				"tab_id": tabID,
			},
			FallbackExpression: fallbackExpr,
		}, nil

	case "modcdp_eval":
		expression, err := requireString(args, "expression")
		if err != nil {
			return nil, err
		}

		return &ToolCommand{
			Action:  "send",
			Browser: browser,
			Method:  "Mod.evaluate",
			Params: map[string]interface{}{
				"expression": expression,
			},
		}, nil

	case "eval_in_tab":
		tabID, err := requireNumber(args, "tab_id")
		if err != nil {
			return nil, err
		}
		expression, err := requireString(args, "expression")
		if err != nil {
			if codeVal, codeErr := requireString(args, "code"); codeErr == nil {
				expression = codeVal
			} else {
				return nil, err
			}
		}

		world := "ISOLATED"
		if wVal, hasWorld, err := optionalString(args, "world"); err != nil {
			return nil, err
		} else if hasWorld && wVal != "" {
			if wVal != "ISOLATED" && wVal != "MAIN" {
				return nil, fmt.Errorf("invalid world '%s': must be 'ISOLATED' or 'MAIN'", wVal)
			}
			world = wVal
		}

		jsonExpr, _ := json.Marshal(expression)
		jsonWorld, _ := json.Marshal(world)
		fallbackExpr := fmt.Sprintf(`(async () => {
            const results = await chrome.scripting.executeScript({
              target: { tabId: %d },
              world: %s,
              func: (code) => eval(code),
              args: [%s]
            });
            return results?.[0]?.result;
          })()`, tabID, string(jsonWorld), string(jsonExpr))

		return &ToolCommand{
			Action:  "send",
			Browser: browser,
			Method:  "Mod.evalInTab",
			Params: map[string]interface{}{
				"tab_id":     tabID,
				"expression": expression,
				"world":      world,
			},
			FallbackExpression: fallbackExpr,
		}, nil

	case "dom_query":
		tabID, err := requireNumber(args, "tab_id")
		if err != nil {
			return nil, err
		}
		selector, err := requireString(args, "selector")
		if err != nil {
			return nil, err
		}

		action := "query_all"
		if aVal, hasAct, err := optionalString(args, "action"); err != nil {
			return nil, err
		} else if hasAct && aVal != "" {
			if !validDomQueryActions[aVal] {
				return nil, fmt.Errorf("invalid action '%s': must be one of query_all, text, html, attribute, click, value, wait", aVal)
			}
			action = aVal
		}

		params := map[string]interface{}{
			"tab_id":   tabID,
			"selector": selector,
			"action":   action,
		}

		// native_mod_handlers.ts reads attribute_name, while Requirements 3.2 names attribute.
		attrName, hasAttrName, err := optionalString(args, "attribute_name")
		if err != nil {
			return nil, err
		}
		if !hasAttrName || attrName == "" {
			attrAlias, hasAttrAlias, aliasErr := optionalString(args, "attribute")
			if aliasErr != nil {
				return nil, aliasErr
			}
			if hasAttrAlias && attrAlias != "" {
				attrName = attrAlias
			}
		}
		if attrName != "" {
			params["attribute_name"] = attrName
		}

		if val, hasVal, err := optionalString(args, "value"); err != nil {
			return nil, err
		} else if hasVal {
			params["value"] = val
		}

		if limit, hasLimit, err := optionalPositiveNumber(args, "limit"); err != nil {
			return nil, err
		} else if hasLimit {
			params["limit"] = limit
		}

		var brokerTimeoutMs int
		if timeoutMs, hasTimeout, err := optionalPositiveNumber(args, "timeout_ms"); err != nil {
			return nil, err
		} else if hasTimeout {
			params["timeout_ms"] = timeoutMs
			brokerTimeoutMs = int(timeoutMs) + 2000
		}

		return &ToolCommand{
			Action:    "send",
			Browser:   browser,
			Method:    "Mod.domQuery",
			Params:    params,
			TimeoutMs: brokerTimeoutMs,
		}, nil

	case "open_tab":
		url, err := requireString(args, "url")
		if err != nil {
			return nil, err
		}
		active := true
		if aVal, hasActive, err := optionalBool(args, "active"); err != nil {
			return nil, err
		} else if hasActive {
			active = aVal
		}

		params := map[string]interface{}{
			"url":    url,
			"active": active,
		}
		if windowID, hasWindowID, err := optionalNumber(args, "window_id"); err != nil {
			return nil, err
		} else if hasWindowID {
			params["window_id"] = windowID
		}

		return &ToolCommand{
			Action:  "send",
			Browser: browser,
			Method:  "Mod.openTab",
			Params:  params,
		}, nil

	case "navigate_tab":
		tabID, err := requireNumber(args, "tab_id")
		if err != nil {
			return nil, err
		}
		url, err := requireString(args, "url")
		if err != nil {
			return nil, err
		}
		waitUntil := "complete"
		if wuVal, hasWU, err := optionalString(args, "wait_until"); err != nil {
			return nil, err
		} else if hasWU && wuVal != "" {
			if wuVal != "loading" && wuVal != "complete" {
				return nil, fmt.Errorf("invalid wait_until '%s': must be 'loading' or 'complete'", wuVal)
			}
			waitUntil = wuVal
		}

		params := map[string]interface{}{
			"tab_id":     tabID,
			"url":        url,
			"wait_until": waitUntil,
		}
		var brokerTimeoutMs int
		effectiveTimeoutMs := int64(15000)
		if timeoutMs, hasTimeout, err := optionalPositiveNumber(args, "timeout_ms"); err != nil {
			return nil, err
		} else if hasTimeout {
			params["timeout_ms"] = timeoutMs
			effectiveTimeoutMs = timeoutMs
		}
		if waitUntil == "complete" {
			brokerTimeoutMs = int(effectiveTimeoutMs) + 2000
		}

		return &ToolCommand{
			Action:    "send",
			Browser:   browser,
			Method:    "Mod.navigateTab",
			Params:    params,
			TimeoutMs: brokerTimeoutMs,
		}, nil

	case "reload_tab":
		tabID, err := requireNumber(args, "tab_id")
		if err != nil {
			return nil, err
		}
		bypassCache := false
		if bcVal, hasBC, err := optionalBool(args, "bypass_cache"); err != nil {
			return nil, err
		} else if hasBC {
			bypassCache = bcVal
		}

		return &ToolCommand{
			Action:  "send",
			Browser: browser,
			Method:  "Mod.reloadTab",
			Params: map[string]interface{}{
				"tab_id":       tabID,
				"bypass_cache": bypassCache,
			},
		}, nil

	case "close_tab":
		tabID, hasTabID, err := optionalNumber(args, "tab_id")
		if err != nil {
			return nil, err
		}
		tabIDs, hasTabIDs, err := optionalNumberSlice(args, "tab_ids")
		if err != nil {
			return nil, err
		}
		if !hasTabID && (!hasTabIDs || len(tabIDs) == 0) {
			return nil, fmt.Errorf("missing required parameter: tab_id or tab_ids")
		}

		params := map[string]interface{}{}
		if hasTabID {
			params["tab_id"] = tabID
		}
		if hasTabIDs && len(tabIDs) > 0 {
			params["tab_ids"] = tabIDs
		}

		return &ToolCommand{
			Action:  "send",
			Browser: browser,
			Method:  "Mod.closeTab",
			Params:  params,
		}, nil

	case "capture_active_tab_screenshot":
		format := "png"
		if fVal, hasFmt, err := optionalString(args, "format"); err != nil {
			return nil, err
		} else if hasFmt && fVal != "" {
			if fVal != "png" && fVal != "jpeg" {
				return nil, fmt.Errorf("invalid format '%s': must be 'png' or 'jpeg'", fVal)
			}
			format = fVal
		}
		jsonFormat, _ := json.Marshal(format)

		tabID, hasTabID, err := optionalNumber(args, "tab_id")
		if err != nil {
			return nil, err
		}

		params := map[string]interface{}{
			"format": format,
		}
		var fallbackExpr string
		if !hasTabID || tabID <= 0 {
			fallbackExpr = fmt.Sprintf(`(async () => {
              const dataUrl = await chrome.tabs.captureVisibleTab(null, { format: %s });
              return { format: %s, dataUrl };
            })()`, string(jsonFormat), string(jsonFormat))
		} else {
			params["tab_id"] = tabID
			fallbackExpr = fmt.Sprintf(`(async () => {
            const [prevActive] = (await chrome.tabs.query({ active: true, lastFocusedWindow: true })) || [];
            await chrome.tabs.update(%d, { active: true });
            const dataUrl = await chrome.tabs.captureVisibleTab(null, { format: %s });
            if (prevActive && prevActive.id !== %d) {
              await chrome.tabs.update(prevActive.id, { active: true });
            }
            return { format: %s, dataUrl, note: "Tab was temporarily focused to capture visual buffer." };
          })()`, tabID, string(jsonFormat), tabID, string(jsonFormat))
		}

		return &ToolCommand{
			Action:             "send",
			Browser:            browser,
			Method:             "Mod.captureActiveTabScreenshot",
			Params:             params,
			FallbackExpression: fallbackExpr,
		}, nil

	default:
		return nil, fmt.Errorf("Unsupported tool: %s", name)
	}
}
