# Nimbus design system — Personal OS

> Supersedes Midnight Vault (dark) and the 3-Pane Pro layout. User-pinned
> direction (Dec 2026): the previous dark sidebar layouts were rejected as
> "same old layout, too dark, too crowded, generic boxes". Nimbus is now a
> **bright personal-OS home screen**: widgets first, folders as cover tiles,
> one clean file pane, floating pill navigation.

## Scene & mode
Operate mode. One owner-operator, all day, desktop and phone. Familiar,
spacious, calm — identity lives in the home-screen widget composition,
cover tiles, and the floating dock, not in chrome.

## Colour (all in `web/src/index.css` `:root`, OKLCH, light only)
| Token | Value | Role |
|---|---|---|
| `--background` | `oklch(0.975 0.004 260)` | Near-white field; body adds one soft indigo wash at the top |
| `--card` / `--popover` | white | Widgets, tiles, menus, dialogs |
| `--primary` | `oklch(0.52 0.19 268)` | Indigo-violet accent: Upload, active dock pill, view toggle, chart 1, focus rings |
| `--primary-foreground` | white | Text on primary (≥4.5:1) |
| `--muted` / `--secondary` | `oklch(0.94 0.006 260)` | Search fields, segmented controls, tinted icon chips |
| `--muted-foreground` | `oklch(0.5 0.02 260)` | Secondary text (≥5.3:1 on bg/card) |
| `--accent` | `oklch(0.93 0.03 270)` | Hover washes |
| `--chart-2/3/4` | cyan 210 / amber 75 / emerald 165 | Storage-by-kind bars — must match legend (`Progress indicatorClassName`) |
| `--radius` | `0.875rem` | Cards 14–24px in components; pills for dock/toggles/chips |

Kind tints (`FileThumb`): folder amber-50/600, image cyan, video violet,
audio teal, pdf rose, text sky, archive orange — saturated glyph on a
pastel pool, never *-300 on white.

## Logo & user chip
- **Logo**: indigo rounded square (25% radius) with a white cloud
  (overlapping circles over a pill bar), inline SVG in `BrandMark`
  (`#5546d8` fill matching `--primary`); `web/public/logo.svg` is the source,
  `logo.png` (512) / `favicon.png` (192) are generated from it for PWA/manifest.
- **User chip**: **name first, avatar after** — right-aligned name/handle
  block, then the avatar flush at the edge (`UserBadge`), inside a pill
  trigger (`UserMenu`). The account dropdown reuses the same badge.

## Auth screens
Split brand panel + form: indigo hero panel (white cloud mark, "Your cloud,
at home.", three checkmarked promises on desktop) beside a centered form
column; on mobile the panel becomes a hero block and the form rises over it
as a white rounded sheet (`-mt-8 rounded-t-[2rem]`). Copy is friendly and
vault-free ("Welcome back", "Unlock Nimbus"). Secrets shown by credential
fields are masked by default (see below) — including the API key.

## Credentials (Settings)
Every credential value uses `CredentialField`: a labeled, break-all mono
block (select-all, ≥44px tall, wraps instead of scrolling sideways) with a
per-field Copy button (Copied feedback; icon-only under `sm` with an
aria-label) and — for secrets — an Eye/EyeOff toggle masking behind fixed
dots. Applies to API key/base, S3 endpoint/access/secret, and every
credential row. Editable fields (Region, backup form) stay real inputs.

## Type
- **Manrope** (600–800) — display: greeting, page titles, widget numerals, card titles.
- **Inter** — UI body, buttons, inputs, tables.
- **IBM Plex Mono** — data labels only: widget labels, counts/meta, table headers, code chips.

## Layout — Personal OS (no sidebar, no inspector)
- **Top bar** (sticky, blur): brand button (→ Home) left, centered ⌘K search
  pill on Drive/Trash (mobile gets its own search row in the file pane),
  Upload + user menu right. Content column `max-w-[1180px]`, generous padding.
- **Home** (section id `dashboard`): greeting by time of day + storage line;
  widget grid — Storage hero (span 7, by-kind bars), Quick actions (span 5,
  Upload/New folder/Fetch/Note tiles), Recent media (span 12, snap-x cover
  carousel from drive root), Folders (span 12, big cover tiles → Drive),
  Upload activity (span 7, 14-day bars), Trash retention (span 5, Run now).
  Every grid card carries `min-w-0` — a wide child must never stretch the page.
- **Drive / Trash**: single pane. Breadcrumb pills → Manrope title + mono
  count → actions row (Grid/List segmented, New folder, Note, Fetch) →
  files. Grid = cover tiles (artwork top, name + menu below, checkbox on the
  artwork corner, visible at rest on touch). List = clean rows in one card
  (Type hides <sm, Size/Location hide <md). Click opens; selection toolbar
  appears in place. Drag-and-drop upload/move unchanged.
- **Floating dock**: centered pill, all viewports — Home, Drive, Upload FAB
  (create sheet: Upload/New folder/Note/Fetch), Trash, More (sheet: Home,
  Trash, Storage API, S3 Buckets, Sign out). Active = indigo pill. Hides on
  scroll down, returns on scroll up; sheets anchor above it. Content gets
  safe-area bottom clearance (no fade strip — it ghosted text above the
  dock and read as a rendering bug). Selecting
  files raises a dark floating selection bar (count / Clear / Select all /
  Move / Delete) above the dock; `/` focuses search, `Esc` in search clears
  it, `⌘K` focuses search at any time. Section switches fade once (200ms).
- **Settings / S3**: shared `PageHeader` in the same centered column.
  Settings uses pill tabs with icons (scrollable on mobile — the tab list
  must be `w-full` inside `min-w-0` ancestors or its intrinsic width forces
  page-level horizontal overflow), rounded-2xl section cards, a
  "Using your API key" 3-step help card beside API access, eye-toggle secret
  reveal, `ConfirmDialog` (never native `window.confirm`) for destructive
  credential actions, iOS-style divided switch rows with descriptions,
  provider initial chips on account cards, and icon-led empty states.
  Mobile-first configuration: the pill tab bar is sticky under the top bar
  (scrollbar hidden, clipped pill shows it scrolls), every Settings input
  and its paired Copy/Eye button is 44px tall, primary action groups stack
  full-width on mobile (`grid-cols-1 → sm:flex`), and account/credential
  action rows stack below their labels. The owner mainly configures from a
  phone, so these targets are not desktop concessions — they are the form.

## Interaction rules
- Indigo carries primary actions, active nav/view states, and focus only.
- Disabled primary buttons keep `opacity-80` so labels stay legible.
- Errors print problem + recovery. Empty states teach with a real action.
- Motion: 150–250ms state transitions, exponential ease-out,
  `prefers-reduced-motion` honoured. No page-load choreography.
- Browser chrome themed: selection, caret, scrollbars, focus rings.

## Durable UX principles (unchanged by reskins)
User-first hierarchy; one design system composed into screens; every
component has default/hover/focus/active/disabled/loading/success/error/
empty states; skeletons over spinners; semantic HTML and keyboard access
first; responsive behaviour is structural; frontend never validates trust —
the server authorises.
