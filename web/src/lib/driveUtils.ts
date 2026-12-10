import type { DayPoint, Node, StorageKindStats } from "../api";
import { previewKind } from "./files";

export type DriveFilterKind = "all" | "folder" | "image" | "video" | "audio" | "doc";
export type DriveSortKey = "name" | "size" | "type";
export type DriveSortDir = "asc" | "desc";

export function matchesDriveFilter(node: Node, filter: DriveFilterKind): boolean {
  if (filter === "all") return true;
  if (filter === "folder") return node.type === "folder";
  if (node.type === "folder") return false;
  const kind = previewKind(node.name, node.mime_type, false);
  if (filter === "doc") {
    return kind === "pdf" || kind === "text" || kind === "archive" || kind === "file";
  }
  return kind === filter;
}

export function filterAndSortNodes(
  nodes: Node[],
  filter: DriveFilterKind,
  sortBy: DriveSortKey,
  sortDir: DriveSortDir = "asc",
): Node[] {
  const filtered = nodes.filter((n) => matchesDriveFilter(n, filter));
  const dir = sortDir === "asc" ? 1 : -1;

  return [...filtered].sort((a, b) => {
    if (sortBy !== "size" && a.type !== b.type) {
      return a.type === "folder" ? -1 : 1;
    }

    if (sortBy === "size") {
      const diff = (a.size - b.size) * dir;
      if (diff !== 0) return diff;
      return a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" });
    }

    if (sortBy === "type") {
      const ka = previewKind(a.name, a.mime_type, a.type === "folder");
      const kb = previewKind(b.name, b.mime_type, b.type === "folder");
      const diff = ka.localeCompare(kb) * dir;
      if (diff !== 0) return diff;
      return a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" });
    }

    return a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" }) * dir;
  });
}

export type StorageKindSlice = {
  kind: string;
  count: number;
  bytes: number;
  percent: number;
};

export function computeStorageBreakdown(byKind: StorageKindStats[] | null | undefined): StorageKindSlice[] {
  if (!byKind?.length) return [];
  const total = byKind.reduce((sum, item) => sum + Math.max(0, item.bytes), 0);
  if (total <= 0) {
    return byKind.map((item) => ({ ...item, percent: 0 }));
  }
  return [...byKind]
    .sort((a, b) => b.bytes - a.bytes)
    .map((item) => ({
      kind: item.kind,
      count: item.count,
      bytes: item.bytes,
      percent: Math.round((Math.max(0, item.bytes) / total) * 1000) / 10,
    }));
}

export type ActivitySummary = {
  totalBytes: number;
  totalFiles: number;
  peakDay: string | null;
  peakBytes: number;
  avgDailyBytes: number;
};

export function computeActivitySummary(daily: DayPoint[] | null | undefined): ActivitySummary {
  if (!daily?.length) {
    return { totalBytes: 0, totalFiles: 0, peakDay: null, peakBytes: 0, avgDailyBytes: 0 };
  }
  let totalBytes = 0;
  let totalFiles = 0;
  let peakDay: string | null = null;
  let peakBytes = -1;

  for (const point of daily) {
    totalBytes += point.bytes;
    totalFiles += point.count;
    if (point.bytes > peakBytes) {
      peakBytes = point.bytes;
      peakDay = point.day;
    }
  }

  return {
    totalBytes,
    totalFiles,
    peakDay,
    peakBytes: Math.max(0, peakBytes),
    avgDailyBytes: Math.round(totalBytes / daily.length),
  };
}

export function timeGreeting(hour: number): string {
  if (hour < 12) return "Good morning";
  if (hour < 18) return "Good afternoon";
  return "Good evening";
}
