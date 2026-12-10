// MODCDP_TS_ONLY: DO NOT TRANSLATE THIS FILE TO OTHER LANGUAGES.
// Reason: not needed by Stagehand (exotic transport).
import {
  CdpCommandMessageSchema,
  type CdpCommandMessage,
  type CdpEventMessage,
  type CdpResponseMessage,
} from "../types/modcdp.js";
import { resolveProfileIdentity } from "../identity/profile_identity.js";
import { DownstreamTransport } from "./DownstreamTransport.js";
import { z } from "zod";

declare const MODCDP_BRIDGE_PORT: number | undefined;

const DEFAULT_REVERSE_BRIDGE_RECONNECT_INTERVAL_MS = 1_000;
const MAX_REVERSE_BRIDGE_RECONNECT_INTERVAL_MS = 30_000;
const HEALTHY_CONNECTION_RESET_MS = 10_000;
const DEFAULT_BRIDGE_PORT = typeof MODCDP_BRIDGE_PORT === "number" ? MODCDP_BRIDGE_PORT : 29292;
const DEFAULT_REVERSE_BRIDGE_URL = `ws://127.0.0.1:${DEFAULT_BRIDGE_PORT}`;

export function computeReconnectDelayMs(
  attempt: number,
  baseDelayMs = DEFAULT_REVERSE_BRIDGE_RECONNECT_INTERVAL_MS,
  maxDelayMs = MAX_REVERSE_BRIDGE_RECONNECT_INTERVAL_MS,
  randFn: () => number = Math.random,
): number {
  const exp = Math.min(maxDelayMs, baseDelayMs * Math.pow(2, Math.max(0, attempt)));
  const jitter = 0.75 + randFn() * 0.5;
  return Math.round(exp * jitter);
}

const ReverseWSDownstreamTransportConfigSchema = z
  .object({
    downstream_reversews_url: z.string().default(DEFAULT_REVERSE_BRIDGE_URL),
    reconnect_interval_ms: z.number().positive().default(DEFAULT_REVERSE_BRIDGE_RECONNECT_INTERVAL_MS),
  })
  .strict();

class ReverseWSDownstreamTransport extends DownstreamTransport {
  readonly name = "reversews" as const;
  config: z.infer<typeof ReverseWSDownstreamTransportConfigSchema> = ReverseWSDownstreamTransportConfigSchema.parse({});

  private started = false;
  private socket: WebSocket | null = null;
  private reconnect_timer: ReturnType<typeof setTimeout> | null = null;
  private healthy_reset_timer: ReturnType<typeof setTimeout> | null = null;
  private reconnect_attempt = 0;
  private storage_listener_registered = false;

  private readonly socket_from_request = new WeakMap<CdpCommandMessage, WebSocket>();

  get connected() {
    return this.socket?.readyState === WebSocket.OPEN;
  }

  start(endpoint?: string, config: z.input<typeof ReverseWSDownstreamTransportConfigSchema> = {}) {
    this.config = ReverseWSDownstreamTransportConfigSchema.parse({
      ...config,
      ...(endpoint ? { downstream_reversews_url: endpoint } : {}),
    });
    if (!/^wss?:\/\//i.test(this.config.downstream_reversews_url)) {
      throw new Error(
        `reverse proxy endpoint must be a ws:// or wss:// URL, got ${this.config.downstream_reversews_url}.`,
      );
    }
    this.started = true;
    this.registerStorageAliasListener();
    void this.connect(this.config.downstream_reversews_url).catch(() => {
      this.scheduleReconnect();
    });
    return {
      downstream_reversews_url: this.config.downstream_reversews_url,
      reconnect_interval_ms: this.config.reconnect_interval_ms,
      connecting: true,
    };
  }

  startPollingForClients() {
    return this.start();
  }

  stop(reason = "stopped") {
    const downstream_reversews_url = this.started ? this.config.downstream_reversews_url : null;
    this.started = false;
    if (this.reconnect_timer) {
      clearTimeout(this.reconnect_timer);
      this.reconnect_timer = null;
    }
    if (this.healthy_reset_timer) {
      clearTimeout(this.healthy_reset_timer);
      this.healthy_reset_timer = null;
    }
    this.reconnect_attempt = 0;
    const socket = this.socket;
    this.socket = null;
    if (socket?.readyState === WebSocket.OPEN || socket?.readyState === WebSocket.CONNECTING) {
      socket.close(1000, reason);
    }
    this.emitDisconnect();
    return { downstream_reversews_url, stopped: true, reason };
  }

  sendResponse(request: CdpCommandMessage, response: CdpResponseMessage) {
    const socket = this.socket_from_request.get(request);
    if (socket?.readyState !== WebSocket.OPEN) return false;
    socket.send(JSON.stringify(response));
    this.socket_from_request.delete(request);
    return true;
  }

  sendEvent(message: CdpEventMessage) {
    if (this.socket?.readyState !== WebSocket.OPEN) return 0;
    this.socket.send(JSON.stringify(message));
    return 1;
  }

  status() {
    return {
      connected: this.connected,
      config: this.started ? this.config : {},
    };
  }

  private registerStorageAliasListener() {
    if (this.storage_listener_registered) return;
    const onChanged = globalThis.chrome?.storage?.onChanged;
    if (!onChanged?.addListener) return;
    this.storage_listener_registered = true;
    onChanged.addListener((changes, areaName) => {
      if (areaName !== "local" || !changes.modcdp_profile_alias) return;
      if (this.socket?.readyState === WebSocket.OPEN) {
        void this.sendHello(this.socket);
      }
    });
  }

  private async sendHello(ws: WebSocket) {
    try {
      const identity = await resolveProfileIdentity();
      if (ws.readyState !== WebSocket.OPEN) return;
      ws.send(
        JSON.stringify({
          type: "modcdp.reverse.hello",
          role: "extension-service-worker",
          version: 1,
          instance_id: identity.instance_id,
          session_nonce: identity.session_nonce,
          browser: identity.browser_tag,
          browser_tag: identity.browser_tag,
          browser_brand: identity.browser_brand,
          browser_version: identity.browser_version,
          extension_id: identity.extension_id,
          ext_version: identity.ext_version,
          build_hash: identity.build_hash,
          email: identity.email,
          gaia_id: identity.gaia_id,
          profile_alias: identity.profile_alias,
          user_agent: identity.user_agent,
        }),
      );
    } catch {
      // Socket close/error handler will schedule reconnect if needed
    }
  }

  private scheduleReconnect() {
    if (!this.started) return;
    if (this.reconnect_timer) return;
    const delayMs = computeReconnectDelayMs(
      this.reconnect_attempt,
      this.config.reconnect_interval_ms,
      MAX_REVERSE_BRIDGE_RECONNECT_INTERVAL_MS,
    );
    this.reconnect_attempt += 1;
    this.reconnect_timer = setTimeout(() => {
      this.reconnect_timer = null;
      if (!this.started) return;
      void this.connect(this.config.downstream_reversews_url).catch(() => {});
    }, delayMs);
  }

  private async connect(endpoint: string) {
    if (this.socket?.readyState === WebSocket.OPEN || this.socket?.readyState === WebSocket.CONNECTING) {
      return {
        downstream_reversews_url: endpoint,
        connected: this.socket.readyState === WebSocket.OPEN,
      };
    }

    const ws = new WebSocket(endpoint);
    this.socket = ws;
    ws.addEventListener("open", () => {
      if (this.healthy_reset_timer) {
        clearTimeout(this.healthy_reset_timer);
      }
      this.healthy_reset_timer = setTimeout(() => {
        if (this.socket === ws && ws.readyState === WebSocket.OPEN) {
          this.reconnect_attempt = 0;
        }
      }, HEALTHY_CONNECTION_RESET_MS);
      void this.sendHello(ws);
    });
    ws.addEventListener("message", (event) => {
      this.reconnect_attempt = 0;
      void this.handleMessage(ws, event.data);
    });
    ws.addEventListener("error", () => {
      if (this.healthy_reset_timer) {
        clearTimeout(this.healthy_reset_timer);
        this.healthy_reset_timer = null;
      }
      if (this.socket === ws) {
        this.socket = null;
        this.emitDisconnect();
      }
      this.scheduleReconnect();
    });
    ws.addEventListener("close", () => {
      if (this.healthy_reset_timer) {
        clearTimeout(this.healthy_reset_timer);
        this.healthy_reset_timer = null;
      }
      if (this.socket === ws) {
        this.socket = null;
        this.emitDisconnect();
      }
      this.scheduleReconnect();
    });
    return { downstream_reversews_url: endpoint, connected: false };
  }

  private async handleMessage(ws: WebSocket, data: unknown) {
    const message = CdpCommandMessageSchema.parse(JSON.parse(typeof data === "string" ? data : String(data)));
    this.socket_from_request.set(message, ws);
    await this.handleRequest(message);
  }
}

export {
  DEFAULT_REVERSE_BRIDGE_RECONNECT_INTERVAL_MS,
  MAX_REVERSE_BRIDGE_RECONNECT_INTERVAL_MS,
  ReverseWSDownstreamTransport,
};
