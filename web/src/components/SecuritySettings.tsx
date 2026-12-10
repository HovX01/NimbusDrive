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
import { Alert, AlertDescription } from "./ui/alert";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "./ui/card";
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

  async function onDelete(pk: PasskeyInfo) {
    if (!window.confirm(`Remove passkey "${pk.name}"? It will no longer unlock this drive.`)) return;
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
      <div className="grid min-w-0 max-w-3xl gap-3">
        <Skeleton className="h-28 w-full" />
        <Skeleton className="h-28 w-full" />
      </div>
    );
  }

  return (
    <div className="grid min-w-0 max-w-3xl gap-4">
      <p className="text-sm text-muted-foreground">
        Passkeys and authenticator (TOTP) codes unlock the access-key screen — after unlocking, Telegram sign-in
        works exactly as before. Passkeys need HTTPS or localhost in the browser.
      </p>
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

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Fingerprint className="h-5 w-5" /> Passkeys
            <Badge variant="secondary">{passkeys.length}</Badge>
          </CardTitle>
          <CardDescription>
            Touch your fingerprint, face, or security key to unlock this drive on this device.
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-3">
          {!supported && (
            <Alert>
              <AlertDescription>
                This browser context does not support passkeys (needs HTTPS or localhost). The access key and
                authenticator code below still work.
              </AlertDescription>
            </Alert>
          )}
          {passkeys.length === 0 ? (
            <p className="text-sm text-muted-foreground">No passkeys registered yet.</p>
          ) : (
            <div className="grid gap-2">
              {passkeys.map((pk) => (
                <div key={pk.id} className="flex items-center justify-between gap-2 rounded-xl border px-3.5 py-3">
                  <span className="grid min-w-0">
                    <strong className="truncate text-sm">{pk.name}</strong>
                    <small className="truncate text-xs text-muted-foreground">
                      Added {fmtDate(pk.created_at)} · Last used {fmtDate(pk.last_used_at)}
                      {pk.transports?.length ? ` · ${pk.transports.join(", ")}` : ""}
                    </small>
                  </span>
                  {renameId === pk.id ? (
                    <span className="flex items-center gap-1.5">
                      <Input
                        value={renameValue}
                        onChange={(e) => setRenameValue(e.target.value)}
                        className="h-8 w-36"
                        autoFocus
                        onKeyDown={(e) => {
                          if (e.key === "Enter" && renameValue.trim()) void onRename(pk.id);
                        }}
                      />
                      <Button size="sm" disabled={busy || !renameValue.trim()} onClick={() => void onRename(pk.id)}>
                        <Check className="h-4 w-4" />
                      </Button>
                    </span>
                  ) : (
                    <span className="flex items-center gap-1.5">
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => {
                          setRenameId(pk.id);
                          setRenameValue(pk.name);
                        }}
                      >
                        <Pencil className="h-4 w-4" />
                      </Button>
                      <Button size="sm" variant="ghost" disabled={busy} onClick={() => void onDelete(pk)}>
                        <Trash2 className="h-4 w-4 text-destructive" />
                      </Button>
                    </span>
                  )}
                </div>
              ))}
            </div>
          )}
          <div className="flex flex-col gap-2 sm:flex-row">
            <Input
              value={newName}
              onChange={(e) => setNewName(e.target.value)}
              placeholder="Name for this passkey (e.g. My laptop)"
              disabled={!supported || busy}
              onKeyDown={(e) => {
                if (e.key === "Enter" && supported) void onAddPasskey();
              }}
            />
            <Button disabled={!supported || busy} onClick={() => void onAddPasskey()}>
              {busy ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : <Fingerprint className="mr-2 h-4 w-4" />}
              Add passkey
            </Button>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            <Timer className="h-5 w-5" /> Authenticator app (TOTP)
            {totpEnabled ? <Badge>Enabled</Badge> : <Badge variant="secondary">Off</Badge>}
          </CardTitle>
          <CardDescription>
            Enter a 6-digit code from your authenticator app (Google Authenticator, Authy, 1Password…) to unlock
            instead of the access key.
          </CardDescription>
        </CardHeader>
        <CardContent className="grid gap-3">
          {totpEnabled ? (
            <div className="flex flex-col gap-2 sm:flex-row sm:items-end">
              <div className="grid flex-1 gap-1.5">
                <Label htmlFor="totp-disable">Current code to disable</Label>
                <Input
                  id="totp-disable"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  placeholder="6-digit code"
                  value={disableCode}
                  onChange={(e) => setDisableCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                />
              </div>
              <Button variant="destructive" disabled={busy || disableCode.length !== 6} onClick={() => void onDisableTotp()}>
                <ShieldCheck className="mr-2 h-4 w-4" /> Disable authenticator
              </Button>
            </div>
          ) : enroll ? (
            <div className="grid gap-3">
              <div className="grid gap-1.5">
                <Label>Secret key</Label>
                <p className="break-all rounded-lg bg-muted px-3 py-2 font-mono text-xs">{enroll.secret}</p>
                <p className="break-all text-xs text-muted-foreground">{enroll.otpauthUri}</p>
                <Button size="sm" variant="outline" className="w-fit" onClick={() => void onCopy(enroll.secret)}>
                  {copied ? <Check className="mr-2 h-4 w-4" /> : <Copy className="mr-2 h-4 w-4" />}
                  {copied ? "Copied" : "Copy secret"}
                </Button>
                <p className="text-xs text-muted-foreground">
                  Add it to your authenticator app, then enter the current 6-digit code to finish.
                </p>
              </div>
              <div className="flex flex-col gap-2 sm:flex-row sm:items-end">
                <div className="grid flex-1 gap-1.5">
                  <Label htmlFor="totp-enroll-code">Code from your app</Label>
                  <Input
                    id="totp-enroll-code"
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    placeholder="6-digit code"
                    value={enrollCode}
                    onChange={(e) => setEnrollCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
                  />
                </div>
                <Button disabled={busy || enrollCode.length !== 6} onClick={() => void onConfirmEnroll()}>
                  {busy ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : <Check className="mr-2 h-4 w-4" />}
                  Enable authenticator
                </Button>
              </div>
            </div>
          ) : (
            <Button className="w-fit" disabled={busy} onClick={() => void onBeginEnroll()}>
              <Timer className="mr-2 h-4 w-4" /> Set up authenticator
            </Button>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
