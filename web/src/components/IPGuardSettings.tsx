import { useEffect, useState } from "react";
import {
  Ban,
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Loader2,
  MapPin,
  RefreshCw,
  Search,
  Send,
  Shield,
  SlidersHorizontal,
  Trash2,
} from "lucide-react";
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
import { cn } from "@/lib/utils";
import { ConfirmDialog } from "./ConfirmDialog";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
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
  return (
    lower === "::1" ||
    lower.startsWith("fc") ||
    lower.startsWith("fd") ||
    lower.startsWith("fe8") ||
    lower.startsWith("fe9") ||
    lower.startsWith("fea") ||
    lower.startsWith("feb")
  );
}

const IP_LIST_PAGE_SIZE = 15;
type IPListFilter = "all" | "pending" | "allow" | "block";
type IPListSort = "last" | "first" | "requests" | "address";

type PendingConfirm = {
  title: string;
  message: string;
  confirmLabel: string;
  danger?: boolean;
  action: () => Promise<void>;
};

function decisionIndicator(entry: IPGuardEntry) {
  if (entry.decision === "allow") {
    return (
      <span className="inline-flex items-center gap-1.5 text-xs font-medium text-emerald-600 dark:text-emerald-400">
        <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
        Allowed
      </span>
    );
  }
  if (entry.decision === "block") {
    return (
      <span className="inline-flex items-center gap-1.5 text-xs font-medium text-destructive">
        <span className="h-1.5 w-1.5 rounded-full bg-destructive" />
        Blocked
      </span>
    );
  }
  return (
    <span className="inline-flex items-center gap-1.5 text-xs font-medium text-amber-600 dark:text-amber-400">
      <span className="h-1.5 w-1.5 rounded-full bg-amber-500" />
      New — review
    </span>
  );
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
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [listQuery, setListQuery] = useState("");
  const [listFilter, setListFilter] = useState<IPListFilter>("all");
  const [listSort, setListSort] = useState<IPListSort>("last");
  const [listPage, setListPage] = useState(0);
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const [confirmState, setConfirmState] = useState<PendingConfirm | null>(null);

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

  useEffect(() => {
    setListPage(0);
  }, [listQuery, listFilter, listSort]);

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
    await run(
      entry.id,
      async () => {
        await setIPGuardDecision(token, entry.id, decision);
      },
      decision === "allow" ? `${entry.address} allowed.` : `${entry.address} blocked.`,
    );
  }

  function requestDelete(entry: IPGuardEntry) {
    setConfirmState({
      title: `Remove ${entry.address}?`,
      message: "If this IP connects again it will be reported as new.",
      confirmLabel: "Remove",
      danger: true,
      action: async () => {
        await run(
          entry.id,
          async () => {
            await deleteIPGuardEntry(token, entry.id);
          },
          `${entry.address} removed.`,
        );
      },
    });
  }

  const settingsDirty =
    !!status &&
    (selectedMode !== status.mode ||
      trustedText !== status.trusted_proxies.join(", ") ||
      selectedAlertDest !== status.alert_dest ||
      (selectedAlertDest === "custom" &&
        alertChatIDText.trim() !== (status.alert_chat_id ? String(status.alert_chat_id) : "")) ||
      botTokenText.trim() !== "" ||
      botChatText !== (status.alert_bot_chat_id ?? "") ||
      botAPIText !== (status.alert_bot_api_url ?? ""));

  async function commitSaveSettings() {
    const proxies = trustedText
      .split(/[\s,]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    let alertChatID: number | undefined;
    if (selectedAlertDest === "custom") {
      alertChatID = Number(alertChatIDText.trim());
      if (!Number.isSafeInteger(alertChatID) || alertChatID === 0) {
        setError("Enter a numeric group/chat ID for the custom alert destination (e.g. -1001234567890).");
        return;
      }
    }
    await run(
      "ui-settings",
      async () => {
        await saveIPGuardSettings(token, {
          mode: selectedMode,
          alert_dest: selectedAlertDest,
          alert_chat_id: alertChatID,
          alert_bot_token: botTokenText.trim() || undefined,
          alert_bot_chat_id: botChatText.trim(),
          alert_bot_api_url: botAPIText.trim(),
          trusted_proxies: proxies,
        });
      },
      "IP guard settings saved — applied immediately, no restart needed.",
    );
    setBotTokenText("");
  }

  function onSaveSettings() {
    if (!status) return;
    if (selectedMode === "enforce" && status.mode !== "enforce") {
      const own =
        status.current_ip && status.current_ip !== "127.0.0.1" && status.current_ip !== "::1"
          ? ` Your current IP (${status.current_ip}) is not whitelisted yet — allow it first, or you will be blocked.`
          : "";
      setConfirmState({
        title: "Turn on Enforce mode?",
        message: `Only allowed IPs can use the API after this.${own}`,
        confirmLabel: "Enable Enforce",
        danger: true,
        action: commitSaveSettings,
      });
      return;
    }
    void commitSaveSettings();
  }

  function requestResetSettings() {
    setConfirmState({
      title: "Reset IP guard settings?",
      message: "This clears UI-saved IP guard settings and restores environment defaults.",
      confirmLabel: "Reset",
      danger: true,
      action: async () => {
        await run(
          "ui-reset",
          async () => {
            await saveIPGuardSettings(token, { reset: true });
          },
          "Reset to environment values.",
        );
      },
    });
  }

  async function onAddManual(decision: "allow" | "block") {
    await run(
      "manual",
      async () => {
        await createIPGuardEntry(token, manualAddress.trim(), decision, manualLabel.trim());
        setManualAddress("");
        setManualLabel("");
      },
      decision === "allow" ? "IP/network allowed." : "IP/network blocked.",
    );
  }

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
        [e.address, e.label, e.city, e.region, e.country_name, e.country_code, e.asn, e.asn_org, e.last_path].some(
          (v) => v?.toLowerCase().includes(queryLower),
        ),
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

  function requestBulk(action: "allow" | "block" | "delete") {
    const ids = [...selectedIds];
    if (ids.length === 0) return;
    const label = action === "delete" ? "Remove" : action === "allow" ? "Allow" : "Block";
    setConfirmState({
      title: `${label} ${ids.length} selected IP${ids.length > 1 ? "s" : ""}?`,
      message:
        action === "delete"
          ? "Selected IP records will be removed from the whitelist log."
          : `All ${ids.length} selected entries will be marked as ${action === "allow" ? "allowed" : "blocked"}.`,
      confirmLabel: label,
      danger: action !== "allow",
      action: async () => {
        await run(
          "bulk",
          async () => {
            for (const id of ids) {
              if (action === "delete") await deleteIPGuardEntry(token, id);
              else await setIPGuardDecision(token, id, action);
            }
            setSelectedIds(new Set());
          },
          `${ids.length} IP${ids.length > 1 ? "s" : ""} ${label.toLowerCase()}ed.`,
        );
      },
    });
  }

  if (loading) {
    return (
      <div className="space-y-4">
        <Skeleton className="h-44 w-full rounded-2xl" />
        <Skeleton className="h-56 w-full rounded-2xl" />
      </div>
    );
  }

  return (
    <div className="space-y-8">
      {(error || message) && (
        <div className="space-y-2">
          {error && (
            <Alert variant="destructive">
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}
          {message && (
            <Alert>
              <Check className="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
              <AlertDescription>{message}</AlertDescription>
            </Alert>
          )}
        </div>
      )}

      {/* Section 1: IP Guard Policy */}
      <section className="space-y-3">
        <div className="flex flex-wrap items-end justify-between gap-2">
          <div className="min-w-0">
            <h2 className="flex items-center gap-2 font-display text-base font-bold tracking-tight text-foreground">
              <Shield className="h-4 w-4 text-primary" />
              IP Guard Protection
            </h2>
            <p className="mt-0.5 text-[13px] text-muted-foreground">
              Monitor or restrict API access by client IP and route new-IP (#IPBLOCK) and successful-login (#LOGIN) alerts to Telegram.
            </p>
          </div>
          {status && (
            <div className="flex items-center gap-2 text-xs font-medium text-muted-foreground">
              {status.pending_count ? (
                <>
                  <span className="text-amber-600 dark:text-amber-400 tabular-nums">{status.pending_count} new</span>
                  <span aria-hidden>·</span>
                </>
              ) : null}
              <span
                className={
                  status.mode === "enforce"
                    ? "font-semibold capitalize text-destructive"
                    : status.mode === "monitor"
                      ? "font-semibold capitalize text-primary"
                      : "capitalize text-muted-foreground"
                }
              >
                {status.mode}
              </span>
            </div>
          )}
        </div>

        {status && (
          <div className="overflow-hidden rounded-2xl border border-border bg-card">
            <div className="divide-y divide-border/70">
              {/* Current session summary */}
              <div className="flex flex-wrap items-center justify-between gap-2 bg-muted/25 px-5 py-3 text-xs text-muted-foreground">
                <span>
                  Current IP:{" "}
                  <code className="font-mono font-semibold text-foreground">{status.current_ip ?? "unknown"}</code>
                  {fmtGeo(status.current_geo) && <> · {fmtGeo(status.current_geo)}</>}
                </span>
                <Button
                  size="sm"
                  variant="outline"
                  className="h-7 text-xs"
                  disabled={busyId != null}
                  onClick={() =>
                    void run(
                      "current",
                      async () => {
                        await allowCurrentIP(token);
                      },
                      "Your current IP is allowed.",
                    )
                  }
                >
                  {busyId === "current" ? <Loader2 className="h-3 w-3 animate-spin" /> : <Check className="h-3 w-3" />}
                  Allow current IP
                </Button>
              </div>

              {/* Row 1: Protection Mode */}
              <div className="grid gap-3 px-5 py-4 sm:grid-cols-[200px_minmax(0,1fr)] sm:items-center">
                <div>
                  <p className="text-sm font-medium text-foreground">Mode</p>
                  <p className="text-xs text-muted-foreground">
                    {status.mode_source === "ui" ? "Saved in UI" : `Env (${status.env_mode})`}
                  </p>
                </div>
                <div className="space-y-2.5">
                  <div className="inline-flex flex-wrap rounded-xl border border-border bg-muted/45 p-1">
                    {(
                      [
                        { id: "monitor", label: "Monitor" },
                        { id: "enforce", label: "Enforce" },
                        { id: "off", label: "Off" },
                      ] as const
                    ).map((m) => (
                      <button
                        key={m.id}
                        type="button"
                        disabled={busyId != null}
                        onClick={() => setSelectedMode(m.id)}
                        className={cn(
                          "rounded-lg px-3.5 py-1.5 text-xs font-medium transition-colors",
                          selectedMode === m.id
                            ? m.id === "enforce"
                              ? "bg-destructive text-destructive-foreground shadow-2xs"
                              : "bg-card text-foreground shadow-2xs"
                            : "text-muted-foreground hover:text-foreground",
                        )}
                      >
                        {m.label}
                      </button>
                    ))}
                  </div>
                  <p className="text-xs text-muted-foreground">
                    {selectedMode === "enforce"
                      ? "Only whitelisted IPs may access the API. Make sure your current IP is allowed first."
                      : selectedMode === "off"
                        ? "IP checks are disabled; no traffic is logged or blocked."
                        : "New IPs are logged and reported to Telegram without interrupting traffic."}
                  </p>
                </div>
              </div>

              {/* Row 2: Alert Destination */}
              <div className="grid gap-3 px-5 py-4 sm:grid-cols-[200px_minmax(0,1fr)] sm:items-start">
                <div>
                  <p className="text-sm font-medium text-foreground">Alert destination</p>
                  <p className="text-xs text-muted-foreground">
                    {status.alert_channel ?? "Not configured"}
                  </p>
                </div>
                <div className="space-y-3">
                  <div className="flex flex-wrap gap-1.5">
                    {(
                      [
                        { value: "storage", label: "Storage group" },
                        { value: "saved", label: "Saved Messages" },
                        { value: "bot", label: "Bot chat" },
                        { value: "custom", label: "Custom group" },
                      ] as const
                    ).map((d) => (
                      <button
                        key={d.value}
                        type="button"
                        disabled={busyId != null}
                        onClick={() => setSelectedAlertDest(d.value)}
                        className={cn(
                          "rounded-lg border px-3 py-1.5 text-xs font-medium transition-colors",
                          selectedAlertDest === d.value
                            ? "border-primary/40 bg-primary/10 text-primary"
                            : "border-border bg-background text-muted-foreground hover:text-foreground",
                        )}
                      >
                        {d.label}
                      </button>
                    ))}
                  </div>

                  {selectedAlertDest === "custom" && (
                    <div className="grid max-w-sm gap-1.5">
                      <Label htmlFor="ip-alert-chat-id" className="text-xs">
                        Group/channel chat ID
                      </Label>
                      <Input
                        id="ip-alert-chat-id"
                        value={alertChatIDText}
                        onChange={(e) => setAlertChatIDText(e.target.value)}
                        placeholder="-1001234567890"
                        className="h-9 font-mono text-xs"
                        disabled={busyId != null}
                      />
                    </div>
                  )}

                  {selectedAlertDest === "bot" && (
                    <div className="grid gap-2.5 sm:grid-cols-2">
                      <div className="grid gap-1">
                        <Label htmlFor="ip-bot-token-inline" className="text-xs">
                          Bot token
                        </Label>
                        <Input
                          id="ip-bot-token-inline"
                          type="password"
                          autoComplete="off"
                          value={botTokenText}
                          onChange={(e) => setBotTokenText(e.target.value)}
                          placeholder={status.alert_bot_configured ? "Configured — leave empty" : "123456:ABC…"}
                          className="h-9 font-mono text-xs"
                          disabled={busyId != null}
                        />
                      </div>
                      <div className="grid gap-1">
                        <Label htmlFor="ip-bot-chat-inline" className="text-xs">
                          Bot chat ID
                        </Label>
                        <Input
                          id="ip-bot-chat-inline"
                          value={botChatText}
                          onChange={(e) => setBotChatText(e.target.value)}
                          placeholder="-1001234567890"
                          className="h-9 font-mono text-xs"
                          disabled={busyId != null}
                        />
                      </div>
                    </div>
                  )}
                </div>
              </div>

              {/* Row 3: Collapsible Advanced Proxy & Bot Settings */}
              <div>
                <button
                  type="button"
                  aria-expanded={showAdvanced}
                  onClick={() => setShowAdvanced((v) => !v)}
                  className="flex w-full items-center justify-between gap-2 px-5 py-3 text-left text-xs font-medium text-muted-foreground transition-colors hover:bg-muted/35 hover:text-foreground"
                >
                  <span className="flex items-center gap-2">
                    <SlidersHorizontal className="h-3.5 w-3.5" />
                    Advanced proxy &amp; bot API settings
                  </span>
                  <ChevronDown className={cn("h-4 w-4 transition-transform", showAdvanced && "rotate-180")} />
                </button>
                {showAdvanced && (
                  <div className="space-y-4 border-t border-border/60 bg-muted/20 px-5 py-4">
                    <div className="grid gap-1.5">
                      <Label htmlFor="ip-trusted-proxies" className="text-xs">
                        Trusted proxies (comma-separated IPs/CIDRs for X-Forwarded-For)
                      </Label>
                      <Textarea
                        id="ip-trusted-proxies"
                        rows={2}
                        value={trustedText}
                        onChange={(e) => setTrustedText(e.target.value)}
                        placeholder="127.0.0.1, ::1, 172.16.0.0/12"
                        className="bg-background font-mono text-xs"
                        disabled={busyId != null}
                      />
                    </div>
                    <div className="grid gap-1.5">
                      <Label htmlFor="ip-bot-api" className="text-xs">
                        Bot API base URL
                      </Label>
                      <Input
                        id="ip-bot-api"
                        value={botAPIText}
                        onChange={(e) => setBotAPIText(e.target.value)}
                        placeholder="https://api.telegram.org"
                        className="h-9 bg-background font-mono text-xs"
                        disabled={busyId != null}
                      />
                    </div>
                    {(status.env_allow.length > 0 || status.env_block.length > 0) && (
                      <div className="space-y-1 text-xs text-muted-foreground">
                        {status.env_allow.length > 0 && (
                          <p>
                            Env allowlist: <code className="font-mono text-foreground">{status.env_allow.join(", ")}</code>
                          </p>
                        )}
                        {status.env_block.length > 0 && (
                          <p>
                            Env blocklist: <code className="font-mono text-foreground">{status.env_block.join(", ")}</code>
                          </p>
                        )}
                      </div>
                    )}
                  </div>
                )}
              </div>

              {/* Footer Action Bar */}
              <div className="flex flex-wrap items-center justify-between gap-2 bg-muted/25 px-5 py-3">
                <div className="flex flex-wrap items-center gap-2">
                  <Button size="sm" disabled={busyId != null || !settingsDirty} onClick={onSaveSettings}>
                    {busyId === "ui-settings" && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                    Save policy
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    disabled={busyId != null}
                    onClick={() =>
                      void run(
                        "test",
                        async () => {
                          await testIPGuardAlert(token);
                        },
                        "Test alert sent — check your Telegram.",
                      )
                    }
                  >
                    {busyId === "test" ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
                    Send test alert
                  </Button>
                </div>
                {(status.mode_source === "ui" ||
                  status.trusted_proxies_source === "ui" ||
                  status.alert_dest_source === "ui") && (
                  <Button
                    size="sm"
                    variant="ghost"
                    className="text-xs text-muted-foreground"
                    disabled={busyId != null}
                    onClick={requestResetSettings}
                  >
                    Reset to env
                  </Button>
                )}
              </div>
            </div>
          </div>
        )}
      </section>

      {/* Section 2: Observed & Whitelisted IPs */}
      <section className="space-y-3">
        <div className="flex flex-wrap items-end justify-between gap-2">
          <div className="min-w-0">
            <h2 className="font-display text-base font-bold tracking-tight text-foreground">
              Observed &amp; Whitelisted IPs
            </h2>
            <p className="mt-0.5 text-[13px] text-muted-foreground">
              Clients with successful API requests plus manual allow/block rules. Successful logins also send a #LOGIN Telegram alert with the client IP (once per IP per 5 minutes; loopback excluded).
            </p>
          </div>
          <Button
            size="sm"
            variant="outline"
            className="h-8 text-xs"
            disabled={busyId != null}
            onClick={() => void run("refresh", refresh)}
          >
            <RefreshCw className={cn("h-3.5 w-3.5", busyId === "refresh" && "animate-spin")} />
            Refresh
          </Button>
        </div>

        <div className="overflow-hidden rounded-2xl border border-border bg-card">
          <div className="divide-y divide-border/70">
            {/* Filter & Search Toolbar */}
            {status && status.entries.length > 0 && (
              <div className="space-y-3 p-4">
                <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
                  <div className="relative flex-1">
                    <Search className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                    <Input
                      value={listQuery}
                      onChange={(e) => setListQuery(e.target.value)}
                      placeholder="Search IP, label, city, or ASN…"
                      className="h-9 pl-8 text-xs"
                      aria-label="Search IPs"
                    />
                  </div>
                  <div className="relative shrink-0">
                    <select
                      value={listSort}
                      onChange={(e) => setListSort(e.target.value as IPListSort)}
                      className="h-9 w-full appearance-none rounded-xl border border-border bg-background pl-3 pr-8 text-xs font-medium text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring sm:w-auto"
                      aria-label="Sort IPs"
                    >
                      <option value="last">Sort: Last seen</option>
                      <option value="first">Sort: First seen</option>
                      <option value="requests">Sort: Requests</option>
                      <option value="address">Sort: IP address</option>
                    </select>
                    <ChevronDown className="pointer-events-none absolute right-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                  </div>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="inline-flex flex-wrap rounded-xl border border-border bg-muted/45 p-1">
                    {(
                      [
                        { v: "all" as const, label: "All" },
                        { v: "pending" as const, label: "New" },
                        { v: "allow" as const, label: "Allowed" },
                        { v: "block" as const, label: "Blocked" },
                      ]
                    ).map((f) => (
                      <button
                        key={f.v}
                        type="button"
                        disabled={busyId != null}
                        onClick={() => setListFilter(f.v)}
                        className={cn(
                          "rounded-lg px-2.5 py-1 text-xs font-medium tabular-nums transition-colors",
                          listFilter === f.v
                            ? "bg-card text-foreground shadow-2xs"
                            : "text-muted-foreground hover:text-foreground",
                        )}
                      >
                        {f.label} ({listCounts[f.v]})
                      </button>
                    ))}
                  </div>

                  {pagedEntries.length > 0 && (
                    <label className="flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground">
                      <input
                        type="checkbox"
                        checked={pageAllSelected}
                        onChange={toggleSelectPage}
                        className="h-3.5 w-3.5 accent-primary"
                        aria-label="Select this page"
                      />
                      Select page
                    </label>
                  )}
                </div>

                {selectedIds.size > 0 && (
                  <div className="flex flex-wrap items-center gap-2 rounded-xl bg-muted/50 px-3 py-2">
                    <span className="text-xs font-medium tabular-nums">{selectedIds.size} selected</span>
                    <Button size="sm" variant="outline" className="h-7 text-xs" disabled={busyId != null} onClick={() => requestBulk("allow")}>
                      <Check className="h-3.5 w-3.5" /> Allow
                    </Button>
                    <Button size="sm" variant="destructive" className="h-7 text-xs" disabled={busyId != null} onClick={() => requestBulk("block")}>
                      <Ban className="h-3.5 w-3.5" /> Block
                    </Button>
                    <Button size="sm" variant="ghost" className="h-7 text-xs text-destructive" disabled={busyId != null} onClick={() => requestBulk("delete")}>
                      <Trash2 className="h-3.5 w-3.5" /> Delete
                    </Button>
                    <Button size="sm" variant="ghost" className="ml-auto h-7 text-xs" disabled={busyId != null} onClick={() => setSelectedIds(new Set())}>
                      Clear
                    </Button>
                  </div>
                )}
              </div>
            )}

            {/* Hairline-Divided IP Entries */}
            {!status || status.entries.length === 0 ? (
              <p className="px-5 py-8 text-center text-sm text-muted-foreground">
                No observed IPs yet. The first successful API request will appear here.
              </p>
            ) : filteredEntries.length === 0 ? (
              <p className="px-5 py-8 text-center text-sm text-muted-foreground">
                No IPs match this filter{listQuery.trim() ? ` for “${listQuery.trim()}”` : ""}.
              </p>
            ) : (
              pagedEntries.map((entry) => (
                <div
                  key={entry.id}
                  className="flex flex-wrap items-center justify-between gap-3 px-5 py-3.5 transition-colors hover:bg-muted/20"
                >
                  <div className="flex min-w-0 items-start gap-3">
                    <input
                      type="checkbox"
                      checked={selectedIds.has(entry.id)}
                      onChange={() => toggleSelect(entry.id)}
                      className="mt-1 h-4 w-4 shrink-0 accent-primary"
                      aria-label={`Select ${entry.address}`}
                    />
                    <div className="grid min-w-0 gap-0.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <code className="font-mono text-sm font-semibold text-foreground">{entry.address}</code>
                        {decisionIndicator(entry)}
                        {entry.label && <span className="text-xs text-muted-foreground">· {entry.label}</span>}
                      </div>
                      <p className="truncate text-xs text-muted-foreground tabular-nums">
                        {entry.request_count.toLocaleString()} requests · Last {fmtDateTime(entry.last_seen_at)}
                        {outcomeText(entry) ? ` · ${outcomeText(entry)}` : ""}
                      </p>
                      {fmtGeo(entry) ? (
                        <p className="flex items-center gap-1 truncate text-xs text-muted-foreground">
                          <MapPin className="h-3 w-3 shrink-0" /> {fmtGeo(entry)}
                        </p>
                      ) : (
                        isPrivateAddress(entry.address) && (
                          <p className="text-xs text-muted-foreground">Private network</p>
                        )
                      )}
                    </div>
                  </div>

                  <div className="flex shrink-0 items-center gap-1.5">
                    {entry.decision !== "allow" && (
                      <Button
                        size="sm"
                        variant="outline"
                        className="h-8 text-xs"
                        disabled={busyId === entry.id}
                        onClick={() => void onDecision(entry, "allow")}
                      >
                        <Check className="h-3.5 w-3.5" /> Allow
                      </Button>
                    )}
                    {entry.decision !== "block" && (
                      <Button
                        size="sm"
                        variant="outline"
                        className="h-8 border-destructive/30 text-xs text-destructive hover:bg-destructive/10 hover:text-destructive"
                        disabled={busyId === entry.id}
                        onClick={() => void onDecision(entry, "block")}
                      >
                        <Ban className="h-3.5 w-3.5" /> Block
                      </Button>
                    )}
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      className="h-8 w-8 text-muted-foreground hover:text-destructive"
                      aria-label={`Remove ${entry.address}`}
                      disabled={busyId === entry.id}
                      onClick={() => requestDelete(entry)}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                </div>
              ))
            )}

            {filteredEntries.length > IP_LIST_PAGE_SIZE && (
              <div className="flex items-center justify-between gap-2 px-5 py-3">
                <span className="text-xs text-muted-foreground tabular-nums">
                  Page {safePage + 1} of {totalPages} · {filteredEntries.length} IPs
                </span>
                <div className="flex gap-1.5">
                  <Button
                    size="sm"
                    variant="outline"
                    className="h-8 text-xs"
                    disabled={busyId != null || safePage === 0}
                    onClick={() => setListPage(safePage - 1)}
                  >
                    <ChevronLeft className="h-3.5 w-3.5" /> Prev
                  </Button>
                  <Button
                    size="sm"
                    variant="outline"
                    className="h-8 text-xs"
                    disabled={busyId != null || safePage >= totalPages - 1}
                    onClick={() => setListPage(safePage + 1)}
                  >
                    Next <ChevronRight className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </div>
            )}

            {/* Manual IP/CIDR Footer Bar */}
            <div className="flex flex-col gap-2 bg-muted/25 px-5 py-3.5 sm:flex-row sm:items-center">
              <Input
                value={manualAddress}
                onChange={(e) => setManualAddress(e.target.value)}
                placeholder="Add IP or CIDR (e.g. 203.0.113.7)"
                className="h-9 flex-1 bg-background font-mono text-xs"
                disabled={busyId === "manual"}
              />
              <Input
                value={manualLabel}
                onChange={(e) => setManualLabel(e.target.value)}
                placeholder="Label (optional)"
                className="h-9 bg-background text-xs sm:w-40"
                disabled={busyId === "manual"}
              />
              <div className="flex shrink-0 gap-1.5">
                <Button
                  size="sm"
                  className="h-9 text-xs"
                  disabled={busyId != null || !manualAddress.trim()}
                  onClick={() => void onAddManual("allow")}
                >
                  Allow
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  className="h-9 border-destructive/30 text-xs text-destructive hover:bg-destructive/10 hover:text-destructive"
                  disabled={busyId != null || !manualAddress.trim()}
                  onClick={() => void onAddManual("block")}
                >
                  Block
                </Button>
              </div>
            </div>
          </div>
        </div>
      </section>

      {confirmState && (
        <ConfirmDialog
          title={confirmState.title}
          message={confirmState.message}
          confirmLabel={confirmState.confirmLabel}
          danger={confirmState.danger}
          onConfirm={() => {
            const runAction = confirmState.action;
            setConfirmState(null);
            void runAction();
          }}
          onCancel={() => setConfirmState(null)}
        />
      )}
    </div>
  );
}
