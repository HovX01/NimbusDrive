import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  clearAccessKey,
  createShare,
  deleteNode,
  downloadUrl,
  emptyTrash,
  fetchFromURL,
  fetchJobStatus,
  importFileURL,
  getAccessKey,
  listFiles,
  listShares,
  listTrash,
  loginWithPasskey,
  logout,
  me,
  moveNodes,
  mkdir,
  purgeNode,
  renameNode,
  resumeSession,
  revokeShare,
  sendCode,
  sendToTelegram,
  setupStatus,
  setupTelegram,
  signIn,
  passkeySupported,
  type Node,
  type ShareInfo,
  type User,
  unlockWithTOTP,
  uploadFile,
  validateAccessKey,
} from "./api";
import { AccessKeyScreen, BootScreen, LoginScreen, SetupScreen } from "./components/AuthScreens";
import { ConfirmDialog } from "./components/ConfirmDialog";
import { DriveShell } from "./components/DriveShell";
import { PromptDialog } from "./components/PromptDialog";
import { ShareModal } from "./components/ShareModal";
import { SendTelegramModal } from "./components/SendTelegramModal";
import { Toaster } from "./components/ui/sonner";
import { toast } from "sonner";
import { UploadPanel, type UploadJob } from "./components/UploadPanel";
import { extractSharedURL, isShareTargetPath } from "./lib/shareTarget";

// The session JWT lives in the HttpOnly `nimbus_session` cookie (set by
// sign-in/resume, cleared by logout); JavaScript cannot read it. This
// non-secret marker only signals "session established" to the existing
// token-parameter plumbing, which now authenticates via the cookie.
// LEGACY_TOKEN_KEY is removed once on load so tokens stored by older
// builds do not linger in localStorage.
const SESSION_MARKER = "cookie";
const LEGACY_TOKEN_KEY = "nimbus_token";

type ToastKind = "success" | "error" | "info";

type UploadTask = UploadJob & {
  file?: File;
  parentId: string;
  token: string;
};

type ConfirmState = {
  title: string;
  message: string;
  confirmLabel: string;
  danger?: boolean;
  onConfirm: () => void;
};

export default function App() {
  const [passkeyAvailable, setPasskeyAvailable] = useState(false);
  const [accessReady, setAccessReady] = useState(false);
  const [totpStage, setTotpStage] = useState(false);
  const [accessChecked, setAccessChecked] = useState(false);
  const [accessDraft, setAccessDraft] = useState("");
  const [token, setToken] = useState<string | null>(() => {
    try {
      localStorage.removeItem(LEGACY_TOKEN_KEY);
    } catch {
      /* storage unavailable — cookie session still works */
    }
    return null;
  });
  const [user, setUser] = useState<User | null>(null);
  const [configured, setConfigured] = useState<boolean | null>(null);
  const [sessionChecked, setSessionChecked] = useState(false);
  const [parentId, setParentId] = useState("root");
  const [trail, setTrail] = useState<{ id: string; name: string }[]>([
    { id: "root", name: "My Drive" },
  ]);
  const [items, setItems] = useState<Node[]>([]);
  const [filesVersion, setFilesVersion] = useState(0);
  const [trashItems, setTrashItems] = useState<Node[]>([]);
  const [section, setSection] = useState<"drive" | "trash" | "settings" | "buckets" | "dashboard">("dashboard");
  const [shareTarget, setShareTarget] = useState<{ id: string; name: string } | null>(null);
  const [sendTarget, setSendTarget] = useState<{ id: string; name: string } | null>(null);
  const [shares, setShares] = useState<ShareInfo[]>([]);
  const [shareBusy, setShareBusy] = useState(false);
  const [sendBusy, setSendBusy] = useState(false);
  const [sendError, setSendError] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [uploads, setUploads] = useState<UploadTask[]>([]);
  const runningUploads = useRef(new Set<string>());

  const [confirm, setConfirm] = useState<ConfirmState | null>(null);
  const [mkdirOpen, setMkdirOpen] = useState(false);
  const [renameTarget, setRenameTarget] = useState<{ id: string; name: string } | null>(null);
  const [sharedFetchUrl, setSharedFetchUrl] = useState<string | null>(null);

  useEffect(() => {
    const path = window.location.pathname;
    const params = new URLSearchParams(window.location.search);
    const shared = extractSharedURL(window.location.search);
    if (!shared) return;
    setSharedFetchUrl(shared);
    const shareLanding = isShareTargetPath(path);
    if (shareLanding || params.has("url") || params.has("link") || params.has("text")) {
      // Drop only share payload params; keep unrelated ones such as ?access=
      // so first-run unlock links are not lost on the share-target cleanup.
      for (const key of ["url", "link", "text", "title"]) params.delete(key);
      const qs = params.toString();
      const nextPath = shareLanding ? "/" : path;
      window.history.replaceState({}, "", `${nextPath}${qs ? `?${qs}` : ""}${window.location.hash}`);
    }
  }, []);

  function pushToast(message: string, kind: ToastKind = "info") {
    if (kind === "success") toast.success(message);
    else if (kind === "error") toast.error(message);
    else toast(message);
  }

  function askConfirm(state: ConfirmState) {
    setConfirm(state);
  }

  const [apiId, setApiId] = useState("");
  const [apiHash, setApiHash] = useState("");
  const [phone, setPhone] = useState("");
  const [code, setCode] = useState("");
  const [password, setPassword] = useState("");
  const [phoneCodeHash, setPhoneCodeHash] = useState("");
  const [need2fa, setNeed2fa] = useState(false);

  const title = useMemo(() => trail[trail.length - 1]?.name ?? "My Drive", [trail]);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      const params = new URLSearchParams(window.location.search);
      const fromUrl = params.get("access")?.trim() || null;
      if (fromUrl) {
        params.delete("access");
        const qs = params.toString();
        window.history.replaceState(
          {},
          "",
          `${window.location.pathname}${qs ? `?${qs}` : ""}${window.location.hash}`,
        );
      }

      try {
        const s = await setupStatus();
        if (cancelled) return;
        const required = s.access_key_required !== false;
        setPasskeyAvailable(Boolean(s.passkey_available));
        if (!required) {
          setAccessReady(true);
          setAccessChecked(true);
          return;
        }
        // The gate credential lives in the HttpOnly gate cookie. Present a
        // key only when one was just supplied via ?access= or is found in
        // legacy localStorage (one-time migration: the server copies it
        // into the cookie, then the local copy is removed); otherwise the
        // probe validates whatever cookie is already there.
        const legacy = fromUrl ?? getAccessKey();
        try {
          const r = await validateAccessKey(legacy ?? "");
          if (cancelled) return;
          if (legacy) clearAccessKey();
          if (r.totp_required) {
            // Access key passed (or gate cookie valid), TOTP still required.
            setTotpStage(true);
          } else {
            setAccessReady(true);
          }
          setAccessChecked(true);
        } catch (e) {
          if (cancelled) return;
          setAccessChecked(true);
          if (isAccessKeyError((e as Error).message)) clearAccessKey();
        }
      } catch (e) {
        if (!cancelled) {
          setAccessChecked(true);
          setError((e as Error).message);
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  useEffect(() => {
    if (!accessReady) return;
    let cancelled = false;
    setSessionChecked(false);
    (async () => {
      try {
        const s = await setupStatus();
        if (cancelled) return;
        setConfigured(s.configured);
        if (!s.configured) return;

        // Refresh path: a valid session cookie is simply revalidated —
        // no new token is minted and no #LOGIN alert fires. Only when
        // there is no (valid) cookie but the Telegram session is still
        // authorized do we silently resume, which sets a fresh cookie.
        try {
          const u = await me(SESSION_MARKER);
          if (cancelled) return;
          setTotpStage(false);
          setToken(SESSION_MARKER);
          setUser(u);
          return;
        } catch {
          /* no/expired cookie — fall through to resume */
        }

        // No pre-auth "authorized" hint anymore: just try the silent
        // resume (401 = no Telegram session → login screen below).
        try {
          const r = await resumeSession();
          if (cancelled) return;
          setTotpStage(false);
          setToken(SESSION_MARKER);
          setUser(r.user);
        } catch (e) {
          if (isAccessKeyError((e as Error).message)) throw e;
          if ((e as Error).message.toLowerCase().includes("authenticator code required")) {
            // Gate passed, but TOTP is still needed for a session.
            if (!cancelled) {
              setTotpStage(true);
              setAccessReady(false);
            }
          }
          /* otherwise not signed in — LoginScreen renders */
        }
      } catch (e) {
        if (!cancelled) {
          const msg = (e as Error).message;
          if (msg.toLowerCase().includes("access key")) {
            clearAccessKey();
            setAccessReady(false);
            setError(msg);
            return;
          }
          setConfigured(false);
          setError(msg);
        }
      } finally {
        if (!cancelled) setSessionChecked(true);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [accessReady]);

  useEffect(() => {
    if (!token) return;
    let cancelled = false;
    setBusy(true);
    setError("");
    listFiles(token, parentId)
      .then((r) => { if (!cancelled) setItems(r.items ?? []); })
      .catch((e: Error) => { if (!cancelled) setError(e.message); })
      .finally(() => { if (!cancelled) setBusy(false); });
    return () => { cancelled = true; };
  }, [token, parentId, filesVersion]);

  async function refreshTrash() {
    if (!token) return;
    try {
      const r = await listTrash(token);
      setTrashItems(r.items ?? []);
    } catch {
      setTrashItems([]);
    }
  }

  useEffect(() => {
    if (!token) return;
    void refreshTrash();
  }, [token]);

  async function onUnlockAccess() {
    setError("");
    setBusy(true);
    try {
      // Server copies the validated secret into the HttpOnly gate cookie.
      const r = await validateAccessKey(accessDraft);
      clearAccessKey();
      setAccessDraft("");
      if (r.totp_required) {
        // Second factor next — do not enter the app or call /auth/resume yet.
        setTotpStage(true);
      } else {
        setTotpStage(false);
        setAccessReady(true);
      }
    } catch (e) {
      clearAccessKey();
      setTotpStage(false);
      setAccessReady(false);
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function onUnlockWithPasskey() {
    setError("");
    setBusy(true);
    try {
      const r = await loginWithPasskey();
      setTotpStage(false);
      setToken(SESSION_MARKER);
      setUser(r.user);
      setAccessReady(true);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function onUnlockWithTOTP(code: string) {
    setError("");
    setBusy(true);
    try {
      const r = await unlockWithTOTP(code);
      setTotpStage(false);
      setToken(SESSION_MARKER);
      setUser(r.user);
      setAccessReady(true);
    } catch (e) {
      const msg = (e as Error).message;
      // Access key / gate cookie rejected or expired: restart at access key.
      if (isAccessKeyError(msg)) setTotpStage(false);
      setError(msg);
    } finally {
      setBusy(false);
    }
  }

  function bounceToAccessScreen(msg: string) {
    clearAccessKey();
    setAccessReady(false);
    setError(msg);
  }

  function isAccessKeyError(msg: string) {
    return msg.toLowerCase().includes("access key");
  }

  async function onSaveApi() {
    setError("");
    setBusy(true);
    try {
      const id = Number(apiId.trim());
      if (!Number.isFinite(id) || id <= 0) throw new Error("API ID must be a number");
      await setupTelegram(id, apiHash.trim());
      setConfigured(true);
    } catch (e) {
      const msg = (e as Error).message;
      if (isAccessKeyError(msg)) {
        bounceToAccessScreen(msg);
        return;
      }
      setError(msg);
    } finally {
      setBusy(false);
    }
  }

  async function onSendCode() {
    setError("");
    setBusy(true);
    try {
      const r = await sendCode(phone);
      setPhoneCodeHash(r.phone_code_hash);
    } catch (e) {
      const msg = (e as Error).message;
      if (isAccessKeyError(msg)) {
        bounceToAccessScreen(msg);
        return;
      }
      setError(msg);
    } finally {
      setBusy(false);
    }
  }

  async function onSignIn() {
    setError("");
    setBusy(true);
    try {
      const r = await signIn({
        phone,
        code,
        phone_code_hash: phoneCodeHash,
        password: need2fa ? password : undefined,
      });
      setToken(SESSION_MARKER);
      setUser(r.user);
    } catch (e) {
      const msg = (e as Error).message;
      if (isAccessKeyError(msg)) {
        bounceToAccessScreen(msg);
        return;
      }
      if (msg.includes("two-factor") || msg.includes("two_fa")) setNeed2fa(true);
      setError(msg);
    } finally {
      setBusy(false);
    }
  }

  async function onLogout() {
    if (!token) return;
    try {
      await logout(token);
    } catch {
      /* ignore */
    }
    setToken(null);
    setUser(null);
  }

  function openFolder(n: Node) {
    setParentId(n.id);
    setTrail((t) => [...t, { id: n.id, name: n.name }]);
  }

  function navigate(crumbs: { id: string; name: string }[]) {
    if (!crumbs.length) return;
    setTrail(crumbs);
    setParentId(crumbs[crumbs.length - 1].id);
  }

  function goCrumb(index: number) {
    const next = trail.slice(0, index + 1);
    setTrail(next);
    setParentId(next[next.length - 1].id);
  }

  async function onMkdir() {
    if (!token) return;
    setMkdirOpen(true);
  }

  async function doMkdir(name: string) {
    if (!token) return;
    setMkdirOpen(false);
    setBusy(true);
    try {
      await mkdir(token, parentId, name.trim());
      const r = await listFiles(token, parentId);
      setItems(r.items ?? []);
      pushToast(`Created “${name.trim()}”`, "success");
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function onFetchURL(
    input: {
      urls: string[];
      mode: "video" | "audio";
      maxHeight: number | null;
    },
    onProgress?: (p: { progress: number; message: string }) => void,
  ) {
    if (!token) return;
    setError("");
    const list = input.urls;
    let saved = 0;
    for (let i = 0; i < list.length; i++) {
      const url = list[i];
      const base = list.length > 1 ? (i / list.length) * 100 : 0;
      const span = list.length > 1 ? 100 / list.length : 100;
      onProgress?.({
        progress: base,
        message: list.length > 1 ? `Link ${i + 1}/${list.length}…` : "Starting…",
      });
      const started = await fetchFromURL(token, parentId, {
        url,
        mode: input.mode,
        max_height: input.maxHeight,
      });
      for (;;) {
        await new Promise((r) => setTimeout(r, 400));
        const st = await fetchJobStatus(token, started.job_id);
        const local = st.progress ?? 0;
        onProgress?.({
          progress: Math.min(99, base + (local / 100) * span),
          message:
            list.length > 1
              ? `Link ${i + 1}/${list.length}: ${st.message || ""}`
              : st.message || "",
        });
        if (st.status === "done") {
          saved += st.count || st.nodes?.length || (st.node ? 1 : 0);
          break;
        }
        if (st.status === "error") {
          throw new Error(
            list.length > 1
              ? `Link ${i + 1}/${list.length}: ${st.message || "Fetch failed"}`
              : st.message || "Fetch failed",
          );
        }
      }
    }
    const r = await listFiles(token, parentId);
    setItems(r.items ?? []);
    onProgress?.({ progress: 100, message: "Done" });
    if (list.length > 1) pushToast(`Fetched ${list.length} links (${saved} files)`, "success");
    else if (saved > 1) pushToast(`Saved ${saved} files to Drive`, "success");
    else pushToast("Saved to Drive", "success");
  }

  async function onImportURL(urls: string[]) {
    if (!token) return;
    setError("");
    setBusy(true);
    try {
      let lastName = "";
      for (const url of urls) {
        const file = await importFileURL(token, parentId, url);
        lastName = file.name;
        if (file.duplicate) {
          pushToast(`${file.name} already in Drive`, "info");
        }
      }
      const r = await listFiles(token, parentId);
      setItems(r.items ?? []);
      if (urls.length > 1) pushToast(`Imported ${urls.length} files`, "success");
      else if (lastName) pushToast(`Imported ${lastName}`, "success");
    } catch (e) {
      setError((e as Error).message);
      throw e;
    } finally {
      setBusy(false);
    }
  }

  const patchUpload = useCallback((id: string, patch: Partial<UploadTask>) => {
    setUploads((prev) => prev.map((j) => (j.id === id ? { ...j, ...patch } : j)));
  }, []);

  const clearUploads = useCallback(
    () => setUploads((prev) => prev.filter((j) => j.status !== "done" && j.status !== "error")),
    [],
  );
  const dismissUpload = useCallback(
    (id: string) => setUploads((prev) => prev.filter(
      (j) => j.id !== id || (j.status !== "done" && j.status !== "error"),
    )),
    [],
  );

  function retryUpload(id: string) {
    if (!token) return;
    setUploads((prev) => prev.map((job) =>
      job.id === id && job.status === "error" && job.file
        ? { ...job, token, status: "queued", progress: 0, bytesPerSecond: undefined, error: undefined }
        : job,
    ));
  }

  function onUpload(files: FileList | File[]) {
    if (!token) return;
    const list = Array.from(files);
    if (!list.length) return;

    const jobs: UploadTask[] = list.map((file) => ({
      id: `${Date.now()}-${file.name}-${Math.random().toString(36).slice(2, 8)}`,
      name: file.name,
      size: file.size,
      progress: 0,
      status: "queued",
      file,
      parentId,
      token,
    }));
    setUploads((prev) => [...prev.filter((j) => j.status !== "done"), ...jobs]);
    setError("");
  }

  useEffect(() => {
    for (const job of uploads) {
      if (runningUploads.current.size >= 3) break;
      const file = job.file;
      if (job.status !== "queued" || !file || runningUploads.current.has(job.id)) continue;
      runningUploads.current.add(job.id);
      patchUpload(job.id, { status: "uploading", progress: 0 });
      void (async () => {
        try {
          const node = await uploadFile(
            job.token,
            job.parentId,
            file,
            (progress, bytesPerSecond) => patchUpload(job.id, { progress, bytesPerSecond, status: "uploading" }),
            () => patchUpload(job.id, { progress: 100, bytesPerSecond: undefined, status: "processing" }),
          );
          patchUpload(job.id, { status: "done", progress: 100, file: undefined });
          setFilesVersion((version) => version + 1);
          if (node.duplicate) pushToast(`${file.name} already in Drive`, "info");
          else pushToast(`Uploaded ${file.name}`, "success");
        } catch (e) {
          patchUpload(job.id, { status: "error", error: (e as Error).message });
          pushToast((e as Error).message, "error");
        } finally {
          runningUploads.current.delete(job.id);
        }
      })();
    }
  }, [uploads, patchUpload]);

  // shortcut: queue lives in this tab; resumable uploads need server support.
  const hasPendingUploads = uploads.some((job) => !!job.file);
  useEffect(() => {
    if (!hasPendingUploads) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [hasPendingUploads]);

  async function onRename(id: string, currentName: string) {
    if (!token) return;
    setRenameTarget({ id, name: currentName });
  }

  async function doRename(name: string) {
    if (!token || !renameTarget) return;
    const { id, name: currentName } = renameTarget;
    if (!name || name === currentName) {
      setRenameTarget(null);
      return;
    }
    setRenameTarget(null);
    setBusy(true);
    try {
      await renameNode(token, id, name);
      const r = await listFiles(token, parentId);
      setItems(r.items ?? []);
      setTrail((t) => t.map((c) => (c.id === id ? { ...c, name } : c)));
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function onMoveMany(ids: string[], destParentId: string) {
    if (!token || !ids.length) return;
    setBusy(true);
    setError("");
    try {
      await moveNodes(token, ids, destParentId);
      const r = await listFiles(token, parentId);
      setItems(r.items ?? []);
      pushToast(`Moved ${ids.length} item${ids.length === 1 ? "" : "s"}`, "success");
    } catch (e) {
      setError((e as Error).message);
      pushToast((e as Error).message, "error");
      throw e;
    } finally {
      setBusy(false);
    }
  }

  function onDelete(id: string) {
    if (!token) return;
    askConfirm({
      title: "Move to trash?",
      message: "This item will stay in Trash until you delete it permanently.",
      confirmLabel: "Move to trash",
      danger: true,
      onConfirm: () => void doDelete(id),
    });
  }

  async function doDelete(id: string) {
    if (!token) return;
    setConfirm(null);
    setBusy(true);
    try {
      await deleteNode(token, id);
      const r = await listFiles(token, parentId);
      setItems(r.items ?? []);
      await refreshTrash();
      pushToast("Moved to trash", "success");
    } catch (e) {
      setError((e as Error).message);
      pushToast((e as Error).message, "error");
    } finally {
      setBusy(false);
    }
  }

  function onDeleteMany(ids: string[]) {
    if (!token || !ids.length) return;
    askConfirm({
      title: `Move ${ids.length} item${ids.length === 1 ? "" : "s"} to trash?`,
      message: "These items will stay in Trash until you delete them permanently.",
      confirmLabel: "Move to trash",
      danger: true,
      onConfirm: () => void doDeleteMany(ids),
    });
  }

  async function doDeleteMany(ids: string[]) {
    if (!token) return;
    setConfirm(null);
    setBusy(true);
    setError("");
    try {
      for (const id of ids) {
        await deleteNode(token, id);
      }
      const r = await listFiles(token, parentId);
      setItems(r.items ?? []);
      await refreshTrash();
      pushToast(`Moved ${ids.length} item${ids.length === 1 ? "" : "s"} to trash`, "success");
    } catch (e) {
      setError((e as Error).message);
      pushToast((e as Error).message, "error");
    } finally {
      setBusy(false);
    }
  }

  function onPurge(id: string) {
    if (!token) return;
    askConfirm({
      title: "Delete forever?",
      message: "This cannot be undone.",
      confirmLabel: "Delete forever",
      danger: true,
      onConfirm: () => void doPurge(id),
    });
  }

  async function doPurge(id: string) {
    if (!token) return;
    setConfirm(null);
    setBusy(true);
    try {
      await purgeNode(token, id);
      await refreshTrash();
      pushToast("Deleted permanently", "info");
    } catch (e) {
      setError((e as Error).message);
      pushToast((e as Error).message, "error");
    } finally {
      setBusy(false);
    }
  }

  function onEmptyTrash() {
    if (!token) return;
    askConfirm({
      title: "Empty trash?",
      message: "All items will be deleted forever.",
      confirmLabel: "Empty trash",
      danger: true,
      onConfirm: () => void doEmptyTrash(),
    });
  }

  async function doEmptyTrash() {
    if (!token) return;
    setConfirm(null);
    setBusy(true);
    try {
      await emptyTrash(token);
      await refreshTrash();
      pushToast("Trash emptied", "info");
    } catch (e) {
      setError((e as Error).message);
      pushToast((e as Error).message, "error");
    } finally {
      setBusy(false);
    }
  }

  async function openShare(id: string, name: string) {
    if (!token) return;
    setShareTarget({ id, name });
    setShareBusy(true);
    try {
      const r = await listShares(token, id);
      setShares(r.items ?? []);
    } catch (e) {
      setError((e as Error).message);
      setShares([]);
    } finally {
      setShareBusy(false);
    }
  }

  async function onCreateShare(): Promise<ShareInfo | null> {
    if (!token || !shareTarget) return null;
    setShareBusy(true);
    try {
      const created = await createShare(token, shareTarget.id);
      const r = await listShares(token, shareTarget.id);
      setShares(r.items ?? []);
      return created;
    } catch (e) {
      setError((e as Error).message);
      pushToast((e as Error).message, "error");
      return null;
    } finally {
      setShareBusy(false);
    }
  }

  function onSectionChange(next: "drive" | "trash" | "settings" | "buckets" | "dashboard") {
    setSection(next);
    if (next === "trash") void refreshTrash();
  }

  async function onRevokeShare(shareId: string) {
    if (!token || !shareTarget) return;
    setShareBusy(true);
    try {
      await revokeShare(token, shareId);
      const r = await listShares(token, shareTarget.id);
      setShares(r.items ?? []);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setShareBusy(false);
    }
  }

  function openSendTelegram(id: string, name: string) {
    setSendError("");
    setSendTarget({ id, name });
  }

  async function onSendTelegram(contact: { id: number; display_name: string }) {
    if (!token || !sendTarget) return;
    setSendBusy(true);
    setSendError("");
    try {
      await sendToTelegram(token, sendTarget.id, contact.id);
      setSendTarget(null);
      pushToast(`Sent "${sendTarget.name}" to ${contact.display_name}`, "success");
    } catch (e) {
      const message = (e as Error).message;
      setSendError(message);
      pushToast(message, "error");
    } finally {
      setSendBusy(false);
    }
  }

  function onDownload(id: string) {
    if (!token) return;
    fetch(downloadUrl(id))
      .then(async (res) => {
        if (!res.ok) throw new Error("Download failed");
        const blob = await res.blob();
        const a = document.createElement("a");
        a.href = URL.createObjectURL(blob);
        a.download = items.find((i) => i.id === id)?.name ?? "download";
        a.click();
        URL.revokeObjectURL(a.href);
      })
      .catch((e: Error) => setError(e.message));
  }

  if (!accessChecked) return <BootScreen />;

  if (!accessReady) {
    return (
      <AccessKeyScreen
        value={accessDraft}
        busy={busy}
        error={error}
        totpStep={totpStage}
        onChange={setAccessDraft}
        onSubmit={onUnlockAccess}
        showPasskey={passkeyAvailable && passkeySupported()}
        onPasskey={onUnlockWithPasskey}
        onTotp={onUnlockWithTOTP}
      />
    );
  }

  if (configured === null || !sessionChecked) return <BootScreen />;

  if (!configured) {
    return (
      <SetupScreen
        apiId={apiId}
        apiHash={apiHash}
        busy={busy}
        error={error}
        onApiId={setApiId}
        onApiHash={setApiHash}
        onSave={onSaveApi}
      />
    );
  }

  if (!token) {
    return (
      <LoginScreen
        phone={phone}
        code={code}
        password={password}
        phoneCodeHash={phoneCodeHash}
        need2fa={need2fa}
        busy={busy}
        error={error}
        onPhone={setPhone}
        onCode={setCode}
        onPassword={setPassword}
        onSendCode={onSendCode}
        onSignIn={onSignIn}
        onChangeNumber={() => {
          setPhoneCodeHash("");
          setCode("");
          setPassword("");
          setNeed2fa(false);
          setError("");
        }}
      />
    );
  }

  return (
    <>
      <DriveShell
        token={token}
        user={user}
        section={section}
        title={title}
        trail={trail}
        items={items}
        trashItems={trashItems}
        busy={busy}
        error={error}
        onSectionChange={onSectionChange}
        onCrumb={goCrumb}
        onOpenFolder={openFolder}
        onNavigate={navigate}
        onMkdir={onMkdir}
        onFetchURL={onFetchURL}
        onImportURL={onImportURL}
        onUpload={onUpload}
        onDownload={onDownload}
        onRename={onRename}
        onMoveMany={onMoveMany}
        onDelete={onDelete}
        onDeleteMany={onDeleteMany}
        onPurge={onPurge}
        onEmptyTrash={onEmptyTrash}
        onShare={openShare}
        onSendTelegram={openSendTelegram}
        onRefresh={async () => {
          if (!token) return;
          try {
            const r = await listFiles(token, parentId);
            setItems(r.items ?? []);
          } catch (e) {
            setError((e as Error).message);
          }
        }}
        onDatabaseImported={() => setFilesVersion((v) => v + 1)}
        onLogout={onLogout}
        onClearError={() => setError("")}
        sharedFetchUrl={sharedFetchUrl}
        onSharedFetchConsumed={() => setSharedFetchUrl(null)}
      />
      {sendTarget && (
        <SendTelegramModal
          token={token}
          fileName={sendTarget.name}
          busy={sendBusy}
          error={sendError}
          onClose={() => {
            setSendTarget(null);
            setSendError("");
          }}
          onSend={onSendTelegram}
        />
      )}
      {shareTarget && (
        <ShareModal
          fileName={shareTarget.name}
          busy={shareBusy}
          shares={shares}
          onClose={() => {
            setShareTarget(null);
            setShares([]);
          }}
          onCreate={onCreateShare}
          onRevoke={onRevokeShare}
        />
      )}
      {confirm && (
        <ConfirmDialog
          title={confirm.title}
          message={confirm.message}
          confirmLabel={confirm.confirmLabel}
          danger={confirm.danger}
          busy={busy}
          onCancel={() => setConfirm(null)}
          onConfirm={confirm.onConfirm}
        />
      )}
      <PromptDialog
        open={mkdirOpen}
        title="New folder"
        description="Give your new folder a name."
        label="Folder name"
        placeholder="e.g. Vacation photos"
        confirmLabel="Create folder"
        busy={busy}
        onClose={() => setMkdirOpen(false)}
        onConfirm={(name) => void doMkdir(name)}
      />
      <PromptDialog
        open={renameTarget !== null}
        title="Rename"
        description={renameTarget ? `Rename “${renameTarget.name}”.` : undefined}
        label="Name"
        placeholder="New name"
        initialValue={renameTarget?.name ?? ""}
        confirmLabel="Rename"
        busy={busy}
        onClose={() => setRenameTarget(null)}
        onConfirm={(name) => void doRename(name)}
      />
      <Toaster />
      <UploadPanel jobs={uploads} onClose={clearUploads} onDismiss={dismissUpload} onRetry={retryUpload} />
    </>
  );
}
