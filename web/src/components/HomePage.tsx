import { useEffect, useRef, useState } from "react";
import {
  ArrowRight,
  CloudDownload,
  ChevronLeft,
  ChevronRight,
  FolderPlus,
  Gauge,
  History,
  Loader2,
  Play,
  RefreshCw,
  StickyNote,
  Upload,
} from "lucide-react";
import { fetchStorageStats, listFiles, runTrashRetention, type Node, type StorageStats, type User } from "../api";
import { formatBytes, isPreviewable } from "../lib/files";
import { cn } from "@/lib/utils";
import { ConfirmDialog } from "./ConfirmDialog";
import { FileThumb } from "./FileThumb";
import { FolderCover } from "./FolderCover";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "./ui/card";
import { Progress } from "./ui/progress";
import { Skeleton } from "./ui/skeleton";

type Props = {
  token: string;
  user: User | null;
  onOpenFolder: (n: Node) => void;
  onOpenDrive: () => void;
  onPreview: (n: Node) => void;
  onUpload: (files: FileList | File[]) => void;
  onMkdir: () => void;
  onFetch: () => void;
  onNote: () => void;
};

function greeting(): string {
  const h = new Date().getHours();
  if (h < 12) return "Good morning";
  if (h < 18) return "Good afternoon";
  return "Good evening";
}

function formatWhen(value: string): string {
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? "—" : d.toLocaleString();
}

export function HomePage(props: Props) {
  const { token, user, onOpenFolder, onOpenDrive, onPreview, onUpload, onMkdir, onFetch, onNote } = props;
  const [stats, setStats] = useState<StorageStats | null>(null);
  const [items, setItems] = useState<Node[]>([]);
  const [loading, setLoading] = useState(true);
  const [retentionBusy, setRetentionBusy] = useState(false);
  const [retentionError, setRetentionError] = useState("");
  const [retentionConfirm, setRetentionConfirm] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const recentRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const [s, f] = await Promise.all([
          fetchStorageStats(token, 14),
          listFiles(token, "root"),
        ]);
        if (cancelled) return;
        setStats(s);
        setItems(f.items ?? []);
      } catch {
        if (!cancelled) { setStats(null); setItems([]); }
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => { cancelled = true; };
  }, [token]);

  async function handleRetentionRun() {
    setRetentionBusy(true);
    setRetentionError("");
    try {
      await runTrashRetention(token);
      setStats(await fetchStorageStats(token, 14));
    } catch (e) {
      setRetentionError((e as Error).message);
    } finally {
      setRetentionBusy(false);
    }
  }

  const name = user?.first_name || user?.username || "there";
  const folders = items.filter((n) => n.type === "folder");
  const recentMedia = items.filter((n) => n.type === "file" && isPreviewable(n.name, n.mime_type, false)).slice(0, 8);
  const s = stats;
  const dailyMax = Math.max(1, ...(s?.daily ?? []).map((d) => d.bytes));
  const kindTotal = (s?.by_kind ?? []).reduce((sum, k) => sum + k.bytes, 0);

  if (loading) {
    return (
      <div className="space-y-4" aria-busy="true">
        <Skeleton className="h-12 w-72" />
        <div className="grid gap-4 lg:grid-cols-12">
          <Skeleton className="h-44 lg:col-span-7" />
          <Skeleton className="h-44 lg:col-span-5" />
          <Skeleton className="h-52 lg:col-span-12" />
          <Skeleton className="h-40 lg:col-span-12" />
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <header>
        <h1 className="font-display text-[34px] font-extrabold leading-none tracking-tight sm:text-[42px]">
          {greeting()}, {name}
        </h1>
        <p className="mt-2 text-[15px] text-muted-foreground">
          {s
            ? `${formatBytes(s.total_bytes)} stored across ${s.total_files.toLocaleString()} files — pick up where you left off.`
            : "Your cloud home, at a glance."}
        </p>
      </header>

      <div className="grid gap-4 lg:grid-cols-12">
        {/* Storage hero */}
        <Card className="min-w-0 self-start lg:col-span-7">
          <CardHeader className="pb-2">
            <div className="flex items-center justify-between">
              <CardTitle className="font-mono text-[11px] font-medium uppercase tracking-[0.16em] text-muted-foreground">
                Storage
              </CardTitle>
              <span className="grid h-9 w-9 place-items-center rounded-xl bg-primary/10 text-primary">
                <Gauge className="h-4.5 w-4.5" />
              </span>
            </div>
          </CardHeader>
          <CardContent>
            <div className="font-display text-[40px] font-extrabold leading-none tabular-nums">
              {s ? formatBytes(s.total_bytes) : "—"}
            </div>
            <div className="mt-4 flex flex-wrap gap-1.5">
              {s && (
                <>
                  <Badge variant="secondary">{s.total_files.toLocaleString()} files</Badge>
                  <Badge variant="secondary">{s.total_folders.toLocaleString()} folders</Badge>
                  <Badge variant="secondary">{(s.by_channel?.length ?? 0).toLocaleString()} Telegram channels</Badge>
                  <Badge variant="outline">{formatBytes(s.trash_bytes)} in trash</Badge>
                </>
              )}
            </div>
            {s && kindTotal > 0 && (
              <div className="mt-5 space-y-2.5">
                {s.by_kind?.slice(0, 4).map((k) => (
                  <div key={k.kind} className="flex items-center gap-3 text-sm">
                    <span className="w-16 shrink-0 capitalize text-muted-foreground">{k.kind}</span>
                    <Progress
                      value={(k.bytes / kindTotal) * 100}
                      className="flex-1"
                      indicatorClassName={cn(
                        k.kind === "video" && "bg-chart-1",
                        k.kind === "image" && "bg-chart-2",
                        k.kind === "audio" && "bg-chart-3",
                        k.kind === "other" && "bg-chart-4",
                      )}
                    />
                    <span className="w-20 shrink-0 text-right tabular-nums text-muted-foreground">{formatBytes(k.bytes)}</span>
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        </Card>

        {/* Quick actions */}
        <Card className="min-w-0 self-start lg:col-span-5">
          <CardHeader className="pb-2">
            <CardTitle className="font-mono text-[11px] font-medium uppercase tracking-[0.16em] text-muted-foreground">
              Quick actions
            </CardTitle>
          </CardHeader>
          <CardContent className="grid grid-cols-2 gap-2.5">
            <button
              type="button"
              onClick={() => fileInput.current?.click()}
              className="group grid gap-2 rounded-2xl bg-primary p-4 text-left text-primary-foreground shadow-sm transition-transform hover:-translate-y-0.5"
            >
              <Upload className="h-5 w-5" />
              <span>
                <span className="block font-display text-[15px] font-bold">Upload</span>
                <span className="block text-xs opacity-80">Files from this device</span>
              </span>
            </button>
            <button
              type="button"
              onClick={onMkdir}
              className="grid cursor-pointer gap-2 rounded-2xl bg-muted/60 p-4 text-left ring-1 ring-foreground/5 transition-all hover:-translate-y-0.5 hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-[0.98]"
            >
              <FolderPlus className="h-5 w-5 text-amber-600" />
              <span>
                <span className="block font-display text-[15px] font-bold">New folder</span>
                <span className="block text-xs text-muted-foreground">Organise your cloud</span>
              </span>
            </button>
            <button
              type="button"
              onClick={onFetch}
              className="grid cursor-pointer gap-2 rounded-2xl bg-muted/60 p-4 text-left ring-1 ring-foreground/5 transition-all hover:-translate-y-0.5 hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-[0.98]"
            >
              <CloudDownload className="h-5 w-5 text-primary" />
              <span>
                <span className="block font-display text-[15px] font-bold">Fetch link</span>
                <span className="block text-xs text-muted-foreground">Save from the web</span>
              </span>
            </button>
            <button
              type="button"
              onClick={onNote}
              className="grid cursor-pointer gap-2 rounded-2xl bg-muted/60 p-4 text-left ring-1 ring-foreground/5 transition-all hover:-translate-y-0.5 hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-[0.98]"
            >
              <StickyNote className="h-5 w-5 text-teal-600" />
              <span>
                <span className="block font-display text-[15px] font-bold">Quick note</span>
                <span className="block text-xs text-muted-foreground">Jot it down</span>
              </span>
            </button>
            <input
              ref={fileInput}
              type="file"
              multiple
              hidden
              onChange={(e) => {
                if (e.target.files?.length) onUpload(e.target.files);
                e.target.value = "";
              }}
            />
          </CardContent>
        </Card>

        {/* Recent media */}
        <section className="min-w-0 self-start lg:col-span-12">
          <div className="mb-3 flex items-end justify-between gap-3">
            <div>
              <h2 className="font-display text-lg font-bold">Recent media</h2>
              <p className="mt-0.5 text-sm text-muted-foreground">Photos and videos from your drive root</p>
            </div>
            <Button variant="ghost" size="sm" onClick={onOpenDrive}>
              Open drive <ArrowRight className="h-4 w-4" />
            </Button>
          </div>
            {recentMedia.length === 0 ? (
              <p className="py-6 text-center text-sm text-muted-foreground">
                No photos or videos at the root yet — upload something and it will appear here.
              </p>
            ) : (
              <div className="relative">
              {recentMedia.length > 3 && (
                <>
                  <button
                    type="button"
                    aria-label="Scroll recent media left"
                    onClick={() => recentRef.current?.scrollBy({ left: -480, behavior: "smooth" })}
                    className="absolute -left-1 top-[38%] z-10 hidden h-9 w-9 -translate-y-1/2 place-items-center rounded-full border bg-card/90 shadow-md backdrop-blur transition-transform hover:scale-105 md:grid"
                  >
                    <ChevronLeft className="h-4.5 w-4.5" />
                  </button>
                  <button
                    type="button"
                    aria-label="Scroll recent media right"
                    onClick={() => recentRef.current?.scrollBy({ left: 480, behavior: "smooth" })}
                    className="absolute -right-1 top-[38%] z-10 hidden h-9 w-9 -translate-y-1/2 place-items-center rounded-full border bg-card/90 shadow-md backdrop-blur transition-transform hover:scale-105 md:grid"
                  >
                    <ChevronRight className="h-4.5 w-4.5" />
                  </button>
                </>
              )}
              <div ref={recentRef} className="flex min-w-0 max-w-full snap-x gap-3 overflow-x-auto pb-1">
                {recentMedia.map((n) => (
                  <button
                    key={n.id}
                    type="button"
                    onClick={() => onPreview(n)}
                    className="group w-56 shrink-0 snap-start overflow-hidden rounded-2xl border bg-card text-left transition-all hover:-translate-y-0.5 hover:shadow-md"
                  >
                    <span className="relative block">
                      <FileThumb token={token} id={n.id} name={n.name} mime={n.mime_type} isFolder={false} />
                      {n.mime_type.startsWith("video") && (
                        <span className="absolute bottom-2 left-2 grid h-7 w-7 place-items-center rounded-full bg-black/60 text-white backdrop-blur">
                          <Play className="h-3 w-3 fill-current" />
                        </span>
                      )}
                    </span>
                    <span className="block truncate px-3 py-2.5 text-sm font-medium">{n.name}</span>
                  </button>
                ))}
              </div>
              </div>
            )}
        </section>

        {/* Folders */}
        <section className="min-w-0 self-start lg:col-span-12">
          <div className="mb-3 flex items-end justify-between gap-3">
            <div>
              <h2 className="font-display text-lg font-bold">Folders</h2>
              <p className="mt-0.5 text-sm text-muted-foreground">Your spaces in the cloud</p>
            </div>
            <Button variant="ghost" size="sm" onClick={onOpenDrive}>
              All files <ArrowRight className="h-4 w-4" />
            </Button>
          </div>
            {folders.length === 0 ? (
              <p className="py-6 text-center text-sm text-muted-foreground">No folders yet — create your first one above.</p>
            ) : (
              <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
                {folders.slice(0, 8).map((n) => (
                  <button
                    key={n.id}
                    type="button"
                    onClick={() => onOpenFolder(n)}
                    className="group overflow-hidden rounded-2xl border bg-card text-left transition-all hover:-translate-y-0.5 hover:shadow-md"
                  >
                    <span className="block">
                      <FolderCover token={token} folderId={n.id} folderName={n.name} />
                    </span>
                    <span className="flex items-center gap-2 px-3.5 py-3">
                      <span className="min-w-0 flex-1">
                        <span className="block truncate font-display text-[15px] font-bold">{n.name}</span>
                        <span className="block font-mono text-[10px] uppercase tracking-[0.16em] text-muted-foreground">Folder</span>
                      </span>
                      <ArrowRight className="h-4 w-4 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5" />
                    </span>
                  </button>
                ))}
              </div>
            )}
        </section>

        {/* Activity */}
        <Card className="min-w-0 self-start lg:col-span-7">
          <CardHeader className="pb-2">
            <CardTitle className="font-display text-lg font-bold">Upload activity</CardTitle>
            <CardDescription>Last 14 days · by upload date</CardDescription>
          </CardHeader>
          <CardContent>
            {!s?.daily?.length ? (
              <p className="py-8 text-center text-sm text-muted-foreground">No uploads in this window.</p>
            ) : (
              <>
              <div
                role="img"
                aria-label={`Uploads in the last 14 days totaled ${formatBytes(s.daily.reduce((sum, d) => sum + d.bytes, 0))} across ${s.daily.reduce((sum, d) => sum + d.count, 0)} files. Peak day ${s.daily.reduce((a, b) => (b.bytes > a.bytes ? b : a)).day}.`}
                className="flex h-28 items-end gap-1"
              >
                {s.daily.map((d) => (
                  <div
                    key={d.day}
                    className="group relative flex h-full flex-1 flex-col justify-end"
                    title={`${d.day}: ${formatBytes(d.bytes)} · ${d.count} files`}
                  >
                    <div
                      aria-hidden
                      className="w-full rounded-t-md bg-primary/70 transition-colors group-hover:bg-primary"
                      style={{ height: `${Math.max(3, (d.bytes / dailyMax) * 100)}%` }}
                    />
                  </div>
                ))}
              </div>
              <div className="mt-2.5 flex items-center justify-between text-xs text-muted-foreground">
                <span>{s.daily[0].day.slice(5)}</span>
                <span className="tabular-nums">
                  {formatBytes(s.daily.reduce((sum, d) => sum + d.bytes, 0))} · {s.daily.reduce((sum, d) => sum + d.count, 0)} files
                </span>
                <span>{s.daily[s.daily.length - 1].day.slice(5)}</span>
              </div>
              </>
            )}
          </CardContent>
        </Card>

        {/* Trash retention */}
        <Card className="min-w-0 self-start lg:col-span-5">
          <CardHeader className="pb-2">
            <CardTitle className="flex items-center gap-2 font-display text-lg font-bold">
              <History className="h-4.5 w-4.5 text-muted-foreground" /> Trash retention
            </CardTitle>
            <CardDescription>
              Expired trash leaves the index after a restorable snapshot goes to Telegram. Files stay put.
            </CardDescription>
          </CardHeader>
          <CardContent>
            {retentionError && (
              <p className="mb-3 rounded-xl border border-destructive/30 bg-destructive/5 p-3 text-xs text-destructive">{retentionError}</p>
            )}
            {s?.trash_retention ? (
              <div className="space-y-2 text-sm">
                <p>
                  <span className="text-muted-foreground">Last run:</span>{" "}
                  <span className="font-medium">{formatWhen(s.trash_retention.ran_at)}</span>
                </p>
                <p>
                  <span className="text-muted-foreground">Removed:</span>{" "}
                  <span className="font-medium tabular-nums">
                    {s.trash_retention.files.toLocaleString()} files · {s.trash_retention.folders.toLocaleString()} folders ·{" "}
                    {formatBytes(s.trash_retention.bytes)}
                  </span>
                </p>
              </div>
            ) : (
              <p className="text-sm text-muted-foreground">No retention run has completed yet.</p>
            )}
            <Button
              size="sm"
              variant="outline"
              className="mt-4"
              disabled={retentionBusy}
              onClick={() => setRetentionConfirm(true)}
            >
              {retentionBusy ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
              {retentionBusy ? "Running…" : "Run now"}
            </Button>
          </CardContent>
        </Card>
      </div>

      {retentionConfirm && (
        <ConfirmDialog
          title="Run trash retention?"
          message={`Remove database entries for trash older than ${s?.trash_retention?.days ?? 30} days. Telegram files are kept and a database snapshot is uploaded first, so the entries can be restored.`}
          confirmLabel="Run cleanup"
          busy={retentionBusy}
          onCancel={() => setRetentionConfirm(false)}
          onConfirm={() => {
            setRetentionConfirm(false);
            void handleRetentionRun();
          }}
        />
      )}
    </div>
  );
}
