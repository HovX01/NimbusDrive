import test from "node:test";
import assert from "node:assert/strict";
import type { Node } from "../api";
import {
  computeActivitySummary,
  computeStorageBreakdown,
  filterAndSortNodes,
  timeGreeting,
} from "./driveUtils";

const sampleNodes: Node[] = [
  { id: "1", name: "Vacation.mp4", type: "file", mime_type: "video/mp4", size: 420_000_000, status: "ready" },
  { id: "2", name: "Notes.md", type: "file", mime_type: "text/markdown", size: 4_000, status: "ready" },
  { id: "3", name: "Photos", type: "folder", mime_type: "", size: 0, status: "ready" },
  { id: "4", name: "Sunset.jpg", type: "file", mime_type: "image/jpeg", size: 8_200_000, status: "ready" },
  { id: "5", name: "Archive", type: "folder", mime_type: "", size: 0, status: "ready" },
  { id: "6", name: "Podcast.m4a", type: "file", mime_type: "audio/mp4", size: 54_000_000, status: "ready" },
];

test("filterAndSortNodes filters by kind and keeps folders pinned on name sort", () => {
  const all = filterAndSortNodes(sampleNodes, "all", "name", "asc");
  assert.deepEqual(
    all.map((n) => n.name),
    ["Archive", "Photos", "Notes.md", "Podcast.m4a", "Sunset.jpg", "Vacation.mp4"],
  );

  const images = filterAndSortNodes(sampleNodes, "image", "name", "asc");
  assert.deepEqual(images.map((n) => n.name), ["Sunset.jpg"]);

  const docs = filterAndSortNodes(sampleNodes, "doc", "name", "asc");
  assert.deepEqual(docs.map((n) => n.name), ["Notes.md"]);

  const folders = filterAndSortNodes(sampleNodes, "folder", "name", "asc");
  assert.deepEqual(folders.map((n) => n.name), ["Archive", "Photos"]);
});

test("filterAndSortNodes sorts by size descending accurately", () => {
  const bySize = filterAndSortNodes(sampleNodes, "all", "size", "desc");
  assert.equal(bySize[0].name, "Vacation.mp4");
  assert.equal(bySize[1].name, "Podcast.m4a");
  assert.equal(bySize[2].name, "Sunset.jpg");
});

test("computeStorageBreakdown calculates sorted percentages", () => {
  const slices = computeStorageBreakdown([
    { kind: "image", count: 10, bytes: 250 },
    { kind: "video", count: 5, bytes: 750 },
  ]);
  assert.equal(slices[0].kind, "video");
  assert.equal(slices[0].percent, 75);
  assert.equal(slices[1].kind, "image");
  assert.equal(slices[1].percent, 25);
});

test("computeActivitySummary calculates totals, peak, and daily average", () => {
  const summary = computeActivitySummary([
    { day: "2026-12-01", count: 3, bytes: 100 },
    { day: "2026-12-02", count: 7, bytes: 500 },
    { day: "2026-12-03", count: 2, bytes: 300 },
  ]);
  assert.equal(summary.totalBytes, 900);
  assert.equal(summary.totalFiles, 12);
  assert.equal(summary.peakDay, "2026-12-02");
  assert.equal(summary.peakBytes, 500);
  assert.equal(summary.avgDailyBytes, 300);
});

test("timeGreeting maps hours cleanly", () => {
  assert.equal(timeGreeting(9), "Good morning");
  assert.equal(timeGreeting(14), "Good afternoon");
  assert.equal(timeGreeting(21), "Good evening");
});
