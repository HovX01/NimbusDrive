import { useEffect, useRef, useState } from "react";
import { motion } from "framer-motion";
import {
  Bot,
  Check,
  ChevronDown,
  ChevronRight,
  Code2,
  Copy,
  DatabaseBackup,
  Eye,
  EyeOff,
  FileUp,
  KeyRound,
  Loader2,
  Plus,
  RefreshCw,
  ShieldCheck,
  Upload,
  Users,
} from "lucide-react";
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
import { EmptyState } from "./EmptyState";
import { formatBytes } from "../lib/files";
import { PageHeader } from "./PageHeader";
import { SecuritySettings } from "./SecuritySettings";
import { IPGuardSettings } from "./IPGuardSettings";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { Skeleton } from "./ui/skeleton";
import { Switch } from "./ui/switch";

type Props = {
  token: string;
  onDatabaseImported?: () => void;
};

type SettingsTab = "storage" | "security" | "backup" | "social" | "bots";

const SETTINGS_NAV: {
  id: SettingsTab;
  label: string;
  hint: string;
  icon: typeof KeyRound;
}[] = [
  { id: "storage", label: "Storage & API", hint: "REST keys & S3 gateway", icon: KeyRound },
  { id: "security", label: "Security", hint: "IP guard, passkeys, TOTP", icon: ShieldCheck },
  { id: "backup", label: "Database Backup", hint: "S3 snapshots & merge", icon: DatabaseBackup },
  { id: "social", label: "Accounts", hint: "Social fetcher logins", icon: Users },
  { id: "bots", label: "Telegram Bots", hint: "Authorized upload bots", icon: Bot },
];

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

/** Section header + single-elevation panel wrapper (never cards-within-cards). */
function SettingsSection({
  title,
  description,
  action,
  children,
}: {
  title: string;
  description?: string;
  action?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-end justify-between gap-2">
        <div className="min-w-0">
          <h2 className="font-display text-base font-bold tracking-tight text-foreground">{title}</h2>
          {description && <p className="mt-0.5 text-[13px] text-muted-foreground">{description}</p>}
        </div>
        {action && <div className="shrink-0">{action}</div>}
      </div>
      <div className="overflow-hidden rounded-2xl border border-border bg-card">{children}</div>
    </section>
  );
}

/** Unified inline credential field with integrated Show/Hide and Copy buttons. */
function CredentialRow({
  label,
  value,
  copyId,
  secret = false,
  copied,
  onCopy,
  helper,
}: {
  label: string;
  value: string;
  copyId: string;
  secret?: boolean;
  copied: string | null;
  onCopy: (text: string, label: string) => void;
  helper?: React.ReactNode;
}) {
  const [shown, setShown] = useState(!secret);
  const display = secret && !shown ? "••••••••••••••••••••••••" : value;
  const isCopied = copied === copyId;

  return (
    <div className="grid gap-1.5 sm:grid-cols-[160px_minmax(0,1fr)] sm:items-center sm:gap-4">
      <div className="min-w-0">
        <span className="text-[13px] font-medium text-foreground">{label}</span>
        {helper && <p className="mt-0.5 text-xs text-muted-foreground">{helper}</p>}
      </div>
      <div className="flex min-w-0 items-center rounded-xl border border-border/80 bg-muted/35 pl-3 pr-1.5 py-1 transition-colors focus-within:border-ring">
        <code className="min-w-0 flex-1 truncate font-mono text-xs text-foreground select-all">
          {display || "—"}
        </code>
        <div className="ml-2 flex shrink-0 items-center gap-0.5">
          {secret && (
            <Button
              variant="ghost"
              size="icon-sm"
              className="h-7 w-7 text-muted-foreground hover:text-foreground"
              aria-label={shown ? `Hide ${label}` : `Show ${label}`}
              aria-pressed={shown}
              onClick={() => setShown((v) => !v)}
            >
              {shown ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
            </Button>
          )}
          <Button
            variant="ghost"
            size="sm"
            className="h-7 gap-1 px-2 text-xs text-muted-foreground hover:text-foreground"
            aria-label={`Copy ${label}`}
            onClick={() => onCopy(value, copyId)}
          >
            {isCopied ? (
              <Check className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />
            ) : (
              <Copy className="h-3.5 w-3.5" />
            )}
            <span className="hidden sm:inline">{isCopied ? "Copied" : "Copy"}</span>
          </Button>
        </div>
      </div>
    </div>
  );
}

export function SettingsPage({ token, onDatabaseImported }: Props) {
  const [activeTab, setActiveTab] = useState<SettingsTab>("storage");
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
  const [openCookieDrawer, setOpenCookieDrawer] = useState<Record<string, boolean>>({});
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
  const [showRclone, setShowRclone] = useState(false);
  const [expandedCredId, setExpandedCredId] = useState<string | null>(null);
  const [newCredLabel, setNewCredLabel] = useState("");
  const [newCredReadOnly, setNewCredReadOnly] = useState(false);
  const [s3Region, setS3Region] = useState("us-east-1");
  const [s3Busy, setS3Busy] = useState(false);
  const [s3Message, setS3Message] = useState("");
  const [s3Error, setS3Error] = useState("");
  const [credConfirm, setCredConfirm] = useState<{ kind: "rotate" | "delete"; cred: S3Credential } | null>(null);
  const connectorTimeout = useRef<number | null>(null);
  const importInputRef = useRef<HTMLInputElement>(null);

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
      .then((s) => {
        setS3({
          enabled: s.enabled,
          region: s.region,
          accessKey: s.access_key,
          secretKey: s.secret_key,
          credentials: s.credentials ?? [],
          endpoint: s.endpoint,
          rclone: s.rclone,
        });
        setS3Region(s.region || "us-east-1");
      })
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
    if (!connectorReady) {
      setSocialBusy(null);
      setOpenCookieDrawer((prev) => ({ ...prev, [provider]: true }));
      setSocialError(
        `Sign in to ${providerLabel(provider)} in another browser tab, export cookies.txt, and upload it below.`,
      );
      return;
    }
    window.postMessage({ type: "NIMBUS_SOCIAL_CONNECT", provider }, window.location.origin);
    connectorTimeout.current = window.setTimeout(() => {
      setSocialBusy(null);
      setSocialError(
        `Still waiting for ${providerLabel(provider)} login. Finish login in the opened tab, then click Connect again if needed.`,
      );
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
      setOpenCookieDrawer((prev) => ({ ...prev, [provider]: false }));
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
      setImportError("Choose a Nimbus .sqlite or .sqlite.enc backup first.");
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
      setExpandedCredId(cred.id);
      setS3Message(`Credential "${cred.label}" created. Copy its secret key now for your S3 client.`);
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
      setS3Message("Primary S3 keys regenerated. Reconfigure your S3 clients.");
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
          p.provider === updated.provider
            ? { ...p, active: p.id === updated.id, enabled: p.id === updated.id ? updated.enabled : p.enabled }
            : p,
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
    <div className="space-y-6">
      <PageHeader
        title="Settings"
        description="Manage storage keys, security policies, database backups, and connected integrations."
      />

      {/* Master-Detail Settings Layout */}
      <div className="grid items-start gap-6 lg:grid-cols-[232px_minmax(0,1fr)] lg:gap-10">
        {/* Left Navigation Rail (Horizontal scrollable pills on mobile, sticky vertical menu on desktop) */}
        <nav aria-label="Settings sections" className="min-w-0 lg:sticky lg:top-20">
          <div
            role="tablist"
            aria-label="Settings categories"
            className="flex gap-1.5 overflow-x-auto pb-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden lg:flex-col lg:gap-1 lg:overflow-visible lg:pb-0"
          >
            {SETTINGS_NAV.map((item) => {
              const active = activeTab === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  onClick={() => setActiveTab(item.id)}
                  className={cn(
                    "relative flex shrink-0 items-center gap-3 rounded-xl px-3 py-2 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring lg:w-full lg:py-2.5",
                    active
                      ? "text-foreground"
                      : "text-muted-foreground hover:bg-muted/60 hover:text-foreground",
                  )}
                >
                  {active && (
                    <motion.span
                      layoutId="nimbus-settings-active"
                      transition={{ type: "spring", stiffness: 460, damping: 36 }}
                      className="absolute inset-0 rounded-xl border border-border/80 bg-card shadow-2xs"
                    />
                  )}
                  <item.icon
                    className={cn(
                      "relative z-10 h-4 w-4 shrink-0",
                      active ? "text-primary" : "text-muted-foreground",
                    )}
                  />
                  <span className="relative z-10 min-w-0">
                    <span className="block truncate text-sm font-medium leading-tight">{item.label}</span>
                    <span className="mt-0.5 hidden truncate text-[11px] text-muted-foreground lg:block">
                      {item.hint}
                    </span>
                  </span>
                </button>
              );
            })}
          </div>
        </nav>

        {/* Right Settings Canvas */}
        <div role="tabpanel" className="min-w-0 max-w-[820px] space-y-8">
          {activeTab === "storage" && (
            <>
              {loading ? (
                <div className="space-y-4">
                  <Skeleton className="h-36 w-full rounded-2xl" />
                  <Skeleton className="h-56 w-full rounded-2xl" />
                </div>
              ) : error ? (
                <Alert variant="destructive">
                  <AlertDescription>{error}</AlertDescription>
                </Alert>
              ) : (
                <>
                  {/* Section 1: REST Storage API */}
                  <SettingsSection
                    title="REST Storage API"
                    description="Authenticate automated uploads and imports directly against your Nimbus server."
                  >
                    <div className="divide-y divide-border/70">
                      <div className="space-y-3.5 p-5">
                        <CredentialRow
                          label="API key"
                          value={apiKey}
                          copyId="key"
                          secret
                          copied={copied}
                          onCopy={copy}
                        />
                        <CredentialRow
                          label="Base URL"
                          value={apiBase}
                          copyId="base"
                          copied={copied}
                          onCopy={copy}
                        />
                      </div>
                      <div className="flex flex-wrap items-center justify-between gap-2 bg-muted/25 px-5 py-3 text-xs text-muted-foreground">
                        <span>
                          Pass <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-foreground">X-Nimbus-Key</code> header on requests such as{" "}
                          <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-foreground">POST /api/v1/files/upload</code>.
                        </span>
                      </div>
                    </div>
                  </SettingsSection>

                  {/* Section 2: S3-Compatible Gateway */}
                  {!s3 ? (
                    <Skeleton className="h-48 w-full rounded-2xl" />
                  ) : (
                    <>
                      <SettingsSection
                        title="S3-Compatible Gateway"
                        description="Connect rclone, rustic, or aws-cli using your primary gateway credentials."
                        action={
                          <span
                            className={cn(
                              "inline-flex items-center gap-1.5 text-xs font-medium",
                              s3.enabled ? "text-emerald-600 dark:text-emerald-400" : "text-muted-foreground",
                            )}
                          >
                            <span
                              className={cn(
                                "h-1.5 w-1.5 rounded-full",
                                s3.enabled ? "bg-emerald-500" : "bg-muted-foreground/50",
                              )}
                            />
                            {s3.enabled ? "Enabled" : "Disabled"}
                          </span>
                        }
                      >
                        <div className="divide-y divide-border/70">
                          {(s3Error || s3Message) && (
                            <div className="space-y-2 p-4">
                              {s3Error && (
                                <Alert variant="destructive">
                                  <AlertDescription>{s3Error}</AlertDescription>
                                </Alert>
                              )}
                              {s3Message && (
                                <Alert>
                                  <Check className="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
                                  <AlertDescription>{s3Message}</AlertDescription>
                                </Alert>
                              )}
                            </div>
                          )}

                          <div className="space-y-3.5 p-5">
                            <CredentialRow
                              label="Endpoint"
                              value={s3.endpoint}
                              copyId="s3-endpoint"
                              copied={copied}
                              onCopy={copy}
                            />
                            <div className="grid gap-1.5 sm:grid-cols-[160px_minmax(0,1fr)] sm:items-center sm:gap-4">
                              <Label htmlFor="s3-region" className="text-[13px] font-medium">
                                Region
                              </Label>
                              <div className="flex items-center gap-2">
                                <Input
                                  id="s3-region"
                                  className="h-9 max-w-[220px] font-mono text-xs"
                                  value={s3Region}
                                  onChange={(e) => setS3Region(e.target.value)}
                                />
                                <Button
                                  size="sm"
                                  variant="outline"
                                  disabled={s3Busy || s3Region === s3.region}
                                  onClick={() => void handleSaveS3Region()}
                                >
                                  Save region
                                </Button>
                              </div>
                            </div>
                            <CredentialRow
                              label="Access Key ID"
                              value={s3.accessKey}
                              copyId="s3-access"
                              copied={copied}
                              onCopy={copy}
                            />
                            <CredentialRow
                              label="Secret Access Key"
                              value={s3.secretKey}
                              copyId="s3-secret"
                              secret
                              copied={copied}
                              onCopy={copy}
                            />
                          </div>

                          {/* Collapsible rclone config */}
                          <div>
                            <button
                              type="button"
                              aria-expanded={showRclone}
                              onClick={() => setShowRclone((v) => !v)}
                              className="flex w-full items-center justify-between gap-2 px-5 py-3 text-left text-xs font-medium text-muted-foreground transition-colors hover:bg-muted/35 hover:text-foreground"
                            >
                              <span className="flex items-center gap-2">
                                <Code2 className="h-3.5 w-3.5" />
                                rclone configuration snippet
                              </span>
                              <ChevronDown
                                className={cn("h-4 w-4 transition-transform", showRclone && "rotate-180")}
                              />
                            </button>
                            {showRclone && (
                              <div className="border-t border-border/60 bg-muted/20 px-5 py-4">
                                <pre className="overflow-x-auto rounded-xl border border-border/80 bg-background p-3.5 font-mono text-xs leading-relaxed text-foreground">
                                  {s3.rclone}
                                </pre>
                              </div>
                            )}
                          </div>

                          {/* Footer actions */}
                          <div className="flex flex-wrap items-center justify-between gap-2 bg-muted/25 px-5 py-3">
                            <Button
                              size="sm"
                              variant="outline"
                              disabled={s3Busy}
                              onClick={() => void copyS3Rclone()}
                            >
                              <Copy className="h-3.5 w-3.5" />
                              Copy rclone config
                            </Button>
                            <Button
                              size="sm"
                              variant="ghost"
                              className="text-muted-foreground hover:text-foreground"
                              disabled={s3Busy}
                              onClick={() => void handleRotateS3Keys()}
                            >
                              <RefreshCw className="h-3.5 w-3.5" />
                              Regenerate primary keys
                            </Button>
                          </div>
                        </div>
                      </SettingsSection>

                      {/* Section 3: Scoped S3 Credentials */}
                      <SettingsSection
                        title="S3 Access Credentials"
                        description="Each credential accesses its own isolated buckets under the same gateway."
                      >
                        <div className="divide-y divide-border/70">
                          {s3.credentials.map((cred) => {
                            const expanded = expandedCredId === cred.id;
                            return (
                              <div key={cred.id} className="px-5 py-3.5">
                                <div className="flex flex-wrap items-center justify-between gap-2">
                                  <button
                                    type="button"
                                    aria-expanded={expanded}
                                    onClick={() => setExpandedCredId(expanded ? null : cred.id)}
                                    className="flex min-w-0 items-center gap-2 text-left"
                                  >
                                    <ChevronRight
                                      className={cn(
                                        "h-4 w-4 shrink-0 text-muted-foreground transition-transform",
                                        expanded && "rotate-90",
                                      )}
                                    />
                                    <span className="truncate text-sm font-medium text-foreground">{cred.label}</span>
                                    {cred.primary && (
                                      <span className="text-xs font-medium text-primary">· Primary</span>
                                    )}
                                    {cred.read_only && (
                                      <span className="text-xs text-muted-foreground">· Read-only</span>
                                    )}
                                  </button>

                                  <div className="flex flex-wrap items-center gap-1.5">
                                    <Button
                                      size="sm"
                                      variant="outline"
                                      className="h-8 text-xs"
                                      disabled={s3Busy}
                                      onClick={() => void copyS3CredentialRclone(cred)}
                                    >
                                      Copy rclone
                                    </Button>
                                    <Button
                                      size="sm"
                                      variant="outline"
                                      className="h-8 text-xs"
                                      disabled={s3Busy}
                                      onClick={() => setCredConfirm({ kind: "rotate", cred })}
                                    >
                                      Rotate
                                    </Button>
                                    {!cred.primary && (
                                      <Button
                                        size="sm"
                                        variant="ghost"
                                        className="h-8 text-xs text-destructive hover:text-destructive"
                                        disabled={s3Busy}
                                        onClick={() => setCredConfirm({ kind: "delete", cred })}
                                      >
                                        Revoke
                                      </Button>
                                    )}
                                  </div>
                                </div>

                                {expanded && (
                                  <div className="mt-3.5 space-y-2.5 border-t border-border/60 pt-3.5 pl-6">
                                    <CredentialRow
                                      label="Access Key ID"
                                      value={cred.access_key}
                                      copyId={`cred-access-${cred.id}`}
                                      copied={copied}
                                      onCopy={copy}
                                    />
                                    <CredentialRow
                                      label="Secret Access Key"
                                      value={cred.secret_key}
                                      copyId={`cred-secret-${cred.id}`}
                                      secret
                                      copied={copied}
                                      onCopy={copy}
                                    />
                                  </div>
                                )}
                              </div>
                            );
                          })}

                          {/* Add new credential footer bar */}
                          <div className="flex flex-col gap-2.5 bg-muted/25 px-5 py-3.5 sm:flex-row sm:items-center">
                            <Input
                              className="h-9 flex-1 bg-background"
                              value={newCredLabel}
                              onChange={(e) => setNewCredLabel(e.target.value)}
                              placeholder="New credential label (e.g. laptop-backup)"
                              aria-label="New credential label"
                              onKeyDown={(e) => {
                                if (e.key === "Enter" && newCredLabel.trim()) void handleCreateS3Credential();
                              }}
                            />
                            <div className="flex items-center justify-between gap-3 sm:justify-end">
                              <label className="flex cursor-pointer items-center gap-2 text-xs font-medium text-muted-foreground">
                                <Switch checked={newCredReadOnly} onCheckedChange={setNewCredReadOnly} />
                                Read-only
                              </label>
                              <Button
                                size="sm"
                                className="h-9"
                                disabled={s3Busy || !newCredLabel.trim()}
                                onClick={() => void handleCreateS3Credential()}
                              >
                                {s3Busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
                                Add credential
                              </Button>
                            </div>
                          </div>
                        </div>
                      </SettingsSection>
                    </>
                  )}
                </>
              )}
            </>
          )}

          {activeTab === "security" && (
            <div className="space-y-8">
              <IPGuardSettings token={token} />
              <SecuritySettings token={token} />
            </div>
          )}

          {activeTab === "backup" && (
            <div className="space-y-8">
              <SettingsSection
                title="Automatic S3 Database Backup"
                description="Snapshot your Nimbus SQLite metadata index to any S3-compatible bucket on a schedule. Database snapshots, backed-up file contents, and manifests are AES-256-GCM encrypted when NIMBUS_ENCRYPTION_KEY is set."
              >
                <div className="divide-y divide-border/70">
                  {(backupError || backupMessage) && (
                    <div className="space-y-2 p-4">
                      {backupError && (
                        <Alert variant="destructive">
                          <AlertDescription>{backupError}</AlertDescription>
                        </Alert>
                      )}
                      {backupMessage && (
                        <Alert>
                          <Check className="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
                          <AlertDescription>{backupMessage}</AlertDescription>
                        </Alert>
                      )}
                    </div>
                  )}

                  <div className="grid gap-4 p-5 sm:grid-cols-2">
                    <div className="grid gap-1.5">
                      <Label htmlFor="b-endpoint">Endpoint</Label>
                      <Input
                        id="b-endpoint"
                        value={backupEndpoint}
                        onChange={(e) => setBackupEndpoint(e.target.value)}
                        placeholder="s3.amazonaws.com"
                      />
                    </div>
                    <div className="grid gap-1.5">
                      <Label htmlFor="b-bucket">Bucket</Label>
                      <Input
                        id="b-bucket"
                        value={backupBucket}
                        onChange={(e) => setBackupBucket(e.target.value)}
                        placeholder="my-backups"
                      />
                    </div>
                    <div className="grid gap-1.5">
                      <Label htmlFor="b-region">Region</Label>
                      <Input
                        id="b-region"
                        value={backupRegion}
                        onChange={(e) => setBackupRegion(e.target.value)}
                      />
                    </div>
                    <div className="grid gap-1.5">
                      <Label htmlFor="b-prefix">Prefix</Label>
                      <Input
                        id="b-prefix"
                        value={backupPrefix}
                        onChange={(e) => setBackupPrefix(e.target.value)}
                        placeholder="nimbus-backups/"
                      />
                    </div>
                    <div className="grid gap-1.5">
                      <Label htmlFor="b-key">Access Key ID</Label>
                      <Input
                        id="b-key"
                        value={backupAccessKeyId}
                        onChange={(e) => setBackupAccessKeyId(e.target.value)}
                      />
                    </div>
                    <div className="grid gap-1.5">
                      <Label htmlFor="b-secret">Secret Key</Label>
                      <Input
                        id="b-secret"
                        type="password"
                        autoComplete="new-password"
                        placeholder={backupCredentialsConfigured ? "Unchanged" : "Required"}
                        value={backupSecretKey}
                        onChange={(e) => setBackupSecretKey(e.target.value)}
                      />
                    </div>
                  </div>

                  {/* Clean hairline-divided toggles */}
                  <div className="flex items-center justify-between gap-4 px-5 py-3.5">
                    <div>
                      <p className="text-sm font-medium text-foreground">Automatic backups</p>
                      <p className="text-xs text-muted-foreground">Snapshot this database to S3 on schedule</p>
                    </div>
                    <Switch
                      aria-label="Automatic backups"
                      checked={backupEnabled}
                      onCheckedChange={setBackupEnabled}
                    />
                  </div>
                  <div className="flex items-center justify-between gap-4 px-5 py-3.5">
                    <div>
                      <p className="text-sm font-medium text-foreground">Use SSL</p>
                      <p className="text-xs text-muted-foreground">Encrypt the transfer connection (recommended)</p>
                    </div>
                    <Switch
                      aria-label="Use SSL"
                      checked={backupUseSsl}
                      onCheckedChange={setBackupUseSsl}
                    />
                  </div>
                  <div className="flex items-center justify-between gap-4 px-5 py-3.5">
                    <div>
                      <p className="text-sm font-medium text-foreground">Path-style addressing</p>
                      <p className="text-xs text-muted-foreground">Required by self-hosted providers like MinIO</p>
                    </div>
                    <Switch
                      aria-label="Path-style addressing"
                      checked={backupPathStyle}
                      onCheckedChange={setBackupPathStyle}
                    />
                  </div>

                  <div className="flex flex-wrap items-center gap-2 bg-muted/25 px-5 py-3.5">
                    <Button size="sm" disabled={backupBusy} onClick={() => void handleSaveBackup()}>
                      {backupBusy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                      Save settings
                    </Button>
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={backupBusy || (!backupCredentialsConfigured && !backupSecretKey)}
                      onClick={() => void handleTestBackup()}
                    >
                      Test connection
                    </Button>
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={backupBusy || !backupEnabled}
                      onClick={() => void handleRunBackup()}
                    >
                      Run backup now
                    </Button>
                  </div>
                </div>
              </SettingsSection>

              <SettingsSection
                title="Import SQLite Backup"
                description="Merge a previous Nimbus .sqlite or encrypted .sqlite.enc backup into this drive without overwriting existing files. Encrypted backups decrypt automatically when NIMBUS_ENCRYPTION_KEY is set."
              >
                <div className="divide-y divide-border/70">
                  {(importError || importMessage) && (
                    <div className="space-y-2 p-4">
                      {importError && (
                        <Alert variant="destructive">
                          <AlertDescription>{importError}</AlertDescription>
                        </Alert>
                      )}
                      {importMessage && (
                        <Alert>
                          <Check className="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
                          <AlertDescription>{importMessage}</AlertDescription>
                        </Alert>
                      )}
                    </div>
                  )}

                  <div className="flex items-center justify-between gap-4 px-5 py-4">
                    <div className="min-w-0">
                      <Label htmlFor="restore-deleted" className="text-sm font-medium">
                        Restore trashed items only
                      </Label>
                      <p className="mt-0.5 text-xs text-muted-foreground">
                        Recover only deleted files and folders from the backup back into Trash with a fresh retention window.
                      </p>
                    </div>
                    <Switch id="restore-deleted" checked={restoreDeleted} onCheckedChange={setRestoreDeleted} />
                  </div>

                  <div className="flex flex-col gap-3 p-5 sm:flex-row sm:items-center sm:justify-between">
                    <input
                      ref={importInputRef}
                      aria-label="Database backup file (.sqlite or .sqlite.enc)"
                      type="file"
                      accept=".sqlite,.sqlite.enc,.db,.enc,application/vnd.sqlite3,application/x-sqlite3,application/octet-stream"
                      className="hidden"
                      onChange={(e) => setImportFile(e.target.files?.[0] ?? null)}
                      disabled={importBusy}
                    />
                    <div className="flex min-w-0 items-center gap-3">
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        disabled={importBusy}
                        onClick={() => importInputRef.current?.click()}
                      >
                        <FileUp className="h-4 w-4" />
                        Choose backup file
                      </Button>
                      <span className="truncate text-xs text-muted-foreground tabular-nums">
                        {importFile
                          ? `${importFile.name} · ${formatBytes(importFile.size)}`
                          : "No backup file selected"}
                      </span>
                    </div>
                    <Button
                      size="sm"
                      disabled={!importFile || importBusy}
                      onClick={() => void handleImportDatabase()}
                    >
                      {importBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Upload className="h-3.5 w-3.5" />}
                      {importBusy
                        ? restoreDeleted
                          ? "Restoring…"
                          : "Merging…"
                        : restoreDeleted
                          ? "Restore to Trash"
                          : "Merge database"}
                    </Button>
                  </div>

                  {importResult && (
                    <div className="space-y-3 bg-muted/20 p-5">
                      <div className="grid gap-x-6 gap-y-1.5 text-xs text-muted-foreground tabular-nums sm:grid-cols-3">
                        <span>Folders merged: <strong className="text-foreground">{importResult.folders_merged}</strong></span>
                        <span>Folders created: <strong className="text-foreground">{importResult.folders_created}</strong></span>
                        <span>Files imported: <strong className="text-foreground">{importResult.files_imported}</strong></span>
                        <span>Duplicates skipped: <strong className="text-foreground">{importResult.files_skipped}</strong></span>
                        <span>Files renamed: <strong className="text-foreground">{importResult.files_renamed}</strong></span>
                        <span>Parts imported: <strong className="text-foreground">{importResult.parts_imported}</strong></span>
                        <span>Shares imported: <strong className="text-foreground">{importResult.shares_imported}</strong></span>
                        <span>Editor projects: <strong className="text-foreground">{importResult.edit_projects_imported}</strong></span>
                        <span>Bot grants: <strong className="text-foreground">{importResult.bot_grants_imported}</strong></span>
                      </div>
                      {importResult.warnings?.length ? (
                        <Alert>
                          <AlertDescription>
                            <div className="grid gap-1 text-xs">
                              {importResult.warnings.map((warning, index) => (
                                <span key={index}>{warning}</span>
                              ))}
                            </div>
                          </AlertDescription>
                        </Alert>
                      ) : null}
                    </div>
                  )}
                </div>
              </SettingsSection>
            </div>
          )}

          {activeTab === "social" && (
            <SettingsSection
              title="Connected Social Accounts"
              description={
                connectorReady
                  ? "Used when fetching authenticated videos from TikTok, Instagram, and Facebook."
                  : "Upload cookies.txt or install the Nimbus Social Connector to fetch private media."
              }
            >
              {socialError && (
                <div className="border-b border-border/70 p-4">
                  <Alert variant="destructive">
                    <AlertDescription>{socialError}</AlertDescription>
                  </Alert>
                </div>
              )}
              {socialLoading ? (
                <div className="space-y-3 p-5">
                  {[0, 1, 2].map((i) => (
                    <Skeleton key={i} className="h-16 w-full rounded-xl" />
                  ))}
                </div>
              ) : (
                <div className="divide-y divide-border/70">
                  {providerOrder.map((provider) => {
                    const accounts = social.filter((conn) => conn.provider === provider && conn.connected);
                    const cookieForm = cookieForms[provider] ?? { displayName: "", file: null };
                    const drawerOpen = Boolean(openCookieDrawer[provider]);
                    return (
                      <div key={provider} className="p-5">
                        <div className="flex flex-wrap items-center justify-between gap-3">
                          <div className="flex items-center gap-3">
                            <span
                              aria-hidden
                              className={cn(
                                "grid h-9 w-9 shrink-0 place-items-center rounded-xl font-display text-xs font-extrabold text-white",
                                provider === "tiktok" && "bg-zinc-900 dark:bg-zinc-800",
                                provider === "instagram" && "bg-pink-600",
                                provider === "facebook" && "bg-blue-600",
                              )}
                            >
                              {provider === "instagram" ? "IG" : providerLabel(provider).charAt(0)}
                            </span>
                            <div>
                              <p className="text-sm font-semibold text-foreground">{providerLabel(provider)}</p>
                              <p className="text-xs text-muted-foreground">
                                {accounts.length ? `${accounts.length} connected` : "Not connected"}
                              </p>
                            </div>
                          </div>

                          <div className="flex items-center gap-2">
                            <Button
                              size="sm"
                              variant="ghost"
                              className="h-8 text-xs text-muted-foreground"
                              onClick={() =>
                                setOpenCookieDrawer((prev) => ({ ...prev, [provider]: !drawerOpen }))
                              }
                            >
                              {drawerOpen ? "Close cookies" : "Import cookies.txt"}
                            </Button>
                            <Button
                              size="sm"
                              variant="outline"
                              className="h-8 text-xs"
                              disabled={socialBusy === provider}
                              onClick={() => void connectProvider(provider)}
                            >
                              {socialBusy === provider && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                              {socialBusy === provider ? "Connecting" : accounts.length ? "Add account" : "Connect"}
                            </Button>
                          </div>
                        </div>

                        {drawerOpen && (
                          <div className="mt-3.5 flex flex-col gap-2 rounded-xl border border-border/70 bg-muted/30 p-3 sm:flex-row sm:items-center">
                            <Input
                              className="h-9 flex-1 bg-background"
                              aria-label={`${providerLabel(provider)} account label`}
                              value={cookieForm.displayName}
                              onChange={(e) => updateCookieForm(provider, { displayName: e.target.value })}
                              placeholder="Account label"
                            />
                            <label className="inline-flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-border bg-background px-3 text-xs font-medium text-foreground hover:bg-muted/60">
                              <FileUp className="h-3.5 w-3.5 text-muted-foreground" />
                              <span className="max-w-[140px] truncate">
                                {cookieForm.file ? cookieForm.file.name : "Select cookies.txt"}
                              </span>
                              <input
                                aria-label={`${providerLabel(provider)} cookies.txt file`}
                                type="file"
                                accept=".txt,text/plain"
                                className="hidden"
                                onChange={(e) =>
                                  updateCookieForm(provider, { file: e.target.files?.[0] ?? null })
                                }
                              />
                            </label>
                            <Button
                              size="sm"
                              className="h-9"
                              disabled={cookieBusy === provider || !cookieForm.file}
                              onClick={() => void addCookieAccount(provider)}
                            >
                              {cookieBusy === provider ? "Uploading…" : "Upload"}
                            </Button>
                          </div>
                        )}

                        {accounts.length > 0 && (
                          <div className="mt-3.5 divide-y divide-border/60 rounded-xl border border-border/70 bg-muted/20">
                            {accounts.map((conn) => (
                              <div
                                key={conn.id}
                                className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5"
                              >
                                <span className="flex min-w-0 items-center gap-2 text-sm">
                                  <span className="truncate font-medium text-foreground">
                                    {conn.display_name || providerLabel(provider)}
                                  </span>
                                  {conn.active && (
                                    <span className="text-xs font-medium text-emerald-600 dark:text-emerald-400">
                                      · Active
                                    </span>
                                  )}
                                </span>
                                <span className="flex items-center gap-2">
                                  {!conn.active && (
                                    <Button
                                      size="sm"
                                      variant="outline"
                                      className="h-7 text-xs"
                                      disabled={socialBusy === provider}
                                      onClick={() => void activateSocial(conn)}
                                    >
                                      Set active
                                    </Button>
                                  )}
                                  <Switch
                                    checked={conn.enabled}
                                    disabled={socialBusy === provider}
                                    onCheckedChange={() => void toggleSocial(conn)}
                                  />
                                  <Button
                                    size="sm"
                                    variant="ghost"
                                    className="h-7 text-xs text-destructive hover:text-destructive"
                                    disabled={socialBusy === provider}
                                    onClick={() => void disconnectProvider(conn)}
                                  >
                                    Remove
                                  </Button>
                                </span>
                              </div>
                            ))}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              )}
            </SettingsSection>
          )}

          {activeTab === "bots" && (
            <SettingsSection
              title="Authorized Telegram Bots"
              description="Control which connected Telegram bots are allowed to upload files into your drive."
            >
              {botsError && (
                <div className="border-b border-border/70 p-4">
                  <Alert variant="destructive">
                    <AlertDescription>{botsError}</AlertDescription>
                  </Alert>
                </div>
              )}
              {botsLoading ? (
                <div className="space-y-3 p-5">
                  {[0, 1].map((i) => (
                    <Skeleton key={i} className="h-14 w-full rounded-xl" />
                  ))}
                </div>
              ) : bots.length === 0 ? (
                <div className="p-6">
                  <EmptyState
                    icon={Bot}
                    title="No bots connected yet"
                    description="Telegram bots allowed to store files in this drive will appear here once they connect."
                  />
                </div>
              ) : (
                <div className="divide-y divide-border/70">
                  {bots.map((bot) => (
                    <div key={bot.id} className="flex items-center justify-between gap-3 px-5 py-3.5">
                      <span className="flex min-w-0 items-center gap-3">
                        <span
                          className={cn(
                            "grid h-9 w-9 shrink-0 place-items-center rounded-xl",
                            bot.allowed
                              ? "bg-emerald-500/12 text-emerald-600 dark:bg-emerald-400/15 dark:text-emerald-400"
                              : "bg-muted text-muted-foreground",
                          )}
                        >
                          <Bot className="h-4 w-4" />
                        </span>
                        <span className="grid min-w-0">
                          <span className="truncate text-sm font-medium text-foreground">{bot.display_name}</span>
                          <span className="truncate text-xs text-muted-foreground">
                            {bot.username ? `@${bot.username}` : "Telegram Bot"} ·{" "}
                            {bot.allowed ? "Allowed" : "Paused"}
                          </span>
                        </span>
                      </span>
                      <Switch
                        checked={bot.allowed}
                        disabled={busyId === bot.id}
                        onCheckedChange={() => void toggleBot(bot)}
                      />
                    </div>
                  ))}
                </div>
              )}
            </SettingsSection>
          )}
        </div>
      </div>

      {credConfirm && (
        <ConfirmDialog
          title={
            credConfirm.kind === "rotate"
              ? `Regenerate keys for “${credConfirm.cred.label}”?`
              : `Revoke “${credConfirm.cred.label}”?`
          }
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
            void (target.kind === "rotate"
              ? handleRotateS3Credential(target.cred)
              : handleDeleteS3Credential(target.cred));
          }}
        />
      )}
    </div>
  );
}
