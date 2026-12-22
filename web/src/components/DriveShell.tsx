import { useEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion } from "framer-motion";
import {
  ArrowUpDown,
  Boxes,
  ChevronDown,
  ChevronRight,
  CloudDownload,
  CloudUpload,
  Download,
  Ellipsis,
  Film,
  FolderInput,
  FolderOpen,
  FolderPlus,
  HardDrive,
  Home,
  LayoutGrid,
  Link2,
  List as ListIcon,
  LogOut,
  Moon,
  Move,
  PenLine,
  Plus,
  Scissors,
  Search,
  SearchX,
  Send,
  Settings2,
  StickyNote,
  Sun,
  Trash2,
  Upload,
  X,
} from "lucide-react";
import { fetchStorageStats, searchFiles, type Node, type SearchHit, type StorageStats, type User } from "../api";
import {
  filterAndSortNodes,
  type DriveFilterKind,
  type DriveSortDir,
  type DriveSortKey,
} from "../lib/driveUtils";
import { formatBytes, isPreviewable, kindLabel, previewKind } from "../lib/files";
import { useTheme } from "../lib/theme";
import { cn } from "@/lib/utils";
import { BrandMark } from "./BrandMark";
import { CommandPalette } from "./CommandPalette";
import { DriveCard } from "./DriveCard";
import { FileThumb } from "./FileThumb";
import { HomePage } from "./HomePage";
import { PreviewModal } from "./PreviewModal";
import { NoteModal } from "./NoteModal";
import { FetchModal } from "./FetchModal";
import { MoveModal } from "./MoveModal";
import { MediaStudioModal } from "./MediaStudioModal";
import { VideoEditor } from "./editor/VideoEditor";
import { UserMenu } from "./UserMenu";
import { SettingsPage } from "./SettingsPage";
import { S3BucketsPage } from "./S3BucketsPage";
import { isFileDrag, isNodeDrag, readNodeDragData, setNodeDragData } from "../lib/drag";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import { Checkbox } from "./ui/checkbox";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu";
import { Input } from "./ui/input";
import { Separator } from "./ui/separator";
import { Skeleton } from "./ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "./ui/table";
import { TooltipProvider } from "./ui/tooltip";

type Crumb = { id: string; name: string };
type ViewMode = "grid" | "list";
type Section = "drive" | "trash" | "settings" | "buckets" | "dashboard";

type Props = {
  token: string;
  user: User | null;
  section: Section;
  title: string;
  trail: Crumb[];
  items: Node[];
  trashItems: Node[];
  busy: boolean;
  error: string;
  onSectionChange: (section: Section) => void;
  onCrumb: (index: number) => void;
  onOpenFolder: (n: Node) => void;
  onNavigate: (crumbs: Crumb[]) => void;
  onMkdir: () => void;
  onFetchURL: (
    input: { urls: string[]; mode: "video" | "audio"; maxHeight: number | null },
    onProgress?: (p: { progress: number; message: string }) => void,
  ) => Promise<void>;
  onImportURL: (urls: string[]) => Promise<void>;
  onUpload: (files: FileList | File[]) => void;
  onDownload: (id: string) => void;
  onRename: (id: string, name: string) => void;
  onMoveMany: (ids: string[], parentId: string) => Promise<void>;
  onDelete: (id: string) => void;
  onDeleteMany: (ids: string[]) => void;
  onPurge: (id: string) => void;
  onEmptyTrash: () => void;
  onShare: (id: string, name: string) => void;
  onSendTelegram: (id: string, name: string) => void;
  onRefresh: () => void | Promise<void>;
  onDatabaseImported?: () => void;
  onLogout: () => void;
  onClearError: () => void;
  sharedFetchUrl?: string | null;
  onSharedFetchConsumed?: () => void;
};

const FILTER_TABS: { id: DriveFilterKind; label: string }[] = [
  { id: "all", label: "All" },
  { id: "folder", label: "Folders" },
  { id: "image", label: "Images" },
  { id: "video", label: "Videos" },
  { id: "audio", label: "Audio" },
  { id: "doc", label: "Docs" },
];

function locationLabel(path: Crumb[]): string {
  if (path.length <= 1) return "My Drive";
  return path
    .slice(0, -1)
    .map((c) => c.name)
    .join(" / ");
}

export function DriveShell(props: Props) {
  const {
    token,
    user,
    section,
    title,
    trail,
    items,
    trashItems,
    busy,
    error,
    onSectionChange,
    onCrumb,
    onOpenFolder,
    onNavigate,
    onMkdir,
    onFetchURL,
    onImportURL,
    onUpload,
    onDownload,
    onRename,
    onMoveMany,
    onDelete,
    onDeleteMany,
    onPurge,
    onEmptyTrash,
    onShare,
    onSendTelegram,
    onRefresh,
    onDatabaseImported,
    onLogout,
    onClearError,
    sharedFetchUrl,
    onSharedFetchConsumed,
  } = props;

  const trashMode = section === "trash";
  const { preference: themePreference, isDark, setPreference: setThemePreference, toggleTheme } = useTheme();

  const [view, setView] = useState<ViewMode>("grid");
  const [filterKind, setFilterKind] = useState<DriveFilterKind>("all");
  const [sortBy, setSortBy] = useState<DriveSortKey>("name");
  const [sortDir, setSortDir] = useState<DriveSortDir>("asc");
  const [query, setQuery] = useState("");
  const [hits, setHits] = useState<SearchHit[] | null>(null);
  const [searching, setSearching] = useState(false);
  const [searchError, setSearchError] = useState("");
  const [searchAttempt, setSearchAttempt] = useState(0);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [sidebarStats, setSidebarStats] = useState<StorageStats | null>(null);
  const [preview, setPreview] = useState<Node | null>(null);
  const [noteOpen, setNoteOpen] = useState(false);
  const [fetchOpen, setFetchOpen] = useState(false);
  const [fetchBusy, setFetchBusy] = useState(false);
  const [fetchProgress, setFetchProgress] = useState(0);
  const [fetchMessage, setFetchMessage] = useState("");
  const [dockSheet, setDockSheet] = useState<null | "create" | "more">(null);
  const [mediaNode, setMediaNode] = useState<Node | null>(null);
  const [editVideoNode, setEditVideoNode] = useState<Node | null>(null);
  const [pendingFetchUrl, setPendingFetchUrl] = useState("");
  const [dragOver, setDragOver] = useState(false);
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [moveIds, setMoveIds] = useState<string[] | null>(null);
  const [crumbDrop, setCrumbDrop] = useState<number | null>(null);

  const fileInput = useRef<HTMLInputElement>(null);
  const dragDepth = useRef(0);
  const onUploadRef = useRef(onUpload);
  onUploadRef.current = onUpload;
  const searchingMode = query.trim().length >= 2;

  // The shell is a fixed h-dvh app frame with its own internal scroller
  // (below), so the document itself must not scroll — otherwise mobile
  // browser chrome showing/hiding would shift the frame. Dialogs manage
  // body overflow on top of this and restore it.
  useEffect(() => {
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => {
      document.body.style.overflow = prevOverflow;
    };
  }, []);

  useEffect(() => {
    let cancelled = false;
    fetchStorageStats(token, 7)
      .then((s) => {
        if (!cancelled) setSidebarStats(s);
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, [token, items.length, trashItems.length]);

  useEffect(() => {
    if (!sharedFetchUrl?.trim()) return;
    setPendingFetchUrl(sharedFetchUrl.trim());
    setFetchOpen(true);
    setDockSheet(null);
    onSharedFetchConsumed?.();
  }, [sharedFetchUrl, onSharedFetchConsumed]);

  useEffect(() => {
    setPreview((p) => {
      if (!p) return p;
      const fresh = items.find((i) => i.id === p.id) ?? hits?.find((h) => h.id === p.id);
      if (!fresh) return null;
      return fresh.name !== p.name ? fresh : p;
    });
  }, [items, hits]);

  useEffect(() => {
    setSelected((prev) => {
      if (!prev.size) return prev;
      const source = searchingMode ? (hits ?? []) : items;
      const alive = new Set(source.map((i) => i.id));
      const next = new Set([...prev].filter((id) => alive.has(id)));
      return next.size === prev.size ? prev : next;
    });
  }, [items, hits, searchingMode]);

  useEffect(() => {
    setSelected(new Set());
    setFilterKind("all");
  }, [trail, section]);

  useEffect(() => {
    if (!dockSheet) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setDockSheet(null);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [dockSheet]);

  useEffect(() => {
    const q = query.trim();
    setSearchError("");
    if (q.length < 2) {
      setHits(null);
      setSearching(false);
      return;
    }
    let cancelled = false;
    setHits(null);
    setSearching(true);
    const t = window.setTimeout(() => {
      searchFiles(token, q)
        .then((r) => {
          if (!cancelled) setHits(r.items ?? []);
        })
        .catch((err) => {
          if (!cancelled) {
            setHits([]);
            setSearchError(err instanceof Error ? err.message : "Search failed. Try again.");
          }
        })
        .finally(() => {
          if (!cancelled) setSearching(false);
        });
    }, 200);
    return () => {
      cancelled = true;
      window.clearTimeout(t);
    };
  }, [query, token, searchAttempt]);

  useEffect(() => {
    function onEnter(e: DragEvent) {
      if (!isFileDrag(e)) return;
      e.preventDefault();
      dragDepth.current += 1;
      setDragOver(true);
    }
    function onOver(e: DragEvent) {
      if (!isFileDrag(e)) return;
      e.preventDefault();
      if (e.dataTransfer) e.dataTransfer.dropEffect = "copy";
    }
    function onLeave(e: DragEvent) {
      if (!isFileDrag(e)) return;
      e.preventDefault();
      dragDepth.current = Math.max(0, dragDepth.current - 1);
      if (dragDepth.current === 0) setDragOver(false);
    }
    function onDrop(e: DragEvent) {
      if (!isFileDrag(e) || isNodeDrag(e)) return;
      e.preventDefault();
      dragDepth.current = 0;
      setDragOver(false);
      if (e.dataTransfer?.files?.length) onUploadRef.current(e.dataTransfer.files);
    }
    window.addEventListener("dragenter", onEnter);
    window.addEventListener("dragover", onOver);
    window.addEventListener("dragleave", onLeave);
    window.addEventListener("drop", onDrop);
    return () => {
      window.removeEventListener("dragenter", onEnter);
      window.removeEventListener("dragover", onOver);
      window.removeEventListener("dragleave", onLeave);
      window.removeEventListener("drop", onDrop);
    };
  }, []);

  const rawDisplayed = useMemo(() => {
    if (trashMode) return trashItems;
    if (searchingMode) return hits ?? [];
    return items;
  }, [trashMode, searchingMode, hits, items, trashItems]);

  const displayed = useMemo(
    () => filterAndSortNodes(rawDisplayed, trashMode ? "all" : filterKind, sortBy, sortDir),
    [rawDisplayed, trashMode, filterKind, sortBy, sortDir],
  );

  const previewPlaylist = useMemo(
    () => displayed.filter((n) => n.type === "file" && isPreviewable(n.name, n.mime_type, false)),
    [displayed],
  );

  const previewIndex = preview ? previewPlaylist.findIndex((n) => n.id === preview.id) : -1;

  const pathById = useMemo(() => {
    const m = new Map<string, Crumb[]>();
    if (!hits) return m;
    for (const h of hits) m.set(h.id, h.path);
    return m;
  }, [hits]);

  const selectedCount = selected.size;
  const selectionMode = selectedCount > 0;
  const allFilteredSelected = displayed.length > 0 && displayed.every((n) => selected.has(n.id));

  function toggleSelect(id: string) {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }

  function selectAllFiltered() {
    setSelected(new Set(displayed.map((n) => n.id)));
  }

  function clearSelection() {
    setSelected(new Set());
  }

  function openMove(ids: string[]) {
    const unique = [...new Set(ids.filter(Boolean))];
    if (!unique.length) return;
    setMoveIds(unique);
  }

  async function confirmMove(parentId: string) {
    if (!moveIds?.length) return;
    try {
      await onMoveMany(moveIds, parentId);
      setMoveIds(null);
      clearSelection();
    } catch {
      /* surfaced by parent */
    }
  }

  async function dragMove(ids: string[], parentId: string) {
    const filtered = ids.filter((id) => id && id !== parentId);
    if (!filtered.length) return;
    await onMoveMany(filtered, parentId);
    clearSelection();
  }

  function openNode(n: Node) {
    if (trashMode) {
      if (n.type === "file") setPreview(n);
      return;
    }
    if (searchingMode) {
      const path = pathById.get(n.id);
      if (n.type === "folder") {
        if (path?.length) onNavigate(path);
        else onOpenFolder(n);
        setQuery("");
        setHits(null);
        return;
      }
      if (path && path.length > 1) onNavigate(path.slice(0, -1));
      setPreview(n);
      return;
    }
    if (n.type === "folder") onOpenFolder(n);
    else setPreview(n);
  }

  function openSearchHit(hit: SearchHit) {
    onSectionChange("drive");
    if (hit.type === "folder") {
      if (hit.path?.length) onNavigate(hit.path);
      else onOpenFolder(hit);
      return;
    }
    if (hit.path && hit.path.length > 1) {
      onNavigate(hit.path.slice(0, -1));
    } else {
      onCrumb(0);
    }
    setPreview(hit);
  }

  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen((open) => !open);
        return;
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "a" && displayed.length && (section === "drive" || section === "trash")) {
        const tag = (e.target as HTMLElement)?.tagName;
        if (tag === "INPUT" || tag === "TEXTAREA") return;
        e.preventDefault();
        selectAllFiltered();
      }
      if (e.key === "Escape" && selectedCount) clearSelection();
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [displayed, selectedCount, section]);

  const pageTitle = trashMode ? "Trash" : searchingMode ? "Search results" : title;
  const pageMeta = trashMode
    ? `${displayed.length} item${displayed.length === 1 ? "" : "s"}`
    : searching
      ? "Searching…"
      : busy && !searchingMode
        ? "Updating…"
        : selectionMode
          ? `${selectedCount} selected`
          : searchingMode
            ? searchError
              ? ""
              : `${displayed.length} result${displayed.length === 1 ? "" : "s"}`
            : `${displayed.length} item${displayed.length === 1 ? "" : "s"}`;

  function navigateSection(next: Section) {
    onSectionChange(next);
    if (next === "drive") onCrumb(0);
    setQuery("");
    setHits(null);
    setDockSheet(null);
  }

  const navItems: { id: Section; label: string; icon: typeof Home; count?: number }[] = [
    { id: "dashboard", label: "Home", icon: Home },
    { id: "drive", label: "My Drive", icon: HardDrive },
    { id: "buckets", label: "S3 Buckets", icon: Boxes },
    { id: "trash", label: "Trash", icon: Trash2, count: trashItems.length > 0 ? trashItems.length : undefined },
    { id: "settings", label: "Settings", icon: Settings2 },
  ];

  const headerContextTitle =
    section === "dashboard"
      ? "Home"
      : section === "buckets"
        ? "S3 Buckets"
        : section === "settings"
          ? "Settings"
          : section === "trash"
            ? "Trash"
            : null;

  return (
    <TooltipProvider>
      <div className="relative flex h-dvh flex-col overflow-hidden bg-background pt-[env(safe-area-inset-top)] text-foreground">
      <div className="flex min-h-0 flex-1">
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

        {/* Desktop Sidebar Workspace Rail */}
        <aside className="hidden h-full w-[252px] shrink-0 flex-col overflow-y-auto border-r border-border bg-card/70 lg:flex">
          <div className="flex h-14 items-center border-b border-border/60 px-5">
            <button
              type="button"
              onClick={() => navigateSection("dashboard")}
              aria-label="Nimbus home"
              className="rounded-xl focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <BrandMark />
            </button>
          </div>

          <div className="px-4 pb-3 pt-4">
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button className="w-full justify-start gap-2.5" size="default">
                  <Plus className="h-4 w-4" />
                  New & Upload
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" className="w-56">
                <DropdownMenuItem onSelect={() => fileInput.current?.click()}>
                  <CloudUpload className="h-4 w-4 text-primary" /> Upload files
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={onMkdir}>
                  <FolderPlus className="h-4 w-4 text-amber-500" /> New folder
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem onSelect={() => setNoteOpen(true)}>
                  <StickyNote className="h-4 w-4 text-teal-500" /> Quick note
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => setFetchOpen(true)}>
                  <CloudDownload className="h-4 w-4 text-sky-500" /> Fetch from URL
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>

          <nav aria-label="Workspace" className="flex-1 space-y-1 overflow-y-auto px-3 py-1">
            {navItems.map((item) => {
              const active = section === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  aria-current={active ? "page" : undefined}
                  onClick={() => navigateSection(item.id)}
                  className={cn(
                    "relative flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-sm font-medium transition-colors duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                    active ? "text-primary" : "text-muted-foreground hover:bg-muted/70 hover:text-foreground",
                  )}
                >
                  {active && (
                    <motion.span
                      layoutId="nimbus-sidebar-active"
                      transition={{ type: "spring", stiffness: 460, damping: 36 }}
                      className="absolute inset-0 rounded-xl bg-primary/10 dark:bg-primary/15"
                    />
                  )}
                  <item.icon className="relative z-10 h-4 w-4 shrink-0" />
                  <span className="relative z-10 flex-1 truncate text-left">{item.label}</span>
                  {item.count !== undefined && (
                    <span className="relative z-10 font-mono text-xs tabular-nums text-muted-foreground">
                      {item.count}
                    </span>
                  )}
                </button>
              );
            })}
          </nav>

          {/* Compact Sidebar Storage Footer */}
          {sidebarStats && (
            <div className="border-t border-border p-4">
              <div className="flex items-baseline justify-between text-xs">
                <span className="font-medium text-foreground">Cloud storage</span>
                <span className="font-mono tabular-nums text-muted-foreground">
                  {formatBytes(sidebarStats.total_bytes)}
                </span>
              </div>
              <div className="mt-2 flex h-1.5 w-full overflow-hidden rounded-full bg-muted">
                {(sidebarStats.by_kind ?? []).slice(0, 4).map((k, idx) => {
                  const pct =
                    sidebarStats.total_bytes > 0
                      ? Math.max(3, (k.bytes / sidebarStats.total_bytes) * 100)
                      : 0;
                  const colors = ["bg-chart-1", "bg-chart-2", "bg-chart-3", "bg-chart-4"];
                  return <span key={k.kind} style={{ width: `${pct}%` }} className={colors[idx % colors.length]} />;
                })}
              </div>
              <p className="mt-2 text-xs text-muted-foreground tabular-nums">
                {sidebarStats.total_files.toLocaleString()} files · {(sidebarStats.by_channel?.length ?? 0)} channels
              </p>
            </div>
          )}
        </aside>

        {/* Main Workspace Column */}
        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
          {/* Crisp 3-Zone Top Header Bar */}
          <header className="z-30 flex h-14 shrink-0 items-center justify-between gap-4 border-b border-border/80 bg-background/85 px-4 backdrop-blur-xl sm:px-6 lg:px-8">
            {/* Left Zone: Mobile brand or Desktop contextual breadcrumb */}
            <div className="flex min-w-0 flex-1 items-center gap-2">
              <button
                type="button"
                onClick={() => navigateSection("dashboard")}
                aria-label="Nimbus home"
                className="shrink-0 rounded-xl focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring lg:hidden"
              >
                <BrandMark showWordmark />
              </button>

              {headerContextTitle ? (
                <div className="hidden min-w-0 items-center gap-1.5 text-sm lg:flex">
                  <button
                    type="button"
                    onClick={() => navigateSection("dashboard")}
                    className="text-muted-foreground transition-colors hover:text-foreground"
                  >
                    Workspace
                  </button>
                  <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground/50" />
                  <span className="truncate font-medium text-foreground">{headerContextTitle}</span>
                </div>
              ) : (
                <nav className="hidden min-w-0 items-center gap-1 overflow-x-auto lg:flex" aria-label="Breadcrumb">
                  {trail.map((c, i) => (
                    <span key={c.id} className="flex shrink-0 items-center gap-1">
                      {i > 0 && <ChevronRight className="h-3.5 w-3.5 text-muted-foreground/50" />}
                      <button
                        type="button"
                        onClick={() => onCrumb(i)}
                        onDragOver={(e) => {
                          if (!isNodeDrag(e.nativeEvent)) return;
                          e.preventDefault();
                          e.dataTransfer.dropEffect = "move";
                          setCrumbDrop(i);
                        }}
                        onDragLeave={() => setCrumbDrop((v) => (v === i ? null : v))}
                        onDrop={(e) => {
                          if (!isNodeDrag(e.nativeEvent)) return;
                          e.preventDefault();
                          setCrumbDrop(null);
                          const ids = readNodeDragData(e.nativeEvent);
                          if (ids.length) void dragMove(ids, c.id);
                        }}
                        className={cn(
                          "rounded-lg px-2 py-1 text-sm transition-colors whitespace-nowrap",
                          i === trail.length - 1
                            ? "font-medium text-foreground"
                            : "text-muted-foreground hover:bg-muted hover:text-foreground",
                          crumbDrop === i && "bg-primary/15 text-primary",
                        )}
                      >
                        {c.name}
                      </button>
                    </span>
                  ))}
                </nav>
              )}
            </div>

            {/* Center Zone: First-class Command Search Trigger (Desktop / Tablet) */}
            <div className="hidden flex-1 justify-center md:flex">
              <button
                type="button"
                onClick={() => setPaletteOpen(true)}
                aria-label="Search files or open command palette"
                className="flex h-9 w-full max-w-[400px] items-center gap-2.5 rounded-xl border border-border/80 bg-muted/45 px-3.5 text-sm text-muted-foreground transition-all hover:border-foreground/20 hover:bg-muted/75 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <Search className="h-3.5 w-3.5 shrink-0" />
                <span className="flex-1 truncate text-left text-[13px]">Search files, folders, or commands…</span>
                <kbd className="rounded-md border border-border/80 bg-background px-1.5 py-0.5 font-mono text-[11px] font-medium text-muted-foreground">
                  ⌘K
                </kbd>
              </button>
            </div>

            {/* Right Zone: Clean utility cluster */}
            <div className="flex flex-1 shrink-0 items-center justify-end gap-1.5 sm:gap-2">
              <Button
                variant="outline"
                size="icon"
                onClick={() => setPaletteOpen(true)}
                aria-label="Search files or open command palette"
                className="h-9 w-9 rounded-xl border-border/80 bg-card/70 text-muted-foreground hover:text-foreground md:hidden"
              >
                <Search className="h-4 w-4" />
              </Button>

              <Button
                variant="outline"
                size="icon"
                onClick={toggleTheme}
                aria-label={isDark ? "Switch to light mode" : "Switch to dark mode"}
                className="h-9 w-9 rounded-xl border-border/80 bg-card/70 text-muted-foreground hover:text-foreground"
              >
                {isDark ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
              </Button>

              <span aria-hidden className="mx-0.5 hidden h-5 w-px bg-border sm:block" />

              <UserMenu
                token={token}
                user={user}
                onLogout={onLogout}
                themePreference={themePreference}
                onThemeChange={setThemePreference}
              />
            </div>
          </header>

          {/* Main Content Viewport — internal scroller inside the h-dvh shell,
              so the mobile nav (in-flow below) stays glued to the visible
              bottom while mobile browser chrome shows/hides on scroll */}
          <div className="min-h-0 flex-1 overflow-y-auto overscroll-y-contain">
          <main className="mx-auto flex w-full min-w-0 max-w-[1220px] flex-col px-4 pb-[calc(1.5rem+env(safe-area-inset-bottom))] pt-6 sm:px-6 lg:px-8 lg:pb-12">
            {section === "settings" ? (
              <SettingsPage token={token} onDatabaseImported={onDatabaseImported} />
            ) : section === "buckets" ? (
              <S3BucketsPage token={token} />
            ) : section === "dashboard" ? (
              <HomePage
                token={token}
                user={user}
                onOpenFolder={(n) => {
                  onSectionChange("drive");
                  onNavigate([
                    { id: "root", name: "My Drive" },
                    { id: n.id, name: n.name },
                  ]);
                  setQuery("");
                  setHits(null);
                }}
                onOpenDrive={() => navigateSection("drive")}
                onPreview={setPreview}
                onUpload={onUpload}
                onMkdir={onMkdir}
                onFetch={() => setFetchOpen(true)}
                onNote={() => setNoteOpen(true)}
              />
            ) : (
              <motion.div
                key={section}
                initial={{ opacity: 0, y: 4 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ duration: 0.16, ease: [0.16, 1, 0.3, 1] }}
                className="flex min-w-0 flex-1 flex-col"
              >
                {/* Mobile Breadcrumb */}
                {!searchingMode && !trashMode && trail.length > 1 && (
                  <nav className="mb-2 flex max-w-full items-center gap-0.5 overflow-x-auto pb-1 lg:hidden" aria-label="Folder path">
                    {trail.map((c, i) => (
                      <span key={c.id} className="flex shrink-0 items-center gap-0.5">
                        {i > 0 && <ChevronRight className="h-3.5 w-3.5 text-muted-foreground/60" />}
                        <button
                          type="button"
                          onClick={() => onCrumb(i)}
                          className={cn(
                            "rounded-lg px-2 py-1 text-sm font-medium",
                            i === trail.length - 1 ? "text-foreground" : "text-muted-foreground",
                          )}
                        >
                          {c.name}
                        </button>
                      </span>
                    ))}
                  </nav>
                )}

                {/* Drive / Trash Page Header */}
                <div className="mb-5 flex flex-wrap items-end justify-between gap-4 border-b border-border pb-5">
                  <div className="min-w-0">
                    <h1 className="font-display text-balance text-2xl font-bold tracking-tight text-foreground sm:text-[30px]">
                      {pageTitle}
                    </h1>
                    <p className="mt-1 text-sm text-muted-foreground tabular-nums">{pageMeta}</p>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    {trashMode ? (
                      displayed.length > 0 && (
                        <Button variant="destructive" size="sm" disabled={busy} onClick={onEmptyTrash}>
                          <Trash2 className="h-4 w-4" /> Empty trash
                        </Button>
                      )
                    ) : (
                      <>
                        <Button variant="outline" size="sm" disabled={busy || searchingMode} onClick={onMkdir}>
                          <FolderPlus className="h-4 w-4 text-amber-500" />
                          <span className="hidden sm:inline">New folder</span>
                        </Button>
                        <Button variant="outline" size="sm" disabled={busy || searchingMode} onClick={() => setNoteOpen(true)}>
                          <StickyNote className="h-4 w-4 text-teal-500" />
                          <span className="hidden sm:inline">Note</span>
                        </Button>
                        <Button variant="outline" size="sm" disabled={busy || searchingMode} onClick={() => setFetchOpen(true)}>
                          <CloudDownload className="h-4 w-4 text-sky-500" />
                          <span className="hidden sm:inline">Fetch</span>
                        </Button>
                        <Button size="sm" disabled={busy || searchingMode} onClick={() => fileInput.current?.click()}>
                          <Upload className="h-4 w-4" />
                          Upload
                        </Button>
                      </>
                    )}
                  </div>
                </div>

                {/* Toolbar: Inline Search, Type Filters, Sort, Grid/List Switch */}
                <div className="mb-5 flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
                  <div className="flex flex-wrap items-center gap-2">
                    {!trashMode && (
                      <div className="relative w-full sm:w-64">
                        <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                        <Input
                          id="drive-search"
                          placeholder="Filter or search drive…"
                          value={query}
                          onChange={(e) => setQuery(e.target.value)}
                          className="h-9 rounded-xl bg-card pl-9 pr-8 text-sm shadow-none"
                          aria-label="Search your drive"
                        />
                        {query && (
                          <button
                            type="button"
                            aria-label="Clear search"
                            onClick={() => {
                              setQuery("");
                              setHits(null);
                            }}
                            className="absolute right-1.5 top-1/2 grid h-6 w-6 -translate-y-1/2 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"
                          >
                            <X className="h-3.5 w-3.5" />
                          </button>
                        )}
                      </div>
                    )}

                    {!trashMode && (
                      <div
                        className="flex items-center gap-0.5 overflow-x-auto rounded-xl border border-border bg-muted/50 p-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
                        role="group"
                        aria-label="Filter by file type"
                      >
                        {FILTER_TABS.map((tab) => {
                          const active = filterKind === tab.id;
                          return (
                            <button
                              key={tab.id}
                              type="button"
                              aria-pressed={active}
                              onClick={() => setFilterKind(tab.id)}
                              className={cn(
                                "rounded-lg px-2.5 py-1 text-xs font-medium whitespace-nowrap shrink-0 transition-colors",
                                active
                                  ? "bg-card text-foreground shadow-xs"
                                  : "text-muted-foreground hover:text-foreground",
                              )}
                            >
                              {tab.label}
                            </button>
                          );
                        })}
                      </div>
                    )}
                  </div>

                  <div className="flex items-center justify-between gap-2 sm:justify-end">
                    <div className="flex items-center gap-1.5">
                      <div className="relative">
                        <select
                          aria-label="Sort files by"
                          value={sortBy}
                          onChange={(e) => setSortBy(e.target.value as DriveSortKey)}
                          className="h-9 appearance-none rounded-xl border border-border bg-card pl-3 pr-8 text-xs font-medium text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                        >
                          <option value="name">Sort: Name</option>
                          <option value="size">Sort: Size</option>
                          <option value="type">Sort: Type</option>
                        </select>
                        <ChevronDown className="pointer-events-none absolute right-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                      </div>
                      <Button
                        variant="outline"
                        size="icon-sm"
                        aria-label={`Sort direction: ${sortDir === "asc" ? "ascending" : "descending"}`}
                        onClick={() => setSortDir((d) => (d === "asc" ? "desc" : "asc"))}
                        className="h-9 w-9 rounded-xl"
                      >
                        <ArrowUpDown className="h-3.5 w-3.5" />
                      </Button>
                    </div>

                    <div className="inline-flex rounded-xl border border-border bg-muted/50 p-1" role="group" aria-label="View mode">
                      <button
                        type="button"
                        aria-label="Grid view"
                        aria-pressed={view === "grid"}
                        onClick={() => setView("grid")}
                        className={cn(
                          "flex items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-medium transition-colors whitespace-nowrap",
                          view === "grid"
                            ? "bg-card text-foreground shadow-xs"
                            : "text-muted-foreground hover:text-foreground",
                        )}
                      >
                        <LayoutGrid className="h-3.5 w-3.5" />
                        <span className="hidden sm:inline">Grid</span>
                      </button>
                      <button
                        type="button"
                        aria-label="List view"
                        aria-pressed={view === "list"}
                        onClick={() => setView("list")}
                        className={cn(
                          "flex items-center gap-1.5 rounded-lg px-2.5 py-1 text-xs font-medium transition-colors whitespace-nowrap",
                          view === "list"
                            ? "bg-card text-foreground shadow-xs"
                            : "text-muted-foreground hover:text-foreground",
                        )}
                      >
                        <ListIcon className="h-3.5 w-3.5" />
                        <span className="hidden sm:inline">List</span>
                      </button>
                    </div>
                  </div>
                </div>

                {error && (
                  <Alert variant="destructive" className="mb-4">
                    <AlertDescription className="flex w-full items-center justify-between gap-2">
                      <span>{error}</span>
                      <Button variant="ghost" size="sm" onClick={onClearError} className="shrink-0">
                        Dismiss
                      </Button>
                    </AlertDescription>
                  </Alert>
                )}

                {/* File Surface */}
                <section
                  className={cn(
                    "relative min-h-[300px] flex-1 rounded-2xl transition-colors",
                    dragOver && "bg-primary/5 ring-2 ring-primary/40",
                  )}
                >
                  {dragOver && !searchingMode && (
                    <div className="pointer-events-none absolute inset-0 z-10 grid place-content-center gap-2 rounded-2xl border-2 border-dashed border-primary bg-background/90 text-center backdrop-blur-sm">
                      <CloudUpload className="mx-auto h-8 w-8 text-primary" />
                      <strong className="font-display text-base font-semibold">Drop files to upload</strong>
                      <span className="text-xs text-muted-foreground">Uploading directly into {title}</span>
                    </div>
                  )}

                  {(busy && items.length === 0 && !searchingMode) || (searching && searchingMode && hits === null) ? (
                    <div className="grid grid-cols-[repeat(auto-fill,minmax(200px,1fr))] gap-4" aria-busy="true">
                      {Array.from({ length: 8 }).map((_, i) => (
                        <div key={i} className="space-y-2.5 rounded-2xl border border-border bg-card p-2">
                          <Skeleton className="aspect-[16/10] w-full rounded-xl" />
                          <Skeleton className="h-4 w-3/4" />
                          <Skeleton className="h-3 w-1/2" />
                        </div>
                      ))}
                    </div>
                  ) : displayed.length === 0 ? (
                    <div className="grid place-items-center gap-3 rounded-2xl border border-dashed border-border bg-card/50 px-6 py-16 text-center">
                      <span className="grid h-12 w-12 place-items-center rounded-2xl border border-border bg-muted/60 text-muted-foreground">
                        {searchingMode || filterKind !== "all" ? (
                          <SearchX className="h-5 w-5" />
                        ) : (
                          <FolderOpen className="h-5 w-5" />
                        )}
                      </span>
                      <div className="space-y-1">
                        <h2 className="font-display text-lg font-semibold text-foreground">
                          {trashMode
                            ? "Trash is empty"
                            : searchingMode
                              ? searchError
                                ? "Search unavailable"
                                : "No results found"
                              : filterKind !== "all"
                                ? "No matching items"
                                : "This folder is empty"}
                        </h2>
                        <p className="max-w-sm text-sm text-muted-foreground">
                          {trashMode
                            ? "Deleted files and folders stay here until you clear them."
                            : searchingMode
                              ? searchError || `Nothing matched “${query.trim()}”. Try a different keyword.`
                              : filterKind !== "all"
                                ? "Try switching back to All to see every item in this folder."
                                : "Drop files here, create a folder, or fetch from a link to get started."}
                        </p>
                      </div>
                      {filterKind !== "all" && !trashMode && !searchingMode && (
                        <Button variant="outline" size="sm" onClick={() => setFilterKind("all")}>
                          Show all items
                        </Button>
                      )}
                      {searchingMode && !trashMode && searchError && (
                        <Button variant="outline" size="sm" onClick={() => setSearchAttempt((n) => n + 1)}>
                          Try again
                        </Button>
                      )}
                      {!searchingMode && !trashMode && filterKind === "all" && (
                        <div className="mt-1 flex flex-wrap justify-center gap-2">
                          <Button size="sm" onClick={() => fileInput.current?.click()}>
                            <Upload className="h-4 w-4" /> Upload files
                          </Button>
                          <Button variant="outline" size="sm" onClick={onMkdir}>
                            New folder
                          </Button>
                          <Button variant="outline" size="sm" onClick={() => setFetchOpen(true)}>
                            Fetch link
                          </Button>
                        </div>
                      )}
                    </div>
                  ) : view === "grid" ? (
                    <ul className="grid grid-cols-[repeat(auto-fill,minmax(205px,1fr))] gap-4">
                      {displayed.map((n) => (
                        <li key={n.id} className="min-w-0">
                          <DriveCard
                            token={token}
                            node={n}
                            trashMode={trashMode}
                            movable={!searchingMode}
                            dropTarget={!searchingMode}
                            selected={selected.has(n.id)}
                            selectionMode={selectionMode}
                            subtitle={searchingMode ? locationLabel(pathById.get(n.id) ?? []) : undefined}
                            dragIds={selected.has(n.id) && selectionMode ? Array.from(selected) : [n.id]}
                            onOpen={() => openNode(n)}
                            onToggleSelect={() => toggleSelect(n.id)}
                            onRename={() => onRename(n.id, n.name)}
                            onMove={() => openMove(selected.has(n.id) && selectionMode ? Array.from(selected) : [n.id])}
                            onDownload={() => onDownload(n.id)}
                            onDelete={() => onDelete(n.id)}
                            onPurge={() => onPurge(n.id)}
                            onShare={() => onShare(n.id, n.name)}
                            onSendTelegram={() => onSendTelegram(n.id, n.name)}
                            onMediaStudio={() => setMediaNode(n)}
                            onEditVideo={() => setEditVideoNode(n)}
                            onDragMove={(ids) => void dragMove(ids, n.id)}
                          />
                        </li>
                      ))}
                    </ul>
                  ) : (
                    <Table>
                      <TableHeader>
                        <TableRow>
                          <TableHead className="w-10">
                            <span
                              className={cn(
                                "block transition-opacity",
                                selectionMode ? "opacity-100" : "opacity-0 focus-within:opacity-100 hover:opacity-100",
                              )}
                            >
                              <Checkbox
                                checked={allFilteredSelected}
                                onCheckedChange={() => (allFilteredSelected ? clearSelection() : selectAllFiltered())}
                                aria-label="Select all"
                              />
                            </span>
                          </TableHead>
                          <TableHead>Name</TableHead>
                          {searchingMode && <TableHead className="hidden md:table-cell">Location</TableHead>}
                          <TableHead className="hidden sm:table-cell">Type</TableHead>
                          <TableHead className="hidden text-right md:table-cell">Size</TableHead>
                          <TableHead className="w-16 text-right">Actions</TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {displayed.map((n) => {
                          const kind = previewKind(n.name, n.mime_type, n.type === "folder");
                          const isSelected = selected.has(n.id);
                          return (
                            <TableRow
                              key={n.id}
                              className="group"
                              data-state={isSelected ? "selected" : undefined}
                              draggable={!trashMode && !searchingMode}
                              onDragStart={(e) => {
                                if (trashMode || searchingMode) return;
                                const ids = isSelected && selectionMode ? Array.from(selected) : [n.id];
                                setNodeDragData(e.nativeEvent, ids);
                              }}
                              onDragOver={(e) => {
                                if (trashMode || searchingMode || n.type !== "folder" || !isNodeDrag(e.nativeEvent)) return;
                                e.preventDefault();
                                e.dataTransfer.dropEffect = "move";
                              }}
                              onDrop={(e) => {
                                if (trashMode || searchingMode || n.type !== "folder" || !isNodeDrag(e.nativeEvent)) return;
                                e.preventDefault();
                                const ids = readNodeDragData(e.nativeEvent).filter((id) => id !== n.id);
                                if (ids.length) void dragMove(ids, n.id);
                              }}
                            >
                              <TableCell>
                                <span
                                  className={cn(
                                    "block transition-opacity",
                                    selectionMode || isSelected ? "opacity-100" : "opacity-0 focus-within:opacity-100 group-hover:opacity-100",
                                  )}
                                >
                                  <Checkbox
                                    checked={isSelected}
                                    onCheckedChange={() => toggleSelect(n.id)}
                                    aria-label={`Select ${n.name}`}
                                  />
                                </span>
                              </TableCell>
                              <TableCell>
                                <button
                                  type="button"
                                  onClick={() => openNode(n)}
                                  className="flex min-w-0 max-w-[400px] items-center gap-3 rounded-lg text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                                >
                                  <FileThumb
                                    token={token}
                                    id={n.id}
                                    name={n.name}
                                    mime={n.mime_type}
                                    isFolder={n.type === "folder"}
                                    compact
                                  />
                                  <span className="truncate text-sm font-medium text-foreground" title={n.name}>
                                    {n.name}
                                  </span>
                                </button>
                              </TableCell>
                              {searchingMode && (
                                <TableCell
                                  className="hidden max-w-[180px] truncate text-xs text-muted-foreground md:table-cell"
                                  title={locationLabel(pathById.get(n.id) ?? [])}
                                >
                                  {locationLabel(pathById.get(n.id) ?? [])}
                                </TableCell>
                              )}
                              <TableCell className="hidden text-xs capitalize text-muted-foreground sm:table-cell">
                                {n.type === "folder" ? "Folder" : kindLabel(kind)}
                              </TableCell>
                              <TableCell className="hidden text-right font-mono text-xs tabular-nums text-muted-foreground md:table-cell">
                                {n.type === "folder" ? "—" : formatBytes(n.size)}
                              </TableCell>
                              <TableCell>
                                <div className="flex justify-end">
                                  {trashMode ? (
                                    <DropdownMenu>
                                      <DropdownMenuTrigger asChild>
                                        <Button variant="ghost" size="icon-sm" aria-label={`Actions for ${n.name}`}>
                                          <Ellipsis className="h-4 w-4" />
                                        </Button>
                                      </DropdownMenuTrigger>
                                      <DropdownMenuContent align="end">
                                        <DropdownMenuItem
                                          className="text-destructive focus:text-destructive"
                                          onClick={() => onPurge(n.id)}
                                        >
                                          <Trash2 className="h-4 w-4" /> Delete forever
                                        </DropdownMenuItem>
                                      </DropdownMenuContent>
                                    </DropdownMenu>
                                  ) : (
                                    <DropdownMenu>
                                      <DropdownMenuTrigger asChild>
                                        <Button variant="ghost" size="icon-sm" aria-label={`Actions for ${n.name}`}>
                                          <Ellipsis className="h-4 w-4" />
                                        </Button>
                                      </DropdownMenuTrigger>
                                      <DropdownMenuContent align="end" className="w-48">
                                        {n.type === "file" && (
                                          <DropdownMenuItem onClick={() => onDownload(n.id)}>
                                            <Download className="h-4 w-4" /> Download
                                          </DropdownMenuItem>
                                        )}
                                        <DropdownMenuItem
                                          onClick={() =>
                                            openMove(isSelected && selectionMode ? Array.from(selected) : [n.id])
                                          }
                                        >
                                          <Move className="h-4 w-4" /> Move
                                        </DropdownMenuItem>
                                        <DropdownMenuItem onClick={() => onRename(n.id, n.name)}>
                                          <PenLine className="h-4 w-4" /> Rename
                                        </DropdownMenuItem>
                                        {n.type === "file" && (
                                          <>
                                            <DropdownMenuSeparator />
                                            <DropdownMenuItem onClick={() => onShare(n.id, n.name)}>
                                              <Link2 className="h-4 w-4" /> Share
                                            </DropdownMenuItem>
                                            <DropdownMenuItem onClick={() => onSendTelegram(n.id, n.name)}>
                                              <Send className="h-4 w-4" /> Send to Telegram
                                            </DropdownMenuItem>
                                            <DropdownMenuItem onClick={() => setMediaNode(n)}>
                                              <Film className="h-4 w-4" /> Media Studio
                                            </DropdownMenuItem>
                                            {(kind === "video" || kind === "image") && (
                                              <DropdownMenuItem onClick={() => setEditVideoNode(n)}>
                                                <Scissors className="h-4 w-4" /> Edit media
                                              </DropdownMenuItem>
                                            )}
                                          </>
                                        )}
                                        <DropdownMenuSeparator />
                                        <DropdownMenuItem
                                          className="text-destructive focus:text-destructive"
                                          onClick={() => onDelete(n.id)}
                                        >
                                          <Trash2 className="h-4 w-4" /> Move to trash
                                        </DropdownMenuItem>
                                      </DropdownMenuContent>
                                    </DropdownMenu>
                                  )}
                                </div>
                              </TableCell>
                            </TableRow>
                          );
                        })}
                      </TableBody>
                    </Table>
                  )}
                </section>
              </motion.div>
            )}
          </main>
          </div>
        </div>
      </div>

        {/* Floating Selection Bar */}
        <AnimatePresence>
          {selectionMode && !trashMode && (
            <motion.div
              initial={{ opacity: 0, y: 16, scale: 0.96 }}
              animate={{ opacity: 1, y: 0, scale: 1 }}
              exit={{ opacity: 0, y: 12, scale: 0.96 }}
              transition={{ duration: 0.16, ease: [0.16, 1, 0.3, 1] }}
              role="toolbar"
              aria-label="Selection actions"
              className="absolute bottom-[calc(5rem+env(safe-area-inset-bottom))] left-1/2 z-40 flex -translate-x-1/2 items-center gap-1 rounded-2xl border border-border bg-foreground px-2 py-1.5 text-background shadow-xl lg:bottom-6"
            >
              <span className="px-2.5 text-xs font-semibold tabular-nums whitespace-nowrap">
                {selectedCount} selected
              </span>
              <button
                type="button"
                onClick={clearSelection}
                className="rounded-xl px-2.5 py-1.5 text-xs font-medium transition-colors hover:bg-background/15 whitespace-nowrap"
              >
                Clear
              </button>
              <button
                type="button"
                onClick={allFilteredSelected ? clearSelection : selectAllFiltered}
                className="rounded-xl px-2.5 py-1.5 text-xs font-medium transition-colors hover:bg-background/15 whitespace-nowrap"
              >
                {allFilteredSelected ? "Deselect all" : "Select all"}
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => openMove(Array.from(selected))}
                className="flex items-center gap-1.5 rounded-xl bg-background/15 px-3 py-1.5 text-xs font-semibold transition-colors hover:bg-background/25 disabled:opacity-50 whitespace-nowrap"
              >
                <FolderInput className="h-3.5 w-3.5" /> Move
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => onDeleteMany(Array.from(selected))}
                className="flex items-center gap-1.5 rounded-xl bg-destructive px-3 py-1.5 text-xs font-semibold text-destructive-foreground transition-colors hover:bg-destructive/90 disabled:opacity-50 whitespace-nowrap"
              >
                <Trash2 className="h-3.5 w-3.5" /> Delete
              </button>
            </motion.div>
          )}
        </AnimatePresence>

        {/* Mobile Bottom Navigation Bar (hidden on lg+ where desktop sidebar is active) */}
        <nav
          aria-label="Mobile navigation"
          className="relative z-40 flex min-h-14 shrink-0 items-center justify-around border-t border-border bg-card/95 px-2 pb-[env(safe-area-inset-bottom)] backdrop-blur-md lg:hidden"
        >
          <button
            type="button"
            aria-label="Home"
            aria-current={section === "dashboard" ? "page" : undefined}
            onClick={() => navigateSection("dashboard")}
            className={cn(
              "flex flex-col items-center gap-0.5 rounded-lg px-3 py-1 text-[11px] font-medium transition-colors",
              section === "dashboard" ? "text-primary" : "text-muted-foreground",
            )}
          >
            <Home className="h-4.5 w-4.5" />
            <span>Home</span>
          </button>
          <button
            type="button"
            aria-label="Drive"
            aria-current={section === "drive" ? "page" : undefined}
            onClick={() => navigateSection("drive")}
            className={cn(
              "flex flex-col items-center gap-0.5 rounded-lg px-3 py-1 text-[11px] font-medium transition-colors",
              section === "drive" ? "text-primary" : "text-muted-foreground",
            )}
          >
            <HardDrive className="h-4.5 w-4.5" />
            <span>Drive</span>
          </button>
          <button
            type="button"
            aria-expanded={dockSheet === "create"}
            aria-label={dockSheet === "create" ? "Close create menu" : "Create or upload"}
            onClick={() => setDockSheet((s) => (s === "create" ? null : "create"))}
            className="grid h-10 w-10 place-items-center rounded-xl bg-primary text-primary-foreground shadow-sm transition-transform active:scale-95"
          >
            {dockSheet === "create" ? <X className="h-5 w-5" /> : <Plus className="h-5 w-5" />}
          </button>
          <button
            type="button"
            aria-label="Trash"
            aria-current={section === "trash" ? "page" : undefined}
            onClick={() => navigateSection("trash")}
            className={cn(
              "flex flex-col items-center gap-0.5 rounded-lg px-3 py-1 text-[11px] font-medium transition-colors",
              section === "trash" ? "text-primary" : "text-muted-foreground",
            )}
          >
            <Trash2 className="h-4.5 w-4.5" />
            <span>Trash</span>
          </button>
          <button
            type="button"
            aria-label="More"
            aria-expanded={dockSheet === "more"}
            onClick={() => setDockSheet((s) => (s === "more" ? null : "more"))}
            className={cn(
              "flex flex-col items-center gap-0.5 rounded-lg px-3 py-1 text-[11px] font-medium transition-colors",
              dockSheet === "more" || section === "settings" || section === "buckets"
                ? "text-primary"
                : "text-muted-foreground",
            )}
          >
            <Ellipsis className="h-4.5 w-4.5" />
            <span>More</span>
          </button>
        </nav>

        {/* Mobile Action Sheets */}
        <AnimatePresence>
          {dockSheet && (
            <div className="fixed inset-0 z-50 lg:hidden">
              <motion.button
                initial={{ opacity: 0 }}
                animate={{ opacity: 1 }}
                exit={{ opacity: 0 }}
                type="button"
                className="absolute inset-0 bg-black/40 backdrop-blur-[2px]"
                aria-label="Close menu"
                onClick={() => setDockSheet(null)}
              />
              <motion.div
                initial={{ opacity: 0, y: 20 }}
                animate={{ opacity: 1, y: 0 }}
                exit={{ opacity: 0, y: 16 }}
                transition={{ duration: 0.16, ease: [0.16, 1, 0.3, 1] }}
                className="absolute inset-x-3 bottom-[calc(4rem+env(safe-area-inset-bottom))] mx-auto grid max-w-[400px] gap-1 rounded-2xl border border-border bg-popover p-2 shadow-xl"
                role="menu"
              >
                {dockSheet === "create" ? (
                  [
                    {
                      id: "upload",
                      title: "Upload files",
                      sub: "Photos, videos, documents",
                      icon: CloudUpload,
                      run: () => {
                        fileInput.current?.click();
                        setDockSheet(null);
                      },
                    },
                    {
                      id: "folder",
                      title: "New folder",
                      sub: "Organize your drive",
                      icon: FolderPlus,
                      run: () => {
                        setDockSheet(null);
                        onMkdir();
                      },
                    },
                    {
                      id: "note",
                      title: "Quick note",
                      sub: "Save markdown or plain text",
                      icon: StickyNote,
                      run: () => {
                        setDockSheet(null);
                        setNoteOpen(true);
                      },
                    },
                    {
                      id: "fetch",
                      title: "Fetch from URL",
                      sub: "Import web media directly",
                      icon: CloudDownload,
                      run: () => {
                        setDockSheet(null);
                        setFetchOpen(true);
                      },
                    },
                  ].map((a) => (
                    <button
                      key={a.id}
                      type="button"
                      role="menuitem"
                      onClick={a.run}
                      className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-left transition-colors hover:bg-muted"
                    >
                      <span className="grid h-9 w-9 place-items-center rounded-xl bg-muted text-foreground">
                        <a.icon className="h-4 w-4" />
                      </span>
                      <span className="grid">
                        <strong className="text-sm font-medium">{a.title}</strong>
                        <small className="text-xs text-muted-foreground">{a.sub}</small>
                      </span>
                    </button>
                  ))
                ) : (
                  <>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => navigateSection("buckets")}
                      className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-left transition-colors hover:bg-muted"
                    >
                      <span className="grid h-9 w-9 place-items-center rounded-xl bg-muted">
                        <Boxes className="h-4 w-4" />
                      </span>
                      <span className="grid">
                        <strong className="text-sm font-medium">S3 Buckets</strong>
                        <small className="text-xs text-muted-foreground">Object storage gateway</small>
                      </span>
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => navigateSection("settings")}
                      className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-left transition-colors hover:bg-muted"
                    >
                      <span className="grid h-9 w-9 place-items-center rounded-xl bg-muted">
                        <Settings2 className="h-4 w-4" />
                      </span>
                      <span className="grid">
                        <strong className="text-sm font-medium">Settings</strong>
                        <small className="text-xs text-muted-foreground">API keys, security & backups</small>
                      </span>
                    </button>
                    <Separator className="my-1" />
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setDockSheet(null);
                        onLogout();
                      }}
                      className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-left text-destructive transition-colors hover:bg-destructive/10"
                    >
                      <span className="grid h-9 w-9 place-items-center rounded-xl bg-destructive/10">
                        <LogOut className="h-4 w-4" />
                      </span>
                      <span className="grid">
                        <strong className="text-sm font-medium">Sign out</strong>
                        <small className="text-xs opacity-80">End this session</small>
                      </span>
                    </button>
                  </>
                )}
              </motion.div>
            </div>
          )}
        </AnimatePresence>

        {/* Global Command Palette (⌘K) */}
        <CommandPalette
          open={paletteOpen}
          onOpenChange={setPaletteOpen}
          token={token}
          isDark={isDark}
          onToggleTheme={toggleTheme}
          onNavigateSection={navigateSection}
          onSelectHit={openSearchHit}
          onUpload={() => fileInput.current?.click()}
          onMkdir={onMkdir}
          onNote={() => setNoteOpen(true)}
          onFetch={() => setFetchOpen(true)}
        />

        {moveIds && (
          <MoveModal
            token={token}
            busy={busy}
            count={moveIds.length}
            excludeIds={moveIds}
            onClose={() => setMoveIds(null)}
            onConfirm={(parentId) => void confirmMove(parentId)}
          />
        )}

        {noteOpen && (
          <NoteModal
            busy={busy}
            onClose={() => setNoteOpen(false)}
            onSave={(name, body) => {
              const file = new File([body], name, { type: "text/plain;charset=utf-8" });
              setNoteOpen(false);
              onUpload([file]);
            }}
          />
        )}

        {fetchOpen && (
          <FetchModal
            busy={fetchBusy}
            progress={fetchProgress}
            message={fetchMessage}
            initialUrl={pendingFetchUrl}
            onClose={() => {
              if (!fetchBusy) {
                setFetchOpen(false);
                setPendingFetchUrl("");
              }
            }}
            onFetch={async (input) => {
              setFetchBusy(true);
              setFetchProgress(0);
              setFetchMessage("Starting…");
              try {
                await onFetchURL(input, ({ progress, message }) => {
                  setFetchProgress(progress);
                  setFetchMessage(message);
                });
                setFetchOpen(false);
              } catch (e) {
                setFetchMessage((e as Error).message);
              } finally {
                setFetchBusy(false);
              }
            }}
            onImport={async (importUrl) => {
              setFetchBusy(true);
              setFetchProgress(0);
              setFetchMessage("Importing…");
              try {
                await onImportURL(importUrl);
                setFetchOpen(false);
              } catch (e) {
                setFetchMessage((e as Error).message);
              } finally {
                setFetchBusy(false);
              }
            }}
          />
        )}

        {preview && (
          <PreviewModal
            token={token}
            node={preview}
            playlist={previewPlaylist}
            index={previewIndex}
            onNavigate={(i) => setPreview(previewPlaylist[i] ?? null)}
            onClose={() => setPreview(null)}
            onDownload={() => onDownload(preview.id)}
            onRename={() => onRename(preview.id, preview.name)}
            onShare={() => onShare(preview.id, preview.name)}
            onSendTelegram={() => onSendTelegram(preview.id, preview.name)}
            onMediaStudio={() => {
              setMediaNode(preview);
              setPreview(null);
            }}
            onEditVideo={() => {
              setEditVideoNode(preview);
              setPreview(null);
            }}
            onDelete={() => {
              onDelete(preview.id);
              setPreview(null);
            }}
          />
        )}

        {mediaNode && (
          <MediaStudioModal
            token={token}
            node={mediaNode}
            busy={busy}
            onClose={() => setMediaNode(null)}
            onDone={() => {
              void onRefresh();
            }}
          />
        )}

        {editVideoNode && (
          <VideoEditor
            token={token}
            node={editVideoNode}
            onClose={() => setEditVideoNode(null)}
            onDone={() => {
              setEditVideoNode(null);
              void onRefresh();
            }}
          />
        )}
      </div>
    </TooltipProvider>
  );
}
