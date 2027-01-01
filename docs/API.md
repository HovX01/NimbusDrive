# Nimbus API Reference (v1)

Base URL: `http://localhost:9090` (or your deployed host)

Nimbus is a self-hosted backend:

- **Storage API** — files on **Telegram** (upload, import, download, public URLs)
- **Data API** — app data in **SQLite** (collections, CRUD, filters)
- **Drive API** — folders, trash, search (web UI + API)

---

## Authentication

### API key (recommended for apps)

Use for Storage API, Data API, and file operations from your backend or demo apps.

```http
X-Nimbus-Key: <your-key>
```

Key location: encrypted in `data/api.key` (auto-created on first run) or `NIMBUS_API_KEY` in `.env`. Reveal the stored key on the server with `nimbus secret show api.key`.

Alternative:

```http
Authorization: Bearer <your-api-key>
```

### Access key (deployment gate)

When `NIMBUS_PUBLIC=false`, also send:

```http
X-Nimbus-Access: <access-secret>
```

From `data/access.secret` (reveal with `nimbus secret show access.secret`) or `NIMBUS_ACCESS_SECRET`.

When `NIMBUS_PUBLIC=true`, this is not required.

The web UI never stores this secret in `localStorage`: presenting it once
at the access screen (or via a one-time `?access=` link, stripped from the
URL immediately) makes the server copy it into the HttpOnly `nimbus_gate`
cookie, which then satisfies the gate on browser requests. A valid session
token/cookie also satisfies the gate. Credentials are **never accepted from
the URL** on API requests (`?access=` / `?token=` are rejected) — they leak
into logs, history, and Referer headers.

### Telegram session (web UI)

Telegram OTP login issues a session JWT (HS256, `JWT_TTL_HOURS`, default
168h = 1 week). The web UI sends `X-Nimbus-Session: cookie` on
`POST /api/v1/auth/sign-in` / `POST /api/v1/auth/resume`; the server then
delivers the JWT only as the HttpOnly `nimbus_session` cookie
(`Path=/api`, `SameSite=Lax`, `Secure` on HTTPS) and omits it from the JSON
body, so page scripts never hold the raw token. The browser attaches the
cookie to same-origin API calls automatically — including `<video>` /
`<audio>` media URLs, which carry no credential at all. Refreshing the page
just revalidates the cookie via `GET /auth/me`; it does not mint a new
token or fire a new `#LOGIN` alert. Enrolling a passkey/TOTP rotates the
session cookie (the pre-enrollment token is revoked). `POST /auth/logout`
clears the cookie and revokes the presented token (`jti` denylist), so a
copied Bearer token dies at logout too.

Programmatic clients omit the opt-in header and keep the historical
behavior — `{token, user}` in the body, sent as:

```http
Authorization: Bearer <jwt>
```

A session is required for `/auth/me`, `/auth/logout`, `/settings/storage`,
and is additionally bound to the authorized Telegram account.

`GET /api/v1/auth/me` returns the signed-in user's current `is_premium` flag,
`storage_backend` (`mtproto` or `bot_api`) and `encryption_enabled` for new uploads.
After a file has been stored, `last_upload_bytes_per_second` gives the most recent
file's average storage rate on this server process. Nimbus divides the original
file size by the time spent reading chunks, encrypting, uploading and retrying.
Browser staging and deduplication are excluded. A streaming S3 PUT includes
time waiting for the client to supply more bytes. Restarting clears this value.

`GET /api/v1/auth/access-check` (inside the access-key gate) validates an
access key without minting a session token or alerting — the UI probes it
on load instead of using `/auth/resume`. Presenting the access secret (or
an access-key unlock token) exchanges it for a signed, revocable gate token
(≤24h) in the HttpOnly gate cookie; the raw access secret is never stored
in the cookie. Older raw-secret gate cookies are migrated on the next
check. The response includes `totp_required`: `true` when the authorized
Telegram account has TOTP enabled and the caller has no valid session yet.

Login-adjacent endpoints are rate-limited per client IP (passkey/TOTP
ceremonies, send-code, sign-in: 10/min; access-check: 30/min; returns
`429 rate_limited`). `JWT_SECRET` shorter than 32 characters is rejected
at startup. `GET /setup/status` is intentionally minimal pre-auth
(`configured`, `access_key_required`, `passkey_available`, `totp_available`).

### Passkey sign-in and TOTP second factor

After signing in once, enable a passkey and/or an authenticator-app (TOTP)
code in **Settings → Security**.

- **Passkey sign-in is passwordless.** A verified assertion for a credential
  belonging to the server's currently authorized Telegram account issues a
  full session immediately — no access key and no TOTP code afterward.
- **TOTP is a second factor, never a standalone login.** `/auth/totp/verify`
  requires a verified access key first: the raw secret or a signed access-key
  gate token in `X-Nimbus-Access`, or the HttpOnly `nimbus_gate` access-key
  cookie on a same-origin browser request (`Origin` required). Once verified,
  it issues a full session just like sign-in.

Both endpoints deliver the session like `/auth/sign-in`: `{ user, token }` in
the body by default, or the HttpOnly `nimbus_session` cookie (and a signed
access-key `nimbus_gate` cookie) with `X-Nimbus-Session: cookie`. `/auth/resume`
no longer converts a gate-only credential into a session when TOTP is enabled
for the current account — it returns `401` (`authenticator code required`)
until `/auth/totp/verify` completes.

```http
POST /api/v1/auth/passkey/options   -> { challenge_id, options }
POST /api/v1/auth/passkey/verify    -> { user, token }   (or HttpOnly session cookie)
POST /api/v1/auth/totp/verify       -> { user, token }   # { "code": "123456" }, access key required first
```

Passkeys require a WebAuthn secure context (HTTPS or localhost). TOTP codes
are single-use; failed attempts are rate-limited per client IP (5 failures
lock that IP for 10 minutes) and globally across all IPs (10 failures lock
TOTP for 10 minutes) to stop distributed guessing.

---

## Errors

All errors return JSON:

```json
{
  "error": {
    "code": "validation_error",
    "message": "human-readable message"
  }
}
```

| HTTP | Code | Meaning |
|------|------|---------|
| 400 | `validation_error` | Bad input |
| 401 | `unauthorized` | Missing/invalid auth |
| 404 | `not_found` | Resource missing |
| 409 | `conflict` | Name conflict, etc. |
| 428 | `not_configured` | Telegram not set up |

---

## Storage API

Upload and serve files. Bytes are stored in your Telegram channel.

### Upload file

```http
POST /api/v1/files/upload
Content-Type: multipart/form-data
X-Nimbus-Key: <key>

file=<binary>
parent_id=root          (optional)
public=true             (optional; API key responses include url by default)
```

Nimbus stores files of 4 GiB and larger across multiple Telegram documents.
Web uploads reuse the multipart staging file for hashing and storage, rather than creating a second full-size copy.
Staging is bounded by available temporary disk space, with 256 MiB reserved for other work and concurrent uploads accounted for. Insufficient space returns HTTP `507` (`insufficient_storage`). For unknown request lengths, the server enforces the available-space limit while reading.
Existing proxy/request timeouts still apply. URL imports retain their 500 MiB limit.
Sending a single document to a Telegram contact is limited to 2,000 MiB for
Standard accounts and 4,000 MiB (4,194,304,000 bytes) for Premium accounts.

**Response `201`:**

```json
{
  "id": "uuid",
  "name": "photo.jpg",
  "mime_type": "image/jpeg",
  "size": 12345,
  "url": "http://localhost:9090/api/v1/share/TOKEN/download"
}
```

### Import from URL

Download any `https://` file and store it (Cloudinary-style fetch).

```http
POST /api/v1/files/import
Content-Type: application/json
X-Nimbus-Key: <key>

{
  "url": "https://example.com/image.jpg",
  "parent_id": "folder-uuid",
  "name": "optional.jpg",
  "public": true
}
```

### Download file

```http
GET /api/v1/files/{id}/download
X-Nimbus-Key: <key>
```

Supports `Range` header for partial content.

### Thumbnail

```http
GET /api/v1/files/{id}/thumb
X-Nimbus-Key: <key>
```

Returns JPEG for images.

### Public share (no auth)

```http
GET /api/v1/share/{token}/download
```

Use the `url` from upload/import responses in `<img src="...">`.

---

## Data API

Store and query JSON documents in named **collections** (like Supabase tables).

Collection names: lowercase letters, numbers, underscore; must start with a letter (`products`, `users`, `orders`).

### List collections

```http
GET /api/v1/data/collections
X-Nimbus-Key: <key>
```

### Query rows

```http
GET /api/v1/data/{collection}?price=gte.10&name=like.*shirt*&order=price.desc&limit=20&offset=0
X-Nimbus-Key: <key>
```

**Query parameters:**

| Param | Example | Meaning |
|-------|---------|---------|
| `{field}=eq.{value}` | `status=eq.active` | Equals |
| `{field}=gt.{value}` | `price=gt.10` | Greater than |
| `{field}=gte.{value}` | `price=gte.10` | Greater or equal |
| `{field}=lt.{value}` | `price=lt.100` | Less than |
| `{field}=lte.{value}` | `price=lte.100` | Less or equal |
| `{field}=like.{pattern}` | `name=like.*shirt*` | LIKE (`*` → `%`) |
| `order` | `order=created_at.desc` | Sort |
| `limit` | `limit=50` | Max rows (default 50, max 100) |
| `offset` | `offset=0` | Pagination |

System fields: `id`, `created_at`, `updated_at`.

**Response:**

```json
{
  "items": [
    {
      "id": "uuid",
      "collection": "products",
      "name": "Blue Shirt",
      "price": 29.99,
      "image_file_id": "file-uuid",
      "image_url": "http://.../share/.../download",
      "created_at": "2026-09-01T12:00:00Z",
      "updated_at": "2026-09-01T12:00:00Z"
    }
  ]
}
```

### Insert row

```http
POST /api/v1/data/{collection}
Content-Type: application/json
X-Nimbus-Key: <key>

{
  "name": "Blue Shirt",
  "price": 29.99,
  "image_file_id": "file-uuid-from-upload"
}
```

### Get one row

```http
GET /api/v1/data/{collection}/{id}
X-Nimbus-Key: <key>
```

### Update row

```http
PATCH /api/v1/data/{collection}/{id}
Content-Type: application/json
X-Nimbus-Key: <key>

{
  "price": 39.99
}
```

Merged into existing JSON fields.

### Delete row

```http
DELETE /api/v1/data/{collection}/{id}
X-Nimbus-Key: <key>
```

---

## Drive API (files & folders)

### List folder

```http
GET /api/v1/files?parent_id=root
X-Nimbus-Key: <key>
```

### Create folder

```http
POST /api/v1/folders
Content-Type: application/json

{ "parent_id": "root", "name": "my-folder" }
```

### Rename

```http
PATCH /api/v1/files/{id}
Content-Type: application/json

{ "name": "new-name.jpg" }
```

### Move

```http
POST /api/v1/files/{id}/move
{ "parent_id": "folder-uuid" }
```

### Delete (trash)

```http
DELETE /api/v1/files/{id}
```

### Search files

```http
GET /api/v1/search?q=photo
```

Search can return `503` with error code `search_preparing` while the index is being built. Retry the search after a short delay. File browsing and uploads remain available.

### Fetch social/video URL (async)

```http
POST /api/v1/files/fetch
{
  "url": "https://youtube.com/watch?v=...",
  "parent_id": "root",
  "mode": "video",
  "max_height": 480
}
```

Poll: `GET /api/v1/files/fetch/{job_id}`

### Share links

```http
POST /api/v1/files/{id}/share
GET  /api/v1/files/{id}/shares
DELETE /api/v1/shares/{shareId}
```

### Trash

```http
GET    /api/v1/trash
DELETE /api/v1/trash/{id}    (permanent purge)
DELETE /api/v1/trash         (empty trash)
```

---

## Database backups

Snapshot `/data/nimbus.db` and upload it to the Telegram storage channel as a named `.sqlite` document. When `NIMBUS_ENCRYPTION_KEY` is set, the snapshot is encrypted with AES-256-GCM before upload and named `.sqlite.enc`; the caption notes the encryption. Existing plaintext `.sqlite` backups remain importable.

Nimbus uploads automatically after startup and then every `NIMBUS_DB_BACKUP_INTERVAL_HOURS` (default `24`). A fresh backup from a manual run or trash retention counts, so restarts do not create duplicates. Set it to `0` to disable automatic backups:

```dotenv
NIMBUS_DB_BACKUP_ENABLED=true
NIMBUS_DB_BACKUP_INTERVAL_HOURS=24
```

For Coolify, the built-in command triggers one backup on demand. It calls the running server over loopback, so a task in the Nimbus container needs no token:

```bash
/app/nimbus backup
```

The command returns as soon as the server accepts the background upload (`202 Accepted`, `status: "started"` or `"already_running"`), so scheduler task timeouts do not interrupt the upload. Use `/app/nimbus backup --wait` to block until the completed backup metadata is returned. If you trigger from Coolify or cron, set `NIMBUS_DB_BACKUP_INTERVAL_HOURS=0` to avoid running both the built-in schedule and an external schedule.

For a task in a separate container, set `NIMBUS_BACKUP_URL` and `NIMBUS_BACKUP_SECRET` (reveal the value with `/app/nimbus secret show backup.secret`). For an external trigger, use the authenticated endpoint. Without `async`, it waits and returns the completed backup; with `?async=1`, it starts a background upload and returns immediately:

```http
POST /api/v1/backups/telegram
X-Nimbus-Access: <access-secret>
X-Nimbus-Key: <api-key>
```

```bash
curl -fsS -X POST "https://your-host/api/v1/backups/telegram" \
  -H "X-Nimbus-Access: $NIMBUS_ACCESS_SECRET" \
  -H "X-Nimbus-Key: $NIMBUS_API_KEY"

curl -fsS -X POST "https://your-host/api/v1/backups/telegram?async=1" \
  -H "X-Nimbus-Access: $NIMBUS_ACCESS_SECRET" \
  -H "X-Nimbus-Key: $NIMBUS_API_KEY"
```

Synchronous response:

```json
{
  "status": "uploaded",
  "name": "nimbus-db-backup-20261025T143000Z-a1b2c3d4.sqlite.enc",
  "message_id": 12345,
  "channel_id": -1001234567890,
  "size": 262189,
  "sha256": "…",
  "encrypted": true,
  "created_at": "2026-10-25T14:30:00Z"
}
```

Asynchronous response:

```json
{
  "status": "started",
  "running": true,
  "started_at": "2026-10-25T14:30:00Z",
  "message": "database backup started in background"
}
```

Duplicate asynchronous triggers while a backup is running return `already_running` without queueing another copy; synchronous triggers return `409 Conflict` while one is running.

`GET /api/v1/backups/telegram` lists locally indexed backups and includes a `status` object with `running`, `started_at`, `finished_at`, `last_error`, and `last_entry`. Set `NIMBUS_DB_BACKUP_KEEP` to prune older backups (`0` keeps all) and `NIMBUS_DB_BACKUP_INTERVAL_HOURS` to change the automatic interval (`0` disables the scheduler). To restore, import the downloaded `.sqlite` or `.sqlite.enc` snapshot via **Settings → Backup → Import old database** or `/api/v1/backups/import`; encrypted backups decrypt automatically when `NIMBUS_ENCRYPTION_KEY` is set. For full file replacement, decrypt with `/app/nimbus decrypt downloaded.sqlite.enc /tmp/nimbus.db`, stop Nimbus, replace `/data/nimbus.db` with the plaintext snapshot, remove stale `nimbus.db-wal` / `nimbus.db-shm` files, and restart. Encrypted backups require the key. The S3 backup job uses the same key to encrypt its database snapshot, file contents, and manifest (stored with `.enc` suffixes), and marks manifest items `"encrypted": true`.

### Trash retention

Expired trash is removed from SQLite automatically. The default window is 30 days and the job runs once per day; both are configurable. Telegram messages are kept, so the files remain in the storage channel and can be restored from a snapshot.

```dotenv
TRASH_RETENTION_ENABLED=true
TRASH_RETENTION_DAYS=30
TRASH_RETENTION_INTERVAL_HOURS=24
```

Before deleting rows, Nimbus uploads a snapshot with a report caption (counts, logical size, DB size before cleanup, retention window). If the backup fails, the run aborts and nothing is deleted. Retention requires `NIMBUS_DB_BACKUP_ENABLED=true`; the automatic job stays off when backups are disabled. The dashboard reads the latest report from `GET /api/v1/stats/storage` and supports a manual run:

```http
POST /api/v1/maintenance/trash-retention
X-Nimbus-Access: <access-secret>
Authorization: Bearer <session-token>
```

```json
{
  "ran_at": "2026-12-06T03:00:00Z",
  "days": 30,
  "files": 120,
  "folders": 14,
  "bytes": 5368709120,
  "db_bytes_before": 31457280,
  "db_bytes_after": 28311552,
  "backup_channel_id": -1001234567890,
  "backup_message_id": 12345,
  "blobs_kept": true,
  "note": "Removed metadata for 134 trash items…"
}
```

Retention compacts SQLite after deleting rows. To run that compaction manually, use the local CLI or the session endpoint:

```bash
/app/nimbus db vacuum
```

```http
POST /api/v1/maintenance/compact
X-Nimbus-Access: <access-secret>
Authorization: Bearer <session-token>
```

```json
{
  "status": "compacted",
  "db_bytes_before": 31457280,
  "db_bytes_after": 28311552,
  "reclaimed": 3145728
}
```

The CLI calls the running server over loopback (or `NIMBUS_BACKUP_URL`), so it does not start a second Nimbus process on the same port.

### Merge an old database

Upload a Nimbus `.sqlite` or encrypted `.sqlite.enc` snapshot and merge it into the live drive. Encrypted backups are decrypted server-side with `NIMBUS_ENCRYPTION_KEY`; a missing key or wrong key returns a validation error. The operation is additive: existing rows win.

```http
POST /api/v1/backups/import
Content-Type: multipart/form-data
X-Nimbus-Access: <access-secret>
Authorization: Bearer <session-token>

file=<nimbus-db-backup.sqlite.enc>
```

```bash
curl -fsS -X POST "https://your-host/api/v1/backups/import" \
  -H "X-Nimbus-Access: $NIMBUS_ACCESS_SECRET" \
  -H "Authorization: Bearer $NIMBUS_SESSION_TOKEN" \
  -F "file=@nimbus-db-backup.sqlite.enc" \
  -F "mode=restore_deleted"
```

Folders merge by name at the same path. Files with an existing content hash are skipped; same-name files with different content become `name (imported).ext`. By default, deleted/trash entries and unfinished uploads are skipped. File parts, hashes, shares, editor projects and supported app rows are remapped.

Add `mode=restore_deleted` to merge only deleted entries back into Trash. Nimbus recreates only the live folders needed to hold those entries, leaves ready files alone, refreshes the retention window, and preserves the original Telegram message IDs. Data rows, bot grants and social connections are not imported in this mode. The response is a summary:

```json
{
  "folders_merged": 2,
  "folders_created": 1,
  "files_imported": 3,
  "files_skipped": 1,
  "files_renamed": 1,
  "parts_imported": 5,
  "hashes_imported": 3,
  "shares_imported": 0,
  "edit_projects_imported": 0,
  "nodes_skipped": 0
}
```

A pre-import safety copy of the live database is written to `/data/import-backups` before the merge. The uploaded snapshot references Telegram messages but does not contain file bytes. Imported files remain readable only while the original channel and messages are accessible.

---

## Auth & setup (Telegram)

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/v1/setup/status` | Public — configured, access-key required, passkey/TOTP availability |
| POST | `/api/v1/setup/telegram` | Set api_id / api_hash |
| POST | `/api/v1/auth/send-code` | Start phone login |
| POST | `/api/v1/auth/sign-in` | Submit OTP code |
| POST | `/api/v1/auth/resume` | Session → JWT (gate-only callers blocked when TOTP enabled) |
| POST | `/api/v1/auth/passkey/options` | Public — start passwordless passkey login |
| POST | `/api/v1/auth/passkey/verify` | Public — passkey assertion → `{user, token}` (or session cookie) |
| POST | `/api/v1/auth/totp/verify` | TOTP `{code}` after valid access key → `{user, token}` (or session cookie) |
| GET | `/api/v1/auth/security` | Passkeys + TOTP status (JWT) |
| POST | `/api/v1/auth/passkeys/options` | Start passkey registration (JWT) |
| POST | `/api/v1/auth/passkeys/verify` | Finish passkey registration (JWT) |
| PATCH | `/api/v1/auth/passkeys/{id}` | Rename passkey (JWT) |
| DELETE | `/api/v1/auth/passkeys/{id}` | Delete passkey (JWT) |
| POST | `/api/v1/auth/totp/enroll/options` | Start TOTP enrollment (JWT) |
| POST | `/api/v1/auth/totp/enroll/verify` | Confirm TOTP enrollment (JWT) |
| POST | `/api/v1/auth/totp/disable` | Disable TOTP with current code (JWT) |
| GET | `/api/v1/auth/me` | Current user (JWT) |
| POST | `/api/v1/auth/logout` | Logout (JWT) |
| GET | `/api/v1/settings/storage` | API key + base URL (JWT) |
| GET | `/api/v1/settings/ip-guard` | IP guard status + entries (JWT) |
| PUT | `/api/v1/settings/ip-guard/settings` | Save UI mode/trusted-proxies overrides, applied immediately (JWT) |
| POST | `/api/v1/settings/ip-guard` | Add IP/CIDR as allow/block (JWT) |
| POST | `/api/v1/settings/ip-guard/allow-current` | Whitelist the caller's IP (JWT) |
| POST | `/api/v1/settings/ip-guard/test-alert` | Send a test Telegram alert (JWT) |
| PATCH | `/api/v1/settings/ip-guard/{id}` | Set allow/block and/or label (JWT) |
| DELETE | `/api/v1/settings/ip-guard/{id}` | Remove entry — a returning IP is reported again (JWT) |

**IP guard:** new client IPs calling `/api/v1/*` (except public `/share/*`) are stored as `pending` and reported once to the owner's Telegram (configured in Settings → Security: storage channel by default, Saved Messages, bot chat, or custom chat ID; a configured bot/custom destination is never rerouted to storage). `NIMBUS_IP_GUARD_MODE=monitor` (default) lets pending IPs keep working until the owner blocks them; `enforce` returns `403 {"error":{"code":"ip_not_allowed"}}` for anything not whitelisted (loopback and `NIMBUS_IP_ALLOWLIST` always pass); blocked IPs get `ip_blocked`. Forwarded headers are honored only from `NIMBUS_TRUSTED_PROXIES` peers (default loopback + private ranges, which includes Coolify's private proxy network — leave the variable unset on Coolify; if Settings → Security shows a `172.x`/`10.x` address as your current IP, your list is too narrow). Successful logins additionally send a `#LOGIN` Telegram alert (same destination) with the client IP, method (Telegram sign-in, session resume, passkey, or TOTP sign-in), time, location/ASN, and user agent — throttled to one per IP per 5 minutes, never for loopback, and disabled when the IP guard mode is `off`.

---

## Health

```http
GET /health
```

```json
{ "status": "ok", "service": "nimbus" }
```

---

## Full example: ecommerce product

```bash
API=http://localhost:9090
KEY=$(/app/nimbus secret show api.key)

# 1. Upload image → Telegram
UPLOAD=$(curl -s -X POST "$API/api/v1/files/upload" \
  -H "X-Nimbus-Key: $KEY" -F "file=@shirt.jpg")
FILE_ID=$(echo "$UPLOAD" | jq -r .id)
IMAGE_URL=$(echo "$UPLOAD" | jq -r .url)

# 2. Insert product row → SQLite
curl -s -X POST "$API/api/v1/data/products" \
  -H "X-Nimbus-Key: $KEY" -H "Content-Type: application/json" \
  -d "{\"name\":\"Blue Shirt\",\"price\":29.99,\"image_file_id\":\"$FILE_ID\",\"image_url\":\"$IMAGE_URL\"}"

# 3. Query products
curl -s "$API/api/v1/data/products?order=created_at.desc" \
  -H "X-Nimbus-Key: $KEY"
```

---

## Demo app

Interactive examples: [`testAPI/`](../testAPI/) — run `cd testAPI && npm run dev` → http://localhost:5199

Browser docs: open [`docs/index.html`](index.html)
