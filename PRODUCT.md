# Nimbus — Product

## What it is
A personal cloud drive whose file bytes live in the owner's own Telegram channels. Metadata lives in a local database (SQLite/Postgres); Nimbus is the always-on web/API server in front of it — no desktop app needed after Telegram login.

## Users
- The owner-operator (single-user, self-hosted): protects the server like a password vault, unlocks it with an access key, signs in with Telegram, manages files from desktop and phone.
- Programmatic clients via the Storage API (`X-Nimbus-Key`) and the S3 gateway for backups.

## Core jobs
1. Unlock the server (access key), connect Telegram (api_id/api_hash), sign in by phone code (+2FA).
2. Organise the drive: folders, upload (drag-and-drop), rename, move, trash/restore, search, preview media, share links, send to Telegram, fetch/import from URLs, quick notes, in-browser media editing.
3. See storage truth: dashboard by kind/channel, trash retention, DB backup to Telegram.
4. Expose storage to tools: Storage API keys and S3 buckets/gateway.

## Visual world — Midnight Vault (user-pinned, Dec 2026)
The drive is a vault you enter at night: files sleep in Telegram channels, so the UI is deep ink-navy with cyan moonlight, glass-dark shell panels, Manrope display type, Inter UI text, and IBM Plex Mono for data labels (counts, sizes, nav groups). Warm-paper light theme was retired as interchangeable with generic Drive clones.

## Constraints
- Operate mode: scanability and familiar affordances outrank decoration; one accent (cyan) carries primary actions, selection, and active states.
- Every interactive element keeps hover/focus/active/disabled/loading/error states; errors name the problem and the recovery.
- Motion is state feedback (150–250ms), respects `prefers-reduced-motion`.
- Never trust frontend validation; sensitive operations are authorised on the server.
