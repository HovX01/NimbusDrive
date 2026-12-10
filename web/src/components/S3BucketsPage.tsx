import { useEffect, useState } from "react";
import { ArrowRight, Check, ChevronLeft, Container, Copy, Folder, Loader2, Plus, RefreshCw } from "lucide-react";
import {
  createS3Bucket,
  fetchS3BucketObjects,
  fetchS3Buckets,
  fetchS3Settings,
  type S3Bucket,
  type S3Credential,
  type S3Object,
} from "../api";
import { cn } from "@/lib/utils";
import { copyText } from "../lib/clipboard";
import { PageHeader } from "./PageHeader";
import { EmptyState } from "./EmptyState";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import { Card, CardContent } from "./ui/card";
import { Input } from "./ui/input";
import { Label } from "./ui/label";
import { Select } from "./ui/select";
import { Skeleton } from "./ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "./ui/table";

type Props = {
  token: string;
};

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let value = bytes / 1024;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return `${value.toFixed(1)} ${units[unit]}`;
}

function shortDate(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? "—" : d.toLocaleDateString();
}

export function S3BucketsPage({ token }: Props) {
  const [buckets, setBuckets] = useState<S3Bucket[]>([]);
  const [credentials, setCredentials] = useState<S3Credential[]>([]);
  const [newBucketCredId, setNewBucketCredId] = useState("");
  const [loading, setLoading] = useState(true);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [openBucket, setOpenBucket] = useState<S3Bucket | null>(null);
  const [objects, setObjects] = useState<S3Object[] | null>(null);
  const [objectsLoading, setObjectsLoading] = useState(false);
  const [uploadHint, setUploadHint] = useState("");
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    void refresh();
    fetchS3Settings(token)
      .then((s) => {
        const creds = s.credentials ?? [];
        setCredentials(creds);
        const primary = creds.find((c) => c.primary) ?? creds[0];
        if (primary) setNewBucketCredId(primary.id);
      })
      .catch(() => undefined);
  }, [token]);

  async function refresh() {
    setLoading(true);
    setError("");
    try {
      const r = await fetchS3Buckets(token);
      setBuckets(r.items ?? []);
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setLoading(false);
    }
  }

  async function handleCreate() {
    const trimmed = name.trim();
    if (!trimmed) return;
    setBusy(true);
    setError("");
    setMessage("");
    try {
      const bucket = await createS3Bucket(token, trimmed, newBucketCredId || undefined);
      setName("");
      const owner = bucket.credential_label && !bucket.primary ? ` for credential "${bucket.credential_label}"` : "";
      setMessage(`Bucket "${bucket.name}"${owner} created. Upload to it with rclone or aws-cli using that credential's keys.`);
      await refresh();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  function openDetail(bucket: S3Bucket) {
    setOpenBucket(bucket);
    setObjects(null);
    setUploadHint("");
    setError("");
    setObjectsLoading(true);
    fetchS3BucketObjects(token, bucket.name, bucket.credential_id)
      .then((r) => {
        setObjects(r.items ?? []);
        setUploadHint(r.upload);
      })
      .catch((e) => setError((e as Error).message))
      .finally(() => setObjectsLoading(false));
  }

  async function copyUploadCommand() {
    if (!uploadHint) return;
    const ok = await copyText(uploadHint);
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    } else {
      setError("Copy blocked by the browser — select the command by hand.");
    }
  }

  return (
    <div className="grid gap-6">
      <PageHeader
        title={openBucket ? openBucket.name : "S3 Buckets"}
        description={
          openBucket
            ? `Objects stored in this bucket via the S3-compatible gateway${openBucket.credential_label ? ` · ${openBucket.credential_label}` : ""}.`
            : "Isolated S3-compatible buckets scoped per credential. Create one and connect with rclone, rustic, or aws-cli."
        }
        actions={
          openBucket ? (
            <Button variant="outline" size="sm" onClick={() => setOpenBucket(null)}>
              <ChevronLeft className="h-4 w-4" /> All buckets
            </Button>
          ) : (
            <Button variant="outline" size="sm" disabled={loading} onClick={() => void refresh()}>
              <RefreshCw className={cn("h-3.5 w-3.5", loading && "animate-spin")} /> Refresh
            </Button>
          )
        }
      />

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

      {openBucket ? (
        <div className="grid gap-4">
          {uploadHint && (
            <div className="flex items-center gap-2 rounded-xl border border-border/80 bg-card px-3.5 py-2.5">
              <code className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground">{uploadHint}</code>
              <Button variant="outline" size="sm" onClick={() => void copyUploadCommand()}>
                {copied ? <Check className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                {copied ? "Copied" : "Copy"}
              </Button>
            </div>
          )}
          {objectsLoading ? (
            <div className="grid gap-2">
              {[0, 1, 2].map((i) => (
                <Skeleton key={i} className="h-11 w-full rounded-xl" />
              ))}
            </div>
          ) : objects === null || objects.length === 0 ? (
            <EmptyState
              icon={Container}
              title="No objects yet"
              description="Upload files to this bucket using the command above, then refresh."
            />
          ) : (
            <BucketObjectsTable objects={objects} />
          )}
        </div>
      ) : (
        <div className="grid gap-6">
          <Card>
            <CardContent className="grid max-w-2xl gap-4 p-5">
              <div className="grid gap-4 sm:grid-cols-[200px_1fr]">
                <div className="grid gap-1.5">
                  <Label htmlFor="bucket-credential">Credential</Label>
                  <Select
                    id="bucket-credential"
                    value={newBucketCredId}
                    onChange={(e) => setNewBucketCredId(e.target.value)}
                    disabled={credentials.length === 0}
                  >
                    {credentials.length === 0 && <option value="">Primary</option>}
                    {credentials.map((c) => (
                      <option key={c.id} value={c.id}>
                        {c.label}{c.primary ? " (primary)" : ""}{c.read_only ? " — read-only" : ""}
                      </option>
                    ))}
                  </Select>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="bucket-name">New bucket name</Label>
                  <div className="flex gap-2">
                    <Input
                      id="bucket-name"
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                      placeholder="e.g. workstation-backups"
                      onKeyDown={(e) => {
                        if (e.key === "Enter") void handleCreate();
                      }}
                    />
                    <Button disabled={busy || !name.trim()} onClick={() => void handleCreate()}>
                      {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Plus className="h-4 w-4" />}
                      Create
                    </Button>
                  </div>
                </div>
              </div>
              <p className="text-xs text-muted-foreground">
                Lowercase letters, numbers, dots, and hyphens (3–63 characters). Identical bucket names under separate credentials remain isolated.
              </p>
            </CardContent>
          </Card>

          {loading ? (
            <div className="grid gap-2">
              {[0, 1, 2].map((i) => (
                <Skeleton key={i} className="h-12 w-full rounded-xl" />
              ))}
            </div>
          ) : buckets.length === 0 ? (
            <EmptyState
              icon={Container}
              title="No buckets yet"
              description="Create your first bucket above to start receiving S3 uploads."
            />
          ) : (
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Bucket</TableHead>
                  <TableHead className="hidden sm:table-cell">Credential</TableHead>
                  <TableHead className="hidden sm:table-cell">Created</TableHead>
                  <TableHead className="w-[100px] text-right">Browse</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {buckets.map((b) => (
                  <TableRow
                    key={`${b.credential_id ?? "primary"}:${b.name}`}
                    className="group cursor-pointer"
                    onClick={() => openDetail(b)}
                  >
                    <TableCell>
                      <span className="flex items-center gap-2.5">
                        <span className="grid h-8 w-8 place-items-center rounded-lg bg-amber-500/12 text-amber-600 dark:bg-amber-400/15 dark:text-amber-400">
                          <Folder className="h-4 w-4" />
                        </span>
                        <span className="font-mono text-[13px] font-medium text-foreground">{b.name}</span>
                      </span>
                    </TableCell>
                    <TableCell className="hidden text-[13px] text-muted-foreground sm:table-cell">
                      {b.credential_label || "Primary"}
                    </TableCell>
                    <TableCell className="hidden text-[13px] text-muted-foreground tabular-nums sm:table-cell">
                      {shortDate(b.created_at)}
                    </TableCell>
                    <TableCell className="text-right">
                      <span className="inline-flex items-center gap-1 text-xs font-medium text-muted-foreground transition-colors group-hover:text-primary">
                        Objects <ArrowRight className="h-3.5 w-3.5" />
                      </span>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          )}
        </div>
      )}
    </div>
  );
}

function BucketObjectsTable({ objects }: { objects: S3Object[] }) {
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>Key</TableHead>
          <TableHead className="hidden sm:table-cell">Type</TableHead>
          <TableHead className="w-[110px] text-right">Size</TableHead>
          <TableHead className="hidden md:table-cell">Modified</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {objects.map((o) => (
          <TableRow key={o.key}>
            <TableCell className="max-w-[320px] truncate font-mono text-xs text-foreground">{o.key}</TableCell>
            <TableCell className="hidden text-xs text-muted-foreground sm:table-cell">
              {o.mime_type || "file"}
            </TableCell>
            <TableCell className="text-right text-[13px] tabular-nums">{formatSize(o.size)}</TableCell>
            <TableCell className="hidden text-xs text-muted-foreground tabular-nums md:table-cell">
              {shortDate(o.modified)}
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}
