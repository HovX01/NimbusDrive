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

## Visual world — Personal OS (user-pinned, Dec 2026)
Bright home-screen layout: no sidebar or inspector. A top bar (brand, ⌘K search, Upload, user), a greeting + widget home screen (storage hero, quick actions, recent media, folder cover tiles, activity, trash retention), a single-pane file view (cover-tile grid or clean list), and a floating pill dock (Home / Drive / Upload / Trash / More). Manrope display, Inter UI, IBM Plex Mono data labels, indigo accent on near-white. Earlier dark Midnight Vault and 3-Pane Pro layouts were rejected by the user as crowded and same-y.

## Constraints
- Operate mode: scanability and familiar affordances outrank decoration; one accent (indigo) carries primary actions, active navigation/view states, and focus.
- Every interactive element keeps hover/focus/active/disabled/loading/error states; errors name the problem and the recovery.
- Motion is state feedback (150–250ms), respects `prefers-reduced-motion`.
- Never trust frontend validation; sensitive operations are authorised on the server.
