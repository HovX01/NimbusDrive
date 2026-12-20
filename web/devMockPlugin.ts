import fs from "node:fs";
import http from "node:http";
import path from "node:path";
import type { Plugin } from "vite";

type MockNode = {
  id: string;
  parent_id: string;
  name: string;
  type: "file" | "folder";
  mime_type: string;
  size: number;
  status: string;
  trashed?: boolean;
  assetKey?: string;
  textContent?: string;
  created_at: string;
};

type MockShare = {
  link: {
    id: string;
    token: string;
    node_id: string;
    created_at: string;
    download_count: number;
  };
  url: string;
};

const ASSET_FILES: Record<string, string> = {
  tokyo: "nimbus_tokyo_dusk_1796901640581.jpg",
  alpine: "nimbus_alpine_lake_1796901650119.jpg",
  desk: "nimbus_studio_desk_1796901628669.jpg",
  coast: "nimbus_coastal_cliff_1796901643878.jpg",
};

function probeGoBackend(): Promise<boolean> {
  return new Promise((resolve) => {
    const req = http.get({ host: "127.0.0.1", port: 9090, path: "/health", timeout: 250 }, (res) => {
      res.resume();
      resolve(res.statusCode !== undefined && res.statusCode < 500);
    });
    req.on("error", () => resolve(false));
    req.on("timeout", () => {
      req.destroy();
      resolve(false);
    });
  });
}

function readJsonBody(req: http.IncomingMessage): Promise<Record<string, unknown>> {
  return new Promise((resolve) => {
    const chunks: Buffer[] = [];
    req.on("data", (c: Buffer) => chunks.push(c));
    req.on("end", () => {
      try {
        const raw = Buffer.concat(chunks).toString("utf8");
        resolve(raw ? (JSON.parse(raw) as Record<string, unknown>) : {});
      } catch {
        resolve({});
      }
    });
    req.on("error", () => resolve({}));
  });
}

function readRawBody(req: http.IncomingMessage): Promise<Buffer> {
  return new Promise((resolve) => {
    const chunks: Buffer[] = [];
    req.on("data", (c: Buffer) => chunks.push(c));
    req.on("end", () => resolve(Buffer.concat(chunks)));
    req.on("error", () => resolve(Buffer.alloc(0)));
  });
}

function sendJson(res: http.ServerResponse, status: number, payload: unknown) {
  res.statusCode = status;
  res.setHeader("Content-Type", "application/json; charset=utf-8");
  res.end(JSON.stringify(payload));
}

function buildRecentDays(count: number) {
  const bytesPattern = [
    145_000_000, 320_000_000, 92_000_000, 580_000_000, 210_000_000,
    430_000_000, 740_000_000, 185_000_000, 620_000_000, 290_000_000,
    510_000_000, 890_000_000, 340_000_000, 675_000_000,
  ];
  const filesPattern = [4, 11, 3, 18, 7, 14, 23, 6, 19, 9, 15, 29, 12, 21];
  const now = new Date();
  const out = [];
  for (let i = count - 1; i >= 0; i--) {
    const d = new Date(now);
    d.setDate(now.getDate() - i);
    const idx = (count - 1 - i) % bytesPattern.length;
    out.push({
      day: d.toISOString().slice(0, 10),
      bytes: bytesPattern[idx],
      count: filesPattern[idx],
    });
  }
  return out;
}

export function nimbusDemoBackendPlugin(): Plugin {
  let goCheckedAt = 0;
  let goAlive = false;

  const user = {
    telegram_id: 90482104,
    username: "alexchen",
    first_name: "Alex",
    phone: "+1 415 555 0194",
    has_avatar: false,
  };

  let signedOut = false;

  const nodes: MockNode[] = [
    { id: "fld-travel", parent_id: "root", name: "Tokyo & Kyoto 2026", type: "folder", mime_type: "", size: 0, status: "ready", created_at: "2026-11-12T08:30:00Z" },
    { id: "fld-studio", parent_id: "root", name: "Studio Projects", type: "folder", mime_type: "", size: 0, status: "ready", created_at: "2026-11-18T14:20:00Z" },
    { id: "fld-nordics", parent_id: "root", name: "Nordic Landscapes", type: "folder", mime_type: "", size: 0, status: "ready", created_at: "2026-11-24T10:15:00Z" },
    { id: "fld-coast", parent_id: "root", name: "Coastal Archive", type: "folder", mime_type: "", size: 0, status: "ready", created_at: "2026-12-01T16:40:00Z" },

    { id: "file-tokyo-dusk", parent_id: "root", name: "Shibuya_Crossing_Dusk.jpg", type: "file", mime_type: "image/jpeg", size: 8_420_000, status: "ready", assetKey: "tokyo", created_at: "2026-12-09T19:45:00Z" },
    { id: "file-alpine-lake", parent_id: "root", name: "Lofoten_Glacial_Dawn.jpg", type: "file", mime_type: "image/jpeg", size: 11_280_000, status: "ready", assetKey: "alpine", created_at: "2026-12-08T07:12:00Z" },
    { id: "file-studio-desk", parent_id: "root", name: "Workspace_Morning_Light.jpg", type: "file", mime_type: "image/jpeg", size: 6_910_000, status: "ready", assetKey: "desk", created_at: "2026-12-07T09:05:00Z" },
    { id: "file-coast-reel", parent_id: "root", name: "Faroe_Cliffs_4K_Aerial.mp4", type: "file", mime_type: "video/mp4", size: 428_500_000, status: "ready", assetKey: "coast", created_at: "2026-12-06T17:30:00Z" },
    { id: "file-architecture-notes", parent_id: "root", name: "Nimbus_Architecture_Notes.md", type: "file", mime_type: "text/markdown", size: 14_820, status: "ready", textContent: "# Nimbus Personal Cloud\n\n- Encrypted chunked uploads to private Telegram channels\n- Local SQLite index with FTS5 full-text search\n- S3-compatible gateway for rclone, rustic, and restic\n- Zero external cloud lock-in\n", created_at: "2026-12-05T11:20:00Z" },
    { id: "file-podcast-mix", parent_id: "root", name: "Ambient_Focus_Session.m4a", type: "file", mime_type: "audio/mp4", size: 54_300_000, status: "ready", created_at: "2026-12-04T22:10:00Z" },
    { id: "file-q4-report", parent_id: "root", name: "Q4_Infrastructure_Audit.pdf", type: "file", mime_type: "application/pdf", size: 3_420_000, status: "ready", created_at: "2026-12-03T15:00:00Z" },
    { id: "file-backup-tar", parent_id: "root", name: "dotfiles-2026-12.tar.gz", type: "file", mime_type: "application/gzip", size: 18_700_000, status: "ready", created_at: "2026-12-02T12:00:00Z" },

    { id: "file-tokyo-inside", parent_id: "fld-travel", name: "Shibuya_Rain_Reflection.jpg", type: "file", mime_type: "image/jpeg", size: 9_150_000, status: "ready", assetKey: "tokyo", created_at: "2026-11-12T09:00:00Z" },
    { id: "file-studio-inside", parent_id: "fld-studio", name: "Desk_Setup_Draft.jpg", type: "file", mime_type: "image/jpeg", size: 7_240_000, status: "ready", assetKey: "desk", created_at: "2026-11-18T14:30:00Z" },
    { id: "file-nordics-inside", parent_id: "fld-nordics", name: "Alpine_Mirror_Lake.jpg", type: "file", mime_type: "image/jpeg", size: 12_640_000, status: "ready", assetKey: "alpine", created_at: "2026-11-24T10:25:00Z" },
    { id: "file-coast-inside", parent_id: "fld-coast", name: "Basalt_Shoreline_Sunset.jpg", type: "file", mime_type: "image/jpeg", size: 10_420_000, status: "ready", assetKey: "coast", created_at: "2026-12-01T16:55:00Z" },

    { id: "trash-old-export", parent_id: "root", name: "Draft_Render_v1_old.mp4", type: "file", mime_type: "video/mp4", size: 312_000_000, status: "ready", trashed: true, assetKey: "coast", created_at: "2026-11-20T18:00:00Z" },
    { id: "trash-scratch-note", parent_id: "root", name: "scratchpad_temp.txt", type: "file", mime_type: "text/plain", size: 2_048, status: "ready", trashed: true, textContent: "Temporary scratch notes.", created_at: "2026-11-22T08:15:00Z" },
  ];

  const shares = new Map<string, MockShare[]>();
  const s3Buckets = [
    { name: "photos-archive", created_at: "2026-09-14T10:00:00Z", credential_id: "cred-primary", credential_label: "Primary", primary: true },
    { name: "macbook-restic", created_at: "2026-10-03T15:22:00Z", credential_id: "cred-laptop", credential_label: "MacBook Backup", primary: false },
    { name: "media-renders", created_at: "2026-11-19T09:10:00Z", credential_id: "cred-primary", credential_label: "Primary", primary: true },
  ];
  const s3Credentials = [
    { id: "cred-primary", label: "Primary", access_key: "NIMBUS_AK_DEMO_ACCESS_KEY_1", secret_key: "mock-secret-key-primary-demo", read_only: false, primary: true },
    { id: "cred-laptop", label: "MacBook Backup", access_key: "NIMBUS_AK_DEMO_ACCESS_KEY_2", secret_key: "mock-secret-key-laptop-demo", read_only: false, primary: false },
  ];
  let s3Region = "us-east-1";

  let ipGuard = {
    mode: "monitor" as "off" | "monitor" | "enforce",
    mode_source: "ui" as "ui" | "environment",
    env_mode: "monitor" as "off" | "monitor" | "enforce",
    alert_configured: true,
    alert_channel: "Nimbus Storage",
    alert_dest: "storage" as "storage" | "saved" | "bot" | "custom",
    alert_dest_source: "environment" as "ui" | "environment",
    alert_chat_id: 0,
    alert_bot_configured: false,
    alert_bot_chat_id: "",
    alert_bot_api_url: "",
    current_ip: "198.51.100.42",
    env_allow: ["127.0.0.1", "::1"],
    env_block: [] as string[],
    trusted_proxies: ["127.0.0.1", "::1", "172.16.0.0/12"],
    trusted_proxies_source: "defaults" as "ui" | "environment" | "defaults",
    env_trusted_proxies: [] as string[],
    geo_ready: true,
    current_geo: { country_code: "US", country_name: "United States", region: "California", city: "San Francisco", asn: "AS15169", asn_org: "Cloud Edge" },
    pending_count: 1,
    entries: [
      {
        id: "ip-1",
        address: "198.51.100.42",
        decision: "allow" as "allow" | "block" | "pending",
        label: "Home Fiber",
        first_seen_at: "2026-11-01T09:00:00Z",
        last_seen_at: "2026-12-10T03:00:00Z",
        request_count: 1482,
        last_path: "/api/v1/files",
        last_user_agent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)",
        created_at: "2026-11-01T09:00:00Z",
        updated_at: "2026-12-10T03:00:00Z",
        country_code: "US",
        country_name: "United States",
        region: "California",
        city: "San Francisco",
        asn: "AS7922",
        asn_org: "Fiber Broadband",
        success_count: 1482,
        failed_count: 0,
        last_status: 200,
      },
      {
        id: "ip-2",
        address: "203.0.113.88",
        decision: "pending" as "allow" | "block" | "pending",
        label: "",
        first_seen_at: "2026-12-09T21:14:00Z",
        last_seen_at: "2026-12-10T02:45:00Z",
        request_count: 14,
        last_path: "/api/v1/stats/storage",
        last_user_agent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X)",
        created_at: "2026-12-09T21:14:00Z",
        updated_at: "2026-12-10T02:45:00Z",
        country_code: "JP",
        country_name: "Japan",
        region: "Tokyo",
        city: "Shibuya",
        asn: "AS2516",
        asn_org: "KDDI Mobile",
        success_count: 14,
        failed_count: 0,
        last_status: 200,
      },
    ],
  };

  let securityState = {
    passkeys: [
      { id: "pk-1", name: "MacBook Pro Touch ID", sign_count: 42, transports: ["internal"], created_at: "2026-10-12T10:00:00Z", last_used_at: "2026-12-09T18:20:00Z" },
    ],
    totp_enabled: false,
  };

  let backupSettings = {
    enabled: true,
    endpoint: "s3.us-west-004.backblazeb2.com",
    region: "us-west-004",
    bucket: "nimbus-sqlite-snapshots",
    prefix: "daily/",
    use_ssl: true,
    path_style: false,
    credentials_configured: true,
    access_key_id_hint: "0049c8f...e21a",
  };

  const bots = [
    { id: 7001, username: "nimbus_clipper_bot", display_name: "Nimbus Clipper", has_avatar: false, allowed: true },
    { id: 7002, username: "receipt_scanner_bot", display_name: "Receipt Scanner", has_avatar: false, allowed: false },
  ];

  const socialConnections = [
    { id: "soc-1", provider: "tiktok", display_name: "Personal TikTok", connected: true, enabled: true, active: true, updated_at: "2026-12-05T10:00:00Z" },
  ];

  const contacts = [
    { id: 101, username: "saved", first_name: "Saved Messages", display_name: "Saved Messages", has_avatar: false },
    { id: 102, username: "maya_design", first_name: "Maya", last_name: "Lin", display_name: "Maya Lin", has_avatar: false },
    { id: 103, username: "nimbus_clipper_bot", first_name: "Nimbus Clipper", display_name: "Nimbus Clipper", has_avatar: false, is_bot: true },
  ];

  function buildPath(nodeId: string) {
    const trail: { id: string; name: string }[] = [];
    let cur = nodes.find((n) => n.id === nodeId);
    while (cur) {
      trail.unshift({ id: cur.id, name: cur.name });
      cur = cur.parent_id && cur.parent_id !== "root" ? nodes.find((n) => n.id === cur?.parent_id) : undefined;
    }
    trail.unshift({ id: "root", name: "My Drive" });
    return trail;
  }

  return {
    name: "nimbus-demo-backend",
    configureServer(server) {
      const assetsDir = path.resolve(server.config.root, "..", "src", "assets", "images");

      server.middlewares.use(async (req, res, next) => {
        const rawUrl = req.url ?? "";
        if (!rawUrl.startsWith("/api/v1/") && rawUrl !== "/health") {
          return next();
        }

        const now = Date.now();
        if (now - goCheckedAt > 15_000) {
          goCheckedAt = now;
          goAlive = await probeGoBackend();
        }
        if (goAlive) {
          return next();
        }

        const urlObj = new URL(rawUrl, "http://localhost:3000");
        const pathname = urlObj.pathname;
        const method = (req.method ?? "GET").toUpperCase();

        if (pathname === "/health") {
          return sendJson(res, 200, { status: "ok", mode: "preview" });
        }

        if (pathname === "/api/v1/setup/status" && method === "GET") {
          return sendJson(res, 200, {
            configured: true,
            access_key_required: false,
            passkey_available: true,
            totp_available: true,
          });
        }

        if (pathname === "/api/v1/auth/access-check" && method === "GET") {
          return sendJson(res, 200, { status: "ok" });
        }

        if (pathname === "/api/v1/auth/resume" && method === "POST") {
          if (signedOut) return sendJson(res, 401, { error: { message: "Not signed in" } });
          return sendJson(res, 200, { token: "demo-session-token", user });
        }

        if (pathname === "/api/v1/auth/me" && method === "GET") {
          if (signedOut) return sendJson(res, 401, { error: { message: "Session expired" } });
          return sendJson(res, 200, user);
        }

        if (pathname === "/api/v1/auth/logout" && method === "POST") {
          signedOut = true;
          return sendJson(res, 200, { status: "ok" });
        }

        if (pathname === "/api/v1/auth/send-code" && method === "POST") {
          return sendJson(res, 200, { phone_code_hash: "demo-hash-001" });
        }

        if (pathname === "/api/v1/auth/sign-in" && method === "POST") {
          signedOut = false;
          return sendJson(res, 200, { token: "demo-session-token", user });
        }

        if (pathname === "/api/v1/files" && method === "GET") {
          const parentId = urlObj.searchParams.get("parent_id") || "root";
          const recursive = urlObj.searchParams.get("recursive") === "true";
          const filtered = nodes.filter((n) => !n.trashed && (recursive || n.parent_id === parentId));
          filtered.sort((a, b) => {
            if (a.type !== b.type) return a.type === "folder" ? -1 : 1;
            return a.name.localeCompare(b.name);
          });
          return sendJson(res, 200, { items: filtered });
        }

        if (pathname === "/api/v1/search" && method === "GET") {
          const q = (urlObj.searchParams.get("q") || "").trim().toLowerCase();
          const matched = nodes
            .filter((n) => !n.trashed && n.name.toLowerCase().includes(q))
            .map((n, idx) => ({ ...n, path: buildPath(n.id), rank: idx + 1 }));
          return sendJson(res, 200, { items: matched });
        }

        if (pathname === "/api/v1/folders" && method === "POST") {
          const body = await readJsonBody(req);
          const name = String(body.name || "New folder").trim();
          const parent_id = String(body.parent_id || "root");
          const created: MockNode = {
            id: `fld-${Date.now()}`,
            parent_id,
            name,
            type: "folder",
            mime_type: "",
            size: 0,
            status: "ready",
            created_at: new Date().toISOString(),
          };
          nodes.unshift(created);
          return sendJson(res, 201, created);
        }

        if (pathname === "/api/v1/files/upload" && method === "POST") {
          const raw = await readRawBody(req);
          const rawStr = raw.toString("latin1");
          const nameMatch = rawStr.match(/filename="([^"]+)"/);
          const parentMatch = rawStr.match(/name="parent_id"\r\n\r\n([^\r\n]+)/);
          const typeMatch = rawStr.match(/Content-Type:\s*([^\r\n]+)/i);
          const name = nameMatch?.[1] || `upload-${Date.now()}.bin`;
          const parent_id = parentMatch?.[1]?.trim() || "root";
          const mime_type = typeMatch?.[1]?.trim() || "application/octet-stream";
          let textContent: string | undefined;
          if (mime_type.startsWith("text/")) {
            const parts = rawStr.split("\r\n\r\n");
            if (parts.length > 1) {
              textContent = parts[1].split("\r\n--")[0];
            }
          }
          const created: MockNode = {
            id: `file-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
            parent_id,
            name,
            type: "file",
            mime_type,
            size: Math.max(128, raw.length),
            status: "ready",
            textContent,
            created_at: new Date().toISOString(),
          };
          nodes.unshift(created);
          return sendJson(res, 201, created);
        }

        if (pathname === "/api/v1/files/move" && method === "POST") {
          const body = await readJsonBody(req);
          const ids = Array.isArray(body.ids) ? (body.ids as string[]) : [];
          const dest = String(body.parent_id || "root");
          for (const id of ids) {
            const found = nodes.find((n) => n.id === id);
            if (found && found.id !== dest) found.parent_id = dest;
          }
          return sendJson(res, 200, { status: "ok" });
        }

        const thumbMatch = pathname.match(/^\/api\/v1\/files\/([^/]+)\/(thumb|download)$/);
        if (thumbMatch && method === "GET") {
          const [, id, kind] = thumbMatch;
          const found = nodes.find((n) => n.id === id);
          if (!found) return sendJson(res, 404, { error: { message: "File not found" } });
          if (found.assetKey && ASSET_FILES[found.assetKey]) {
            const filePath = path.join(assetsDir, ASSET_FILES[found.assetKey]);
            if (fs.existsSync(filePath)) {
              res.statusCode = 200;
              res.setHeader("Content-Type", kind === "thumb" ? "image/jpeg" : found.mime_type.startsWith("image/") ? "image/jpeg" : "image/jpeg");
              res.setHeader("Cache-Control", "public, max-age=3600");
              fs.createReadStream(filePath).pipe(res);
              return;
            }
          }
          if (found.textContent !== undefined) {
            res.statusCode = 200;
            res.setHeader("Content-Type", "text/plain; charset=utf-8");
            res.end(found.textContent);
            return;
          }
          return sendJson(res, 404, { error: { message: "No preview bytes" } });
        }

        const shareListMatch = pathname.match(/^\/api\/v1\/files\/([^/]+)\/shares$/);
        if (shareListMatch && method === "GET") {
          return sendJson(res, 200, { items: shares.get(shareListMatch[1]) ?? [] });
        }

        const shareCreateMatch = pathname.match(/^\/api\/v1\/files\/([^/]+)\/share$/);
        if (shareCreateMatch && method === "POST") {
          const nodeId = shareCreateMatch[1];
          const tok = Math.random().toString(36).slice(2, 12);
          const item: MockShare = {
            link: { id: `sh-${Date.now()}`, token: tok, node_id: nodeId, created_at: new Date().toISOString(), download_count: 0 },
            url: `http://localhost:3000/api/v1/share/${tok}/download`,
          };
          shares.set(nodeId, [...(shares.get(nodeId) ?? []), item]);
          return sendJson(res, 201, item);
        }

        const shareRevokeMatch = pathname.match(/^\/api\/v1\/shares\/([^/]+)$/);
        if (shareRevokeMatch && method === "DELETE") {
          const shareId = shareRevokeMatch[1];
          for (const [k, list] of shares.entries()) {
            shares.set(k, list.filter((s) => s.link.id !== shareId));
          }
          return sendJson(res, 200, { status: "ok" });
        }

        const fileNodeMatch = pathname.match(/^\/api\/v1\/files\/([^/]+)$/);
        if (fileNodeMatch) {
          const id = fileNodeMatch[1];
          const found = nodes.find((n) => n.id === id);
          if (!found) return sendJson(res, 404, { error: { message: "Not found" } });
          if (method === "PATCH") {
            const body = await readJsonBody(req);
            if (body.name) found.name = String(body.name).trim();
            return sendJson(res, 200, found);
          }
          if (method === "DELETE") {
            found.trashed = true;
            return sendJson(res, 200, { status: "ok" });
          }
        }

        if (pathname === "/api/v1/trash" && method === "GET") {
          return sendJson(res, 200, { items: nodes.filter((n) => n.trashed) });
        }

        if (pathname === "/api/v1/trash" && method === "DELETE") {
          for (let i = nodes.length - 1; i >= 0; i--) {
            if (nodes[i].trashed) nodes.splice(i, 1);
          }
          return sendJson(res, 200, { status: "ok" });
        }

        const purgeMatch = pathname.match(/^\/api\/v1\/trash\/([^/]+)$/);
        if (purgeMatch && method === "DELETE") {
          const idx = nodes.findIndex((n) => n.id === purgeMatch[1]);
          if (idx >= 0) nodes.splice(idx, 1);
          return sendJson(res, 200, { status: "ok" });
        }

        if (pathname === "/api/v1/stats/storage" && method === "GET") {
          const activeFiles = nodes.filter((n) => !n.trashed && n.type === "file");
          const activeFolders = nodes.filter((n) => !n.trashed && n.type === "folder");
          const trashedFiles = nodes.filter((n) => n.trashed && n.type === "file");
          const extraBytes = activeFiles.reduce((s, f) => s + f.size, 0);
          return sendJson(res, 200, {
            total_bytes: 18_420_000_000 + extraBytes,
            total_files: 1_276 + activeFiles.length,
            total_folders: 20 + activeFolders.length,
            trash_bytes: trashedFiles.reduce((s, f) => s + f.size, 0),
            trash_files: trashedFiles.length,
            by_kind: [
              { kind: "video", count: 184, bytes: 11_480_000_000 },
              { kind: "image", count: 842, bytes: 4_860_000_000 },
              { kind: "audio", count: 96, bytes: 1_340_000_000 },
              { kind: "other", count: 162, bytes: 740_000_000 },
            ],
            by_channel: [
              { channel_id: 1, count: 640, bytes: 9_800_000_000 },
              { channel_id: 2, count: 420, bytes: 5_900_000_000 },
              { channel_id: 3, count: 224, bytes: 2_720_000_000 },
            ],
            daily: buildRecentDays(14),
            encryption_enabled: true,
            trash_retention: {
              ran_at: "2026-12-09T04:00:00Z",
              days: 30,
              files: 14,
              folders: 2,
              bytes: 486_000_000,
              db_bytes_before: 18_400_000,
              db_bytes_after: 17_950_000,
              blobs_kept: true,
            },
          });
        }

        if (pathname === "/api/v1/maintenance/trash-retention" && method === "POST") {
          return sendJson(res, 200, {
            ran_at: new Date().toISOString(),
            days: 30,
            files: 0,
            folders: 0,
            bytes: 0,
            db_bytes_before: 17_950_000,
            db_bytes_after: 17_950_000,
            blobs_kept: true,
          });
        }

        if (pathname === "/api/v1/settings/storage" && method === "GET") {
          return sendJson(res, 200, {
            api_key: "nmb_live_98d3f04a1b6e42c8a71294f0c5d83b1e",
            api_base: "http://localhost:9090",
          });
        }

        if (pathname === "/api/v1/settings/s3" && method === "GET") {
          const primary = s3Credentials[0];
          return sendJson(res, 200, {
            enabled: true,
            region: s3Region,
            access_key: primary.access_key,
            secret_key: primary.secret_key,
            credentials: s3Credentials,
            endpoint: "http://localhost:9091",
            rclone: `[nimbus]\ntype = s3\nprovider = Other\nenv_auth = false\naccess_key_id = ${primary.access_key}\nsecret_access_key = ${primary.secret_key}\nregion = ${s3Region}\nendpoint = http://localhost:9091\npath_style_address = true`,
          });
        }

        if (pathname === "/api/v1/settings/s3" && method === "PUT") {
          const body = await readJsonBody(req);
          if (typeof body.region === "string" && body.region.trim()) s3Region = body.region.trim();
          const primary = s3Credentials[0];
          return sendJson(res, 200, {
            enabled: true,
            region: s3Region,
            access_key: primary.access_key,
            secret_key: primary.secret_key,
            credentials: s3Credentials,
            endpoint: "http://localhost:9091",
            rclone: `[nimbus]\ntype = s3\nprovider = Other\nenv_auth = false\naccess_key_id = ${primary.access_key}\nsecret_access_key = ${primary.secret_key}\nregion = ${s3Region}\nendpoint = http://localhost:9091\npath_style_address = true`,
          });
        }

        if (pathname === "/api/v1/settings/s3/credentials" && method === "POST") {
          const body = await readJsonBody(req);
          const cred = {
            id: `cred-${Date.now()}`,
            label: String(body.label || "New Client"),
            access_key: `NIMBUS_AK_${Math.random().toString(36).slice(2, 12).toUpperCase()}`,
            secret_key: `mock-secret-${Math.random().toString(36).slice(2, 26)}`,
            read_only: Boolean(body.read_only),
            primary: false,
          };
          s3Credentials.push(cred);
          return sendJson(res, 201, cred);
        }

        if (pathname === "/api/v1/s3/buckets" && method === "GET") {
          return sendJson(res, 200, { items: s3Buckets });
        }

        if (pathname === "/api/v1/s3/buckets" && method === "POST") {
          const body = await readJsonBody(req);
          const cred = s3Credentials.find((c) => c.id === body.credential_id) ?? s3Credentials[0];
          const created = {
            name: String(body.name || "bucket").trim().toLowerCase(),
            created_at: new Date().toISOString(),
            credential_id: cred.id,
            credential_label: cred.label,
            primary: cred.primary,
          };
          s3Buckets.unshift(created);
          return sendJson(res, 201, created);
        }

        const bucketDetailMatch = pathname.match(/^\/api\/v1\/s3\/buckets\/([^/]+)$/);
        if (bucketDetailMatch && method === "GET") {
          const bucket = decodeURIComponent(bucketDetailMatch[1]);
          return sendJson(res, 200, {
            bucket,
            upload: `rclone copy ./folder nimbus:${bucket}`,
            items: [
              { key: "2026/12/tokyo-raw-01.dng", size: 42_800_000, mime_type: "image/x-adobe-dng", modified: "2026-12-09T14:10:00Z" },
              { key: "2026/12/manifest.json", size: 14_320, mime_type: "application/json", modified: "2026-12-09T14:12:00Z" },
              { key: "snapshots/db-2026-12-08.sqlite.zst", size: 12_900_000, mime_type: "application/zstd", modified: "2026-12-08T04:00:00Z" },
            ],
          });
        }

        if (pathname === "/api/v1/settings/backup" && method === "GET") {
          return sendJson(res, 200, backupSettings);
        }
        if (pathname === "/api/v1/settings/backup" && method === "PUT") {
          const body = await readJsonBody(req);
          backupSettings = { ...backupSettings, ...body, credentials_configured: true } as typeof backupSettings;
          return sendJson(res, 200, { status: "ok" });
        }
        if (pathname === "/api/v1/settings/backup/test" && method === "POST") {
          return sendJson(res, 200, { ok: true, message: "Bucket reachable (42ms)" });
        }
        if (pathname === "/api/v1/backups" && method === "POST") {
          return sendJson(res, 200, { job_id: `bkp-${Date.now()}`, status: "queued" });
        }

        if (pathname === "/api/v1/settings/ip-guard" && method === "GET") {
          return sendJson(res, 200, ipGuard);
        }
        if (pathname === "/api/v1/settings/ip-guard/settings" && method === "PUT") {
          const body = await readJsonBody(req);
          if (body.mode) ipGuard = { ...ipGuard, mode: body.mode as typeof ipGuard.mode, mode_source: "ui" };
          if (body.alert_dest) ipGuard = { ...ipGuard, alert_dest: body.alert_dest as typeof ipGuard.alert_dest, alert_dest_source: "ui" };
          return sendJson(res, 200, ipGuard);
        }
        if (pathname === "/api/v1/settings/ip-guard/allow-current" && method === "POST") {
          return sendJson(res, 200, ipGuard.entries[0]);
        }
        if (pathname === "/api/v1/settings/ip-guard/test-alert" && method === "POST") {
          return sendJson(res, 200, { status: "sent", channel: "Nimbus Storage" });
        }
        const ipDecisionMatch = pathname.match(/^\/api\/v1\/settings\/ip-guard\/([^/]+)$/);
        if (ipDecisionMatch) {
          const id = ipDecisionMatch[1];
          const entry = ipGuard.entries.find((e) => e.id === id);
          if (method === "PATCH" && entry) {
            const body = await readJsonBody(req);
            entry.decision = (body.decision as "allow" | "block") || "allow";
            ipGuard.pending_count = ipGuard.entries.filter((e) => e.decision === "pending").length;
            return sendJson(res, 200, entry);
          }
          if (method === "DELETE") {
            ipGuard.entries = ipGuard.entries.filter((e) => e.id !== id);
            ipGuard.pending_count = ipGuard.entries.filter((e) => e.decision === "pending").length;
            return sendJson(res, 200, { status: "ok" });
          }
        }

        if (pathname === "/api/v1/auth/security" && method === "GET") {
          return sendJson(res, 200, securityState);
        }
        if (pathname === "/api/v1/auth/totp/enroll/options" && method === "POST") {
          return sendJson(res, 200, {
            challenge_id: "totp-demo-1",
            secret: "JBSWY3DPEHPK3PXP",
            otpauth_uri: "otpauth://totp/Nimbus:alexchen?secret=JBSWY3DPEHPK3PXP&issuer=Nimbus",
          });
        }
        if (pathname === "/api/v1/auth/totp/enroll/verify" && method === "POST") {
          securityState = { ...securityState, totp_enabled: true };
          return sendJson(res, 200, { status: "ok" });
        }
        if (pathname === "/api/v1/auth/totp/disable" && method === "POST") {
          securityState = { ...securityState, totp_enabled: false };
          return sendJson(res, 200, { status: "ok" });
        }

        if (pathname === "/api/v1/social/connections" && method === "GET") {
          return sendJson(res, 200, { items: socialConnections });
        }
        if (pathname === "/api/v1/bots" && method === "GET") {
          return sendJson(res, 200, { items: bots });
        }
        const botMatch = pathname.match(/^\/api\/v1\/bots\/(\d+)$/);
        if (botMatch && method === "PATCH") {
          const id = Number(botMatch[1]);
          const body = await readJsonBody(req);
          const found = bots.find((b) => b.id === id);
          if (found) found.allowed = Boolean(body.allowed);
          return sendJson(res, 200, found ?? {});
        }
        if (pathname === "/api/v1/contacts" && method === "GET") {
          return sendJson(res, 200, { items: contacts });
        }

        if (pathname.match(/^\/api\/v1\/files\/[^/]+\/send-telegram$/) && method === "POST") {
          return sendJson(res, 200, { status: "sent" });
        }

        if (pathname === "/api/v1/files/import" && method === "POST") {
          const body = await readJsonBody(req);
          const u = String(body.url || "https://example.com/file.jpg");
          const fileName = u.split("/").pop() || "imported-file.bin";
          const created: MockNode = {
            id: `file-imp-${Date.now()}`,
            parent_id: String(body.parent_id || "root"),
            name: fileName,
            type: "file",
            mime_type: "image/jpeg",
            size: 4_200_000,
            status: "ready",
            assetKey: "alpine",
            created_at: new Date().toISOString(),
          };
          nodes.unshift(created);
          return sendJson(res, 201, created);
        }

        if (pathname === "/api/v1/files/fetch" && method === "POST") {
          return sendJson(res, 200, { job_id: `fetch-${Date.now()}` });
        }
        if (pathname.startsWith("/api/v1/files/fetch/") && method === "GET") {
          return sendJson(res, 200, {
            id: pathname.split("/").pop(),
            status: "done",
            phase: "done",
            progress: 100,
            message: "Saved to Drive",
            count: 1,
          });
        }

        return sendJson(res, 200, { status: "ok", items: [] });
      });
    },
  };
}
