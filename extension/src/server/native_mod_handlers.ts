// MODCDP_TS_ONLY: DO NOT TRANSLATE THIS FILE TO OTHER LANGUAGES.
// Reason: native Chrome MV3 command handlers that execute without chrome.debugger.

import type { ProtocolParams, ProtocolResult } from "../types/modcdp.js";

declare const MODCDP_BUILD_HASH: string | undefined;

const NATIVE_MOD_METHODS = new Set<string>([
  "Mod.getActiveTab",
  "Mod.findTabsByTitle",
  "Mod.focusTab",
  "Mod.captureActiveTabScreenshot",
  "Mod.evalInTab",
  "Mod.domQuery",
  "Mod.openTab",
  "Mod.navigateTab",
  "Mod.reloadTab",
  "Mod.closeTab",
  "Mod.reloadSelf",
]);

export function isNativeModMethod(method: string): boolean {
  return NATIVE_MOD_METHODS.has(method);
}

function formatTabInfo(t: Partial<chrome.tabs.Tab>) {
  return {
    id: t.id ?? 0,
    title: t.title ?? "",
    url: t.url ?? "",
    windowId: t.windowId ?? 0,
    active: Boolean(t.active),
  };
}

async function handleGetActiveTab(): Promise<ProtocolResult> {
  const tabsApi = globalThis.chrome?.tabs;
  if (!tabsApi?.query) throw new Error("chrome.tabs.query is unavailable");
  let tabs = await tabsApi.query({ active: true, lastFocusedWindow: true });
  if (!tabs || tabs.length === 0) {
    tabs = await tabsApi.query({ active: true });
  }
  const activeTab = tabs?.[0];
  if (!activeTab) {
    throw new Error("No active tab found");
  }
  return formatTabInfo(activeTab);
}

function matchesPattern(value: string, pattern: string): boolean {
  if (!pattern) return true;
  try {
    return new RegExp(pattern, "i").test(value);
  } catch {
    return value.toLowerCase().includes(pattern.toLowerCase());
  }
}

async function handleFindTabsByTitle(params: Record<string, unknown>): Promise<ProtocolResult> {
  const tabsApi = globalThis.chrome?.tabs;
  if (!tabsApi?.query) throw new Error("chrome.tabs.query is unavailable");
  const titlePattern = typeof params.title_pattern === "string" ? params.title_pattern : "";
  const urlPattern = typeof params.url_pattern === "string" ? params.url_pattern : "";
  if (!titlePattern) {
    throw new Error("title_pattern is required");
  }
  const allTabs = await tabsApi.query({});
  const matches = (allTabs ?? [])
    .filter((t) => {
      const titleOk = matchesPattern(t.title ?? "", titlePattern);
      const urlOk = urlPattern ? matchesPattern(t.url ?? "", urlPattern) : true;
      return titleOk && urlOk;
    })
    .map(formatTabInfo);
  return { tabs: matches };
}

async function handleFocusTab(params: Record<string, unknown>): Promise<ProtocolResult> {
  const tabsApi = globalThis.chrome?.tabs;
  if (!tabsApi?.update) throw new Error("chrome.tabs.update is unavailable");
  const tabId = Number(params.tab_id);
  if (!Number.isFinite(tabId)) throw new Error("tab_id is required");

  const updated = await tabsApi.update(tabId, { active: true });
  const windowId = updated?.windowId ?? (tabsApi.get ? (await tabsApi.get(tabId))?.windowId : undefined);
  if (typeof windowId === "number" && globalThis.chrome?.windows?.update) {
    await globalThis.chrome.windows.update(windowId, { focused: true });
  }
  return {
    focused: true,
    tab_id: updated?.id ?? tabId,
    window_id: windowId ?? null,
  };
}

async function handleCaptureActiveTabScreenshot(params: Record<string, unknown>): Promise<ProtocolResult> {
  const tabsApi = globalThis.chrome?.tabs;
  if (!tabsApi?.captureVisibleTab) throw new Error("chrome.tabs.captureVisibleTab is unavailable");
  const format = params.format === "jpeg" ? "jpeg" : "png";
  const tabId = params.tab_id != null ? Number(params.tab_id) : null;

  if (tabId != null && Number.isFinite(tabId)) {
    const tab = tabsApi.get ? await tabsApi.get(tabId) : null;
    if (tab && !tab.active && tabsApi.update) {
      await tabsApi.update(tabId, { active: true });
    }
    const windowId = tab?.windowId ?? (null as unknown as number);
    const dataUrl = await tabsApi.captureVisibleTab(windowId, { format });
    return { format, dataUrl };
  }

  const dataUrl = await tabsApi.captureVisibleTab(null as unknown as number, { format });
  return { format, dataUrl };
}

function pageEvalRunner(code: string) {
  return (async () => {
    try {
      const fn = new Function(`return (${code})`);
      const val = await fn();
      return { ok: true, result: val };
    } catch (firstErr) {
      try {
        const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
        const asyncFn = new AsyncFunction(code);
        const val = await asyncFn();
        return { ok: true, result: val };
      } catch {
        return {
          ok: false,
          error: firstErr instanceof Error ? firstErr.message : String(firstErr),
        };
      }
    }
  })();
}

export interface NativeModExecutionOptions {
  debuggerEvalFallback?: (tabId: number, expression: string) => Promise<unknown>;
}

async function handleEvalInTab(
  params: Record<string, unknown>,
  options: NativeModExecutionOptions = {},
): Promise<ProtocolResult> {
  const scriptingApi = globalThis.chrome?.scripting;
  if (!scriptingApi?.executeScript) throw new Error("chrome.scripting.executeScript is unavailable");
  const tabId = Number(params.tab_id);
  if (!Number.isFinite(tabId)) throw new Error("tab_id is required");
  const expression = typeof params.expression === "string" ? params.expression.trim() : "";
  if (!expression) throw new Error("expression is required");

  const requestedWorld = params.world === "MAIN" ? "MAIN" : "ISOLATED";
  const cspPattern = /Content Security Policy|unsafe-eval|EvalError/i;

  const runInWorld = async (world: "ISOLATED" | "MAIN") => {
    const results = await scriptingApi.executeScript({
      target: { tabId },
      world: world as chrome.scripting.ExecutionWorld,
      func: pageEvalRunner,
      args: [expression],
    });
    return results?.[0]?.result as { ok?: boolean; result?: unknown; error?: string } | undefined;
  };

  let res = await runInWorld(requestedWorld);
  if (
    requestedWorld === "MAIN" &&
    res?.ok === false &&
    typeof res.error === "string" &&
    cspPattern.test(res.error)
  ) {
    res = await runInWorld("ISOLATED");
  }

  if (
    res?.ok === false &&
    typeof res.error === "string" &&
    cspPattern.test(res.error) &&
    typeof options.debuggerEvalFallback === "function"
  ) {
    const fallbackVal = await options.debuggerEvalFallback(tabId, expression);
    return { result: fallbackVal ?? null };
  }

  if (!res) {
    return { result: null };
  }
  if (res.ok === false) {
    throw new Error(res.error || "Tab script execution failed");
  }
  return { result: res.result ?? null };
}

interface DomQueryArgs {
  selector: string;
  action: "query_all" | "text" | "html" | "attribute" | "click" | "value" | "wait";
  attribute_name: string;
  value: string;
  limit: number;
  timeout_ms: number;
}

function domQueryRunner(opts: DomQueryArgs) {
  const { selector, action, attribute_name, value, limit, timeout_ms } = opts;

  const summarizeElement = (el: Element) => {
    const rect = typeof el.getBoundingClientRect === "function" ? el.getBoundingClientRect() : null;
    const attributes: Record<string, string> = {};
    if (el.attributes && typeof el.attributes.length === "number") {
      for (let i = 0; i < el.attributes.length; i++) {
        const attr = el.attributes[i];
        if (attr?.name) {
          attributes[attr.name] = String(attr.value ?? "").slice(0, 200);
        }
      }
    }
    const style = typeof globalThis.getComputedStyle === "function" ? globalThis.getComputedStyle(el) : null;
    const display = style?.display ?? "";
    const cssVisibility = style?.visibility ?? "";
    const opacity = style?.opacity != null && style.opacity !== "" ? Number(style.opacity) : 1;
    const hasBoundingBox = rect ? rect.width > 0 && rect.height > 0 : false;
    const checkVisibilityFn = (el as Element & { checkVisibility?: () => boolean }).checkVisibility;
    const visible =
      typeof checkVisibilityFn === "function"
        ? Boolean(checkVisibilityFn.call(el)) && display !== "none" && cssVisibility !== "hidden" && opacity > 0
        : display !== "none" && cssVisibility !== "hidden" && opacity > 0 && (rect ? hasBoundingBox : true);

    return {
      tag: el.tagName?.toLowerCase?.() ?? "",
      id: el.id || "",
      className: typeof el.className === "string" ? el.className : "",
      text: (el.textContent ?? "").trim().slice(0, 500),
      attributes,
      visibility: {
        visible,
        display,
        visibility: cssVisibility,
        opacity: Number.isFinite(opacity) ? opacity : 1,
        hasBoundingBox,
      },
      href: (el as HTMLAnchorElement).href || el.getAttribute?.("href") || undefined,
      value: (el as HTMLInputElement).value ?? undefined,
      rect: rect ? { x: Math.round(rect.x), y: Math.round(rect.y), width: Math.round(rect.width), height: Math.round(rect.height) } : undefined,
    };
  };

  return (async () => {
    try {
      if (action === "wait") {
        const deadline = Date.now() + Math.max(100, timeout_ms || 5000);
        while (Date.now() < deadline) {
          const found = document.querySelector(selector);
          if (found) {
            return { ok: true, action, selector, found: true, element: summarizeElement(found) };
          }
          await new Promise((r) => setTimeout(r, 100));
        }
        return { ok: false, error: `Timed out after ${timeout_ms}ms waiting for selector: ${selector}` };
      }

      if (action === "query_all") {
        const nodes = Array.from(document.querySelectorAll(selector)).slice(0, Math.max(1, limit || 50));
        return {
          ok: true,
          action,
          selector,
          count: nodes.length,
          elements: nodes.map(summarizeElement),
        };
      }

      const el = document.querySelector(selector);
      if (!el) {
        return { ok: false, error: `No element matched selector: ${selector}` };
      }

      switch (action) {
        case "text":
          return { ok: true, action, selector, text: (el.textContent ?? "").trim() };
        case "html":
          return { ok: true, action, selector, html: el.innerHTML ?? "" };
        case "attribute":
          return {
            ok: true,
            action,
            selector,
            attribute: attribute_name,
            value: attribute_name ? el.getAttribute(attribute_name) : null,
          };
        case "click":
          if (typeof (el as HTMLElement).click === "function") {
            (el as HTMLElement).click();
          } else {
            el.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
          }
          return { ok: true, action, selector, clicked: true, element: summarizeElement(el) };
        case "value": {
          const inputEl = el as HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement;
          if (value !== undefined) {
            inputEl.value = value;
            inputEl.dispatchEvent(new Event("input", { bubbles: true }));
            inputEl.dispatchEvent(new Event("change", { bubbles: true }));
          }
          return { ok: true, action, selector, value: inputEl.value ?? "" };
        }
        default:
          return { ok: true, action, selector, element: summarizeElement(el) };
      }
    } catch (err) {
      return { ok: false, error: err instanceof Error ? err.message : String(err) };
    }
  })();
}

async function handleDomQuery(params: Record<string, unknown>): Promise<ProtocolResult> {
  const scriptingApi = globalThis.chrome?.scripting;
  if (!scriptingApi?.executeScript) throw new Error("chrome.scripting.executeScript is unavailable");
  const tabId = Number(params.tab_id);
  if (!Number.isFinite(tabId)) throw new Error("tab_id is required");
  const selector = typeof params.selector === "string" ? params.selector.trim() : "";
  if (!selector) throw new Error("selector is required");

  const validActions = new Set(["query_all", "text", "html", "attribute", "click", "value", "wait"]);
  const rawAction = typeof params.action === "string" ? params.action : "query_all";
  const action = (validActions.has(rawAction) ? rawAction : "query_all") as DomQueryArgs["action"];

  const queryArgs: DomQueryArgs = {
    selector,
    action,
    attribute_name: typeof params.attribute_name === "string" ? params.attribute_name : "",
    value: typeof params.value === "string" ? params.value : "",
    limit: typeof params.limit === "number" && params.limit > 0 ? params.limit : 50,
    timeout_ms: typeof params.timeout_ms === "number" && params.timeout_ms > 0 ? params.timeout_ms : 5_000,
  };

  const results = await scriptingApi.executeScript({
    target: { tabId },
    world: "ISOLATED" as chrome.scripting.ExecutionWorld,
    func: domQueryRunner,
    args: [queryArgs],
  });

  const res = results?.[0]?.result as Record<string, unknown> | undefined;
  if (!res) {
    throw new Error("DOM query returned no result");
  }
  if (res.ok === false) {
    throw new Error(typeof res.error === "string" ? res.error : "DOM query failed");
  }
  return res as ProtocolResult;
}

async function handleOpenTab(params: Record<string, unknown>): Promise<ProtocolResult> {
  const tabsApi = globalThis.chrome?.tabs;
  if (!tabsApi?.create) throw new Error("chrome.tabs.create is unavailable");
  const url = typeof params.url === "string" && params.url.trim() ? params.url.trim() : "about:blank";
  const active = typeof params.active === "boolean" ? params.active : true;
  const windowId = typeof params.window_id === "number" ? params.window_id : undefined;

  const created = await tabsApi.create({
    url,
    active,
    ...(windowId != null ? { windowId } : {}),
  });
  return {
    ...formatTabInfo(created),
    tab_id: created.id ?? 0,
    window_id: created.windowId ?? 0,
  };
}

async function handleNavigateTab(params: Record<string, unknown>): Promise<ProtocolResult> {
  const tabsApi = globalThis.chrome?.tabs;
  if (!tabsApi?.update) throw new Error("chrome.tabs.update is unavailable");
  const tabId = Number(params.tab_id);
  if (!Number.isFinite(tabId)) throw new Error("tab_id is required");
  const url = typeof params.url === "string" ? params.url.trim() : "";
  if (!url) throw new Error("url is required");

  const waitUntil = params.wait_until === "loading" ? "loading" : "complete";
  const timeoutMs = typeof params.timeout_ms === "number" && params.timeout_ms > 0 ? params.timeout_ms : 15_000;

  const updated = await tabsApi.update(tabId, { url });
  if (
    waitUntil === "complete" &&
    updated?.status !== "complete" &&
    tabsApi.onUpdated?.addListener &&
    tabsApi.onUpdated?.removeListener
  ) {
    await new Promise<void>((resolve) => {
      let timer: ReturnType<typeof setTimeout> | null = null;
      const listener = (changedTabId: number, changeInfo: { status?: string }) => {
        if (changedTabId === tabId && changeInfo.status === "complete") {
          cleanup();
          resolve();
        }
      };
      const cleanup = () => {
        if (timer) clearTimeout(timer);
        tabsApi.onUpdated.removeListener(listener);
      };
      timer = setTimeout(() => {
        cleanup();
        resolve();
      }, timeoutMs);
      tabsApi.onUpdated.addListener(listener);
    });
  }

  const finalTab =
    waitUntil === "complete" && tabsApi.get
      ? await tabsApi.get(tabId)
      : (updated ?? (tabsApi.get ? await tabsApi.get(tabId) : null));
  return {
    ...formatTabInfo(finalTab ?? { id: tabId, url, title: "", windowId: 0, active: true }),
    url: finalTab?.url || url,
    status: finalTab?.status ?? "complete",
  };
}

async function handleReloadTab(params: Record<string, unknown>): Promise<ProtocolResult> {
  const tabsApi = globalThis.chrome?.tabs;
  if (!tabsApi?.reload) throw new Error("chrome.tabs.reload is unavailable");
  const tabId = Number(params.tab_id);
  if (!Number.isFinite(tabId)) throw new Error("tab_id is required");
  const bypassCache = Boolean(params.bypass_cache);

  await tabsApi.reload(tabId, { bypassCache });
  return {
    reloaded: true,
    tab_id: tabId,
    bypass_cache: bypassCache,
  };
}

async function handleCloseTab(params: Record<string, unknown>): Promise<ProtocolResult> {
  const tabsApi = globalThis.chrome?.tabs;
  if (!tabsApi?.remove) throw new Error("chrome.tabs.remove is unavailable");
  const ids: number[] = [];
  if (Array.isArray(params.tab_ids)) {
    for (const raw of params.tab_ids) {
      const n = Number(raw);
      if (Number.isFinite(n)) ids.push(n);
    }
  }
  if (params.tab_id != null) {
    const n = Number(params.tab_id);
    if (Number.isFinite(n) && !ids.includes(n)) ids.push(n);
  }
  if (ids.length === 0) {
    throw new Error("tab_id or tab_ids is required");
  }
  await tabsApi.remove(ids);
  return {
    closed: true,
    tab_ids: ids,
  };
}

async function handleReloadSelf(params: Record<string, unknown>): Promise<ProtocolResult> {
  const runtimeApi = globalThis.chrome?.runtime;
  if (typeof runtimeApi?.reload !== "function") {
    throw new Error("chrome.runtime.reload is unavailable");
  }
  const rawDelay = typeof params.delay_ms === "number" && Number.isFinite(params.delay_ms) ? params.delay_ms : 50;
  const delayMs = Math.min(2000, Math.max(10, Math.round(rawDelay)));
  const buildHash = typeof MODCDP_BUILD_HASH === "string" ? MODCDP_BUILD_HASH : "dev";

  setTimeout(() => {
    runtimeApi.reload();
  }, delayMs);

  return {
    reloading: true,
    delay_ms: delayMs,
    extension_id: runtimeApi.id ?? "",
    build_hash: buildHash,
  };
}

export async function executeNativeModMethod(
  method: string,
  rawParams: ProtocolParams = {},
  options: NativeModExecutionOptions = {},
): Promise<ProtocolResult> {
  const params = (rawParams && typeof rawParams === "object" ? rawParams : {}) as Record<string, unknown>;
  switch (method) {
    case "Mod.getActiveTab":
      return handleGetActiveTab();
    case "Mod.findTabsByTitle":
      return handleFindTabsByTitle(params);
    case "Mod.focusTab":
      return handleFocusTab(params);
    case "Mod.captureActiveTabScreenshot":
      return handleCaptureActiveTabScreenshot(params);
    case "Mod.evalInTab":
      return handleEvalInTab(params, options);
    case "Mod.domQuery":
      return handleDomQuery(params);
    case "Mod.openTab":
      return handleOpenTab(params);
    case "Mod.navigateTab":
      return handleNavigateTab(params);
    case "Mod.reloadTab":
      return handleReloadTab(params);
    case "Mod.closeTab":
      return handleCloseTab(params);
    case "Mod.reloadSelf":
      return handleReloadSelf(params);
    default:
      throw new Error(`Unsupported native Mod method: ${method}`);
  }
}
