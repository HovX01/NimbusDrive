import { useEffect, useState } from "react";
import { Ban, Check, Loader2, RefreshCw, Send, Shield, Trash2 } from "lucide-react";
import {
  allowCurrentIP,
  createIPGuardEntry,
  deleteIPGuardEntry,
  fetchIPGuardSettings,
  setIPGuardDecision,
  testIPGuardAlert,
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

function fmtDateTime(value?: string) {
  if (!value) return "—";
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? "—" : d.toLocaleString();
}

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

  async function refresh() {
    const s = await fetchIPGuardSettings(token);
    setStatus(s);
  }

  useEffect(() => {
    refresh()
      .catch((e: Error) => setError(e.message))
      .finally(() => setLoading(false));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [token]);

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

  async function onAddManual(decision: "allow" | "block") {
    await run("manual", async () => {
      await createIPGuardEntry(token, manualAddress.trim(), decision, manualLabel.trim());
      setManualAddress("");
      setManualLabel("");
    }, decision === "allow" ? "IP/network allowed." : "IP/network blocked.");
  }

  if (loading) {
    return <Skeleton className="h-40 w-full max-w-3xl" />;
  }

  const modeText =
    status?.mode === "enforce"
      ? "Enforce: only allowed IPs can use the API. New IPs are still reported to Telegram."
      : status?.mode === "off"
        ? "Off: IP checking is disabled (NIMBUS_IP_GUARD_MODE=off)."
        : "Monitor: new IPs are sent to your Telegram and kept working until you block them. Normal traffic is never interrupted.";

  return (
    <Card className="max-w-3xl">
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
            </span>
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
            {status.trusted_proxies && status.trusted_proxies.length > 0 && (
              <span>
                Trusted proxies (<code>NIMBUS_TRUSTED_PROXIES</code>): <code className="font-mono">{status.trusted_proxies.join(", ")}</code>
              </span>
            )}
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

        {!status || status.entries.length === 0 ? (
          <p className="text-sm text-muted-foreground">No IPs seen yet. The first API call from a new IP will appear here and be sent to your Telegram.</p>
        ) : (
          <div className="grid gap-2">
            {status.entries.map((entry) => (
              <div key={entry.id} className="flex flex-wrap items-center justify-between gap-2 rounded-xl border px-3.5 py-3">
                <span className="grid min-w-0 gap-0.5">
                  <span className="flex flex-wrap items-center gap-2">
                    <code className="font-mono text-sm font-semibold">{entry.address}</code>
                    {decisionBadge(entry)}
                    {entry.label && <span className="text-xs text-muted-foreground">{entry.label}</span>}
                  </span>
                  <small className="truncate text-xs text-muted-foreground">
                    First {fmtDateTime(entry.first_seen_at)} · Last {fmtDateTime(entry.last_seen_at)} · {entry.request_count} requests
                    {entry.last_path ? ` · ${entry.last_path}` : ""}
                  </small>
                  {entry.last_user_agent && <small className="truncate text-xs text-muted-foreground">{entry.last_user_agent}</small>}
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
