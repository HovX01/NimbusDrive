import { useEffect, useMemo, useRef, useState } from "react";
import { motion } from "framer-motion";
import {
  ArrowRight,
  ChevronLeft,
  ChevronRight,
  CloudDownload,
  FolderPlus,
  History,
  Loader2,
  RefreshCw,
  ShieldCheck,
  StickyNote,
  Upload,
} from "lucide-react";
import {
  Area,
  AreaChart,
  CartesianGrid,
  ResponsiveContainer,
  Tooltip as RechartsTooltip,
  XAxis,
  YAxis,
} from "recharts";
import { fetchStorageStats, listFiles, runTrashRetention, type Node, type StorageStats, type User } from "../api";
import { computeActivitySummary, computeStorageBreakdown, timeGreeting } from "../lib/driveUtils";
import { formatBytes, isPreviewable, kindLabel, previewKind } from "../lib/files";
import { cn } from "@/lib/utils";
import { ConfirmDialog } from "./ConfirmDialog";
import { FileThumb } from "./FileThumb";
import { FolderCover } from "./FolderCover";
import { Button } from "./ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "./ui/card";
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

const KIND_COLOR: Record<string, string> = {
  video: "bg-chart-1",
  image: "bg-chart-2",
  audio: "bg-chart-3",
  other: "bg-chart-4",
};

function formatWhen(value: string): string {
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? "—" : d.toLocaleDateString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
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
        if (!cancelled) {
          setStats(null);
          setItems([]);
        }
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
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
  const folders = useMemo(() => items.filter((n) => n.type === "folder"), [items]);
  const recentMedia = useMemo(() => {
    const media = items.filter((n) => n.type === "file" && isPreviewable(n.name, n.mime_type, false));
    const visualRank = (n: Node) => {
      const k = previewKind(n.name, n.mime_type, false);
      return k === "image" || k === "video" ? 0 : 1;
    };
    return [...media].sort((a, b) => visualRank(a) - visualRank(b)).slice(0, 8);
  }, [items]);
  const slices = useMemo(() => computeStorageBreakdown(stats?.by_kind), [stats?.by_kind]);
  const activity = useMemo(() => computeActivitySummary(stats?.daily), [stats?.daily]);
  const chartData = useMemo(
    () =>
      (stats?.daily ?? []).map((d) => ({
        day: d.day,
        label: d.day.slice(5),
        bytes: d.bytes,
        count: d.count,
        mb: Math.round((d.bytes / 1_000_000) * 10) / 10,
      })),
    [stats?.daily],
  );

  if (loading) {
    return (
      <div className="space-y-6" aria-busy="true">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div className="space-y-2">
            <Skeleton className="h-9 w-72" />
            <Skeleton className="h-4 w-96 max-w-full" />
          </div>
          <Skeleton className="h-10 w-36" />
        </div>
        <div className="grid gap-5 lg:grid-cols-12">
          <Skeleton className="h-56 rounded-2xl lg:col-span-5" />
          <Skeleton className="h-56 rounded-2xl lg:col-span-7" />
          <Skeleton className="h-48 rounded-2xl lg:col-span-12" />
          <Skeleton className="h-48 rounded-2xl lg:col-span-12" />
        </div>
      </div>
    );
  }

  return (
    <motion.div
      initial={{ opacity: 0, y: 6 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.18, ease: [0.16, 1, 0.3, 1] }}
      className="space-y-7"
    >
      {/* Hero Greeting & Primary Actions */}
      <header className="flex flex-wrap items-end justify-between gap-4 border-b border-border pb-6">
        <div className="min-w-0">
          <h1 className="font-display text-balance text-3xl font-bold tracking-tight text-foreground sm:text-[34px]">
            {timeGreeting(new Date().getHours())}, {name}
          </h1>
          <p className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-sm text-muted-foreground">
            {stats ? (
              <>
                <span className="font-mono font-medium tabular-nums text-foreground">
                  {formatBytes(stats.total_bytes)}
                </span>
                <span>stored across</span>
                <span className="tabular-nums text-foreground">{stats.total_files.toLocaleString()} files</span>
                <span aria-hidden="true">·</span>
                <span className="tabular-nums">{stats.total_folders.toLocaleString()} folders</span>
                <span aria-hidden="true">·</span>
                <span className="tabular-nums">{(stats.by_channel?.length ?? 0).toLocaleString()} Telegram channels</span>
                {stats.encryption_enabled && (
                  <>
                    <span aria-hidden="true">·</span>
                    <span className="inline-flex items-center gap-1 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-400">
                      <ShieldCheck className="h-3 w-3" aria-hidden="true" />
                      AES-256-GCM encryption enabled
                    </span>
                  </>
                )}
                <span aria-hidden="true">·</span>
                <span className="font-mono text-[10px] text-muted-foreground/70" title="Web build">
                  build {__BUILD_ID__}
                </span>
              </>
            ) : (
              <span>Your personal cloud, ready when you are.</span>
            )}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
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
          <Button variant="outline" size="sm" onClick={onMkdir}>
            <FolderPlus className="h-4 w-4 text-amber-500" />
            New folder
          </Button>
          <Button variant="outline" size="sm" onClick={onFetch}>
            <CloudDownload className="h-4 w-4 text-sky-500" />
            Fetch link
          </Button>
          <Button variant="outline" size="sm" onClick={onNote}>
            <StickyNote className="h-4 w-4 text-teal-500" />
            Quick note
          </Button>
          <Button size="sm" onClick={() => fileInput.current?.click()}>
            <Upload className="h-4 w-4" />
            Upload files
          </Button>
        </div>
      </header>

      {/* Primary Telemetry Grid: Storage Composition + Recharts Activity */}
      <div className="grid gap-5 lg:grid-cols-12">
        <Card className="flex min-w-0 flex-col justify-between lg:col-span-5">
          <CardHeader className="pb-3">
            <CardTitle>Storage breakdown</CardTitle>
            <CardDescription>Distribution by file category across Telegram channels</CardDescription>
          </CardHeader>
          <CardContent className="space-y-5">
            <div>
              <div className="font-display text-4xl font-bold leading-none tabular-nums text-foreground">
                {stats ? formatBytes(stats.total_bytes) : "—"}
              </div>
              {stats && (
                <p className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted-foreground tabular-nums">
                  <span>{stats.total_files.toLocaleString()} files</span>
                  <span aria-hidden="true">·</span>
                  <span>{stats.total_folders.toLocaleString()} folders</span>
                  <span aria-hidden="true">·</span>
                  <span>{formatBytes(stats.trash_bytes)} in trash</span>
                </p>
              )}
            </div>

            {slices.length > 0 && (
              <div className="space-y-3.5">
                {/* Segmented Composition Bar */}
                <div className="flex h-2.5 w-full overflow-hidden rounded-full bg-muted">
                  {slices.map((slice) => (
                    <div
                      key={slice.kind}
                      style={{ width: `${Math.max(2, slice.percent)}%` }}
                      title={`${slice.kind}: ${formatBytes(slice.bytes)} (${slice.percent}%)`}
                      className={cn(
                        "h-full first:rounded-l-full last:rounded-r-full transition-opacity hover:opacity-85",
                        KIND_COLOR[slice.kind] ?? "bg-chart-4",
                      )}
                    />
                  ))}
                </div>

                {/* Clean Tabular Breakdown List */}
                <div className="divide-y divide-border/60">
                  {slices.slice(0, 4).map((slice) => (
                    <div key={slice.kind} className="flex items-center justify-between py-2 text-sm first:pt-0 last:pb-0">
                      <span className="flex items-center gap-2.5 capitalize text-foreground">
                        <span
                          aria-hidden="true"
                          className={cn("h-2.5 w-2.5 rounded-sm", KIND_COLOR[slice.kind] ?? "bg-chart-4")}
                        />
                        <span className="font-medium">{slice.kind}</span>
                        <span className="text-xs text-muted-foreground tabular-nums">
                          {slice.count.toLocaleString()}
                        </span>
                      </span>
                      <span className="flex items-center gap-3 font-mono text-xs tabular-nums text-muted-foreground">
                        <span>{slice.percent.toFixed(1)}%</span>
                        <span className="w-16 text-right font-medium text-foreground">{formatBytes(slice.bytes)}</span>
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </CardContent>
        </Card>

        <Card className="flex min-w-0 flex-col lg:col-span-7">
          <CardHeader className="flex-row flex-wrap items-start justify-between gap-2 space-y-0 pb-2">
            <div>
              <CardTitle>Upload activity</CardTitle>
              <CardDescription>Daily transfer volume over the last 14 days</CardDescription>
            </div>
            {activity.totalFiles > 0 && (
              <div className="font-mono text-xs tabular-nums text-muted-foreground sm:text-right">
                <div className="font-semibold text-foreground">{formatBytes(activity.totalBytes)}</div>
                <div>
                  {activity.totalFiles.toLocaleString()} files · avg {formatBytes(activity.avgDailyBytes)}/day
                </div>
              </div>
            )}
          </CardHeader>
          <CardContent className="flex flex-1 flex-col justify-end pt-2">
            {chartData.length === 0 ? (
              <p className="py-12 text-center text-sm text-muted-foreground">No uploads recorded in the last 14 days.</p>
            ) : (
              <div className="h-[210px] w-full">
                <ResponsiveContainer width="100%" height="100%">
                  <AreaChart data={chartData} margin={{ top: 8, right: 16, left: -12, bottom: 0 }}>
                    <defs>
                      <linearGradient id="nimbusActivityFill" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="0%" stopColor="var(--color-primary)" stopOpacity={0.28} />
                        <stop offset="100%" stopColor="var(--color-primary)" stopOpacity={0.01} />
                      </linearGradient>
                    </defs>
                    <CartesianGrid strokeDasharray="3 3" vertical={false} stroke="var(--color-border)" />
                    <XAxis
                      dataKey="label"
                      axisLine={false}
                      tickLine={false}
                      tickMargin={8}
                      minTickGap={28}
                      padding={{ left: 6, right: 10 }}
                      tick={{ fill: "var(--color-muted-foreground)", fontSize: 11, fontFamily: "var(--font-mono)" }}
                    />
                    <YAxis
                      axisLine={false}
                      tickLine={false}
                      tickFormatter={(v: number) => `${v >= 1000 ? `${(v / 1000).toFixed(1)}G` : `${Math.round(v)}M`}`}
                      tick={{ fill: "var(--color-muted-foreground)", fontSize: 11, fontFamily: "var(--font-mono)" }}
                    />
                    <RechartsTooltip
                      cursor={{ stroke: "var(--color-primary)", strokeWidth: 1, strokeDasharray: "4 4" }}
                      content={({ active, payload }) => {
                        if (!active || !payload?.length) return null;
                        const point = payload[0].payload as { day: string; bytes: number; count: number };
                        return (
                          <div className="rounded-xl border border-border bg-popover px-3 py-2 text-xs shadow-md">
                            <p className="font-mono font-medium text-foreground">{point.day}</p>
                            <p className="mt-1 font-mono tabular-nums text-muted-foreground">
                              <span className="font-semibold text-primary">{formatBytes(point.bytes)}</span>
                              {" · "}
                              {point.count} {point.count === 1 ? "file" : "files"}
                            </p>
                          </div>
                        );
                      }}
                    />
                    <Area
                      type="monotone"
                      dataKey="mb"
                      stroke="var(--color-primary)"
                      strokeWidth={2}
                      fill="url(#nimbusActivityFill)"
                      activeDot={{ r: 4, fill: "var(--color-primary)", stroke: "var(--color-card)", strokeWidth: 2 }}
                    />
                  </AreaChart>
                </ResponsiveContainer>
              </div>
            )}
          </CardContent>
        </Card>
      </div>

      {/* Recent Media Strip */}
      <section className="min-w-0">
        <div className="mb-3.5 flex items-end justify-between gap-3">
          <div>
            <h2 className="font-display text-lg font-semibold tracking-tight text-foreground">Recent media</h2>
            <p className="text-xs text-muted-foreground">Quick preview of photos and videos in your root folder</p>
          </div>
          <Button variant="ghost" size="sm" onClick={onOpenDrive}>
            Open drive <ArrowRight className="h-4 w-4" />
          </Button>
        </div>

        {recentMedia.length === 0 ? (
          <div className="rounded-2xl border border-dashed border-border bg-card/50 px-6 py-10 text-center text-sm text-muted-foreground">
            No photos or videos in your root folder yet. Upload media to see instant previews here.
          </div>
        ) : (
          <div className="relative">
            {recentMedia.length > 3 && (
              <>
                <button
                  type="button"
                  aria-label="Scroll recent media left"
                  onClick={() => recentRef.current?.scrollBy({ left: -480, behavior: "smooth" })}
                  className="absolute -left-3 top-[40%] z-10 hidden h-9 w-9 -translate-y-1/2 place-items-center rounded-full border border-border bg-card/95 text-foreground shadow-sm backdrop-blur transition-transform hover:scale-105 md:grid"
                >
                  <ChevronLeft className="h-4 w-4" />
                </button>
                <button
                  type="button"
                  aria-label="Scroll recent media right"
                  onClick={() => recentRef.current?.scrollBy({ left: 480, behavior: "smooth" })}
                  className="absolute -right-3 top-[40%] z-10 hidden h-9 w-9 -translate-y-1/2 place-items-center rounded-full border border-border bg-card/95 text-foreground shadow-sm backdrop-blur transition-transform hover:scale-105 md:grid"
                >
                  <ChevronRight className="h-4 w-4" />
                </button>
              </>
            )}
            <div ref={recentRef} className="flex min-w-0 max-w-full snap-x gap-4 overflow-x-auto pb-2">
              {recentMedia.map((n) => {
                const kind = previewKind(n.name, n.mime_type, false);
                return (
                  <button
                    key={n.id}
                    type="button"
                    onClick={() => onPreview(n)}
                    className="group w-64 shrink-0 snap-start overflow-hidden rounded-2xl border border-border bg-card text-left transition-all duration-150 hover:border-foreground/20 nimbus-card-shadow focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    <span className="relative block overflow-hidden">
                      <FileThumb token={token} id={n.id} name={n.name} mime={n.mime_type} isFolder={false} />
                      {n.mime_type.startsWith("video") && (
                        <span className="sr-only">Video file</span>
                      )}
                    </span>
                    <div className="px-3.5 py-3">
                      <p className="truncate text-sm font-medium text-foreground">{n.name}</p>
                      <p className="mt-0.5 flex items-center gap-1.5 text-xs text-muted-foreground tabular-nums">
                        <span className="capitalize">{kindLabel(kind)}</span>
                        <span aria-hidden="true">·</span>
                        <span>{formatBytes(n.size)}</span>
                      </p>
                    </div>
                  </button>
                );
              })}
            </div>
          </div>
        )}
      </section>

      {/* Spaces (Folders) Grid */}
      <section className="min-w-0">
        <div className="mb-3.5 flex items-end justify-between gap-3">
          <div>
            <h2 className="font-display text-lg font-semibold tracking-tight text-foreground">Folders</h2>
            <p className="text-xs text-muted-foreground">Jump straight into your organized collections</p>
          </div>
          <Button variant="ghost" size="sm" onClick={onOpenDrive}>
            All files <ArrowRight className="h-4 w-4" />
          </Button>
        </div>

        {folders.length === 0 ? (
          <div className="rounded-2xl border border-dashed border-border bg-card/50 px-6 py-10 text-center text-sm text-muted-foreground">
            No folders yet. Create your first folder above to organize files.
          </div>
        ) : (
          <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            {folders.slice(0, 8).map((n) => (
              <button
                key={n.id}
                type="button"
                onClick={() => onOpenFolder(n)}
                className="group overflow-hidden rounded-2xl border border-border bg-card text-left transition-all duration-150 hover:border-foreground/20 nimbus-card-shadow focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <span className="block overflow-hidden">
                  <FolderCover token={token} folderId={n.id} folderName={n.name} />
                </span>
                <span className="flex items-center justify-between gap-2 px-3.5 py-3">
                  <span className="min-w-0">
                    <span className="block truncate font-display text-sm font-semibold text-foreground">{n.name}</span>
                    <span className="mt-0.5 block text-xs text-muted-foreground">Folder</span>
                  </span>
                  <ArrowRight className="h-4 w-4 shrink-0 text-muted-foreground transition-transform duration-150 group-hover:translate-x-0.5 group-hover:text-foreground" />
                </span>
              </button>
            ))}
          </div>
        )}
      </section>

      {/* Maintenance & Retention Strip */}
      <Card>
        <div className="flex flex-col justify-between gap-4 p-5 sm:flex-row sm:items-center sm:p-6">
          <div className="flex items-start gap-3.5">
            <span className="grid h-10 w-10 shrink-0 place-items-center rounded-xl border border-border bg-muted/60 text-muted-foreground">
              <History className="h-4.5 w-4.5" />
            </span>
            <div className="space-y-1">
              <h2 className="font-display text-base font-semibold text-foreground">Trash retention</h2>
              <p className="max-w-2xl text-xs leading-relaxed text-muted-foreground">
                Expired trash leaves the SQLite index after a restorable snapshot is backed up to Telegram.
              </p>
              {retentionError && (
                <p className="pt-1 text-xs font-medium text-destructive">{retentionError}</p>
              )}
              {stats?.trash_retention ? (
                <p className="flex flex-wrap items-center gap-x-2 gap-y-0.5 pt-1 text-xs text-muted-foreground tabular-nums">
                  <span>Last run {formatWhen(stats.trash_retention.ran_at)}</span>
                  <span aria-hidden="true">·</span>
                  <span>
                    Removed {stats.trash_retention.files.toLocaleString()} files,{" "}
                    {stats.trash_retention.folders.toLocaleString()} folders ({formatBytes(stats.trash_retention.bytes)})
                  </span>
                </p>
              ) : (
                <p className="pt-1 text-xs text-muted-foreground">No retention run completed yet.</p>
              )}
            </div>
          </div>

          <Button
            size="sm"
            variant="outline"
            className="shrink-0 self-start sm:self-center"
            disabled={retentionBusy}
            onClick={() => setRetentionConfirm(true)}
          >
            {retentionBusy ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
            {retentionBusy ? "Running…" : "Run retention"}
          </Button>
        </div>
      </Card>

      {retentionConfirm && (
        <ConfirmDialog
          title="Run trash retention?"
          message={`Remove database entries for trash older than ${stats?.trash_retention?.days ?? 30} days. Telegram files are kept and a database snapshot is uploaded first, so entries can be restored.`}
          confirmLabel="Run cleanup"
          busy={retentionBusy}
          onCancel={() => setRetentionConfirm(false)}
          onConfirm={() => {
            setRetentionConfirm(false);
            void handleRetentionRun();
          }}
        />
      )}
    </motion.div>
  );
}
