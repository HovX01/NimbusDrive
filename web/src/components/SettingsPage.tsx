import { useEffect, useRef, useState } from "react";
import { Bot, Check, Copy, DatabaseBackup, Eye, EyeOff, KeyRound, Loader2, Plus, ShieldCheck, Upload, Users } from "lucide-react";
import {
  addSocialCookieConnection,
  disconnectSocialConnection,
  fetchStorageSettings,
  fetchBackupSettings,
  importDatabaseBackup,
  saveBackupSettings,
  testBackupSettings,
  startBackup,
  fetchS3Settings,
  saveS3Settings,
  createS3Credential,
  rotateS3Credential,
  deleteS3Credential,
  type S3Credential,
  listBots,
  listSocialConnections,
  setBotAllowed,
  setActiveSocialConnection,
  setSocialConnectionEnabled,
  type ImportSummary,
  type SocialConnection,
  type SocialProvider,
  type TelegramBot,
} from "../api";
import { cn } from "@/lib/utils";
import { copyText } from "../lib/clipboard";
import { ConfirmDialog } from "./ConfirmDialog";
import { formatBytes } from "../lib/files";
import { PageHeader } from "./PageHeader";
import { SecuritySettings } from "./SecuritySettings";
import { IPGuardSettings } from "./IPGuardSettings";
import { Alert, AlertDescription } from "./ui/alert";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "./ui/card";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { Skeleton } from "./ui/skeleton";
import { Switch } from "./ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "./ui/tabs";
import { Textarea } from "./ui/textarea";

type Props = {
  token: string;
  onDatabaseImported?: () => void;
};

const providerOrder: SocialProvider[] = ["tiktok", "instagram", "facebook"];

function providerLabel(provider: SocialProvider) {
  switch (provider) {
    case "tiktok":
      return "TikTok";
    case "instagram":
      return "Instagram";
    case "facebook":
      return "Facebook";
    default:
      return provider;
  }
}

export function SettingsPage({ token, onDatabaseImported }: Props) {
  const [apiKey, setApiKey] = useState("");
  const [apiBase, setApiBase] = useState("");
  const [bots, setBots] = useState<TelegramBot[]>([]);
  const [botsLoading, setBotsLoading] = useState(true);
  const [botsError, setBotsError] = useState("");
  const [busyId, setBusyId] = useState<number | null>(null);
  const [social, setSocial] = useState<SocialConnection[]>([]);
  const [socialLoading, setSocialLoading] = useState(true);
  const [socialError, setSocialError] = useState("");
  const [socialBusy, setSocialBusy] = useState<SocialProvider | null>(null);
  const [connectorReady, setConnectorReady] = useState(false);
  const [cookieForms, setCookieForms] = useState<Record<string, { displayName: string; file: File | null }>>({});
  const [cookieBusy, setCookieBusy] = useState<SocialProvider | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [copied, setCopied] = useState<string | null>(null);
  const [backupEndpoint, setBackupEndpoint] = useState("");
  const [backupBucket, setBackupBucket] = useState("");
  const [backupRegion, setBackupRegion] = useState("us-east-1");
  const [backupPrefix, setBackupPrefix] = useState("");
  const [backupAccessKeyId, setBackupAccessKeyId] = useState("");
  const [backupSecretKey, setBackupSecretKey] = useState("");
  const [backupEnabled, setBackupEnabled] = useState(false);
  const [backupUseSsl, setBackupUseSsl] = useState(true);
  const [backupPathStyle, setBackupPathStyle] = useState(false);
  const [backupCredentialsConfigured, setBackupCredentialsConfigured] = useState(false);
  const [backupBusy, setBackupBusy] = useState(false);
  const [backupMessage, setBackupMessage] = useState("");
  const [backupError, setBackupError] = useState("");
  const [importFile, setImportFile] = useState<File | null>(null);
  const [importBusy, setImportBusy] = useState(false);
  const [importMessage, setImportMessage] = useState("");
  const [importError, setImportError] = useState("");
  const [importResult, setImportResult] = useState<ImportSummary | null>(null);
  const [restoreDeleted, setRestoreDeleted] = useState(false);
  const [s3, setS3] = useState<{
    enabled: boolean;
    region: string;
    accessKey: string;
    secretKey: string;
    credentials: S3Credential[];
    endpoint: string;
    rclone: string;
  } | null>(null);
  const [newCredLabel, setNewCredLabel] = useState("");
  const [newCredReadOnly, setNewCredReadOnly] = useState(false);
  const [s3Region, setS3Region] = useState("us-east-1");
  const [s3Busy, setS3Busy] = useState(false);
  const [s3Message, setS3Message] = useState("");
  const [s3Error, setS3Error] = useState("");
  const [showS3Secret, setShowS3Secret] = useState(false);
  const [credConfirm, setCredConfirm] = useState<{ kind: "rotate" | "delete"; cred: S3Credential } | null>(null);
  const connectorTimeout = useRef<number | null>(null);

  async function refreshSocial() {
    const connections = await listSocialConnections(token);
    setSocial(connections.items ?? []);
  }

  useEffect(() => {
    let cancelled = false;
    fetchStorageSettings(token)
      .then((s) => {
        if (cancelled) return;
        setApiKey(s.api_key);
        setApiBase(s.api_base);
      })
      .catch((e) => {
        if (!cancelled) setError((e as Error).message);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [token]);

  useEffect(() => {
    fetchBackupSettings(token)
      .then((s) => {
        setBackupEndpoint(s.endpoint);
        setBackupBucket(s.bucket);
        setBackupRegion(s.region || "us-east-1");
        setBackupPrefix(s.prefix || "");
        setBackupAccessKeyId(s.access_key_id_hint || "");
        setBackupEnabled(s.enabled);
        setBackupUseSsl(s.use_ssl);
        setBackupPathStyle(s.path_style);
        setBackupCredentialsConfigured(s.credentials_configured);
      })
      .catch(() => undefined);

    fetchS3Settings(token)
      .then((s) => setS3({
        enabled: s.enabled,
        region: s.region,
        accessKey: s.access_key,
        secretKey: s.secret_key,
        credentials: s.credentials ?? [],
        endpoint: s.endpoint,
        rclone: s.rclone,
      }))
      .catch(() => undefined);

    listSocialConnections(token)
      .then((r) => {
        setSocial(r.items ?? []);
        setConnectorReady(true);
      })
      .catch((e) => setSocialError((e as Error).message))
      .finally(() => setSocialLoading(false));

    listBots(token)
      .then((r) => setBots(r.items ?? []))
      .catch((e) => setBotsError((e as Error).message))
      .finally(() => setBotsLoading(false));
  }, [token]);

  async function copy(text: string, label: string) {
    const ok = await copyText(text);
    if (ok) {
      setCopied(label);
      window.setTimeout(() => setCopied(null), 2000);
    } else {
      setError("Copy blocked by the browser — select the text by hand.");
    }
  }

  async function toggleBot(bot: TelegramBot) {
    setBusyId(bot.id);
    setBotsError("");
    try {
      const updated = await setBotAllowed(token, bot.id, !bot.allowed);
      setBots((prev) => prev.map((b) => (b.id === updated.id ? updated : b)));
    } catch (e) {
      setBotsError((e as Error).message);
    } finally {
      setBusyId(null);
    }
  }

  function connectProvider(provider: SocialProvider) {
    setSocialBusy(provider);
    setSocialError("");
    const url = `https://${provider}.com/login`;
    if (!connectorReady) {
      const opened = window.open(url, "_blank", "noopener,noreferrer");
      if (!opened) {
        window.location.href = url;
        return;
      }
      setSocialBusy(null);
      setSocialError("Upload a cookies.txt below to connect this account.");
      return;
    }
    window.postMessage({ type: "NIMBUS_SOCIAL_CONNECT", provider }, window.location.origin);
    connectorTimeout.current = window.setTimeout(() => {
      setSocialBusy(null);
      setSocialError(`Still waiting for ${providerLabel(provider)} login. Finish login in the opened tab, then click Connect again if needed.`);
    }, 5 * 60 * 1000 + 1000);
  }

  async function addCookieAccount(provider: SocialProvider) {
    const form = cookieForms[provider] ?? { displayName: "", file: null };
    if (!form.file) {
      setSocialError(`Choose a ${providerLabel(provider)} cookies.txt file first.`);
      return;
    }
    setCookieBusy(provider);
    setSocialError("");
    try {
      await addSocialCookieConnection(token, provider, form.displayName, form.file);
      setCookieForms((prev) => ({ ...prev, [provider]: { displayName: "", file: null } }));
      await refreshSocial();
    } catch (e) {
      setSocialError((e as Error).message);
    } finally {
      setCookieBusy(null);
    }
  }

  async function handleSaveBackup() {
    setBackupBusy(true);
    setBackupError("");
    setBackupMessage("");
    try {
      await saveBackupSettings(token, {
        enabled: backupEnabled,
        endpoint: backupEndpoint,
        region: backupRegion,
        bucket: backupBucket,
        prefix: backupPrefix,
        access_key_id: backupAccessKeyId,
        secret_key: backupSecretKey,
        use_ssl: backupUseSsl,
        path_style: backupPathStyle,
      });
      setBackupSecretKey("");
      setBackupCredentialsConfigured(true);
      setBackupMessage("Backup settings saved.");
    } catch (e) {
      setBackupError((e as Error).message);
    } finally {
      setBackupBusy(false);
    }
  }

  async function handleTestBackup() {
    setBackupBusy(true);
    setBackupError("");
    setBackupMessage("");
    try {
      const result = await testBackupSettings(token);
      setBackupMessage(result.message || "Connection successful");
    } catch (e) {
      setBackupError((e as Error).message);
    } finally {
      setBackupBusy(false);
    }
  }

  async function handleRunBackup() {
    setBackupBusy(true);
    setBackupError("");
    setBackupMessage("");
    try {
      const result = await startBackup(token, "database");
      setBackupMessage(`Backup started: ${result.job_id}`);
    } catch (e) {
      setBackupError((e as Error).message);
    } finally {
      setBackupBusy(false);
    }
  }

  async function handleImportDatabase() {
    if (!importFile) {
      setImportError("Choose a Nimbus .sqlite backup first.");
      return;
    }
    setImportBusy(true);
    setImportError("");
    setImportMessage("");
    setImportResult(null);
    try {
      const result = await importDatabaseBackup(token, importFile, restoreDeleted ? "restore_deleted" : "merge");
      setImportResult(result);
      setImportMessage(
        restoreDeleted
          ? `Restored ${result.files_imported} files and ${result.folders_created} folders from the backup.`
          : `Merged ${result.files_imported} files, ${result.folders_created} folders and ${result.parts_imported} parts.`,
      );
      setImportFile(null);
      onDatabaseImported?.();
    } catch (e) {
      setImportError((e as Error).message);
    } finally {
      setImportBusy(false);
    }
  }

  function applyS3Settings(s: {
    enabled: boolean;
    region: string;
    access_key: string;
    secret_key: string;
    credentials?: S3Credential[];
    endpoint: string;
    rclone: string;
  }) {
    setS3({
      enabled: s.enabled,
      region: s.region,
      accessKey: s.access_key,
      secretKey: s.secret_key,
      credentials: s.credentials ?? [],
      endpoint: s.endpoint,
      rclone: s.rclone,
    });
    setS3Region(s.region);
  }

  async function refreshS3Settings() {
    applyS3Settings(await fetchS3Settings(token));
  }

  function rcloneFor(cred: S3Credential): string {
    if (!s3) return "";
    const remote = cred.primary
      ? "nimbus"
      : `nimbus-${cred.label.trim().toLowerCase().split(/\s+/).join("-") || cred.id}`;
    return `[${remote}]\ntype = s3\nprovider = Other\nenv_auth = false\naccess_key_id = ${cred.access_key}\nsecret_access_key = ${cred.secret_key}\nregion = ${s3.region}\nendpoint = ${s3.endpoint}\npath_style_address = true`;
  }

  async function handleCreateS3Credential() {
    setS3Busy(true);
    setS3Error("");
    setS3Message("");
    try {
      const cred = await createS3Credential(token, { label: newCredLabel.trim(), read_only: newCredReadOnly });
      setNewCredLabel("");
      setNewCredReadOnly(false);
      await refreshS3Settings();
      setS3Message(`Credential "${cred.label}" created. Save its secret key now — point its S3 client at this endpoint; it only sees its own buckets.`);
    } catch (e) {
      setS3Error((e as Error).message);
    } finally {
      setS3Busy(false);
    }
  }

  async function handleRotateS3Credential(cred: S3Credential) {
    setS3Busy(true);
    setS3Error("");
    setS3Message("");
    try {
      await rotateS3Credential(token, cred.id);
      await refreshS3Settings();
      setS3Message(`Keys regenerated for "${cred.label}".`);
    } catch (e) {
      setS3Error((e as Error).message);
    } finally {
      setS3Busy(false);
    }
  }

  async function handleDeleteS3Credential(cred: S3Credential) {
    setS3Busy(true);
    setS3Error("");
    setS3Message("");
    try {
      await deleteS3Credential(token, cred.id);
      await refreshS3Settings();
      setS3Message(`Credential "${cred.label}" revoked. Its buckets were kept.`);
    } catch (e) {
      setS3Error((e as Error).message);
    } finally {
      setS3Busy(false);
    }
  }

  async function copyS3CredentialRclone(cred: S3Credential) {
    const ok = await copyText(rcloneFor(cred));
    if (ok) setS3Message(`rclone config for "${cred.label}" copied.`);
    else setS3Error("Copy blocked by the browser. Select the text manually.");
  }

  async function handleSaveS3Region() {
    setS3Busy(true);
    setS3Error("");
    setS3Message("");
    try {
      const s = await saveS3Settings(token, { region: s3Region });
      applyS3Settings(s);
      setS3Message("Region saved. Restart Nimbus to apply.");
    } catch (e) {
      setS3Error((e as Error).message);
    } finally {
      setS3Busy(false);
    }
  }

  async function handleRotateS3Keys() {
    setS3Busy(true);
    setS3Error("");
    setS3Message("");
    try {
      const s = await saveS3Settings(token, { regenerate: true });
      applyS3Settings(s);
      setS3Message("Keys regenerated. Reconfigure your S3 clients.");
    } catch (e) {
      setS3Error((e as Error).message);
    } finally {
      setS3Busy(false);
    }
  }

  async function copyS3Rclone() {
    if (!s3) return;
    const ok = await copyText(s3.rclone);
    if (ok) setS3Message("rclone config copied to clipboard.");
    else setS3Error("Copy blocked by the browser. Select the text manually.");
  }

  function updateCookieForm(provider: SocialProvider, patch: Partial<{ displayName: string; file: File | null }>) {
    setCookieForms((prev) => {
      const nextForm = prev[provider] ?? { displayName: "", file: null };
      return { ...prev, [provider]: { ...nextForm, ...patch } };
    });
  }

  async function toggleSocial(conn: SocialConnection) {
    setSocialBusy(conn.provider);
    setSocialError("");
    try {
      const updated = await setSocialConnectionEnabled(token, conn.provider, !conn.enabled);
      setSocial((prev) => prev.map((p) => (p.id === updated.id ? updated : p)));
    } catch (e) {
      setSocialError((e as Error).message);
    } finally {
      setSocialBusy(null);
    }
  }

  async function activateSocial(conn: SocialConnection) {
    if (!conn.id || conn.active) return;
    setSocialBusy(conn.provider);
    setSocialError("");
    try {
      const updated = await setActiveSocialConnection(token, conn.provider, conn.id);
      setSocial((prev) =>
        prev.map((p) =>
          p.provider === updated.provider ? { ...p, active: p.id === updated.id, enabled: p.id === updated.id ? updated.enabled : p.enabled } : p,
        ),
      );
    } catch (e) {
      setSocialError((e as Error).message);
    } finally {
      setSocialBusy(null);
    }
  }

  async function disconnectProvider(conn: SocialConnection) {
    if (!conn.id) return;
    const provider = conn.provider;
    setSocialBusy(provider);
    setSocialError("");
    try {
      await disconnectSocialConnection(token, provider, conn.id);
      await refreshSocial();
    } catch (e) {
      setSocialError((e as Error).message);
    } finally {
      setSocialBusy(null);
    }
  }

  return (
    <div className="grid gap-5">
      <PageHeader title="Settings" description="Keys, backups, security & accounts." />

      <Tabs defaultValue="storage" className="w-full min-w-0">
        <div className="sticky top-16 z-30 -mx-4 bg-background px-4 py-1 sm:-mx-6 sm:px-6">
        <TabsList className="w-full max-w-full justify-start overflow-x-auto shadow-sm [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
          <TabsTrigger value="storage"><KeyRound /> Storage</TabsTrigger>
          <TabsTrigger value="security"><ShieldCheck /> Security</TabsTrigger>
          <TabsTrigger value="backup"><DatabaseBackup /> Backup</TabsTrigger>
          <TabsTrigger value="social"><Users /> Accounts</TabsTrigger>
          <TabsTrigger value="bots"><Bot /> Bots</TabsTrigger>
        </TabsList>
        </div>

        <TabsContent value="security" className="grid min-w-0 gap-4 mt-1.5">
          <IPGuardSettings token={token} />
          <SecuritySettings token={token} />
        </TabsContent>

        <TabsContent value="storage" className="grid min-w-0 max-w-5xl gap-4 lg:grid-cols-3 mt-1.5">
          {loading ? (
            <div className="grid gap-2">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : error ? (
            <Alert variant="destructive">
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          ) : (
            <>
              <Card className="min-w-0 rounded-2xl lg:col-span-2">
                <CardHeader>
                  <CardTitle>API access</CardTitle>
                  <CardDescription>Use these to upload/import through the REST storage API.</CardDescription>
                </CardHeader>
                <CardContent className="grid gap-4">
                  <div className="grid gap-1.5">
                    <Label htmlFor="s-api-key">API key</Label>
                    <div className="flex gap-2">
                      <Input id="s-api-key" readOnly value={apiKey} className="min-w-0 flex-1 font-mono text-xs" />
                      <Button className="h-11 shrink-0" variant="outline" onClick={() => copy(apiKey, "key")}>
                        {copied === "key" ? <Check /> : <Copy />}
                        {copied === "key" ? "Copied" : "Copy"}
                      </Button>
                    </div>
                  </div>
                  <div className="grid gap-1.5">
                    <Label htmlFor="s-api-base">API base URL</Label>
                    <div className="flex gap-2">
                      <Input id="s-api-base" readOnly value={apiBase} className="min-w-0 flex-1 font-mono text-xs" />
                      <Button className="h-11 shrink-0" variant="outline" onClick={() => copy(apiBase, "base")}>
                        {copied === "base" ? <Check /> : <Copy />}
                        {copied === "base" ? "Copied" : "Copy"}
                      </Button>
                    </div>
                  </div>
                  <p className="text-xs text-muted-foreground">
                    Send header <code className="rounded bg-muted px-1">X-Nimbus-Key</code> on upload/import.
                  </p>
                </CardContent>
              </Card>

              <Card className="min-w-0 rounded-2xl">
                <CardHeader>
                  <CardTitle>Using your API key</CardTitle>
                  <CardDescription>Two minutes to your first call.</CardDescription>
                </CardHeader>
                <CardContent className="grid gap-3.5 text-sm">
                  <p className="flex gap-2.5">
                    <span className="grid h-6 w-6 shrink-0 place-items-center rounded-full bg-primary/10 font-display text-xs font-extrabold text-primary">1</span>
                    <span>Copy your API key above and keep it somewhere safe — it never leaves this device.</span>
                  </p>
                  <p className="flex gap-2.5">
                    <span className="grid h-6 w-6 shrink-0 place-items-center rounded-full bg-primary/10 font-display text-xs font-extrabold text-primary">2</span>
                    <span>
                      Send it as the <code className="rounded bg-muted px-1 py-0.5 font-mono text-xs">X-Nimbus-Key</code> header with every request.
                    </span>
                  </p>
                  <p className="flex gap-2.5">
                    <span className="grid h-6 w-6 shrink-0 place-items-center rounded-full bg-primary/10 font-display text-xs font-extrabold text-primary">3</span>
                    <span>
                      Upload or import files against your base URL — for example{" "}
                      <code className="rounded bg-muted px-1 py-0.5 font-mono text-xs">POST /api/v1/files/upload</code>.
                    </span>
                  </p>
                </CardContent>
              </Card>

              {!s3 ? (
                <p className="text-sm text-muted-foreground">Loading S3 access…</p>
              ) : (
                <Card className="min-w-0 rounded-2xl lg:col-span-3">
                  <CardHeader>
                    <CardTitle className="flex items-center gap-2">
                      S3-compatible access
                      {!s3.enabled && <Badge variant="muted">Disabled</Badge>}
                    </CardTitle>
                    <CardDescription>Point rclone, aws-cli or any S3 client at this endpoint.</CardDescription>
                  </CardHeader>
                  <CardContent className="grid gap-3">
                    {s3Error && (
                      <Alert variant="destructive">
                        <AlertDescription>{s3Error}</AlertDescription>
                      </Alert>
                    )}
                    {s3Message && (
                      <Alert>
                        <AlertDescription>{s3Message}</AlertDescription>
                      </Alert>
                    )}
                    <div className="grid gap-1.5">
                      <Label htmlFor="s3-endpoint">Endpoint</Label>
                      <div className="flex gap-2">
                        <Input id="s3-endpoint" value={s3.endpoint} readOnly className="min-w-0 flex-1 font-mono text-xs" />
                        <Button className="h-11 shrink-0" variant="outline" onClick={() => copy(s3.endpoint, "s3-endpoint")} aria-label="Copy endpoint">
                          {copied === "s3-endpoint" ? <Check /> : <Copy />}
                        </Button>
                      </div>
                    </div>
                    <div className="grid gap-3 sm:grid-cols-2">
                      <div className="grid gap-1.5">
                        <Label htmlFor="s3-region">Region</Label>
                        <Input id="s3-region" className="h-11" value={s3Region} onChange={(e) => setS3Region(e.target.value)} />
                      </div>
                      <div className="grid gap-1.5">
                        <Label>Access Key ID</Label>
                        <Input value={s3.accessKey} readOnly className="h-11 font-mono text-xs" />
                      </div>
                    </div>
                    <div className="grid gap-1.5">
                      <Label htmlFor="s3-secret">Secret Access Key</Label>
                      <div className="flex gap-2">
                        <Input id="s3-secret" type={showS3Secret ? "text" : "password"} value={s3.secretKey} readOnly className="min-w-0 flex-1 font-mono text-xs" />
                        <Button
                          className="h-11 shrink-0"
                          variant="outline"
                          aria-label={showS3Secret ? "Hide secret key" : "Show secret key"}
                          aria-pressed={showS3Secret}
                          onClick={() => setShowS3Secret((v) => !v)}
                        >
                          {showS3Secret ? <EyeOff /> : <Eye />}
                        </Button>
                      </div>
                    </div>
                    <div className="grid gap-1.5">
                      <Label>rclone config</Label>
                      <Textarea rows={6} value={s3.rclone} readOnly className="h-11 font-mono text-xs" />
                    </div>
                    <div className="grid grid-cols-1 gap-2 sm:flex sm:flex-wrap">
                      <Button className="w-full sm:w-auto" disabled={s3Busy} onClick={() => void handleSaveS3Region()}>Save region</Button>
                      <Button className="w-full sm:w-auto" variant="outline" disabled={s3Busy} onClick={() => void copyS3Rclone()}>Copy rclone config</Button>
                      <Button className="w-full sm:w-auto" variant="outline" disabled={s3Busy} onClick={() => void handleRotateS3Keys()}>Regenerate keys</Button>
                    </div>

                    <div className="grid gap-3 border-t pt-4">
                      <div>
                        <Label>Credentials</Label>
                        <p className="mt-1 text-xs text-muted-foreground">
                          Each credential has its own isolated buckets — the same bucket name can exist
                          under different credentials. The primary credential above keeps the existing
                          top-level buckets.
                        </p>
                      </div>
                      {s3.credentials.map((cred) => (
                        <div key={cred.id} className="grid gap-2 rounded-xl bg-muted/50 px-3 py-2.5">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="min-w-0 truncate text-sm font-medium">{cred.label}</span>
                            {cred.primary && <Badge variant="secondary">Primary</Badge>}
                            {cred.read_only && <Badge variant="muted">Read-only</Badge>}
                            <span className="flex w-full flex-wrap gap-1.5 sm:ml-auto sm:w-auto sm:justify-end">
                              <Button variant="outline" className="h-9" disabled={s3Busy} onClick={() => void copyS3CredentialRclone(cred)}>Copy rclone</Button>
                              <Button variant="outline" className="h-9" disabled={s3Busy} onClick={() => setCredConfirm({ kind: "rotate", cred })}>Rotate</Button>
                              {!cred.primary && (
                                <Button variant="ghost" className="h-9 text-destructive hover:text-destructive" disabled={s3Busy} onClick={() => setCredConfirm({ kind: "delete", cred })}>Revoke</Button>
                              )}
                            </span>
                          </div>
                          <div className="grid gap-2 sm:grid-cols-2">
                            <Input value={cred.access_key} readOnly className="h-11 font-mono text-xs" aria-label={`Access key for ${cred.label}`} />
                            <Input type={showS3Secret ? "text" : "password"} value={cred.secret_key} readOnly className="h-11 font-mono text-xs" aria-label={`Secret key for ${cred.label}`} />
                          </div>
                        </div>
                      ))}
                      <div className="grid gap-2 sm:grid-cols-[1fr_auto_auto]">
                        <Input
                          className="h-11"
                          value={newCredLabel}
                          onChange={(e) => setNewCredLabel(e.target.value)}
                          placeholder="Credential label (e.g. arcane, laptop backup)"
                          aria-label="New credential label"
                          onKeyDown={(e) => { if (e.key === "Enter") void handleCreateS3Credential(); }}
                        />
                        <label className="flex cursor-pointer items-center gap-2 text-sm">
                          <Switch checked={newCredReadOnly} onCheckedChange={setNewCredReadOnly} />
                          Read-only
                        </label>
                        <Button className="h-11" disabled={s3Busy} onClick={() => void handleCreateS3Credential()}>
                          {s3Busy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Plus />}
                          Add credential
                        </Button>
                      </div>
                    </div>
                  </CardContent>
                </Card>
              )}
            </>
          )}
        </TabsContent>

        <TabsContent value="backup" className="grid min-w-0 max-w-3xl gap-3 mt-1.5">
          <Card className="min-w-0 rounded-2xl">
            <CardHeader>
              <CardTitle>Database backup</CardTitle>
              <CardDescription>S3-compatible storage for automatic database backups.</CardDescription>
            </CardHeader>
            <CardContent className="grid gap-3">
              {backupError && (
                <Alert variant="destructive">
                  <AlertDescription>{backupError}</AlertDescription>
                </Alert>
              )}
              {backupMessage && (
                <Alert>
                  <Check className="h-4 w-4 text-green-600" />
                  <AlertDescription>{backupMessage}</AlertDescription>
                </Alert>
              )}
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="b-endpoint">Endpoint</Label>
                  <Input id="b-endpoint" className="h-11" value={backupEndpoint} onChange={(e) => setBackupEndpoint(e.target.value)} placeholder="s3.amazonaws.com" />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="b-bucket">Bucket</Label>
                  <Input id="b-bucket" className="h-11" value={backupBucket} onChange={(e) => setBackupBucket(e.target.value)} />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="b-region">Region</Label>
                  <Input id="b-region" className="h-11" value={backupRegion} onChange={(e) => setBackupRegion(e.target.value)} />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="b-prefix">Prefix</Label>
                  <Input id="b-prefix" className="h-11" value={backupPrefix} onChange={(e) => setBackupPrefix(e.target.value)} placeholder="nimbus-backups/" />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="b-key">Access Key ID</Label>
                  <Input id="b-key" className="h-11" value={backupAccessKeyId} onChange={(e) => setBackupAccessKeyId(e.target.value)} />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="b-secret">Secret Key</Label>
                  <Input id="b-secret" className="h-11" type="password" autoComplete="new-password" placeholder={backupCredentialsConfigured ? "Unchanged" : "Required"} value={backupSecretKey} onChange={(e) => setBackupSecretKey(e.target.value)} />
                </div>
              </div>
              <div className="grid divide-y rounded-2xl bg-muted/50">
                <div className="flex items-center justify-between gap-3 px-4 py-3">
                  <div>
                    <p className="text-sm font-medium">Automatic backups</p>
                    <p className="text-xs text-muted-foreground">Snapshot this database to S3 on schedule</p>
                  </div>
                  <Switch aria-label="Automatic backups" checked={backupEnabled} onCheckedChange={setBackupEnabled} />
                </div>
                <div className="flex items-center justify-between gap-3 px-4 py-3">
                  <div>
                    <p className="text-sm font-medium">Use SSL</p>
                    <p className="text-xs text-muted-foreground">Encrypt the connection (recommended)</p>
                  </div>
                  <Switch aria-label="Use SSL" checked={backupUseSsl} onCheckedChange={setBackupUseSsl} />
                </div>
                <div className="flex items-center justify-between gap-3 px-4 py-3">
                  <div>
                    <p className="text-sm font-medium">Path-style addressing</p>
                    <p className="text-xs text-muted-foreground">Some providers only accept URLs like host/bucket/key</p>
                  </div>
                  <Switch aria-label="Path-style addressing" checked={backupPathStyle} onCheckedChange={setBackupPathStyle} />
                </div>
              </div>
              <div className="grid grid-cols-1 gap-2 sm:flex sm:flex-wrap">
                <Button className="w-full sm:w-auto" disabled={backupBusy} onClick={() => void handleSaveBackup()}>
                  {backupBusy && <Loader2 className="h-4 w-4 animate-spin" />} Save
                </Button>
                <Button className="w-full sm:w-auto" variant="outline" disabled={backupBusy || (!backupCredentialsConfigured && !backupSecretKey)} onClick={() => void handleTestBackup()}>
                  Test connection
                </Button>
                <Button className="w-full sm:w-auto" variant="outline" disabled={backupBusy || !backupEnabled} onClick={() => void handleRunBackup()}>
                  Run backup now
                </Button>
              </div>
            </CardContent>
          </Card>

          <Card className="min-w-0 rounded-2xl">
            <CardHeader>
              <CardTitle>Import old database</CardTitle>
              <CardDescription>
                Merge a Nimbus .sqlite backup into this drive. Folders with matching names merge, duplicate files are skipped, and conflicting file names get an “imported” suffix. Existing data is kept.
              </CardDescription>
            </CardHeader>
            <CardContent className="grid gap-3">
              {importError && (
                <Alert variant="destructive">
                  <AlertDescription>{importError}</AlertDescription>
                </Alert>
              )}
              {importMessage && (
                <Alert>
                  <Check className="h-4 w-4 text-green-600" />
                  <AlertDescription>{importMessage}</AlertDescription>
                </Alert>
              )}
              <div className="flex items-center justify-between gap-4 rounded-lg border p-3">
                <div className="min-w-0">
                  <Label htmlFor="restore-deleted" className="text-sm">
                    Restore trashed items only
                  </Label>
                  <p className="mt-1 text-xs text-muted-foreground">
                    Merge only deleted files and folders from the backup back into Trash. Existing drive
                    items are left alone, and restored items get a fresh retention window.
                  </p>
                </div>
                <Switch id="restore-deleted" checked={restoreDeleted} onCheckedChange={setRestoreDeleted} />
              </div>
              <div className="flex flex-col gap-2 sm:flex-row">
                <Input
                  aria-label="Database backup file (.sqlite)"
                  className="h-11"
                  type="file"
                  accept=".sqlite,.db,application/vnd.sqlite3,application/x-sqlite3"
                  onChange={(e) => setImportFile(e.target.files?.[0] ?? null)}
                  disabled={importBusy}
                />
                <Button className="w-full sm:w-auto" disabled={!importFile || importBusy} onClick={() => void handleImportDatabase()}>
                  {importBusy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Upload className="h-4 w-4" />}
                  {importBusy ? (restoreDeleted ? "Restoring…" : "Merging…") : restoreDeleted ? "Restore to Trash" : "Merge database"}
                </Button>
              </div>
              {importFile && (
                <p className="flex items-center gap-2 text-sm text-muted-foreground">
                  <Check className="h-4 w-4 shrink-0 text-green-600" />
                  <span className="truncate">{importFile.name}</span>
                  <span className="shrink-0 tabular-nums">· {formatBytes(importFile.size)}</span>
                </p>
              )}
              {importResult && (
                <div className="grid gap-3">
                  <div className="grid gap-x-5 gap-y-1 text-sm sm:grid-cols-2">
                    <span>Folders merged: {importResult.folders_merged}</span>
                    <span>Folders created: {importResult.folders_created}</span>
                    <span>Files imported: {importResult.files_imported}</span>
                    <span>Duplicate files skipped: {importResult.files_skipped}</span>
                    <span>Files renamed: {importResult.files_renamed}</span>
                    <span>Parts imported: {importResult.parts_imported}</span>
                    <span>Shares imported: {importResult.shares_imported}</span>
                    <span>Editor projects: {importResult.edit_projects_imported}</span>
                    <span>Data rows: {importResult.data_rows_imported}</span>
                    <span>Bot grants: {importResult.bot_grants_imported}</span>
                    <span>Social accounts: {importResult.social_connections_imported}</span>
                    <span>OAuth configs: {importResult.social_oauth_configs_imported}</span>
                  </div>
                  {importResult.warnings?.length ? (
                    <Alert>
                      <AlertDescription>
                        <div className="grid gap-1">
                          {importResult.warnings.map((warning, index) => (
                            <span key={index}>{warning}</span>
                          ))}
                        </div>
                      </AlertDescription>
                    </Alert>
                  ) : null}
                </div>
              )}
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="social" className="grid min-w-0 max-w-3xl gap-3 mt-1.5">
          <p className="text-sm text-muted-foreground">
            Connect with your browser login. {connectorReady ? "Connector is ready." : "Install the Nimbus Social Connector once for one-click connect."}
          </p>
          {socialError && (
            <Alert variant="destructive">
              <AlertDescription>{socialError}</AlertDescription>
            </Alert>
          )}
          {socialLoading ? (
            <div className="grid gap-2">
              {[0, 1, 2].map((i) => (
                <Skeleton key={i} className="h-20 w-full" />
              ))}
            </div>
          ) : (
            <div className="grid gap-3">
              {providerOrder.map((provider) => {
                const accounts = social.filter((conn) => conn.provider === provider && conn.connected);
                const cookieForm = cookieForms[provider] ?? { displayName: "", file: null };
                return (
                  <Card key={provider} className="min-w-0 rounded-2xl">
                    <CardHeader className="flex-row items-center justify-between space-y-0">
                      <div className="flex items-center gap-3">
                        <span
                          aria-hidden
                          className={cn(
                            "grid h-10 w-10 shrink-0 place-items-center rounded-2xl font-display text-sm font-extrabold text-white",
                            provider === "tiktok" && "bg-zinc-900",
                            provider === "instagram" && "bg-pink-600",
                            provider === "facebook" && "bg-blue-600",
                          )}
                        >
                          {provider === "instagram" ? "IG" : providerLabel(provider).charAt(0)}
                        </span>
                        <div>
                          <CardTitle className="text-base">{providerLabel(provider)}</CardTitle>
                          <CardDescription>{accounts.length ? `${accounts.length} connected` : "No account connected"}</CardDescription>
                        </div>
                      </div>
                      <Button variant="outline" className="h-9" disabled={socialBusy === provider} onClick={() => void connectProvider(provider)}>
                        {socialBusy === provider ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : null}
                        {socialBusy === provider ? "Connecting" : accounts.length ? "Add account" : "Connect"}
                      </Button>
                    </CardHeader>
                    <CardContent className="grid gap-2">
                      <div className="grid gap-2.5 rounded-xl bg-muted/50 p-3.5 sm:grid-cols-[1fr_1fr_auto]">
                        <Input
                          className="h-11"
                          aria-label={`${providerLabel(provider)} account label`}
                          value={cookieForm.displayName}
                          onChange={(e) => updateCookieForm(provider, { displayName: e.target.value })}
                          placeholder={`${providerLabel(provider)} label`}
                        />
                        <Input
                          className="h-11"
                          aria-label={`${providerLabel(provider)} cookies.txt file`}
                          type="file"
                          accept=".txt,text/plain"
                          onChange={(e) => updateCookieForm(provider, { file: e.target.files?.[0] ?? null })}
                        />
                        <Button className="h-11 w-full sm:w-auto" variant="outline" disabled={cookieBusy === provider} onClick={() => void addCookieAccount(provider)}>
                          {cookieBusy === provider ? "Connecting" : "Upload cookies"}
                        </Button>
                      </div>
                      {accounts.map((conn) => (
                        <div key={conn.id} className="flex flex-col gap-2.5 rounded-xl bg-muted/50 px-3.5 py-3 sm:flex-row sm:items-center sm:justify-between">
                          <span className="flex min-w-0 items-center gap-2">
                            <span className="truncate text-sm">{conn.display_name || providerLabel(provider)}</span>
                            {conn.active && <Badge variant="secondary">Active</Badge>}
                          </span>
                          <span className="flex w-full items-center justify-end gap-2 sm:w-auto">
                            <Button className="h-9" variant="outline" disabled={socialBusy === provider || conn.active} onClick={() => void activateSocial(conn)}>
                              Use
                            </Button>
                            <Switch checked={conn.enabled} disabled={socialBusy === provider} onCheckedChange={() => void toggleSocial(conn)} />
                            <Button variant="ghost" className="h-9 text-destructive hover:text-destructive" disabled={socialBusy === provider} onClick={() => void disconnectProvider(conn)}>
                              Remove
                            </Button>
                          </span>
                        </div>
                      ))}
                    </CardContent>
                  </Card>
                );
              })}
            </div>
          )}
        </TabsContent>

        <TabsContent value="bots" className="grid min-w-0 max-w-3xl gap-3 mt-1.5">
          <p className="text-sm text-muted-foreground">Telegram bots allowed to store files in this drive.</p>
          {botsError && (
            <Alert variant="destructive">
              <AlertDescription>{botsError}</AlertDescription>
            </Alert>
          )}
          {botsLoading ? (
            <div className="grid gap-2">
              {[0, 1].map((i) => (
                <Skeleton key={i} className="h-12 w-full" />
              ))}
            </div>
          ) : bots.length === 0 ? (
            <div className="grid place-items-center gap-2 rounded-2xl bg-muted/60 px-4 py-10 text-center">
              <span className="grid h-11 w-11 place-items-center rounded-full bg-card text-muted-foreground">
                <Bot className="h-5 w-5" />
              </span>
              <p className="font-display text-[15px] font-bold">No bots yet</p>
              <p className="max-w-sm text-sm text-muted-foreground">
                Telegram bots allowed to store files in this drive will show up here when they connect.
              </p>
            </div>
          ) : (
            <div className="grid gap-2">
              {bots.map((bot) => (
                <div key={bot.id} className="flex items-center justify-between gap-2 rounded-xl border px-3.5 py-3">
                  <span className="flex min-w-0 items-center gap-2.5">
                    <span className={cn("grid h-9 w-9 place-items-center rounded-full", bot.allowed ? "bg-green-100 text-green-700" : "bg-muted text-muted-foreground")}>
                      <Bot className="h-4 w-4" />
                    </span>
                    <span className="grid min-w-0">
                      <strong className="truncate text-sm">{bot.display_name}</strong>
                      {bot.username && <small className="truncate text-xs text-muted-foreground">@{bot.username}</small>}
                    </span>
                  </span>
                  <Switch checked={bot.allowed} disabled={busyId === bot.id} onCheckedChange={() => void toggleBot(bot)} />
                </div>
              ))}
            </div>
          )}
        </TabsContent>
      </Tabs>

      {credConfirm && (
        <ConfirmDialog
          title={credConfirm.kind === "rotate" ? `Regenerate keys for “${credConfirm.cred.label}”?` : `Revoke “${credConfirm.cred.label}”?`}
          message={
            credConfirm.kind === "rotate"
              ? "Its existing S3 clients will stop working until reconfigured with the new keys."
              : "Its clients lose access immediately. Its bucket folders and objects are kept in the drive."
          }
          confirmLabel={credConfirm.kind === "rotate" ? "Regenerate keys" : "Revoke credential"}
          danger={credConfirm.kind === "delete"}
          busy={s3Busy}
          onCancel={() => setCredConfirm(null)}
          onConfirm={() => {
            const target = credConfirm;
            setCredConfirm(null);
            void (target.kind === "rotate" ? handleRotateS3Credential(target.cred) : handleDeleteS3Credential(target.cred));
          }}
        />
      )}
    </div>
  );
}
