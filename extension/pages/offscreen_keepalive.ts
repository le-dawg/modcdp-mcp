// MODCDP_TS_ONLY: DO NOT TRANSLATE THIS FILE TO OTHER LANGUAGES.
// Reason: only runs in browser offscreen document.
export const MODCDP_OFFSCREEN_KEEPALIVE_PORT = "ModCDPOffscreenKeepAlive";
export const KEEPALIVE_INTERVAL_MS = 25_000;
export const RECONNECT_DELAY_MS = 1_000;

let port: chrome.runtime.Port | null = null;

function sendKeepAlive() {
  try {
    port?.postMessage({ type: "ModCDPOffscreenKeepAlive", at: Date.now() });
  } catch {
    // Ignore disconnected port errors; onDisconnect triggers reconnect
  }
}

function connectKeepAlivePort() {
  try {
    port = chrome.runtime.connect({ name: MODCDP_OFFSCREEN_KEEPALIVE_PORT });
    port.onDisconnect.addListener(() => {
      port = null;
      setTimeout(connectKeepAlivePort, RECONNECT_DELAY_MS);
    });
    sendKeepAlive();
  } catch {
    setTimeout(connectKeepAlivePort, RECONNECT_DELAY_MS);
  }
}

connectKeepAlivePort();
setInterval(sendKeepAlive, KEEPALIVE_INTERVAL_MS);
