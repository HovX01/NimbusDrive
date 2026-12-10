import { useEffect, useMemo, useState } from "react";
import { ChartColumn, FileDigit, FolderOpen, Gauge, History, Loader2, RadioTower, RefreshCw } from "lucide-react";
import { fetchStorageStats, runTrashRetention, type StorageStats } from "../api";
import { formatBytes } from "../lib/files";
import { cn } from "@/lib/utils";
import { PageHeader } from "./PageHeader";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "./ui/card";
import { ConfirmDialog } from "./ConfirmDialog";
import { Progress } from "./ui/progress";
import { Skeleton } from "./ui/skeleton";

type Props = {
  token: string;
};

type RangeKey = "7d" | "30d" | "90d";

const RANGES: { key: RangeKey; label: string; days: number }[] = [
  { key: "7d", label: "7 days", days: 7 },
  { key: "30d", label: "30 days", days: 30 },
  { key: "90d", label: "90 days", days: 90 },
];

const KIND_COLORS: Record<string, string> = {
  video: "bg-chart-1",
  image: "bg-chart-2",
  audio: "bg-chart-3",
  other: "bg-chart-4",
};

function kindLabel(kind: string): string {
  switch (kind) {
    case "video":
      return "Video";
    case "image":
      return "Images";
    case "audio":
      return "Audio";
    default:
      return "Other";
  }
}

function formatWhen(value: string): string {
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? "—" : d.toLocaleString();
}

function StatCard({
  icon: Icon,
  label,
  value,
  hint,
  tint,
  hero = false,
  className,
}: {
  icon: typeof Gauge;
  label: string;
  value: string;
  hint?: string;
  tint?: string;
  hero?: boolean;
  className?: string;
}) {
  return (
    <Card className={cn("h-full transition-colors hover:border-primary/40", className)}>
      <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
        <CardTitle className="font-mono text-[11px] font-medium uppercase tracking-[0.16em] text-muted-foreground">{label}</CardTitle>
        <span className={cn("grid h-8 w-8 place-items-center rounded-lg", tint ?? "bg-primary/12 text-primary")}>
          <Icon className="h-4 w-4" />
        </span>
      </CardHeader>
      <CardContent>
        <div className={cn("font-display font-extrabold leading-none tabular-nums", hero ? "text-[40px]" : "text-[28px]")}>{value}</div>
        {hint && <p className="mt-1.5 text-xs text-muted-foreground">{hint}</p>}
      </CardContent>
    </Card>
  );
}

export function DashboardPage({ token }: Props) {
  const [stats, setStats] = useState<StorageStats | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [range, setRange] = useState<RangeKey>("30d");
  const [retentionBusy, setRetentionBusy] = useState(false);
  const [retentionError, setRetentionError] = useState("");
  const [retentionConfirm, setRetentionConfirm] = useState(false);

  const days = RANGES.find((r) => r.key === range)?.days ?? 30;

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError(null);
    fetchStorageStats(token, days)
      .then((s) => {
        if (!cancelled) setStats(s);
      })
      .catch((err: Error) => {
        if (!cancelled) setError(err.message);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [token, days]);

  const kindTotal = useMemo(
    () => (stats?.by_kind ?? []).reduce((sum, k) => sum + k.bytes, 0),
    [stats],
  );
  const channelTotal = useMemo(
    () => (stats?.by_channel ?? []).reduce((sum, c) => sum + c.bytes, 0),
    [stats],
  );
  const dailyMax = useMemo(
    () => Math.max(1, ...(stats?.daily ?? []).map((d) => d.bytes)),
    [stats],
  );

  async function handleRetentionRun() {
    setRetentionBusy(true);
    setRetentionError("");
    try {
      await runTrashRetention(token);
      const next = await fetchStorageStats(token, days);
      setStats(next);
    } catch (e) {
      setRetentionError((e as Error).message);
    } finally {
      setRetentionBusy(false);
    }
  }

  if (loading && !stats) {
    return (
      <div className="space-y-4">
        <Skeleton className="h-10 w-52" />
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          {Array.from({ length: 4 }).map((_, i) => (
            <Skeleton key={i} className="h-28 w-full" />
          ))}
        </div>
        <Skeleton className="h-64 w-full" />
      </div>
    );
  }

  if (error && !stats) {
    return (
      <div className="space-y-4">
        <PageHeader title="Dashboard" description="Storage usage and activity at a glance." />
        <Card>
          <CardContent className="py-10 text-center text-sm text-muted-foreground">
            Could not load storage stats: {error}
          </CardContent>
        </Card>
      </div>
    );
  }

  const s = stats!;

  return (
    <div className="space-y-5">
      <PageHeader
        title="Dashboard"
        description="Storage usage and activity at a glance."
        actions={
          <div className="flex items-center gap-0.5 rounded-full border bg-muted/50 p-0.5">
            {RANGES.map((r) => (
              <button
                key={r.key}
                type="button"
                onClick={() => setRange(r.key)}
                aria-pressed={range === r.key}
                className={cn(
                  "rounded-md px-2.5 py-1 text-xs font-medium transition-colors",
                  range === r.key
                    ? "bg-primary font-bold text-primary-foreground"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                {r.label}
              </button>
            ))}
          </div>
        }
      />

      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-12">
        <StatCard
          hero
          className="sm:col-span-2 lg:col-span-5"
          tint="bg-primary/12 text-primary"
          icon={Gauge}
          label="Stored"
          value={formatBytes(s.total_bytes)}
          hint={`${s.total_files.toLocaleString()} files · ${s.total_folders.toLocaleString()} folders`}
        />
        <StatCard
          className="lg:col-span-3"
          tint="bg-violet-400/12 text-violet-300"
          icon={FileDigit}
          label="Files"
          value={s.total_files.toLocaleString()}
          hint={`${s.total_folders.toLocaleString()} folders`}
        />
        <StatCard
          className="lg:col-span-4"
          tint="bg-amber-400/12 text-amber-300"
          icon={FolderOpen}
          label="In trash"
          value={formatBytes(s.trash_bytes)}
          hint={`${s.trash_files.toLocaleString()} files`}
        />
      </div>

      <div className="grid items-start gap-4 lg:grid-cols-12">
        {/* Activity — inline CSS bars, no chart dependency */}
        <Card className="self-start lg:col-span-7">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <ChartColumn className="h-4 w-4 text-muted-foreground" />
              Bytes uploaded
            </CardTitle>
            <CardDescription>
              Last {days} days · by upload date
            </CardDescription>
          </CardHeader>
          <CardContent>
            {!s.daily || s.daily.length === 0 ? (
              <p className="py-10 text-center text-sm text-muted-foreground">
                No uploads in this window.
              </p>
            ) : (
              <div className="flex h-40 items-end gap-1">
                {s.daily.map((d) => (
                  <div
                    key={d.day}
                    className="group relative flex h-full flex-1 flex-col justify-end"
                    title={`${d.day}: ${formatBytes(d.bytes)} · ${d.count} files`}
                  >
                    <div
                      className="w-full rounded-t bg-primary/70 shadow-[0_0_12px_-2px_oklch(0.72_0.135_222/0.6)] transition-all group-hover:bg-primary"
                      style={{ height: `${Math.max(2, (d.bytes / dailyMax) * 100)}%` }}
                    />
                  </div>
                ))}
              </div>
            )}
          </CardContent>
        </Card>

        {/* Breakdown by kind */}
        <Card className="self-start lg:col-span-5">
          <CardHeader>
            <CardTitle className="text-base">By file type</CardTitle>
            <CardDescription>Ready files only</CardDescription>
          </CardHeader>
          <CardContent className="space-y-3">
            {!s.by_kind || s.by_kind.length === 0 ? (
              <p className="py-10 text-center text-sm text-muted-foreground">Nothing stored yet.</p>
            ) : (
              s.by_kind.map((k) => {
                const pct = kindTotal > 0 ? (k.bytes / kindTotal) * 100 : 0;
                return (
                  <div key={k.kind} className="space-y-1.5">
                    <div className="flex items-center justify-between text-sm">
                      <span className="flex items-center gap-2">
                        <span
                          className={cn(
                            "h-2.5 w-2.5 rounded-full",
                            KIND_COLORS[k.kind] ?? "bg-chart-4",
                          )}
                        />
                        {kindLabel(k.kind)}
                        <span className="text-muted-foreground">
                          ({k.count.toLocaleString()})
                        </span>
                      </span>
                      <span className="tabular-nums text-muted-foreground">
                        {formatBytes(k.bytes)}
                      </span>
                    </div>
                    <Progress value={pct} indicatorClassName={KIND_COLORS[k.kind] ?? "bg-chart-4"} />
                  </div>
                );
              })
            )}
          </CardContent>
        </Card>
      </div>

      <div className="grid items-start gap-4 lg:grid-cols-12">
      {/* Per-channel breakdown */}
      <Card className="self-start lg:col-span-7">
        <CardHeader>
          <div className="flex items-start justify-between gap-3">
            <CardTitle className="flex items-center gap-2 text-base">
              <RadioTower className="h-4 w-4 text-muted-foreground" />
              By Telegram channel
            </CardTitle>
            <Badge variant="secondary" className="shrink-0 tabular-nums">
              {(s.by_channel?.length ?? 0).toLocaleString()} channels
            </Badge>
          </div>
          <CardDescription>
            Bytes are stored as documents across channels. The S3 gateway keeps
            its own separate buckets.
          </CardDescription>
        </CardHeader>
        <CardContent>
          {!s.by_channel || s.by_channel.length === 0 ? (
            <p className="py-6 text-center text-sm text-muted-foreground">
              No channel-hosted files.
            </p>
          ) : (
            <div className="divide-y">
              {s.by_channel.map((c) => {
                const pct = channelTotal > 0 ? (c.bytes / channelTotal) * 100 : 0;
                return (
                  <div
                    key={c.channel_id}
                    className="flex items-center gap-4 py-2.5 text-sm first:pt-0 last:pb-0"
                  >
                    <Badge variant="secondary" className="shrink-0 tabular-nums">
                      #{c.channel_id}
                    </Badge>
                    <div className="min-w-0 flex-1">
                      <Progress value={pct} />
                    </div>
                    <span className="w-24 shrink-0 text-right tabular-nums text-muted-foreground">
                      {formatBytes(c.bytes)}
                    </span>
                    <span className="hidden w-20 shrink-0 text-right tabular-nums text-muted-foreground sm:block">
                      {c.count.toLocaleString()} files
                    </span>
                  </div>
                );
              })}
            </div>
          )}
        </CardContent>
      </Card>

      {/* Trash retention report */}
      <Card className="self-start lg:col-span-5">
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <History className="h-4 w-4 text-muted-foreground" />
            Trash retention
          </CardTitle>
          <CardDescription>
            Expired trash is removed from the database after a restorable snapshot is uploaded to
            Telegram. The original Telegram files are kept, so a backup can merge them back into Trash.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
            <p className="text-xs text-muted-foreground">
              Runs automatically in the background. You can also run it now.
            </p>
            <Button
              size="sm"
              variant="outline"
              disabled={retentionBusy}
              onClick={() => setRetentionConfirm(true)}
            >
              {retentionBusy ? (
                <Loader2 className="h-4 w-4 animate-spin" />
              ) : (
                <RefreshCw className="h-4 w-4" />
              )}
              {retentionBusy ? "Running…" : "Run now"}
            </Button>
          </div>
          {retentionError && (
            <p className="mb-3 rounded-lg border border-destructive/40 bg-destructive/5 p-3 text-xs text-destructive">
              {retentionError}
            </p>
          )}
          {!s.trash_retention ? (
            <p className="py-6 text-center text-sm text-muted-foreground">
              No retention run has completed yet.
            </p>
          ) : (
            <div className="space-y-4">
              <div className="grid gap-x-6 gap-y-3 text-sm sm:grid-cols-2 lg:grid-cols-4">
                <div>
                  <div className="text-xs text-muted-foreground">Last run</div>
                  <div className="mt-0.5 font-medium">{formatWhen(s.trash_retention.ran_at)}</div>
                </div>
                <div>
                  <div className="text-xs text-muted-foreground">Removed from database</div>
                  <div className="mt-0.5 font-medium tabular-nums">
                    {s.trash_retention.files.toLocaleString()} files ·{" "}
                    {s.trash_retention.folders.toLocaleString()} folders
                  </div>
                </div>
                <div>
                  <div className="text-xs text-muted-foreground">Logical trash size</div>
                  <div className="mt-0.5 font-medium tabular-nums">
                    {formatBytes(s.trash_retention.bytes)}
                  </div>
                </div>
                <div>
                  <div className="text-xs text-muted-foreground">Database</div>
                  <div className="mt-0.5 font-medium tabular-nums">
                    {s.trash_retention.db_bytes_before > 0
                      ? `${formatBytes(s.trash_retention.db_bytes_before)}${
                          s.trash_retention.db_bytes_after > 0
                            ? ` → ${formatBytes(s.trash_retention.db_bytes_after)}`
                            : ""
                        }`
                      : "—"}
                  </div>
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Badge variant="secondary">Retention: {s.trash_retention.days} days</Badge>
                <Badge variant="secondary">
                  {s.trash_retention.blobs_kept ? "Telegram files kept" : "Telegram files removed"}
                </Badge>
                {s.trash_retention.backup_message_id ? (
                  <Badge variant="outline">
                    Backup: message #{s.trash_retention.backup_message_id}
                  </Badge>
                ) : (
                  <Badge variant="outline">No backup this run</Badge>
                )}
              </div>
              {s.trash_retention.note && (
                <p className="whitespace-pre-line rounded-lg bg-muted/50 p-3 text-xs text-muted-foreground">
                  {s.trash_retention.note}
                </p>
              )}
            </div>
          )}
        </CardContent>
      </Card>

      </div>

      {retentionConfirm && (
        <ConfirmDialog
          title="Run trash retention?"
          message={`Remove database entries for trash older than ${s.trash_retention?.days ?? 30} days. Telegram files are kept and a database snapshot is uploaded first, so the entries can be restored.`}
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
