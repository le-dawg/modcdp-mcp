// MODCDP_TS_ONLY: DO NOT TRANSLATE THIS FILE TO OTHER LANGUAGES.
// Reason: only runs in browser extension options page.

interface StatusNode {
  type?: string;
  config?: Record<string, unknown>;
  state?: Record<string, unknown>;
  children?: Record<string, StatusNode>;
}

const out = document.getElementById("out");
const aliasInput = document.getElementById("profile-alias") as HTMLInputElement | null;
const saveAliasBtn = document.getElementById("save-alias") as HTMLButtonElement | null;
const aliasStatus = document.getElementById("alias-status");

function renderObject(title: string, value: unknown) {
  const details = document.createElement("details");
  details.open = true;
  const summary = document.createElement("summary");
  summary.textContent = title;
  details.append(summary);
  const pre = document.createElement("pre");
  pre.textContent = JSON.stringify(value ?? {}, null, 2);
  details.append(pre);
  return details;
}

function renderNode(node: StatusNode) {
  const section = document.createElement("section");
  const heading = document.createElement("h2");
  heading.textContent = node.type ?? "Unknown";
  section.append(heading);
  section.append(renderObject("config", node.config ?? {}));
  section.append(renderObject("state", node.state ?? {}));
  for (const [name, child] of Object.entries(node.children ?? {})) {
    const childSection = renderNode(child);
    const label = document.createElement("h3");
    label.textContent = name;
    childSection.prepend(label);
    section.append(childSection);
  }
  return section;
}

function loadStatus() {
  if (!out) return;
  chrome.runtime.sendMessage({ type: "modcdp.config.status" }, (status?: StatusNode) => {
    out.replaceChildren(
      renderNode(status || { type: "Error", state: { error: chrome.runtime.lastError?.message ?? "No status" } }),
    );
  });
}

function loadAlias() {
  if (!aliasInput || !chrome.storage?.local) return;
  chrome.storage.local.get(["modcdp_profile_alias", "modcdp_instance_id"], (res) => {
    if (typeof res?.modcdp_profile_alias === "string") {
      aliasInput.value = res.modcdp_profile_alias;
    }
    if (aliasStatus && typeof res?.modcdp_instance_id === "string") {
      aliasStatus.textContent = `Instance ID: ${res.modcdp_instance_id}`;
    }
  });
}

function saveAlias() {
  if (!aliasInput || !chrome.storage?.local) return;
  const val = aliasInput.value.trim();
  chrome.storage.local.set({ modcdp_profile_alias: val }, () => {
    if (aliasStatus) {
      aliasStatus.textContent = val ? `Saved profile_alias = "${val}"` : "Cleared profile_alias";
    }
    loadStatus();
  });
}

const refreshBtn = document.getElementById("refresh");
if (refreshBtn) {
  refreshBtn.onclick = loadStatus;
}
if (saveAliasBtn) {
  saveAliasBtn.onclick = saveAlias;
}

loadAlias();
loadStatus();
setInterval(loadStatus, 5_000);
export {};
