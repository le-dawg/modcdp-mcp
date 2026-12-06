declare const MODCDP_BROWSER_TAG: string | undefined;
declare const MODCDP_BUILD_HASH: string | undefined;

export interface ProfileIdentity {
  instance_id: string;
  session_nonce: number;
  browser_tag: "main" | "dev";
  browser_brand: "chrome" | "chrome-dev" | "edge" | "chromium";
  browser_version: string;
  extension_id: string;
  ext_version: string;
  build_hash: string;
  email: string;
  gaia_id: string;
  profile_alias: string;
  user_agent: string;
}

const SESSION_NONCE = Date.now() * 1000 + Math.floor(Math.random() * 1000);

function generateUUIDv4(): string {
  if (typeof globalThis.crypto?.randomUUID === "function") {
    return globalThis.crypto.randomUUID();
  }
  return "xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx".replace(/[xy]/g, (c) => {
    const r = (Math.random() * 16) | 0;
    const v = c === "x" ? r : (r & 0x3) | 0x8;
    return v.toString(16);
  });
}

export function detectBrowserBrand(
  userAgent: string,
  brands: Array<{ brand: string; version?: string }> | undefined,
  browserTag: "main" | "dev",
): "chrome" | "chrome-dev" | "edge" | "chromium" {
  const brandNames = (brands ?? []).map((b) => b.brand).join(" ");
  const combined = `${brandNames} ${userAgent}`;
  if (/Microsoft Edge|Edg\//i.test(combined)) {
    return "edge";
  }
  if (browserTag === "dev" && /Google Chrome|Chrome\//i.test(combined)) {
    return "chrome-dev";
  }
  if (/Google Chrome|Chrome\//i.test(combined)) {
    return "chrome";
  }
  return "chromium";
}

export function extractBrowserVersion(userAgent: string): string {
  const edgeMatch = userAgent.match(/Edg\/([\d.]+)/);
  if (edgeMatch?.[1]) return edgeMatch[1];
  const chromeMatch = userAgent.match(/Chrome\/([\d.]+)/);
  if (chromeMatch?.[1]) return chromeMatch[1];
  return "";
}

async function readStorageLocal(keys: string[]): Promise<Record<string, unknown>> {
  const storage = globalThis.chrome?.storage?.local;
  if (!storage?.get) return {};
  try {
    return await new Promise<Record<string, unknown>>((resolve) => {
      let settled = false;
      const done = (val: Record<string, unknown> | undefined) => {
        if (!settled) {
          settled = true;
          resolve(val ?? {});
        }
      };
      const maybePromise: unknown = storage.get(keys, done);
      if (maybePromise && typeof (maybePromise as Promise<Record<string, unknown>>).then === "function") {
        (maybePromise as Promise<Record<string, unknown>>).then(done).catch(() => done({}));
      }
    });
  } catch {
    return {};
  }
}

async function writeStorageLocal(items: Record<string, unknown>): Promise<void> {
  const storage = globalThis.chrome?.storage?.local;
  if (!storage?.set) return;
  try {
    await new Promise<void>((resolve) => {
      let settled = false;
      const done = () => {
        if (!settled) {
          settled = true;
          resolve();
        }
      };
      const maybePromise: unknown = storage.set(items, done);
      if (maybePromise && typeof (maybePromise as Promise<void>).then === "function") {
        (maybePromise as Promise<void>).then(done).catch(done);
      }
    });
  } catch {
    // Ignore storage write failures
  }
}

async function readProfileUserInfo(): Promise<{ email: string; id: string }> {
  const identity = globalThis.chrome?.identity;
  if (!identity?.getProfileUserInfo) return { email: "", id: "" };
  try {
    return await new Promise<{ email: string; id: string }>((resolve) => {
      let settled = false;
      const done = (info?: { email?: string; id?: string }) => {
        if (!settled) {
          settled = true;
          resolve({
            email: typeof info?.email === "string" ? info.email : "",
            id: typeof info?.id === "string" ? info.id : "",
          });
        }
      };
      const maybePromise: unknown = identity.getProfileUserInfo(
        { accountStatus: "ANY" as chrome.identity.AccountStatus },
        done,
      );
      if (maybePromise && typeof (maybePromise as Promise<{ email?: string; id?: string }>).then === "function") {
        (maybePromise as Promise<{ email?: string; id?: string }>).then(done).catch(() => done());
      }
    });
  } catch {
    return { email: "", id: "" };
  }
}

export async function resolveProfileIdentity(): Promise<ProfileIdentity> {
  const stored = await readStorageLocal(["modcdp_instance_id", "modcdp_profile_alias"]);
  let instanceId = typeof stored.modcdp_instance_id === "string" && stored.modcdp_instance_id.trim()
    ? stored.modcdp_instance_id.trim()
    : "";
  if (!instanceId) {
    instanceId = generateUUIDv4();
    await writeStorageLocal({ modcdp_instance_id: instanceId });
  }
  const profileAlias = typeof stored.modcdp_profile_alias === "string" ? stored.modcdp_profile_alias.trim() : "";
  const userInfo = await readProfileUserInfo();

  const rawTag = typeof MODCDP_BROWSER_TAG === "string" ? MODCDP_BROWSER_TAG : "main";
  const browserTag: "main" | "dev" = rawTag === "dev" ? "dev" : "main";
  const buildHash = typeof MODCDP_BUILD_HASH === "string" ? MODCDP_BUILD_HASH : "";

  const nav = globalThis.navigator as (Navigator & { userAgentData?: { brands?: Array<{ brand: string; version?: string }> } }) | undefined;
  const userAgent = nav?.userAgent ?? "";
  const brands = nav?.userAgentData?.brands;
  const browserBrand = detectBrowserBrand(userAgent, brands, browserTag);
  const browserVersion = extractBrowserVersion(userAgent);

  const extensionId = globalThis.chrome?.runtime?.id ?? "mdedooklbnfejodmnhmkdpkaedafkehf";
  const extVersion = globalThis.chrome?.runtime?.getManifest?.()?.version ?? "0.2.0";

  return {
    instance_id: instanceId,
    session_nonce: SESSION_NONCE,
    browser_tag: browserTag,
    browser_brand: browserBrand,
    browser_version: browserVersion,
    extension_id: extensionId,
    ext_version: extVersion,
    build_hash: buildHash,
    email: userInfo.email,
    gaia_id: userInfo.id,
    profile_alias: profileAlias,
    user_agent: userAgent,
  };
}
