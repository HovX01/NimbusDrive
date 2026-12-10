import { useEffect, useState } from "react";
import { Ban, Check, ChevronLeft, ChevronRight, Loader2, MapPin, RefreshCw, Search, Send, Shield, Trash2 } from "lucide-react";
import {
  allowCurrentIP,
  createIPGuardEntry,
  deleteIPGuardEntry,
  fetchIPGuardSettings,
  saveIPGuardSettings,
  setIPGuardDecision,
  testIPGuardAlert,
  type IPGeoInfo,
  type IPGuardEntry,
  type IPGuardStatus,
} from "../api";
import { Alert, AlertDescription } from "./ui/alert";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "./ui/card";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { Skeleton } from "./ui/skeleton";
import { Textarea } from "./ui/textarea";

function fmtDateTime(value?: string) {
  if (!value) return "—";
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? "—" : d.toLocaleString();
}

function fmtGeo(geo?: IPGeoInfo | null): string {
  if (!geo) return "";
  const parts = [geo.city, geo.region, geo.country_name].filter(Boolean);
  const loc = parts.join(", ") || geo.country_code || "";
  const asn = geo.asn ? `${geo.asn}${geo.asn_org ? ` ${geo.asn_org}` : ""}` : "";
  return [loc, asn].filter(Boolean).join(" · ");
}

function outcomeText(entry: IPGuardEntry): string {
  const parts: string[] = [];
  if (entry.success_count > 0) parts.push(`${entry.success_count} ok`);
  if (entry.failed_count > 0) parts.push(`${entry.failed_count} failed`);
  if (entry.last_status) parts.push(`last ${entry.last_status}`);
  return parts.join(" · ");
}

function isPrivateAddress(address: string): boolean {
  const v4 = address.split(".");
  if (v4.length === 4) {
    const a = Number(v4[0]);
    const b = Number(v4[1]);
    if (a === 10 || a === 127) return true;
    if (a === 172 && b >= 16 && b <= 31) return true;
    if (a === 192 && b === 168) return true;
    if (a === 169 && b === 254) return true;
    if (a === 100 && b >= 64 && b <= 127) return true;
    return false;
  }
  const lower = address.toLowerCase();
  return lower === "::1" || lower.startsWith("fc") || lower.startsWith("fd") || lower.startsWith("fe8") || lower.startsWith("fe9") || lower.startsWith("fea") || lower.startsWith("feb");
}

const IP_LIST_PAGE_SIZE = 15;
type IPListFilter = "all" | "pending" | "allow" | "block";
type IPListSort = "last" | "first" | "requests" | "address";

function decisionBadge(entry: IPGuardEntry) {
  if (entry.decision === "allow") return <Badge>Allowed</Badge>;
  if (entry.decision === "block") return <Badge className="bg-destructive text-destructive-foreground">Blocked</Badge>;
  return <Badge variant="secondary">New — review</Badge>;
}

export function IPGuardSettings({ token }: { token: string }) {
  const [status, setStatus] = useState<IPGuardStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [busyId, setBusyId] = useState<string | null>(null);
  const [manualAddress, setManualAddress] = useState("");
  const [manualLabel, setManualLabel] = useState("");
  const [selectedMode, setSelectedMode] = useState<IPGuardStatus["mode"]>("monitor");
  const [trustedText, setTrustedText] = useState("");
  const [selectedAlertDest, setSelectedAlertDest] = useState<IPGuardStatus["alert_dest"]>("storage");
  const [alertChatIDText, setAlertChatIDText] = useState("");
  const [botTokenText, setBotTokenText] = useState("");
  const [botChatText, setBotChatText] = useState("");
  const [botAPIText, setBotAPIText] = useState("");
  const [listQuery, setListQuery] = useState("");
  const [listFilter, setListFilter] = useState<IPListFilter>("all");
  const [listSort, setListSort] = useState<IPListSort>("last");
  const [listPage, setListPage] = useState(0);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());

  async function refresh() {
    const s = await fetchIPGuardSettings(token);
    setStatus(s);
    setSelectedMode(s.mode);
    setTrustedText(s.trusted_proxies.join(", "));
    setSelectedAlertDest(s.alert_dest);
    setAlertChatIDText(s.alert_chat_id ? String(s.alert_chat_id) : "");
    setBotChatText(s.alert_bot_chat_id ?? "");
    setBotAPIText(s.alert_bot_api_url ?? "");
  }

  useEffect(() => {
    refresh()
      .catch((e: Error) => setError(e.message))
      .finally(() => setLoading(false));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [token]);

  // Reset to the first page whenever the view changes.
  useEffect(() => {
    setListPage(0);
  }, [listQuery, listFilter, listSort]);

  // Keep selection within entries that still exist after a refresh.
  useEffect(() => {
    setSelectedIds((prev) => {
      if (prev.size === 0) return prev;
      const valid = new Set((status?.entries ?? []).map((e) => e.id));
      const next = new Set([...prev].filter((id) => valid.has(id)));
      return next.size === prev.size ? prev : next;
    });
  }, [status]);

  async function run(id: string, fn: () => Promise<void>, ok?: string) {
    setBusyId(id);
    setError("");
    setMessage("");
    try {
      await fn();
      await refresh();
      if (ok) setMessage(ok);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusyId(null);
    }
  }

  async function onDecision(entry: IPGuardEntry, decision: "allow" | "block") {
    await run(entry.id, async () => {
      await setIPGuardDecision(token, entry.id, decision);
    }, decision === "allow" ? `${entry.address} allowed — keep normal.` : `${entry.address} blocked.`);
  }

  async function onDelete(entry: IPGuardEntry) {
    if (!window.confirm(`Remove ${entry.address}? If it connects again it will be reported as new.`)) return;
    await run(entry.id, async () => {
      await deleteIPGuardEntry(token, entry.id);
    }, `${entry.address} removed.`);
  }

  const settingsDirty =
    !!status &&
    (selectedMode !== status.mode ||
      trustedText !== status.trusted_proxies.join(", ") ||
      selectedAlertDest !== status.alert_dest ||
      (selectedAlertDest === "custom" && alertChatIDText.trim() !== (status.alert_chat_id ? String(status.alert_chat_id) : "")) ||
      botTokenText.trim() !== "" ||
      botChatText !== (status.alert_bot_chat_id ?? "") ||
      botAPIText !== (status.alert_bot_api_url ?? ""));

  async function onSaveSettings() {
    if (!status) return;
    if (selectedMode === "enforce" && status.mode !== "enforce") {
      const own = status.current_ip && status.current_ip !== "127.0.0.1" && status.current_ip !== "::1" ? ` Your current IP (${status.current_ip}) is not whitelisted yet — allow it first, or you will be blocked.` : "";
      if (!window.confirm(`Turn on Enforce mode? Only allowed IPs can use the API after this.${own}`)) return;
    }
    const proxies = trustedText.split(/[\s,]+/).map((s) => s.trim()).filter(Boolean);
    let alertChatID: number | undefined;
    if (selectedAlertDest === "custom") {
      alertChatID = Number(alertChatIDText.trim());
      if (!Number.isSafeInteger(alertChatID) || alertChatID === 0) {
        setError("Enter a numeric group/chat ID for the custom alert destination (e.g. -1001234567890).");
        return;
      }
    }
    await run("ui-settings", async () => {
      await saveIPGuardSettings(token, {
        mode: selectedMode,
        alert_dest: selectedAlertDest,
        alert_chat_id: alertChatID,
        alert_bot_token: botTokenText.trim() || undefined,
        alert_bot_chat_id: botChatText.trim(),
        alert_bot_api_url: botAPIText.trim(),
        trusted_proxies: proxies,
      });
    }, "IP guard settings saved — applied immediately, no restart needed.");
    setBotTokenText("");
  }

  async function onResetSettings() {
    if (!window.confirm("Clear the UI-saved IP guard settings and go back to the environment values?")) return;
    await run("ui-reset", async () => {
      await saveIPGuardSettings(token, { reset: true });
    }, "Reset to environment values.");
  }

  async function onAddManual(decision: "allow" | "block") {
    await run("manual", async () => {
      await createIPGuardEntry(token, manualAddress.trim(), decision, manualLabel.trim());
      setManualAddress("");
      setManualLabel("");
    }, decision === "allow" ? "IP/network allowed." : "IP/network blocked.");
  }

  // --- IP list view: search / filter / sort / paginate / bulk-select ---
  const allEntries = status?.entries ?? [];
  const listCounts: Record<IPListFilter, number> = {
    all: allEntries.length,
    pending: allEntries.filter((e) => e.decision === "pending").length,
    allow: allEntries.filter((e) => e.decision === "allow").length,
    block: allEntries.filter((e) => e.decision === "block").length,
  };
  const queryLower = listQuery.trim().toLowerCase();
  const filteredEntries = allEntries
    .filter((e) => listFilter === "all" || e.decision === listFilter)
    .filter(
      (e) =>
        !queryLower ||
        [e.address, e.label, e.city, e.region, e.country_name, e.country_code, e.asn, e.asn_org, e.last_path]
          .some((v) => v?.toLowerCase().includes(queryLower)),
    )
    .sort((a, b) => {
      switch (listSort) {
        case "first":
          return new Date(b.first_seen_at).getTime() - new Date(a.first_seen_at).getTime();
        case "requests":
          return b.request_count - a.request_count;
        case "address":
          return a.address.localeCompare(b.address);
        default:
          return new Date(b.last_seen_at).getTime() - new Date(a.last_seen_at).getTime();
      }
    });
  const totalPages = Math.max(1, Math.ceil(filteredEntries.length / IP_LIST_PAGE_SIZE));
  const safePage = Math.min(listPage, totalPages - 1);
  const pagedEntries = filteredEntries.slice(safePage * IP_LIST_PAGE_SIZE, (safePage + 1) * IP_LIST_PAGE_SIZE);
  const pageAllSelected = pagedEntries.length > 0 && pagedEntries.every((e) => selectedIds.has(e.id));

  function toggleSelect(id: string) {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  function toggleSelectPage() {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (pageAllSelected) pagedEntries.forEach((e) => next.delete(e.id));
      else pagedEntries.forEach((e) => next.add(e.id));
      return next;
    });
  }

  async function onBulk(action: "allow" | "block" | "delete") {
    const ids = [...selectedIds];
    if (ids.length === 0) return;
    const label = action === "delete" ? "Remove" : action === "allow" ? "Allow" : "Block";
    if (!window.confirm(`${label} ${ids.length} selected IP${ids.length > 1 ? "s" : ""}?`)) return;
    await run("bulk", async () => {
      for (const id of ids) {
        if (action === "delete") await deleteIPGuardEntry(token, id);
        else await setIPGuardDecision(token, id, action);
      }
      setSelectedIds(new Set());
    }, `${ids.length} IP${ids.length > 1 ? "s" : ""} ${label.toLowerCase()}ed.`);
  }

  if (loading) {
    return <Skeleton className="h-40 w-full max-w-3xl" />;
  }

  const modeText =
    status?.mode === "enforce"
      ? "Enforce: only allowed IPs can use the API. New IPs are still reported to Telegram."
      : status?.mode === "off"
        ? "Off: IP checking is disabled. Turn it back on here anytime — settings save to the server, no restart or .env edit needed."
        : "Monitor: new IPs are sent to your Telegram and kept working until you block them. Normal traffic is never interrupted.";

  return (
    <Card className="min-w-0 max-w-3xl">
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <Shield className="h-5 w-5" /> IP whitelist
          {status?.pending_count ? <Badge variant="secondary">{status.pending_count} new</Badge> : null}
          {status && (
            <Badge
              variant={status.mode === "off" ? "muted" : "secondary"}
              className={status.mode === "enforce" ? "bg-destructive text-destructive-foreground" : undefined}
            >
              {status.mode}
            </Badge>
          )}
        </CardTitle>
        <CardDescription>
          {modeText} New IPs are reported via Telegram ({status?.alert_channel ?? "not configured"}
          {status?.alert_configured ? ", configured" : ", not configured — alerts only appear here"}). Allow means
          “keep normal”; Block rejects that IP.
        </CardDescription>
      </CardHeader>
      <CardContent className="grid gap-3">
        {error && (
          <Alert variant="destructive">
            <AlertDescription>{error}</AlertDescription>
          </Alert>
        )}
        {message && (
          <Alert>
            <AlertDescription>{message}</AlertDescription>
          </Alert>
        )}

        {status && (
          <div className="grid gap-1 text-sm text-muted-foreground">
            <span>
              Your current IP: <code className="font-mono text-foreground">{status.current_ip ?? "unknown"}</code>
              {fmtGeo(status.current_geo) && <> — {fmtGeo(status.current_geo)}</>}
            </span>
            {status.geo_ready && (
              <span>IP geolocation by DB-IP (CC BY 4.0) via ip2geo — databases update monthly.</span>
            )}
            {status.env_allow.length > 0 && (
              <span>
                Always allowed (env <code>NIMBUS_IP_ALLOWLIST</code>): <code className="font-mono">{status.env_allow.join(", ")}</code>
              </span>
            )}
            {status.env_block.length > 0 && (
              <span>
                Always blocked (env <code>NIMBUS_IP_BLOCKLIST</code>): <code className="font-mono">{status.env_block.join(", ")}</code>
              </span>
            )}
          </div>
        )}

        {status && (
          <div className="grid gap-3 rounded-xl border p-3.5">
            <div className="grid gap-2">
              <span className="flex flex-wrap items-center gap-2">
                <Label>Mode</Label>
                <Badge variant="secondary">
                  {status.mode_source === "ui" ? "saved from this UI" : `environment (${status.env_mode})`}
                </Badge>
              </span>
              <div className="flex flex-wrap gap-2">
                {(["monitor", "enforce", "off"] as const).map((m) => (
                  <Button
                    key={m}
                    size="sm"
                    variant={selectedMode === m ? "default" : "outline"}
                    disabled={busyId != null}
                    onClick={() => setSelectedMode(m)}
                  >
                    {selectedMode === m && <Check className="mr-1 h-4 w-4" />}
                    {m === "monitor" ? "Monitor (alert only)" : m === "enforce" ? "Enforce (whitelist only)" : "Off"}
                  </Button>
                ))}
              </div>
              {selectedMode === "enforce" && status.mode !== "enforce" && (
                <Alert variant="destructive">
                  <AlertDescription>
                    Enforce blocks every IP that is not allowed — including your current IP ({status.current_ip ?? "unknown"}) unless you allow it first below.
                  </AlertDescription>
                </Alert>
              )}
            </div>
            <div className="grid gap-1.5">
              <span className="flex flex-wrap items-center gap-2">
                <Label htmlFor="ip-trusted-proxies">Trusted proxies</Label>
                <Badge variant="secondary">
                  {status.trusted_proxies_source === "ui"
                    ? "saved from this UI"
                    : status.trusted_proxies_source === "environment"
                      ? "environment"
                      : "defaults (loopback + private)"}
                </Badge>
              </span>
              <Textarea
                id="ip-trusted-proxies"
                rows={2}
                value={trustedText}
                onChange={(e) => setTrustedText(e.target.value)}
                placeholder="127.0.0.1, ::1, 172.16.0.0/12"
                className="font-mono text-xs"
                disabled={busyId != null}
              />
              <p className="text-xs text-muted-foreground">
                Only these peers may supply <code>X-Forwarded-For</code> / <code>X-Real-IP</code> (comma-separated IPs/CIDRs).
                Clear the field to trust nobody. Leave it as shown to keep the current list.
              </p>
            </div>
            <div className="grid gap-2">
              <span className="flex flex-wrap items-center gap-2">
                <Label>Alert destination</Label>
                <Badge variant="secondary">
                  {status.alert_dest_source === "ui" ? "saved from this UI" : "environment / default"}
                </Badge>
              </span>
              <div className="flex flex-wrap gap-2">
                {(
                  [
                    { value: "storage", label: "Storage group (default)" },
                    { value: "saved", label: "Saved Messages" },
                    { value: "bot", label: "Bot chat" },
                    { value: "custom", label: "Custom group" },
                  ] as const
                ).map((d) => (
                  <Button
                    key={d.value}
                    size="sm"
                    variant={selectedAlertDest === d.value ? "default" : "outline"}
                    disabled={busyId != null}
                    title={d.value === "bot" && !status.alert_bot_configured ? "Fill the bot token + chat ID below, then Save with Bot chat selected" : undefined}
                    onClick={() => setSelectedAlertDest(d.value)}
                  >
                    {selectedAlertDest === d.value && <Check className="mr-1 h-4 w-4" />}
                    {d.label}
                  </Button>
                ))}
              </div>
              {selectedAlertDest === "custom" && (
                <div className="grid gap-1.5">
                  <Label htmlFor="ip-alert-chat-id">Group/channel chat ID</Label>
                  <Input
                    id="ip-alert-chat-id"
                    value={alertChatIDText}
                    onChange={(e) => setAlertChatIDText(e.target.value)}
                    placeholder="-1001234567890 or 1234567890"
                    className="font-mono text-xs"
                    disabled={busyId != null}
                  />
                  <p className="text-xs text-muted-foreground">
                    Any group, channel, or user this Telegram account can see. Bot-style <code>-100…</code> IDs are accepted.
                    Alerts are tagged <code>#IPBLOCK</code> (new IPs) and <code>#LOGIN</code> (successful logins) with Phnom Penh time.
                  </p>
                </div>
              )}
              {selectedAlertDest === "storage" && (
                <p className="text-xs text-muted-foreground">
                  Alerts post as text into the Nimbus Storage channel — the same group your files are stored in. No env config needed.
                </p>
              )}
            </div>
            <div className="grid gap-2">
              <span className="flex flex-wrap items-center gap-2">
                <Label>Bot chat (optional)</Label>
                <Badge variant="secondary">{status.alert_bot_configured ? "configured" : "not configured"}</Badge>
              </span>
              <div className="grid gap-2 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="ip-bot-token">Bot token</Label>
                  <Input
                    id="ip-bot-token"
                    type="password"
                    autoComplete="off"
                    value={botTokenText}
                    onChange={(e) => setBotTokenText(e.target.value)}
                    placeholder={status.alert_bot_configured ? "Configured — leave empty to keep" : "123456:ABC… from @BotFather"}
                    className="font-mono text-xs"
                    disabled={busyId != null}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="ip-bot-chat">Bot chat ID</Label>
                  <Input
                    id="ip-bot-chat"
                    value={botChatText}
                    onChange={(e) => setBotChatText(e.target.value)}
                    placeholder="-1001234567890"
                    className="font-mono text-xs"
                    disabled={busyId != null}
                  />
                </div>
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="ip-bot-api">Bot API base URL</Label>
                <Input
                  id="ip-bot-api"
                  value={botAPIText}
                  onChange={(e) => setBotAPIText(e.target.value)}
                  placeholder="https://api.telegram.org"
                  className="font-mono text-xs"
                  disabled={busyId != null}
                />
              </div>
              <p className="text-xs text-muted-foreground">
                Used when the destination is Bot chat. The token is stored encrypted in the database and never shown again;
                leave it empty to keep the saved one. Env <code>NIMBUS_IP_ALERT_*</code> remains only as the initial fallback.
              </p>
            </div>
            <div className="flex flex-wrap gap-2">
              <Button size="sm" disabled={busyId != null || !settingsDirty} onClick={() => void onSaveSettings()}>
                {busyId === "ui-settings" ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : null}
                Save settings
              </Button>
              {(status.mode_source === "ui" || status.trusted_proxies_source === "ui" || status.alert_dest_source === "ui") && (
                <Button size="sm" variant="ghost" disabled={busyId != null} onClick={() => void onResetSettings()}>
                  Reset to environment
                </Button>
              )}
            </div>
          </div>
        )}

        <div className="flex flex-wrap gap-2">
          <Button size="sm" disabled={busyId != null} onClick={() => void run("current", async () => { await allowCurrentIP(token); }, "Your current IP is allowed.")}>
            {busyId === "current" ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : <Check className="mr-2 h-4 w-4" />}
            Allow my current IP
          </Button>
          <Button size="sm" variant="outline" disabled={busyId != null} onClick={() => void run("test", async () => { await testIPGuardAlert(token); }, "Test alert sent — check your Telegram.")}>
            {busyId === "test" ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : <Send className="mr-2 h-4 w-4" />}
            Send test alert
          </Button>
          <Button size="sm" variant="ghost" disabled={busyId != null} onClick={() => void run("refresh", refresh)}>
            <RefreshCw className={`mr-2 h-4 w-4 ${busyId === "refresh" ? "animate-spin" : ""}`} /> Refresh
          </Button>
        </div>

        <p className="text-xs text-muted-foreground">
          Listed here: IPs with at least one successful call, plus anything you manually allow/block. IPs that only
          fail (e.g. repeated 401s) are not listed, but bursts of 10+ failures send a Telegram alert.
          Successful logins also send a <code>#LOGIN</code> Telegram alert with the client IP (once per IP per 5 minutes; loopback excluded).
        </p>
        {!status || status.entries.length === 0 ? (
          <p className="text-sm text-muted-foreground">No successful IPs yet. The first successful API call from a new IP will appear here and be sent to your Telegram.</p>
        ) : (
          <div className="grid gap-3">
            <div className="grid gap-2">
              <div className="flex flex-col gap-2 sm:flex-row">
                <div className="relative flex-1">
                  <Search className="pointer-events-none absolute left-2.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={listQuery}
                    onChange={(e) => setListQuery(e.target.value)}
                    placeholder="Search IP, label, city, ASN…"
                    className="pl-8"
                    aria-label="Search IPs"
                  />
                </div>
                <select
                  value={listSort}
                  onChange={(e) => setListSort(e.target.value as IPListSort)}
                  className="h-9 rounded-md border border-input bg-background px-2 text-sm"
                  aria-label="Sort IPs"
                >
                  <option value="last">Last seen</option>
                  <option value="first">First seen</option>
                  <option value="requests">Most requests</option>
                  <option value="address">IP address</option>
                </select>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                {(
                  [
                    { v: "all" as const, label: "All" },
                    { v: "pending" as const, label: "New" },
                    { v: "allow" as const, label: "Allowed" },
                    { v: "block" as const, label: "Blocked" },
                  ]
                ).map((f) => (
                  <Button
                    key={f.v}
                    size="sm"
                    variant={listFilter === f.v ? "default" : "outline"}
                    disabled={busyId != null}
                    onClick={() => setListFilter(f.v)}
                  >
                    {f.label} ({listCounts[f.v]})
                  </Button>
                ))}
                {pagedEntries.length > 0 && (
                  <label className="ml-1 flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground">
                    <input
                      type="checkbox"
                      checked={pageAllSelected}
                      onChange={toggleSelectPage}
                      className="h-4 w-4 accent-primary"
                      aria-label="Select this page"
                    />
                    Select page
                  </label>
                )}
              </div>
              {selectedIds.size > 0 && (
                <div className="flex flex-wrap items-center gap-2 rounded-xl bg-muted/50 px-3 py-2">
                  <span className="text-sm font-medium">{selectedIds.size} selected</span>
                  <Button size="sm" variant="outline" disabled={busyId != null} onClick={() => void onBulk("allow")}>
                    <Check className="mr-1 h-4 w-4" /> Allow
                  </Button>
                  <Button size="sm" variant="destructive" disabled={busyId != null} onClick={() => void onBulk("block")}>
                    <Ban className="mr-1 h-4 w-4" /> Block
                  </Button>
                  <Button size="sm" variant="ghost" disabled={busyId != null} onClick={() => void onBulk("delete")}>
                    <Trash2 className="mr-1 h-4 w-4 text-destructive" /> Delete
                  </Button>
                  <Button size="sm" variant="ghost" disabled={busyId != null} onClick={() => setSelectedIds(new Set())}>
                    Clear
                  </Button>
                </div>
              )}
            </div>
            {filteredEntries.length === 0 ? (
              <p className="text-sm text-muted-foreground">No IPs match this filter{listQuery.trim() ? ` for “${listQuery.trim()}”` : ""}.</p>
            ) : (
              <div className="grid gap-2">
                {pagedEntries.map((entry) => (
                  <div key={entry.id} className="flex flex-wrap items-center justify-between gap-2 rounded-xl border px-3.5 py-3">
                    <span className="flex min-w-0 items-start gap-2.5">
                      <input
                        type="checkbox"
                        checked={selectedIds.has(entry.id)}
                        onChange={() => toggleSelect(entry.id)}
                        className="mt-1 h-4 w-4 shrink-0 accent-primary"
                        aria-label={`Select ${entry.address}`}
                      />
                      <span className="grid min-w-0 gap-0.5">
                  <span className="flex flex-wrap items-center gap-2">
                    <code className="font-mono text-sm font-semibold">{entry.address}</code>
                    {decisionBadge(entry)}
                    {entry.label && <span className="text-xs text-muted-foreground">{entry.label}</span>}
                  </span>
                  <small className="truncate text-xs text-muted-foreground">
                    First {fmtDateTime(entry.first_seen_at)} · Last {fmtDateTime(entry.last_seen_at)} · {entry.request_count} requests
                    {outcomeText(entry) ? ` · ${outcomeText(entry)}` : ""}
                    {entry.last_path ? ` · ${entry.last_path}` : ""}
                  </small>
                  {entry.last_user_agent && <small className="truncate text-xs text-muted-foreground">{entry.last_user_agent}</small>}
                  {fmtGeo(entry) ? (
                    <small className="flex items-center gap-1 truncate text-xs text-muted-foreground">
                      <MapPin className="h-3 w-3 shrink-0" /> {fmtGeo(entry)}
                    </small>
                  ) : (
                    isPrivateAddress(entry.address) && (
                      <small className="text-xs text-muted-foreground">Private network</small>
                    )
                  )}
                      </span>
                    </span>
                    <span className="flex items-center gap-1.5">
                  {entry.decision !== "allow" && (
                    <Button size="sm" variant="outline" disabled={busyId === entry.id} onClick={() => void onDecision(entry, "allow")}>
                      <Check className="mr-1 h-4 w-4" /> Keep / Allow
                    </Button>
                  )}
                  {entry.decision !== "block" && (
                    <Button size="sm" variant="destructive" disabled={busyId === entry.id} onClick={() => void onDecision(entry, "block")}>
                      <Ban className="mr-1 h-4 w-4" /> Block
                    </Button>
                  )}
                      <Button size="sm" variant="ghost" disabled={busyId === entry.id} onClick={() => void onDelete(entry)}>
                        <Trash2 className="h-4 w-4 text-destructive" />
                      </Button>
                    </span>
                  </div>
                ))}
              </div>
            )}
            {filteredEntries.length > IP_LIST_PAGE_SIZE && (
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs text-muted-foreground">
                  Page {safePage + 1} of {totalPages} · {filteredEntries.length} IPs
                </span>
                <div className="flex gap-1.5">
                  <Button size="sm" variant="outline" disabled={busyId != null || safePage === 0} onClick={() => setListPage(safePage - 1)}>
                    <ChevronLeft className="mr-1 h-4 w-4" /> Prev
                  </Button>
                  <Button size="sm" variant="outline" disabled={busyId != null || safePage >= totalPages - 1} onClick={() => setListPage(safePage + 1)}>
                    Next <ChevronRight className="ml-1 h-4 w-4" />
                  </Button>
                </div>
              </div>
            )}
          </div>
        )}

        <div className="grid gap-2 border-t pt-3">
          <Label>Add IP or CIDR manually</Label>
          <div className="flex flex-col gap-2 sm:flex-row">
            <Input
              value={manualAddress}
              onChange={(e) => setManualAddress(e.target.value)}
              placeholder="203.0.113.7 or 192.168.1.0/24"
              className="font-mono"
              disabled={busyId === "manual"}
            />
            <Input
              value={manualLabel}
              onChange={(e) => setManualLabel(e.target.value)}
              placeholder="Label (optional)"
              disabled={busyId === "manual"}
            />
          </div>
          <div className="flex gap-2">
            <Button size="sm" disabled={busyId != null || !manualAddress.trim()} onClick={() => void onAddManual("allow")}>
              Add as allowed
            </Button>
            <Button size="sm" variant="destructive" disabled={busyId != null || !manualAddress.trim()} onClick={() => void onAddManual("block")}>
              Add as blocked
            </Button>
          </div>
        </div>
      </CardContent>
    </Card>
  );
}
