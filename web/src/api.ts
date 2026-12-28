const API = import.meta.env.VITE_API_BASE ?? "";

export const ACCESS_KEY = "nimbus_access";

export type User = {
  telegram_id: number;
  username: string;
  first_name: string;
  phone: string;
  has_avatar?: boolean;
  is_premium?: boolean;
  storage_backend?: "mtproto" | "bot_api";
  encryption_enabled?: boolean;
  last_upload_bytes_per_second?: number;
};

export type Node = {
  id: string;
  parent_id?: string;
  name: string;
  type: "file" | "folder";
  mime_type: string;
  size: number;
  status: string;
  duplicate?: boolean;
  url?: string;
};

export type PathCrumb = { id: string; name: string };

export type SearchHit = Node & {
  path: PathCrumb[];
  rank: number;
};

// Legacy migration only: builds before the HttpOnly gate cookie stored the
// access credential in localStorage under ACCESS_KEY. On load the app
// presents it once to /auth/access-check (the server copies it into the
// HttpOnly `nimbus_gate` cookie) and then removes it. Never write it back.
export function getAccessKey(): string | null {
  return localStorage.getItem(ACCESS_KEY);
}

export function clearAccessKey() {
  localStorage.removeItem(ACCESS_KEY);
}

// Session and gate auth are the HttpOnly `nimbus_session` / `nimbus_gate`
// cookies: the browser sends them automatically on same-origin fetch/XHR
// (default credentials mode), and page code never holds either raw
// credential. The `token` parameters throughout this module are retained
// only so existing call sites keep compiling — the value is a non-secret
// "session established" marker, never sent anywhere.
function authHeaders(_token: string | null): HeadersInit {
  return {};
}

// Asks sign-in/resume to deliver the session as the HttpOnly cookie only
// (no token in the JSON body for scripts to capture).
const cookieSessionHeaders: HeadersInit = { "X-Nimbus-Session": "cookie" };

async function parse<T>(res: Response): Promise<T> {
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const msg = data?.error?.message ?? res.statusText;
    throw new Error(msg);
  }
  return data as T;
}

export async function setupStatus() {
  return parse<{
    configured: boolean;
    access_key_required?: boolean;
    passkey_available?: boolean;
    totp_available?: boolean;
  }>(await fetch(`${API}/api/v1/setup/status`));
}

export async function validateAccessKey(key: string): Promise<{ totp_required?: boolean }> {
  // Probe the gate-only endpoint: it validates the key without minting a
  // session token or firing a #LOGIN alert (probing via /auth/resume made
  // every page load/refresh count as a new login). Presenting the access
  // secret in the header makes the server copy it into the HttpOnly gate
  // cookie; with no key presented, an existing gate/session cookie is
  // what gets validated. Returns totp_required when the second factor is
  // still needed before a session can be issued.
  const res = await fetch(`${API}/api/v1/auth/access-check`, {
    headers: key ? { "X-Nimbus-Access": key.trim() } : {},
  });
  return parse<{ totp_required?: boolean }>(res);
}

export async function setupTelegram(apiId: number, apiHash: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/setup/telegram`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ api_id: apiId, api_hash: apiHash }),
    }),
  );
}

export async function resumeSession() {
  return parse<{ user: User }>(
    await fetch(`${API}/api/v1/auth/resume`, {
      method: "POST",
      headers: { ...cookieSessionHeaders },
    }),
  );
}

export async function sendCode(phone: string) {
  return parse<{ phone_code_hash: string }>(
    await fetch(`${API}/api/v1/auth/send-code`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ phone }),
    }),
  );
}

export async function signIn(body: {
  phone: string;
  code: string;
  phone_code_hash: string;
  password?: string;
}) {
  return parse<{ user: User }>(
    await fetch(`${API}/api/v1/auth/sign-in`, {
      method: "POST",
      headers: { ...cookieSessionHeaders, "Content-Type": "application/json" },
      body: JSON.stringify(body),
    }),
  );
}

// --- Passkey (WebAuthn) passwordless sign-in + TOTP second factor ---
// These replace the access-key gate only; Telegram sign-in stays unchanged.

export type PasskeyInfo = {
  id: string;
  credential_id?: string;
  name: string;
  sign_count: number;
  transports?: string[];
  backup_eligible?: boolean;
  backup_state?: boolean;
  created_at: string;
  last_used_at?: string;
};

export type SecurityStatus = {
  passkeys: PasskeyInfo[];
  totp_enabled: boolean;
};

export function passkeySupported(): boolean {
  return (
    typeof window !== "undefined" &&
    "PublicKeyCredential" in window &&
    Boolean(navigator.credentials)
  );
}

function b64urlToBuffer(input: string): ArrayBuffer {
  const padded = input.replace(/-/g, "+").replace(/_/g, "/");
  const binary = atob(padded + "=".repeat((4 - (padded.length % 4)) % 4));
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes.buffer as ArrayBuffer;
}

function bufferToB64url(buffer: ArrayBuffer | Uint8Array): string {
  const bytes = buffer instanceof Uint8Array ? buffer : new Uint8Array(buffer);
  let binary = "";
  for (let i = 0; i < bytes.length; i++) binary += String.fromCharCode(bytes[i]);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function credentialJSON(cred: PublicKeyCredential): Record<string, unknown> {
  const anyCred = cred as unknown as { toJSON?: () => Record<string, unknown> };
  if (anyCred.toJSON) return anyCred.toJSON();
  const response = cred.response as AuthenticatorAttestationResponse | AuthenticatorAssertionResponse;
  const payload: Record<string, unknown> = {
    id: cred.id,
    rawId: bufferToB64url(cred.rawId),
    type: cred.type,
    response: {
      clientDataJSON: bufferToB64url(response.clientDataJSON),
    },
  };
  if (response instanceof AuthenticatorAttestationResponse) {
    payload.response = {
      ...(payload.response as object),
      attestationObject: bufferToB64url(response.attestationObject),
      transports: response.getTransports?.() ?? [],
    };
  } else if (response instanceof AuthenticatorAssertionResponse) {
    payload.response = {
      ...(payload.response as object),
      authenticatorData: bufferToB64url(response.authenticatorData),
      signature: bufferToB64url(response.signature),
      userHandle: response.userHandle ? bufferToB64url(response.userHandle) : null,
    };
  }
  return payload;
}

function unwrapOptions(options: unknown): Record<string, any> {
  const obj = (options ?? {}) as Record<string, any>;
  return (obj.publicKey ?? obj) as Record<string, any>;
}

export async function loginWithPasskey(): Promise<{ user: User }> {
  if (!passkeySupported()) throw new Error("Passkeys are not supported in this browser.");
  const begin = await parse<{ challenge_id: string; options: unknown }>(
    await fetch(`${API}/api/v1/auth/passkey/options`, { method: "POST" }),
  );
  const pk = unwrapOptions(begin.options);
  const assertion = (await navigator.credentials.get({
    publicKey: {
      challenge: b64urlToBuffer(pk.challenge),
      rpId: pk.rpId,
      allowCredentials: (pk.allowCredentials ?? []).map((c: any) => ({
        ...c,
        id: b64urlToBuffer(c.id),
      })),
      userVerification: pk.userVerification ?? "required",
      timeout: pk.timeout,
    },
  } as unknown as CredentialRequestOptions)) as PublicKeyCredential | null;
  if (!assertion) throw new Error("Passkey sign-in was cancelled.");
  // Passwordless sign-in: cookie opt-in delivers the session JWT only as
  // the HttpOnly session cookie; body carries the user profile.
  return parse<{ user: User }>(
    await fetch(`${API}/api/v1/auth/passkey/verify`, {
      method: "POST",
      headers: { ...cookieSessionHeaders, "Content-Type": "application/json" },
      body: JSON.stringify({ challenge_id: begin.challenge_id, credential: credentialJSON(assertion) }),
    }),
  );
}

export async function unlockWithTOTP(code: string): Promise<{ user: User }> {
  // Second factor: requires the access-key gate cookie (or X-Nimbus-Access).
  return parse<{ user: User }>(
    await fetch(`${API}/api/v1/auth/totp/verify`, {
      method: "POST",
      headers: { ...cookieSessionHeaders, "Content-Type": "application/json" },
      body: JSON.stringify({ code: code.trim() }),
    }),
  );
}

export async function fetchSecurityStatus(token: string): Promise<SecurityStatus> {
  return parse<SecurityStatus>(
    await fetch(`${API}/api/v1/auth/security`, { headers: authHeaders(token) }),
  );
}

export async function registerPasskey(token: string, label: string): Promise<PasskeyInfo> {
  if (!passkeySupported()) throw new Error("Passkeys are not supported in this browser.");
  const begin = await parse<{ challenge_id: string; options: unknown }>(
    await fetch(`${API}/api/v1/auth/passkeys/options`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ name: label }),
    }),
  );
  const pk = unwrapOptions(begin.options);
  const created = (await navigator.credentials.create({
    publicKey: {
      ...pk,
      challenge: b64urlToBuffer(pk.challenge),
      user: { ...pk.user, id: b64urlToBuffer(pk.user.id) },
      excludeCredentials: (pk.excludeCredentials ?? []).map((c: any) => ({
        ...c,
        id: b64urlToBuffer(c.id),
      })),
    },
  } as unknown as CredentialCreationOptions)) as PublicKeyCredential | null;
  if (!created) throw new Error("Passkey registration was cancelled.");
  return parse<PasskeyInfo>(
    await fetch(`${API}/api/v1/auth/passkeys/verify`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ challenge_id: begin.challenge_id, credential: credentialJSON(created) }),
    }),
  );
}

export async function renamePasskey(token: string, id: string, name: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/auth/passkeys/${encodeURIComponent(id)}`, {
      method: "PATCH",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ name }),
    }),
  );
}

export async function deletePasskey(token: string, id: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/auth/passkeys/${encodeURIComponent(id)}`, {
      method: "DELETE",
      headers: authHeaders(token),
    }),
  );
}

export async function beginTOTPEnrollment(token: string) {
  return parse<{ challenge_id: string; secret: string; otpauth_uri: string }>(
    await fetch(`${API}/api/v1/auth/totp/enroll/options`, {
      method: "POST",
      headers: authHeaders(token),
    }),
  );
}

export async function confirmTOTPEnrollment(token: string, challengeId: string, code: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/auth/totp/enroll/verify`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ challenge_id: challengeId, code: code.trim() }),
    }),
  );
}

export async function disableTOTP(token: string, code: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/auth/totp/disable`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ code: code.trim() }),
    }),
  );
}

export async function me(token: string) {
  return parse<User>(
    await fetch(`${API}/api/v1/auth/me`, { headers: authHeaders(token) }),
  );
}

export async function logout(token: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/auth/logout`, {
      method: "POST",
      headers: authHeaders(token),
    }),
  );
}

export async function listFiles(token: string, parentId: string, options?: { recursive?: boolean; limit?: number }) {
  const params = new URLSearchParams();
  if (parentId) params.set("parent_id", parentId);
  if (options?.recursive) params.set("recursive", "true");
  if (options?.limit) params.set("limit", String(options.limit));
  const q = params.toString() ? `?${params.toString()}` : "";
  return parse<{ items: Node[] }>(
    await fetch(`${API}/api/v1/files${q}`, { headers: authHeaders(token) }),
  );
}

export async function searchFiles(token: string, query: string) {
  const q = `?q=${encodeURIComponent(query)}`;
  return parse<{ items: SearchHit[] }>(
    await fetch(`${API}/api/v1/search${q}`, { headers: authHeaders(token) }),
  );
}

export async function mkdir(token: string, parentId: string, name: string) {
  return parse<Node>(
    await fetch(`${API}/api/v1/folders`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ parent_id: parentId, name }),
    }),
  );
}

export async function uploadFile(
  _token: string,
  parentId: string,
  file: File,
  onProgress?: (pct: number, bytesPerSecond?: number) => void,
  onBodySent?: () => void,
) {
  const fd = new FormData();
  fd.append("file", file);
  if (parentId) fd.append("parent_id", parentId);

  return new Promise<Node>((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("POST", `${API}/api/v1/files/upload`);
    // Session + gate ride the HttpOnly cookies (sent same-origin).
    xhr.withCredentials = true;
    const started = performance.now();
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable && e.total > 0 && onProgress) {
        const elapsed = (performance.now() - started) / 1000;
        onProgress(Math.min(99, Math.round((e.loaded / e.total) * 100)), elapsed > 0 ? e.loaded / elapsed : undefined);
      }
    };
    xhr.upload.onload = () => {
      onProgress?.(100);
      onBodySent?.();
    };
    xhr.onload = () => {
      let data: { error?: { message?: string } } & Partial<Node> = {};
      try {
        data = JSON.parse(xhr.responseText);
      } catch {
        /* ignore */
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        if (typeof data?.id !== "string" || !data.id) {
          reject(new Error("Invalid upload response. Check Drive before retrying."));
          return;
        }
        resolve(data as Node);
        return;
      }
      reject(new Error(data?.error?.message ?? (xhr.statusText || "Upload failed")));
    };
    xhr.onerror = () => reject(new Error("Upload failed. Check your connection and retry."));
    xhr.onabort = () => reject(new Error("Upload cancelled. Retry the upload."));
    xhr.ontimeout = () => reject(new Error("Upload timed out. Retry the upload."));
    xhr.send(fd);
  });
}

export async function renameNode(token: string, id: string, name: string) {
  return parse<Node>(
    await fetch(`${API}/api/v1/files/${id}`, {
      method: "PATCH",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ name }),
    }),
  );
}

export async function moveNode(token: string, id: string, parentId: string) {
  return parse<Node>(
    await fetch(`${API}/api/v1/files/${id}/move`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ parent_id: parentId }),
    }),
  );
}

export async function moveNodes(token: string, ids: string[], parentId: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/files/move`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ ids, parent_id: parentId }),
    }),
  );
}

export async function deleteNode(token: string, id: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/files/${id}`, {
      method: "DELETE",
      headers: authHeaders(token),
    }),
  );
}

export async function listTrash(token: string) {
  return parse<{ items: Node[] }>(
    await fetch(`${API}/api/v1/trash`, { headers: authHeaders(token) }),
  );
}

export async function purgeNode(token: string, id: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/trash/${id}`, {
      method: "DELETE",
      headers: authHeaders(token),
    }),
  );
}

export async function emptyTrash(token: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/trash`, {
      method: "DELETE",
      headers: authHeaders(token),
    }),
  );
}

export type TelegramContact = {
  id: number;
  username?: string;
  first_name: string;
  last_name?: string;
  display_name: string;
  has_avatar: boolean;
  /** Present when this recipient is an allowed Telegram bot. */
  is_bot?: boolean;
};

export async function listContacts(token: string, query = "") {
  const q = query.trim() ? `?q=${encodeURIComponent(query.trim())}` : "";
  return parse<{ items: TelegramContact[] }>(
    await fetch(`${API}/api/v1/contacts${q}`, { headers: authHeaders(token) }),
  );
}

export async function sendToTelegram(token: string, fileId: string, userId: number) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/files/${fileId}/send-telegram`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ user_id: userId }),
    }),
  );
}

export function contactAvatarUrl(id: number) {
  return `${API}/api/v1/contacts/${id}/avatar`;
}

export async function fetchContactAvatarBlob(token: string, id: number): Promise<Blob> {
  const res = await fetch(contactAvatarUrl(id), { headers: authHeaders(token) });
  if (!res.ok) throw new Error("No avatar");
  return res.blob();
}

export type ShareInfo = {
  link: {
    id: string;
    token: string;
    node_id: string;
    created_at: string;
    download_count: number;
  };
  url: string;
};

export async function createShare(token: string, fileId: string) {
  return parse<ShareInfo>(
    await fetch(`${API}/api/v1/files/${fileId}/share`, {
      method: "POST",
      headers: authHeaders(token),
    }),
  );
}

export async function listShares(token: string, fileId: string) {
  return parse<{ items: ShareInfo[] }>(
    await fetch(`${API}/api/v1/files/${fileId}/shares`, { headers: authHeaders(token) }),
  );
}

export async function revokeShare(token: string, shareId: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/shares/${shareId}`, {
      method: "DELETE",
      headers: authHeaders(token),
    }),
  );
}

export function publicShareUrl(token: string) {
  return `${API}/api/v1/share/${token}/download`;
}

export type StoredFile = Node & { url?: string };

export async function fetchStorageSettings(token: string) {
  return parse<{ api_key: string; api_base: string }>(
    await fetch(`${API}/api/v1/settings/storage`, { headers: authHeaders(token) }),
  );
}

export type StorageKindStats = { kind: string; count: number; bytes: number };
export type StorageBucketStats = { channel_id: number; count: number; bytes: number };
export type DayPoint = { day: string; count: number; bytes: number };

export type TrashRetentionReport = {
  ran_at: string;
  days: number;
  files: number;
  folders: number;
  bytes: number;
  db_bytes_before: number;
  db_bytes_after: number;
  backup_channel_id?: number;
  backup_message_id?: number;
  blobs_kept: boolean;
  note?: string;
};

export type StorageStats = {
  total_bytes: number;
  total_files: number;
  total_folders: number;
  trash_bytes: number;
  trash_files: number;
  by_kind: StorageKindStats[] | null;
  by_channel: StorageBucketStats[] | null;
  daily: DayPoint[] | null;
  trash_retention?: TrashRetentionReport | null;
  encryption_enabled?: boolean;
};

export async function fetchStorageStats(token: string, days = 30) {
  return parse<StorageStats>(
    await fetch(`${API}/api/v1/stats/storage?days=${days}`, { headers: authHeaders(token) }),
  );
}

export async function runTrashRetention(token: string) {
  return parse<TrashRetentionReport>(
    await fetch(`${API}/api/v1/maintenance/trash-retention`, {
      method: "POST",
      headers: authHeaders(token),
    }),
  );
}

export type BackupSettings = {
  enabled: boolean;
  endpoint: string;
  region: string;
  bucket: string;
  prefix: string;
  use_ssl: boolean;
  path_style: boolean;
  credentials_configured: boolean;
  access_key_id_hint?: string;
};

export async function fetchBackupSettings(token: string) {
  return parse<BackupSettings>(
    await fetch(`${API}/api/v1/settings/backup`, { headers: authHeaders(token) }),
  );
}

export async function saveBackupSettings(
  token: string,
  body: {
    enabled: boolean;
    endpoint: string;
    region: string;
    bucket: string;
    prefix: string;
    access_key_id: string;
    secret_key: string;
    use_ssl: boolean;
    path_style: boolean;
  },
) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/settings/backup`, {
      method: "PUT",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify(body),
    }),
  );
}

export async function testBackupSettings(token: string) {
  return parse<{ ok: boolean; message: string }>(
    await fetch(`${API}/api/v1/settings/backup/test`, {
      method: "POST",
      headers: authHeaders(token),
    }),
  );
}

export async function startBackup(token: string, type: string) {
  return parse<{ job_id: string; status: string }>(
    await fetch(`${API}/api/v1/backups`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ type }),
    }),
  );
}

export async function backupStatus(token: string, jobId: string) {
  return parse<{ status: string; progress: number; message: string }>(
    await fetch(`${API}/api/v1/backups/${encodeURIComponent(jobId)}`, {
      headers: authHeaders(token),
    }),
  );
}

export type ImportSummary = {
  folders_merged: number;
  folders_created: number;
  files_imported: number;
  files_skipped: number;
  files_renamed: number;
  parts_imported: number;
  hashes_imported: number;
  shares_imported: number;
  edit_projects_imported: number;
  data_rows_imported: number;
  bot_grants_imported: number;
  social_connections_imported: number;
  social_oauth_configs_imported: number;
  nodes_skipped: number;
  warnings?: string[];
};

export async function importDatabaseBackup(token: string, file: File, mode: "merge" | "restore_deleted" = "merge") {
  const form = new FormData();
  form.append("file", file);
  if (mode === "restore_deleted") form.append("mode", "restore_deleted");
  return parse<ImportSummary>(
    await fetch(`${API}/api/v1/backups/import`, {
      method: "POST",
      headers: authHeaders(token),
      body: form,
    }),
  );
}

export type S3Credential = {
  id: string;
  label: string;
  access_key: string;
  secret_key: string;
  read_only: boolean;
  primary: boolean;
};

export type S3Settings = {
  enabled: boolean;
  region: string;
  access_key: string;
  secret_key: string;
  credentials?: S3Credential[];
  endpoint: string;
  rclone: string;
};

export async function fetchS3Settings(token: string) {
  return parse<S3Settings>(
    await fetch(`${API}/api/v1/settings/s3`, { headers: authHeaders(token) }),
  );
}

export async function saveS3Settings(
  token: string,
  body: { region?: string; regenerate?: boolean },
) {
  return parse<S3Settings>(
    await fetch(`${API}/api/v1/settings/s3`, {
      method: "PUT",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify(body),
    }),
  );
}

export async function createS3Credential(
  token: string,
  body: { label: string; read_only: boolean },
) {
  return parse<S3Credential>(
    await fetch(`${API}/api/v1/settings/s3/credentials`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify(body),
    }),
  );
}

export async function rotateS3Credential(token: string, credentialId: string) {
  return parse<S3Credential>(
    await fetch(`${API}/api/v1/settings/s3/credentials/${encodeURIComponent(credentialId)}/rotate`, {
      method: "POST",
      headers: authHeaders(token),
    }),
  );
}

export async function deleteS3Credential(token: string, credentialId: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/settings/s3/credentials/${encodeURIComponent(credentialId)}`, {
      method: "DELETE",
      headers: authHeaders(token),
    }),
  );
}

export type S3Bucket = {
  name: string;
  created_at: string;
  credential_id?: string;
  credential_label?: string;
  primary?: boolean;
};

export type S3Object = { key: string; size: number; mime_type: string; modified: string };

export async function fetchS3Buckets(token: string) {
  return parse<{ items: S3Bucket[] }>(
    await fetch(`${API}/api/v1/s3/buckets`, { headers: authHeaders(token) }),
  );
}

export async function createS3Bucket(token: string, name: string, credentialId?: string) {
  return parse<S3Bucket>(
    await fetch(`${API}/api/v1/s3/buckets`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ name, credential_id: credentialId ?? "" }),
    }),
  );
}

export async function fetchS3BucketObjects(token: string, bucket: string, credentialId?: string) {
  const qs = credentialId ? `?credential_id=${encodeURIComponent(credentialId)}` : "";
  return parse<{ bucket: string; credential_id?: string; items: S3Object[]; upload: string }>(
    await fetch(`${API}/api/v1/s3/buckets/${encodeURIComponent(bucket)}${qs}`, {
      headers: authHeaders(token),
    }),
  );
}

export type TelegramBot = {
  id: number;
  username?: string;
  display_name: string;
  has_avatar: boolean;
  allowed: boolean;
};

export async function listBots(token: string) {
  return parse<{ items: TelegramBot[] }>(
    await fetch(`${API}/api/v1/bots`, { headers: authHeaders(token) }),
  );
}

export async function setBotAllowed(token: string, botId: number, allowed: boolean) {
  return parse<TelegramBot>(
    await fetch(`${API}/api/v1/bots/${botId}`, {
      method: "PATCH",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ allowed }),
    }),
  );
}

export type SocialProvider = "tiktok" | "instagram" | "facebook";

export type SocialConnection = {
  id?: string;
  provider: SocialProvider;
  account_id?: string;
  auth_type?: string;
  display_name?: string;
  username?: string;
  scopes?: string[];
  connected: boolean;
  enabled: boolean;
  active: boolean;
  expires_at?: string;
  updated_at: string;
};

export type SocialOAuthAppConfig = {
  provider: SocialProvider;
  client_id?: string;
  client_secret?: string;
  public_base_url?: string;
  configured: boolean;
  updated_at: string;
};

export async function listSocialConnections(token: string) {
  return parse<{ items: SocialConnection[] }>(
    await fetch(`${API}/api/v1/social/connections`, { headers: authHeaders(token) }),
  );
}

export async function listSocialOAuthConfigs(token: string) {
  return parse<{ items: SocialOAuthAppConfig[] }>(
    await fetch(`${API}/api/v1/social/oauth/config`, { headers: authHeaders(token) }),
  );
}

export async function saveSocialOAuthConfig(
  token: string,
  provider: SocialProvider,
  body: { client_id: string; client_secret: string; public_base_url: string },
) {
  return parse<SocialOAuthAppConfig>(
    await fetch(`${API}/api/v1/social/oauth/config/${provider}`, {
      method: "PUT",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify(body),
    }),
  );
}

export async function addSocialCookieConnection(
  token: string,
  provider: SocialProvider,
  displayName: string,
  file: Blob,
) {
  const fd = new FormData();
  fd.append("cookies", file, "cookies.txt");
  if (displayName.trim()) fd.append("display_name", displayName.trim());
  return parse<SocialConnection>(
    await fetch(`${API}/api/v1/social/connections/${provider}/cookies`, {
      method: "POST",
      headers: authHeaders(token),
      body: fd,
    }),
  );
}

export async function startSocialOAuth(token: string, provider: SocialProvider) {
  return parse<{ url: string }>(
    await fetch(`${API}/api/v1/social/oauth/${provider}/start`, { headers: authHeaders(token) }),
  );
}

export function socialOAuthStartUrl(_token: string, provider: SocialProvider) {
  // Session cookie travels with the same-site navigation; no token in URL.
  const q = new URLSearchParams({ redirect: "1" });
  return `${API}/api/v1/social/oauth/${provider}/start?${q}`;
}

export async function setSocialConnectionEnabled(token: string, provider: SocialProvider, enabled: boolean) {
  return parse<SocialConnection>(
    await fetch(`${API}/api/v1/social/connections/${provider}`, {
      method: "PATCH",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ enabled }),
    }),
  );
}

export async function setActiveSocialConnection(token: string, provider: SocialProvider, id: string) {
  return parse<SocialConnection>(
    await fetch(`${API}/api/v1/social/connections/${provider}/${encodeURIComponent(id)}/active`, {
      method: "POST",
      headers: authHeaders(token),
    }),
  );
}

export async function disconnectSocialConnection(token: string, provider: SocialProvider, id: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/social/connections/${provider}/${encodeURIComponent(id)}`, {
      method: "DELETE",
      headers: authHeaders(token),
    }),
  );
}

export type MediaAction = "enhance" | "compress" | "playable" | "extract_audio";

export type MediaJobStatus = {
  id: string;
  action: MediaAction | string;
  status: "queued" | "running" | "done" | "error" | string;
  phase: string;
  progress: number;
  message: string;
  node?: Node;
};

export type EditProject = {
  id: string;
  source_node_id: string;
  name: string;
  timeline_json: string;
  created_at: string;
  updated_at: string;
};

export type TimelineData = {
  duration: number;
  tracks: TimelineTrack[];
};

export type TimelineTrack = {
  id: string;
  type: "video" | "audio" | "text" | "caption" | "image";
  clips: TimelineClip[];
  muted?: boolean;
};

export type TimelineClip = {
  id: string;
  sourceNodeId: string;
  startInSource: number;
  endInSource: number;
  startOnTimeline: number;
  speed?: number;
  hasEffects?: boolean;
  volume?: number;
  fade_in?: number;
  fade_out?: number;
  text?: TextOverlay;
  transition?: Transition;
};

export type ExportPreset = "match" | "1080p" | "compressed";

export type TextOverlay = {
  content: string;
  font_size: number;
  font_family: string;
  color: string;
  bg_color: string;
  x: number;
  y: number;
  alignment: "center" | "left" | "right";
  animation: "none" | "fade" | "slide-up" | "typewriter";
};

export type Transition = {
  type: "crossfade" | "fade-black" | "wipe-left";
  duration: number;
};

export type FileProbe = {
  duration: number;
  width: number;
  height: number;
  video_codec: string;
  audio_codec: string;
  has_audio: boolean;
};

export type Caption = {
  index: number;
  start_time: number;
  end_time: number;
  text: string;
};

export type EditExportJobStatus = {
  id: string;
  project_id: string;
  status: "queued" | "running" | "done" | "error" | string;
  phase: string;
  progress: number;
  message: string;
  node?: Node;
};

export async function startMediaJob(token: string, fileId: string, action: MediaAction) {
  return parse<{ job_id: string }>(
    await fetch(`${API}/api/v1/files/${fileId}/media`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ action }),
    }),
  );
}

export async function mediaJobStatus(token: string, jobId: string) {
  return parse<MediaJobStatus>(
    await fetch(`${API}/api/v1/files/media/${encodeURIComponent(jobId)}`, {
      headers: authHeaders(token),
    }),
  );
}

export async function createEditProject(token: string, fileId: string) {
  return parse<{ project: EditProject }>(
    await fetch(`${API}/api/v1/files/${fileId}/edit/projects`, {
      method: "POST",
      headers: authHeaders(token),
    }),
  );
}

export async function listEditProjects(token: string) {
  return parse<{ projects: EditProject[] }>(
    await fetch(`${API}/api/v1/edit/projects`, { headers: authHeaders(token) }),
  );
}

export async function getEditProject(token: string, projectId: string) {
  return parse<{ project: EditProject }>(
    await fetch(`${API}/api/v1/edit/projects/${encodeURIComponent(projectId)}`, {
      headers: authHeaders(token),
    }),
  );
}

export async function saveEditTimeline(token: string, projectId: string, timeline: TimelineData) {
  return parse<{ ok: boolean }>(
    await fetch(`${API}/api/v1/edit/projects/${encodeURIComponent(projectId)}`, {
      method: "PATCH",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ timeline_json: JSON.stringify(timeline) }),
    }),
  );
}

export function saveEditTimelineBeacon(_token: string, projectId: string, timeline: TimelineData) {
  const body = JSON.stringify({ timeline_json: JSON.stringify(timeline) });
  const blob = new Blob([body], { type: "application/json" });
  return navigator.sendBeacon?.(`${API}/api/v1/edit/projects/${encodeURIComponent(projectId)}`, blob) ?? false;
}

export async function deleteEditProject(token: string, projectId: string) {
  const res = await fetch(`${API}/api/v1/edit/projects/${encodeURIComponent(projectId)}`, {
    method: "DELETE",
    headers: authHeaders(token),
  });
  if (!res.ok) await parse(res);
}

export async function startEditExport(token: string, projectId: string, preset: ExportPreset) {
  return parse<{ job_id: string }>(
    await fetch(`${API}/api/v1/edit/projects/${encodeURIComponent(projectId)}/export`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ preset }),
    }),
  );
}

export async function getEditExportStatus(token: string, jobId: string) {
  return parse<EditExportJobStatus>(
    await fetch(`${API}/api/v1/edit/jobs/${encodeURIComponent(jobId)}`, {
      headers: authHeaders(token),
    }),
  );
}

export async function probeFile(token: string, fileId: string) {
  return parse<FileProbe>(
    await fetch(`${API}/api/v1/files/${encodeURIComponent(fileId)}/probe`, {
      headers: authHeaders(token),
    }),
  );
}

export async function getKeyframes(token: string, fileId: string, start = 0, end = 0) {
  const q = new URLSearchParams({ start: String(start), end: String(end) });
  return parse<{ keyframes: number[] }>(
    await fetch(`${API}/api/v1/files/${encodeURIComponent(fileId)}/keyframes?${q}`, {
      headers: authHeaders(token),
    }),
  );
}

export async function getProxyStatus(token: string, id: string) {
  return parse<{ status: "none" | "generating" | "ready" | "error"; message?: string }>(
    await fetch(`${API}/api/v1/files/${encodeURIComponent(id)}/proxy/status`, {
      headers: authHeaders(token),
    }),
  );
}

export function proxyStreamUrl(_token: string, id: string) {
  return `${API}/api/v1/files/${encodeURIComponent(id)}/proxy`;
}

export async function importCaptions(token: string, projectId: string, file: File) {
  const fd = new FormData();
  fd.append("file", file);
  return parse<{ captions: Caption[] }>(
    await fetch(`${API}/api/v1/edit/projects/${encodeURIComponent(projectId)}/captions/import`, {
      method: "POST",
      headers: authHeaders(token),
      body: fd,
    }),
  );
}

export function captionExportUrl(_token: string, projectId: string) {
  return `${API}/api/v1/edit/projects/${encodeURIComponent(projectId)}/captions/export`;
}

export async function importFileURL(token: string, parentId: string, url: string) {
  return parse<StoredFile>(
    await fetch(`${API}/api/v1/files/import`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ parent_id: parentId, url, public: true }),
    }),
  );
}

export async function fetchFromURL(
  token: string,
  parentId: string,
  body: { url: string; mode: "video" | "audio"; max_height?: number | null },
) {
  return parse<{ job_id: string }>(
    await fetch(`${API}/api/v1/files/fetch`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({
        parent_id: parentId,
        url: body.url,
        mode: body.mode,
        max_height: body.max_height ?? 0,
      }),
    }),
  );
}

export type FetchJobStatus = {
  id: string;
  status: "queued" | "running" | "done" | "error" | string;
  phase: string;
  progress: number;
  message: string;
  error_code?: string;
  service?: string;
  node?: Node;
  nodes?: Node[];
  count?: number;
};

export async function fetchJobStatus(token: string, jobId: string) {
  return parse<FetchJobStatus>(
    await fetch(`${API}/api/v1/files/fetch/${encodeURIComponent(jobId)}`, {
      headers: authHeaders(token),
    }),
  );
}

export function downloadUrl(id: string) {
  return `${API}/api/v1/files/${id}/download`;
}

/** Authenticated media URL for <video>/<audio> (supports Range streaming).
 * Auth rides the HttpOnly session/gate cookies sent with the same-site
 * request — no credential in the URL. */
export function mediaStreamUrl(_token: string, id: string) {
  return downloadUrl(id);
}

export function thumbUrl(id: string) {
  return `${API}/api/v1/files/${id}/thumb`;
}

export function avatarUrl() {
  return `${API}/api/v1/auth/avatar`;
}

/** Fetch file bytes with auth for in-browser preview. */
export async function fetchFileBlob(token: string, id: string): Promise<Blob> {
  const res = await fetch(downloadUrl(id), { headers: authHeaders(token) });
  if (!res.ok) throw new Error("Could not load preview");
  return res.blob();
}

/** Small cached JPEG for grid cards (fast). */
export async function fetchThumbBlob(token: string, id: string): Promise<Blob> {
  const res = await fetch(thumbUrl(id), { headers: authHeaders(token) });
  if (!res.ok) throw new Error("No thumb");
  return res.blob();
}

export async function fetchAvatarBlob(token: string): Promise<Blob> {
  const res = await fetch(avatarUrl(), { headers: authHeaders(token) });
  if (!res.ok) throw new Error("No avatar");
  return res.blob();
}

export type IPGuardDecision = "allow" | "block" | "pending";

export type IPGeoInfo = {
  country_code?: string;
  country_name?: string;
  region?: string;
  city?: string;
  asn?: string;
  asn_org?: string;
};

export type IPGuardEntry = {
  id: string;
  address: string;
  decision: IPGuardDecision;
  label?: string;
  first_seen_at: string;
  last_seen_at: string;
  request_count: number;
  last_path?: string;
  last_user_agent?: string;
  notified_at?: string;
  created_at: string;
  updated_at: string;
  country_code?: string;
  country_name?: string;
  region?: string;
  city?: string;
  asn?: string;
  asn_org?: string;
  success_count: number;
  failed_count: number;
  last_status?: number;
};

export type IPGuardStatus = {
  mode: "off" | "monitor" | "enforce";
  mode_source: "ui" | "environment";
  env_mode: "off" | "monitor" | "enforce";
  alert_configured: boolean;
  alert_channel?: string;
  alert_dest: "storage" | "saved" | "bot" | "custom";
  alert_dest_source: "ui" | "environment";
  alert_chat_id: number;
  alert_bot_configured: boolean;
  alert_bot_chat_id?: string;
  alert_bot_api_url?: string;
  current_ip?: string;
  env_allow: string[];
  env_block: string[];
  trusted_proxies: string[];
  trusted_proxies_source: "ui" | "environment" | "defaults";
  env_trusted_proxies: string[];
  geo_ready: boolean;
  current_geo?: IPGeoInfo;
  pending_count: number;
  entries: IPGuardEntry[];
};

export async function fetchIPGuardSettings(token: string) {
  return parse<IPGuardStatus>(
    await fetch(`${API}/api/v1/settings/ip-guard`, { headers: authHeaders(token) }),
  );
}

/** Save UI overrides for mode/trusted proxies (applied immediately, persisted).
 *  Omit a field to leave it unchanged; mode:"" or reset:true clears back to env. */
export async function saveIPGuardSettings(
  token: string,
  body: { mode?: string; alert_dest?: string; alert_chat_id?: number; alert_bot_token?: string; alert_bot_chat_id?: string; alert_bot_api_url?: string; trusted_proxies?: string[]; reset?: boolean },
) {
  return parse<IPGuardStatus>(
    await fetch(`${API}/api/v1/settings/ip-guard/settings`, {
      method: "PUT",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify(body),
    }),
  );
}

export async function createIPGuardEntry(token: string, address: string, decision: "allow" | "block", label: string) {
  return parse<IPGuardEntry>(
    await fetch(`${API}/api/v1/settings/ip-guard`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ address, decision, label }),
    }),
  );
}

export async function setIPGuardDecision(token: string, id: string, decision: "allow" | "block") {
  return parse<IPGuardEntry>(
    await fetch(`${API}/api/v1/settings/ip-guard/${encodeURIComponent(id)}`, {
      method: "PATCH",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({ decision }),
    }),
  );
}

export async function deleteIPGuardEntry(token: string, id: string) {
  return parse<{ status: string }>(
    await fetch(`${API}/api/v1/settings/ip-guard/${encodeURIComponent(id)}`, {
      method: "DELETE",
      headers: authHeaders(token),
    }),
  );
}

export async function allowCurrentIP(token: string) {
  return parse<IPGuardEntry>(
    await fetch(`${API}/api/v1/settings/ip-guard/allow-current`, {
      method: "POST",
      headers: { ...authHeaders(token), "Content-Type": "application/json" },
      body: JSON.stringify({}),
    }),
  );
}

export async function testIPGuardAlert(token: string) {
  return parse<{ status: string; channel?: string }>(
    await fetch(`${API}/api/v1/settings/ip-guard/test-alert`, {
      method: "POST",
      headers: authHeaders(token),
    }),
  );
}
