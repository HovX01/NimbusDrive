# Nimbus

Personal cloud storage backed by **your Telegram account**. Always-on web/API server — no desktop app required after login.

Synthesizes the best of three open-source models:

| Source | Taken | Left behind |
|--------|--------|-------------|
| [Teldrive](https://github.com/tgdrive/teldrive) | Always-on server, staging uploads → commit, channel storage | God-service, JSONB parts, spoofed Telegram app IDs |
| [Telegram-Drive](https://github.com/caamer20/Telegram-Drive) | User-account MTProto login, channel-as-folder mindset | Desktop-only loopback API |
| [Pentaract](https://github.com/Dominux/Pentaract) | Layered API, chunk index, Docker shape | Bot-only blob store, whole-file-in-RAM |

## Architecture

```
Presentation (HTTP) → Application (use cases) → Domain
                              ↓
              Infrastructure (SQLite/Postgres ports, Telegram MTProto)
```

- **Metadata** lives in SQLite (default) or Postgres — files, folders, `file_parts`
- **Bytes** live in a Telegram channel owned by your account
- **BlobStore** is a port: Telegram today; swap later without rewriting the drive

## Requirements

- Go 1.26+ (the Docker build uses Go 1.27)
- Telegram `api_id` + `api_hash` from [my.telegram.org](https://my.telegram.org) (**your own** — never share/spoof)
- Node 24+ (UI only; matches the Docker image)

## Quick start

```bash
# 1) Server (JWT secret auto-creates; Telegram API optional in .env)
go run ./cmd/nimbus

# 2) UI
cd web && npm install && npm run dev
```

Open http://localhost:5173

1. Paste **api_id** / **api_hash** in the web form (from [my.telegram.org/apps](https://my.telegram.org/apps))
2. Sign in with your phone number
3. Upload files

You do **not** need to put Telegram credentials in `.env` anymore.

## API documentation

Full reference: **[docs/API.md](docs/API.md)** · Browser: open **[docs/index.html](docs/index.html)**

## API (v1) quick reference

| Method | Path | Description |
|--------|------|-------------|
| POST | `/api/v1/auth/send-code` | Start phone login |
| POST | `/api/v1/auth/sign-in` | Submit code (and 2FA if needed) |
| GET | `/api/v1/auth/me` | Current user |
| POST | `/api/v1/auth/logout` | Revoke session |
| GET | `/api/v1/files?parent_id=` | List folder |
| POST | `/api/v1/folders` | Create folder |
| POST | `/api/v1/files/upload` | Upload file (multipart) |
| POST | `/api/v1/files/import` | Import file from remote URL |
| GET | `/api/v1/files/{id}/download` | Download file |
| GET | `/api/v1/data/{collection}` | Query rows (filters) |
| POST | `/api/v1/data/{collection}` | Insert row |
| PATCH | `/api/v1/data/{collection}/{id}` | Update row |
| DELETE | `/api/v1/data/{collection}/{id}` | Delete row |
| GET | `/api/v1/data/collections` | List collection names |
| DELETE | `/api/v1/files/{id}` | Move file/folder to trash |
| POST | `/api/v1/backups/telegram` | Snapshot DB and upload to Telegram |
| GET | `/api/v1/backups/telegram` | List indexed DB backups |
| GET | `/health` | Health check |

### Storage API (for your apps)

Use `X-Nimbus-Key` (reveal the auto-created key with `/app/nimbus secret show api.key`) for programmatic access. See [docs/API.md](docs/API.md) for examples.

### S3 gateway

Enable `NIMBUS_S3_ENABLED=true` and point a path-style S3 client at port `9091` (or its HTTPS reverse proxy). Credentials appear in **Settings > S3 Access**. Buckets map to drive folders; keys map to nested paths.

Multiple credentials are supported (**Settings > S3 Access > Add credential**). Each credential has an isolated bucket namespace, so different apps/tenants can each own a bucket with the same name (e.g. `photos`) without seeing each other's buckets. The original primary credential is unchanged — same keys, same top-level buckets — and extra credentials can optionally be read-only. Revoking a credential stops its keys immediately but keeps its bucket folders.

Supports bucket create/list/head/delete, object put/get/head/delete/copy, bulk delete, byte ranges, ListObjects v1/v2 pagination, empty objects and trailing-slash directory markers, multipart upload/list/complete/abort, and signed/presigned SigV4 requests. Overwrites publish atomically; failed uploads preserve the previous object. Deleting a marker leaves its children intact.

This is a Telegram-backed S3 gateway. AWS management APIs (ACLs, policies, versioning, lifecycle, tagging, and similar subresources) return `NotImplemented`. Keys follow drive name/path rules: 255 characters per segment, no empty intermediate segments or backslashes, and files cannot share a name with a folder. Unfinished multipart uploads expire on restart. Deleted/replaced objects enter drive trash.

S3 and WebDAV requests upload concurrently without a process-wide queue or pacing delay; each request uploads its own chunks in order, and `UPLOAD_WORKERS` only controls parallel chunks per web upload. MTProto uploads use 16 pooled upload connections without gzip compression (gotd also waits out part-level `FLOOD_WAIT` and `FLOOD_PREMIUM_WAIT` responses internally, and transient broken-pipe/connection-reset part writes are retried on a fresh pool connection), and Bot API uploads reuse pooled HTTP connections so many simultaneous requests can run at once. `FLOOD_PREMIUM_WAIT` is Telegram's upload speed cap for non-Premium accounts after heavy upload volume; it limits throughput regardless of pool/worker configuration and is lifted/reduced by a Premium subscription on the storage account. Rate-limit responses (`FLOOD_WAIT` / Bot API `retry_after`) are waited out and retried; a `messages.sendMedia` flood wait retries the already-uploaded file reference with the same random ID instead of re-uploading the chunk, transient broken-pipe/connection-reset errors also retry upload parts and `messages.sendMedia` with the same request/random ID, and chunk uploads returned a rate-limit error get up to five attempts with a fresh encrypted stream. CompleteMultipartUpload keeps running server-side if the S3 client or proxy disconnects/times out. `CHUNK_SIZE` is honored up to `MAX_CHUNK_SIZE` (default 2000 MiB); byte-size env values accept suffixes such as `200MiB` or `200MB`. The effective value and web worker count are logged at startup. Every in-flight request buffers one chunk in memory, so memory use scales with simultaneous uploads × chunk size. S3 completion waits for Telegram storage, so configure the S3 client and reverse proxy timeouts for the total backup time. Telegram account rate limits still apply across concurrent requests and multiple Nimbus replicas.

For 50 MiB chunks, set `CHUNK_SIZE=52428800` and `UPLOAD_WORKERS=3` in the Nimbus Coolify service. For 200 MiB chunks, set `CHUNK_SIZE=209715200`; lower `UPLOAD_WORKERS` and limit simultaneous S3/WebDAV uploads if memory is tight. If `TELEGRAM_BOT_CHUNK_SIZE` is set for the Bot API backend, it overrides `CHUNK_SIZE`. The hosted Bot API still limits each document to 50 MB; use MTProto or a self-hosted Bot API server for larger chunks. Redeploy Nimbus to apply environment changes.

A 4 GiB object uses 82 Telegram chunks at 50 MiB, including with encryption enabled. Multipart backup parts are staged on disk until completion. Keep enough free space for the backups arriving together. Nimbus returns S3 `SlowDown` when it cannot reserve staging space.

Open the account menu to check the current Telegram plan, storage backend, encryption for new uploads and the last file's storage speed. Reopen it to refresh. Premium applies to the MTProto user account. Bot API storage has separate limits. A direct send to a contact uses one Telegram document, up to 2,000 MiB on Standard or 4,000 MiB on Premium. Keep storage chunks small even for multi-gigabyte files.

The web upload queue shows browser-to-Nimbus speed. The account menu measures the last file stored by this server process, including chunk reads, optional AES-256-GCM encryption, Telegram waits and retries. For S3 PUT this includes time waiting for incoming bytes. For multipart uploads it measures the storage step during completion. A duplicate that skips storage leaves the previous measurement intact.

Run `go test ./internal/s3gw ./internal/webdavgw ./internal/app ./internal/store/sqlite` for gateway/storage checks. Set `NIMBUS_TEST_RUSTIC` to a Rustic executable to include local backup, S3 replication, byte-for-byte restore, integrity checks, and pruning.

### WebDAV gateway

Enable `NIMBUS_WEBDAV_ENABLED=true` and point a WebDAV client at port `9092` (or its HTTPS reverse proxy). It is a separate listener, like the S3 gateway, and uses the **same credentials from Settings > S3 Access**: the Basic-auth username is the S3 access key and the password is the S3 secret key. Use HTTPS in front of it; Basic auth is only as private as the connection.

The primary credential is rooted at the drive itself, so `/` lists your top-level folders and files. Additional S3 credentials are rooted at their isolated `.s3-<id>` namespace, exactly as in S3. The `.s3-*` containers are hidden from the primary namespace. Read-only S3 credentials are enforced as read-only in WebDAV too.

Supported methods include `OPTIONS`, `PROPFIND` (Depth 0/1/infinity), `GET`, `HEAD` (with byte ranges and ETags), `PUT`, `MKCOL`, `DELETE`, `COPY`, `MOVE`, `LOCK`, and `UNLOCK`. `PUT` uploads are staged and published atomically: a failed or truncated upload leaves any existing file untouched. `DELETE` moves items to the drive trash, not permanent deletion. `PROPPATCH` cannot store dead properties: Nimbus returns a 207 MultiStatus that refuses each property with 403 because it does not persist arbitrary WebDAV properties. Locks are class 2 and held in memory, so they reset when the process restarts.

Example rclone remote:

```ini
[nimbus]
type = webdav
url = https://your-domain.example
vendor = other
user = <S3 access key>
pass = <S3 secret key>
```

Then `rclone lsd nimbus:` or `rclone mount nimbus: /mnt/nimbus`. For macOS Finder use **Go > Connect to Server** with `https://your-domain.example:9092/`; Windows can map a network drive with WebClient, though Windows may require its Basic-auth-over-HTTP policy to be relaxed when testing without TLS.

### Database backup to Telegram

Nimbus can snapshot its SQLite metadata and upload it to the Telegram storage channel as a clearly named document. Filenames use `<prefix>-<UTC timestamp>-<random>.sqlite` (default prefix `nimbus-db-backup`), or `.sqlite.enc` when `NIMBUS_ENCRYPTION_KEY` is set, in which case the snapshot is AES-256-GCM encrypted before upload. The caption includes the timestamp, size, SHA-256 and an encryption marker when enabled. Snapshots use SQLite's online backup API so the drive stays available while the copy runs; encryption and uploads stream from disk, Telegram rate-limit waits are retried, and a manual HTTP backup keeps running if the client or reverse proxy disconnects (bounded by the two-hour server limit).

Automatic backups run after startup and then every `NIMBUS_DB_BACKUP_INTERVAL_HOURS` (default `24`). A restart does not create a duplicate when a newer backup already exists. Set the interval to `0` to disable the scheduler while keeping manual backups and the retention pre-cleanup snapshot:

```dotenv
NIMBUS_DB_BACKUP_ENABLED=true
NIMBUS_DB_BACKUP_INTERVAL_HOURS=24
```

The built-in command still triggers one backup on demand. It calls the running server over loopback, so a task in the Nimbus container needs no token or auth values:

```bash
/app/nimbus backup
```

It returns immediately after the server starts the upload in the background (`status: "started"`, or `"already_running"` if one is still uploading), so a Coolify scheduled task does not hit its 300-second timeout while Telegram is still receiving the file. The upload continues on the server (bounded by the two-hour server limit). Use `/app/nimbus backup --wait` if you want the command to block until it returns the backup name, Telegram message ID, size, and SHA-256.

If you use Coolify or cron as the external schedule, set `NIMBUS_DB_BACKUP_INTERVAL_HOURS=0` to disable the built-in scheduler, use a single schedule, and avoid duplicate backups:

```dotenv
NIMBUS_DB_BACKUP_INTERVAL_HOURS=0
```

For a task in a separate container, set `NIMBUS_BACKUP_URL` and `NIMBUS_BACKUP_SECRET` (reveal the value with `/app/nimbus secret show backup.secret`). For an external trigger, the authenticated HTTP endpoint is also available. By default it waits and returns the completed backup; add `?async=1` for scheduler-friendly background triggering:

```bash
curl -fsS -X POST "https://your-host/api/v1/backups/telegram" \
  -H "X-Nimbus-Access: $NIMBUS_ACCESS_SECRET" \
  -H "X-Nimbus-Key: $NIMBUS_API_KEY"

curl -fsS -X POST "https://your-host/api/v1/backups/telegram?async=1" \
  -H "X-Nimbus-Access: $NIMBUS_ACCESS_SECRET" \
  -H "X-Nimbus-Key: $NIMBUS_API_KEY"
```

The synchronous response includes the backup name, Telegram message ID, size, and SHA-256. `GET /api/v1/backups/telegram` lists locally indexed backups and includes a `status` object (`running`, `started_at`, `finished_at`, `last_error`, and `last_entry`). Server logs also print per-stage timings (`snapshot created`, `snapshot encrypted`, `hashed`, `uploaded`, `completed`) so a slow upload can be distinguished from snapshot or encryption time. Set `NIMBUS_DB_BACKUP_ENABLED=false` to disable, `NIMBUS_DB_BACKUP_PREFIX` to change the searchable name prefix, and `NIMBUS_DB_BACKUP_KEEP` to retain only the newest N backups (0 keeps all; consider setting a limit if your external schedule runs frequently).

To restore, download the `.sqlite` or `.sqlite.enc` snapshot. **Settings → Backup → Import old database** and the HTTP import endpoint accept both and decrypt `.sqlite.enc` automatically when `NIMBUS_ENCRYPTION_KEY` is set. For a full file replacement, decrypt first with the same key (`/app/nimbus decrypt downloaded.sqlite.enc /tmp/nimbus.db`), stop Nimbus, replace `/data/nimbus.db` with the plaintext snapshot, remove stale `nimbus.db-wal` / `nimbus.db-shm` files, and restart. Encrypted backups cannot be restored without the key.

### Trash retention

Nimbus removes expired trash metadata automatically. The defaults are a 30-day window and one run per day:

```dotenv
TRASH_RETENTION_ENABLED=true
TRASH_RETENTION_DAYS=30
TRASH_RETENTION_INTERVAL_HOURS=24
```

Only database rows are deleted. The original Telegram messages are kept, so retention does not reduce Telegram storage; it reduces SQLite size. Before deleting anything, Nimbus uploads a database snapshot to the Telegram storage channel with a report caption (file/folder counts, logical trash size, DB size before cleanup, retention window, and restore hint). If that backup fails, the run is aborted and no rows are removed. Retention requires `NIMBUS_DB_BACKUP_ENABLED=true`; with backups disabled the scheduler stays off.

The dashboard shows the last run, logical trash size purged, DB size before/after, and the backup message ID. A manual run is available from **Dashboard → Trash retention** (or `POST /api/v1/maintenance/trash-retention` with a session). Retention compacts SQLite after deleting rows; to run the same compaction manually, use `/app/nimbus db vacuum` or `POST /api/v1/maintenance/compact` with a session. The CLI calls the running server over loopback, so it does not start a second server on the same port.

To bring purged entries back, download the snapshot from Telegram and use **Settings → Backup → Import old database** with **Restore trashed items only** enabled, or call the import endpoint with `mode=restore_deleted`. This merges only deleted files/folders back into Trash and gives them a fresh retention window; existing drive data is left alone.

### Merge an old database

Use **Settings → Backup → Import old database** to merge a `.sqlite` snapshot (or an encrypted `.sqlite.enc` snapshot) into the live drive. The merge is additive: existing rows are kept. Encrypted backups are decrypted server-side using `NIMBUS_ENCRYPTION_KEY`; importing one without the key, or with the wrong key, is rejected.

- Folders with the same name at the same path are merged.
- Files whose content hash already exists are skipped.
- A different file with the same name is imported as `name (imported).ext`.
- Deleted/trash entries and unfinished uploads are skipped.
- File parts and hashes are remapped to the imported file IDs.
- Shares, editor projects, data rows, bot grants, social accounts and OAuth configs are imported only when they do not already exist.

With **Restore trashed items only** enabled, Nimbus imports just deleted entries and the live folders needed to place them back in Trash. Ready files stay untouched, and restored entries get a fresh retention window.

A pre-import safety copy of the current database is written to `/data/import-backups` before the merge. To roll back, stop Nimbus, copy the pre-import file over `/data/nimbus.db`, remove `/data/nimbus.db-wal` and `/data/nimbus.db-shm` if present, then restart. The uploaded snapshot holds metadata and Telegram message references, not file bytes. Imported files open only while their original Telegram channel and messages remain available.

The same merge is available over HTTP:

```bash
curl -fsS -X POST "https://your-host/api/v1/backups/import" \
  -H "X-Nimbus-Access: $NIMBUS_ACCESS_SECRET" \
  -H "Authorization: Bearer $NIMBUS_SESSION_TOKEN" \
  -F "file=@nimbus-db-backup.sqlite.enc"
```

### Media fetch engine

Nimbus keeps its existing native extractors and configured API fallbacks. When those cannot resolve a link, it can fall back to local `yt-dlp` for broad site support and high-quality video/audio merging via `ffmpeg`. The Docker image includes both `yt-dlp` and `ffmpeg`; bare-metal installs can set `NIMBUS_YTDLP_PATH`.

## Config

See [`.env.example`](.env.example). Data directory defaults to `./data` (DB + Telegram session).

### TikTok / Instagram / Facebook connections

Settings includes account switching for TikTok, Instagram, and Facebook. Without a developer account, export a Netscape-format `cookies.txt` from a browser where you are logged in, then use **Connect browser session** in Settings. Nimbus encrypts that session at rest and decrypts it only to a temporary file for the active fetch job, then removes it. The externally supplied fallback `NIMBUS_COOKIES` path or `data/cookies.txt` is used as-is (plaintext) and is not managed by Nimbus.

Official provider-app OAuth is only an advanced optional path for deployments that own TikTok/Meta developer apps. Create developer apps with each provider, add the callback URLs below, then save setup in Settings or set the matching environment variables from [`.env.example`](.env.example):

```text
https://your-domain.example/api/v1/social/oauth/tiktok/callback
https://your-domain.example/api/v1/social/oauth/instagram/callback
https://your-domain.example/api/v1/social/oauth/facebook/callback
```

OAuth providers generally require a public HTTPS callback. If Nimbus is only at `http://192.168.100.49:9090` on your LAN, put it behind a reverse proxy/tunnel with TLS and set `NIMBUS_PUBLIC_BASE_URL` to that public URL.

You can connect multiple accounts for the same provider. Use **Connect browser session** or **Add account** to add another login, then **Switch** in Settings to choose the active account Nimbus uses for provider-aware fetches.

## Security notes

- **IP guard (whitelist alerts):** every new client IP that calls the API is recorded and reported **once to your Telegram** (the Nimbus Storage channel by default — the same group as your files — with Saved Messages only as its send-failure fallback, Saved Messages, a custom group by chat ID, or a bot chat configured in Settings → Security with its token stored encrypted in the DB; all chosen in the UI with no env editing, `NIMBUS_IP_ALERT_*` env vars remain only as the initial fallback, tagged `#IPBLOCK` with Phnom Penh time, and never sent as files; every alert type — new IP, login, repeated failures, S3 lockout, test — uses the same chosen destination, and a bot/custom destination never silently falls back to the storage channel), so you can tell whether it's you. The Settings list is **successful-only** (IPs with at least one successful call, plus manual allow/block entries, with ok/failed counts and last status); IPs that only fail are not listed, but a burst of 10+ failed calls (401/403…) triggers its own Telegram alert at most once an hour per IP. In **Settings → Security** choose **Allow** (keep normal) or **Block** for each IP. Default mode `monitor` only alerts — nothing is locked out until you block an IP. Mode and trusted proxies are changed in **Settings → Security** (saved to the DB and applied immediately; `NIMBUS_IP_GUARD_MODE`/`NIMBUS_TRUSTED_PROXIES` are only the initial fallback). `enforce` rejects everything not whitelisted (loopback and `NIMBUS_IP_ALLOWLIST` always pass — use that env list as your lockout escape hatch before enabling enforce). `off` disables tracking. `NIMBUS_IP_BLOCKLIST` always blocks. Alerts are capped at 30/hour; entries can be deleted in Settings, after which a returning IP is reported again. Public IPs are enriched with location + ASN from the free [ip2geo](https://github.com/haxqer/ip2geo) databases (DB-IP Lite, CC BY 4.0) — auto-downloaded into `<DATA_DIR>/ip2geo` on first start and refreshed monthly, checksum-verified, no API key (`NIMBUS_IP2GEO_OFF=true` disables) — and shown in Settings and in the Telegram alert. Forwarded headers (`X-Forwarded-For`/`X-Real-IP`, plus `CF-Connecting-IP` as a fallback) are honored only from trusted proxies (`NIMBUS_TRUSTED_PROXIES`; defaults are loopback + private ranges — covering a same-host/Docker Caddy and Coolify's private (`172.x`) proxy network — plus Cloudflare's edge ranges, so Cloudflare-fronted Coolify traffic resolves to the real client instead of a `172.64–73.x.x` Cloudflare IP; leave it unset on Coolify, remove the Cloudflare ranges in Settings → Security if you don't use Cloudflare, and check Settings → Security shows your real public IP, not a proxy IP), so internet clients cannot spoof a whitelisted IP. Successful logins (Telegram sign-in, session resume, passkey/TOTP sign-in) also send a `#LOGIN` Telegram alert with the client IP, method, time, location/ASN, and user agent — throttled to one per IP per 5 minutes, never for loopback, and disabled when the guard mode is `off`. Public share links and health checks are not IP-gated.
- **Passkey sign-in & TOTP second factor (optional):** after signing in, enable a passkey and/or authenticator-app code in **Settings → Security**. Signing in with a passkey is passwordless — a verified assertion for the server's Telegram account issues a full session immediately with no access key or TOTP afterward. TOTP is a second factor, not a standalone login: after entering the correct access key (and its HttpOnly gate cookie is set), the UI asks for the 6-digit authenticator code to get the session, and `/auth/totp/verify` and gate-only `/auth/resume` both refuse to issue a session without that second factor. Passkeys need HTTPS or localhost (WebAuthn secure context); TOTP secrets are stored encrypted, codes are single-use, and failures are rate-limited per client IP (5 failures lock that IP for 10 minutes) plus a global cap across all IPs (10 failures lock TOTP for 10 minutes) so rotating source addresses cannot brute-force codes. The browser gate cookie holds a signed ≤24h access-key unlock token (not the raw access secret), is exchanged automatically for older raw-secret cookies, and is revoked on logout.
- **Encryption at rest:** when `NIMBUS_ENCRYPTION_KEY` is set (32 bytes as hex or base64; environment only, never stored in the database or Telegram), every new upload to storage is encrypted with AES-256-GCM: file parts from the web UI, API, S3, or WebDAV (including imports, fetched media, and editor exports), Telegram database backups (`.sqlite.enc` snapshots), and all S3 backup objects (database snapshots, file contents, and manifests with `.enc` suffixes). If the variable is unset, new uploads and backups stay plaintext; the dashboard shows an encryption badge only when it is enabled. Downloads, byte-range reads, media caching, thumbnails, and backup imports decrypt transparently; files and backups created before encryption was enabled keep working unchanged. Back up the key securely — losing it makes encrypted file bytes and database backups unrecoverable, and changing it later makes previously encrypted data unreadable. Use `/app/nimbus decrypt <backup.sqlite.enc> <out.sqlite>` with the same key to decrypt a database backup for manual restore.
- **Local credentials and sessions:** Nimbus always encrypts its own secrets at rest with AES-256-GCM, even when `NIMBUS_ENCRYPTION_KEY` is unset. That covers `data/telegram.session`, `data/telegram_api.json`, auto-created bootstrap secrets (`jwt.secret`, `access.secret`, `api.key`, `backup.secret`), S3 gateway credentials (`s3gw.json`), S3 backup settings (`s3-backup.json`, `backup_s3.json`), social OAuth tokens/client secrets, saved social cookie files, OAuth/refresh tokens and share-link tokens in SQLite, and the encrypted TOTP/IP-alert bot secrets in the database. `NIMBUS_ENCRYPTION_KEY` is used as the master key when set (with per-purpose derivation); otherwise Nimbus auto-creates `data/secrets.key` (0600) bound to the host identity. Legacy plaintext files/columns are migrated automatically on load. Reveal a bootstrap secret with `/app/nimbus secret show <name>` (for example `api.key`); the command reads the encrypted file without modifying it. Changing or losing the key makes encrypted local credentials unreadable rather than regenerating them.
- **Telegram session protection:** `data/telegram.session` (the MTProto auth key) is encrypted at rest with AES-256-GCM, so stealing the file alone is not enough to log in as you. Set `NIMBUS_TELEGRAM_SESSION_KEY` (32 bytes as hex/base64) to keep the key only in the environment — then even a copy of the whole `/data` directory cannot decrypt the session. If that is unset, the existing `NIMBUS_ENCRYPTION_KEY` is reused with domain separation when configured. If neither is set, a random key is auto-created at `data/telegram.session.key` (0600) and bound to the host's machine identity, so copying `/data` to another host makes the session unreadable and requires a fresh Telegram sign-in. Legacy plaintext session files are migrated automatically on load; a session that cannot be decrypted (wrong key/host or tampering) is quarantined as `telegram.session.unreadable-*` instead of being used. Losing or rotating the key only invalidates the saved Telegram session.
- Protect the server like a password vault: it also holds `data/telegram.session.key` when no `NIMBUS_TELEGRAM_SESSION_KEY` is configured, and `data/secrets.key` when no `NIMBUS_ENCRYPTION_KEY` is configured, plus your API keys and database.
- Every `/api/v1/*` call requires header `X-Nimbus-Access` matching the access secret (reveal with `/app/nimbus secret show access.secret`, or set `NIMBUS_ACCESS_SECRET`).
- Put TLS + network auth in front if exposed beyond localhost
- Respect [Telegram ToS](https://core.telegram.org/api/terms); this is for personal use

## License

MIT — not affiliated with Telegram, AWS, or Oracle.
