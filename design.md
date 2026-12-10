# Nimbus design system — Midnight Vault

> Supersedes the previous warm-paper light theme. User-pinned direction (Dec 2026):
> a personal drive whose bytes sleep in Telegram channels is presented as a
> **midnight vault you enter**, not a generic light Drive clone.

## Scene & mode
Operate mode. One owner-operator, mostly at night, on desktop and phone.
Scanability and familiar affordances outrank decoration; the vault identity
lives in ground, colour commitment, type character, and a few signature
surfaces (auth door, sidebar frame, mobile dock).

## Colour (all in `web/src/index.css` `:root`, OKLCH, dark only)
| Token | Value | Role |
|---|---|---|
| `--background` | `oklch(0.165 0.028 258)` | Ink-navy field; body adds a fixed cyan moonlight glow top-left, violet depth bottom-right, sparse 1px stars |
| `--card` / `--popover` | `0.205` / `0.225` (259) | Panels, dialogs, menus |
| `--primary` | `oklch(0.72 0.135 222)` | Sky-cyan accent: primary actions, active nav/view states, selection, focus rings, chart 1 |
| `--primary-foreground` | `oklch(0.145 0.035 258)` | Ink text on cyan (contrast 8.3:1) |
| `--muted-foreground` | `oklch(0.74 0.022 250)` | Secondary text (≥7.8:1 on bg/card) |
| `--accent` | `oklch(0.31 0.07 232)` | Hover washes, drop targets |
| `--chart-2/3/4` | violet 292 / amber 78 / teal 185 | Dashboard kind colours — bars must match legend dots (`Progress indicatorClassName`) |
| `--radius` | `0.75rem` | Cards 12px; pills only for small toggles/chips |

## Type
- **Manrope** (600–800) — display: page titles, stat numerals, card/dialog titles, wordmark. Tight tracking (−0.02em).
- **Inter** — UI body, buttons, inputs, tables.
- **IBM Plex Mono** — data labels only: nav group labels, stat labels, counts/meta lines, table headers, code chips. Never body copy.

## Surfaces & signature moves
- `.vault-glass` — blur + inner top highlight + soft shadow; reserved for the sidebar frame, auth door card, and nothing else. Flat panels elsewhere carry border **or** shadow, never both.
- `.vault-glow` — cyan ring + outer glow; selection, empty-state icon tiles.
- Kind-tinted file glyphs (`FileThumb`): folder amber, image cyan, video violet, audio teal, pdf rose, text sky, archive orange — a moonlight pool behind each glyph over ink.
- Mobile dock: solid `bg-popover` (never translucent over content) with a fixed fade strip (`from-background`) above it so scrolling content dissolves instead of clipping.
- Auth: drenched glow behind the door card is the one theatrical moment; error alerts always print problem + recovery.

## Interaction rules
- Cyan carries primary action, current section/view, and selection only — not decoration.
- Disabled primary buttons keep `opacity-80` so the label stays legible.
- Grid checkboxes overlay the thumbnail: hidden at rest on hover-capable pointers, 60% at rest on touch (`[@media(hover:none)]`), full in selection mode.
- Motion: 150–250ms state transitions, exponential ease-out, `prefers-reduced-motion` honoured. No page-load choreography.
- Browser chrome is themed: selection, caret, scrollbars, focus rings all draw from the tokens.

## Durable UX principles (unchanged by the reskin)
User-first hierarchy; one design system composed into screens; every component
has default/hover/focus/active/disabled/loading/success/error/empty states;
skeletons over spinners; errors say what happened and what to do next; empty
states teach with a real action; semantic HTML and keyboard access first;
responsive behaviour is structural (sidebar collapse, dock, table density);
frontend never validates trust — the server authorises.

## Layout — 3-Pane Pro (Dec 2026, user-pinned)

Replaces the previous single-canvas sidebar+table layout. Three panes from `lg` (≥1024px):

1. **Nav pane** (260px, collapsible to 72px rail): brand, FILES/STORAGE groups, user footer. Vault-glass.
2. **Work pane** (flexible): pane toolbar (⌘K-focused search with kbd hint, Grid/List toggle, New folder / Note / Fetch / cyan Upload), breadcrumb, Manrope folder title with mono count, dense file table or grid. Row click inspects; name/thumb click opens (unchanged flow); drag-and-drop upload/move unchanged.
3. **Inspector pane** (300px at `lg`, 340px at `xl`, sticky, `border-l`): last clicked / single-selected item — large preview surface, name, kind badge, type/size/status metadata, full action stack (Open, Download, Share, Send to Telegram, Media Studio, Edit, Rename, Move, Delete). Multi-selection shows bulk Move/Delete. Empty state teaches the pane. At `lg` (1024–1279px) the nav pane is forced to its 72px rail so all three panes fit. Below `lg` the pane is hidden and the preview modal carries the job. Clicking a row/card inspects (highlighted in pane 2); opening is explicit via double-click, the inspector's Open button, or the item menu.

Dashboard is a **bento grid** (`lg:grid-cols-12`): Stored hero (span 5, 40px numeral) + Files (3) + In trash (4); activity chart (7) + by-type (5); by-channel (7, with channel-count badge) + trash retention (5). Mobile stacks hero-first.

Settings, S3 Buckets, and Trash render inside panes 1–2 with the shared `PageHeader`; Trash also gets the inspector (Delete forever).
