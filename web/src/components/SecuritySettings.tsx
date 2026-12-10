import { useEffect, useState } from "react";
import { Check, Copy, Fingerprint, Loader2, Pencil, ShieldCheck, Timer, Trash2 } from "lucide-react";
import {
  beginTOTPEnrollment,
  confirmTOTPEnrollment,
  deletePasskey,
  disableTOTP,
  fetchSecurityStatus,
  passkeySupported,
  registerPasskey,
  renamePasskey,
  type PasskeyInfo,
} from "../api";
import { copyText } from "../lib/clipboard";
import { ConfirmDialog } from "./ConfirmDialog";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { Skeleton } from "./ui/skeleton";

function fmtDate(value?: string) {
  if (!value) return "never";
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? "never" : d.toLocaleDateString();
}

export function SecuritySettings({ token }: { token: string }) {
  const [passkeys, setPasskeys] = useState<PasskeyInfo[]>([]);
  const [totpEnabled, setTotpEnabled] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [newName, setNewName] = useState("");
  const [busy, setBusy] = useState(false);
  const [renameId, setRenameId] = useState<string | null>(null);
  const [renameValue, setRenameValue] = useState("");
  const [copied, setCopied] = useState(false);
  const [pendingDelete, setPendingDelete] = useState<PasskeyInfo | null>(null);

  const [enroll, setEnroll] = useState<{ challengeId: string; secret: string; otpauthUri: string } | null>(null);
  const [enrollCode, setEnrollCode] = useState("");
  const [disableCode, setDisableCode] = useState("");

  const supported = passkeySupported();

  async function refresh() {
    const s = await fetchSecurityStatus(token);
    setPasskeys(s.passkeys ?? []);
    setTotpEnabled(Boolean(s.totp_enabled));
  }

  useEffect(() => {
    refresh()
      .catch((e: Error) => setError(e.message))
      .finally(() => setLoading(false));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [token]);

  async function run(fn: () => Promise<void>, ok?: string) {
    setBusy(true);
    setError("");
    setMessage("");
    try {
      await fn();
      if (ok) setMessage(ok);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function onAddPasskey() {
    await run(async () => {
      await registerPasskey(token, newName.trim() || "Passkey");
      setNewName("");
      await refresh();
    }, "Passkey added. You can now unlock with it instead of the access key.");
  }

  async function onRename(id: string) {
    await run(async () => {
      await renamePasskey(token, id, renameValue.trim());
      setRenameId(null);
      await refresh();
    });
  }

  async function confirmDeletePasskey(pk: PasskeyInfo) {
    setPendingDelete(null);
    await run(async () => {
      await deletePasskey(token, pk.id);
      await refresh();
    }, "Passkey removed.");
  }

  async function onBeginEnroll() {
    await run(async () => {
      const r = await beginTOTPEnrollment(token);
      setEnroll({ challengeId: r.challenge_id, secret: r.secret, otpauthUri: r.otpauth_uri });
      setEnrollCode("");
    });
  }

  async function onConfirmEnroll() {
    if (!enroll) return;
    await run(async () => {
      await confirmTOTPEnrollment(token, enroll.challengeId, enrollCode);
      setEnroll(null);
      setEnrollCode("");
      await refresh();
    }, "Authenticator enabled. Use a 6-digit code to unlock instead of the access key.");
  }

  async function onDisableTotp() {
    await run(async () => {
      await disableTOTP(token, disableCode);
      setDisableCode("");
      await refresh();
    }, "Authenticator disabled.");
  }

  async function onCopy(text: string) {
    if (await copyText(text)) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    }
  }

  if (loading) {
    return (
      <div className="space-y-4">
        <Skeleton className="h-36 w-full rounded-2xl" />
        <Skeleton className="h-32 w-full rounded-2xl" />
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

      {/* Passkeys Section */}
      <section className="space-y-3">
        <div className="flex flex-wrap items-end justify-between gap-2">
          <div>
            <h2 className="flex items-center gap-2 font-display text-base font-bold tracking-tight text-foreground">
              <Fingerprint className="h-4 w-4 text-primary" />
              Passkeys
            </h2>
            <p className="mt-0.5 text-[13px] text-muted-foreground">
              Unlock with Touch ID, Face ID, or a hardware security key instead of the access key.
            </p>
          </div>
          <span className="text-xs font-medium text-muted-foreground tabular-nums">
            {passkeys.length} registered
          </span>
        </div>

        <div className="overflow-hidden rounded-2xl border border-border bg-card">
          <div className="divide-y divide-border/70">
            {!supported && (
              <div className="p-4">
                <Alert>
                  <AlertDescription>
                    Passkeys require HTTPS or localhost in this browser. Access keys and TOTP codes still work.
                  </AlertDescription>
                </Alert>
              </div>
            )}

            {passkeys.length === 0 ? (
              <p className="px-5 py-6 text-sm text-muted-foreground">No passkeys registered yet.</p>
            ) : (
              passkeys.map((pk) => (
                <div key={pk.id} className="flex items-center justify-between gap-3 px-5 py-3.5">
                  <div className="min-w-0">
                    <p className="truncate text-sm font-medium text-foreground">{pk.name}</p>
                    <p className="truncate text-xs text-muted-foreground tabular-nums">
                      Added {fmtDate(pk.created_at)} · Last used {fmtDate(pk.last_used_at)}
                      {pk.transports?.length ? ` · ${pk.transports.join(", ")}` : ""}
                    </p>
                  </div>

                  {renameId === pk.id ? (
                    <div className="flex items-center gap-1.5">
                      <Input
                        value={renameValue}
                        onChange={(e) => setRenameValue(e.target.value)}
                        className="h-8 w-36 text-xs"
                        autoFocus
                        onKeyDown={(e) => {
                          if (e.key === "Enter" && renameValue.trim()) void onRename(pk.id);
                        }}
                      />
                      <Button size="sm" className="h-8" disabled={busy || !renameValue.trim()} onClick={() => void onRename(pk.id)}>
                        <Check className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                  ) : (
                    <div className="flex shrink-0 items-center gap-1">
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        className="h-8 w-8 text-muted-foreground hover:text-foreground"
                        aria-label={`Rename ${pk.name}`}
                        onClick={() => {
                          setRenameId(pk.id);
                          setRenameValue(pk.name);
                        }}
                      >
                        <Pencil className="h-3.5 w-3.5" />
                      </Button>
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        className="h-8 w-8 text-muted-foreground hover:text-destructive"
                        aria-label={`Remove ${pk.name}`}
                        disabled={busy}
                        onClick={() => setPendingDelete(pk)}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    </div>
                  )}
                </div>
              ))
            )}

            <div className="flex flex-col gap-2 bg-muted/25 px-5 py-3.5 sm:flex-row sm:items-center">
              <Input
                value={newName}
                onChange={(e) => setNewName(e.target.value)}
                placeholder="Passkey label (e.g. MacBook Pro)"
                className="h-9 flex-1 bg-background"
                disabled={!supported || busy}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && supported) void onAddPasskey();
                }}
              />
              <Button size="sm" className="h-9" disabled={!supported || busy} onClick={() => void onAddPasskey()}>
                {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Fingerprint className="h-3.5 w-3.5" />}
                Add passkey
              </Button>
            </div>
          </div>
        </div>
      </section>

      {/* Authenticator App (TOTP) Section */}
      <section className="space-y-3">
        <div className="flex flex-wrap items-end justify-between gap-2">
          <div>
            <h2 className="flex items-center gap-2 font-display text-base font-bold tracking-tight text-foreground">
              <Timer className="h-4 w-4 text-primary" />
              Authenticator App (TOTP)
            </h2>
            <p className="mt-0.5 text-[13px] text-muted-foreground">
              Use a 6-digit code from 1Password, Authy, or Google Authenticator to unlock this server.
            </p>
          </div>
          <span
            className={
              totpEnabled
                ? "text-xs font-semibold text-emerald-600 dark:text-emerald-400"
                : "text-xs font-medium text-muted-foreground"
            }
          >
            {totpEnabled ? "Enabled" : "Off"}
          </span>
        </div>

        <div className="overflow-hidden rounded-2xl border border-border bg-card p-5">
          {totpEnabled ? (
            <div className="flex flex-col gap-3 sm:flex-row sm:items-end">
              <div className="grid flex-1 gap-1.5">
                <Label htmlFor="totp-disable" className="text-xs">
                  Enter current 6-digit code to disable
                </Label>
                <Input
                  id="totp-disable"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  placeholder="000000"
                  className="h-9 max-w-[200px] font-mono"
                  value={disableCode}
                  onChange={(e) => setDisableCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                />
              </div>
              <Button
                size="sm"
                variant="destructive"
                className="h-9"
                disabled={busy || disableCode.length !== 6}
                onClick={() => void onDisableTotp()}
              >
                <ShieldCheck className="h-3.5 w-3.5" /> Disable authenticator
              </Button>
            </div>
          ) : enroll ? (
            <div className="space-y-4">
              <div className="space-y-2">
                <Label className="text-xs">Secret key</Label>
                <div className="flex items-center gap-2 rounded-xl border border-border/80 bg-muted/35 pl-3 pr-1.5 py-1.5">
                  <code className="min-w-0 flex-1 break-all font-mono text-xs text-foreground">
                    {enroll.secret}
                  </code>
                  <Button size="sm" variant="ghost" className="h-7 text-xs" onClick={() => void onCopy(enroll.secret)}>
                    {copied ? (
                      <Check className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
                    ) : (
                      <Copy className="h-3.5 w-3.5" />
                    )}
                    {copied ? "Copied" : "Copy"}
                  </Button>
                </div>
                <p className="text-xs text-muted-foreground">
                  Add this key to your authenticator app, then enter the generated 6-digit code below.
                </p>
              </div>
              <div className="flex flex-col gap-2 sm:flex-row sm:items-end">
                <div className="grid flex-1 gap-1.5">
                  <Label htmlFor="totp-enroll-code" className="text-xs">
                    Verification code
                  </Label>
                  <Input
                    id="totp-enroll-code"
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    placeholder="6-digit code"
                    className="h-9 max-w-[200px] font-mono"
                    value={enrollCode}
                    onChange={(e) => setEnrollCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                  />
                </div>
                <Button size="sm" className="h-9" disabled={busy || enrollCode.length !== 6} onClick={() => void onConfirmEnroll()}>
                  {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
                  Enable authenticator
                </Button>
              </div>
            </div>
          ) : (
            <div className="flex flex-wrap items-center justify-between gap-3">
              <p className="text-sm text-muted-foreground">
                Add a time-based one-time password as an alternative unlock method.
              </p>
              <Button size="sm" disabled={busy} onClick={() => void onBeginEnroll()}>
                <Timer className="h-3.5 w-3.5" /> Set up authenticator
              </Button>
            </div>
          )}
        </div>
      </section>

      {pendingDelete && (
        <ConfirmDialog
          title={`Remove passkey “${pendingDelete.name}”?`}
          message="This passkey will no longer unlock this drive."
          confirmLabel="Remove passkey"
          danger
          onConfirm={() => void confirmDeletePasskey(pendingDelete)}
          onCancel={() => setPendingDelete(null)}
        />
      )}
    </div>
  );
}
