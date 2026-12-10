import { useEffect, useMemo, useRef, useState } from "react";
import {
  Boxes,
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
  LayoutDashboard,
  LayoutGrid,
  Link2,
  List as ListIcon,
  LogOut,
  Move,
  PenLine,
  Plus,
  Scissors,
  Search,
  SearchX,
  Send,
  Settings2,
  StickyNote,
  Trash2,
  Upload,
  X,
} from "lucide-react";
import { searchFiles, type Node, type SearchHit, type User } from "../api";
import { formatBytes, isPreviewable, previewKind } from "../lib/files";
import { HomePage } from "./HomePage";
import { cn } from "@/lib/utils";
import { BrandMark } from "./BrandMark";
import { DriveCard } from "./DriveCard";
import { FileThumb } from "./FileThumb";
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
import { Card } from "./ui/card";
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

  const [view, setView] = useState<ViewMode>("list");
  const [query, setQuery] = useState("");
  const [hits, setHits] = useState<SearchHit[] | null>(null);
  const [searching, setSearching] = useState(false);
  const [searchError, setSearchError] = useState("");
  const [searchAttempt, setSearchAttempt] = useState(0);
  const [preview, setPreview] = useState<Node | null>(null);
  const [noteOpen, setNoteOpen] = useState(false);
  const [fetchOpen, setFetchOpen] = useState(false);
  const [fetchBusy, setFetchBusy] = useState(false);
  const [fetchProgress, setFetchProgress] = useState(0);
  const [fetchMessage, setFetchMessage] = useState("");
  const [dockSheet, setDockSheet] = useState<null | "create" | "more">(null);
  const [dockHidden, setDockHidden] = useState(false);
  const [mediaNode, setMediaNode] = useState<Node | null>(null);
  const [editVideoNode, setEditVideoNode] = useState<Node | null>(null);
  const [pendingFetchUrl, setPendingFetchUrl] = useState("");
  const lastScrollY = useRef(0);
  const searchingMode = query.trim().length >= 2;

  useEffect(() => {
    if (!sharedFetchUrl?.trim()) return;
    setPendingFetchUrl(sharedFetchUrl.trim());
    setFetchOpen(true);
    setDockSheet(null);
    onSharedFetchConsumed?.();
  }, [sharedFetchUrl, onSharedFetchConsumed]);
  const [dragOver, setDragOver] = useState(false);
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [moveIds, setMoveIds] = useState<string[] | null>(null);
  const [crumbDrop, setCrumbDrop] = useState<number | null>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const dragDepth = useRef(0);
  const onUploadRef = useRef(onUpload);
  onUploadRef.current = onUpload;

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
  }, [trail]);

  useEffect(() => {
    if (!dockSheet) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setDockSheet(null);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [dockSheet]);

  useEffect(() => {
    if (dockSheet) setDockHidden(false);
  }, [dockSheet]);

  useEffect(() => {
    lastScrollY.current = window.scrollY || document.documentElement.scrollTop || 0;
    const onScroll = () => {
      const y = window.scrollY || document.documentElement.scrollTop || 0;
      const delta = y - lastScrollY.current;
      lastScrollY.current = y;
      if (dockSheet) {
        setDockHidden(false);
        return;
      }
      if (y < 40) {
        setDockHidden(false);
        return;
      }
      if (delta > 10) setDockHidden(true);
      else if (delta < -10) setDockHidden(false);
    };
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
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
    }, 220);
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

  const displayed = useMemo(() => {
    if (trashMode) return trashItems;
    if (searchingMode) return hits ?? [];
    return items;
  }, [trashMode, searchingMode, hits, items, trashItems]);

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
  const allFilteredSelected =
    displayed.length > 0 && displayed.every((n) => selected.has(n.id));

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

  useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "a" && displayed.length) {
        const tag = (e.target as HTMLElement)?.tagName;
        if (tag === "INPUT" || tag === "TEXTAREA") return;
        e.preventDefault();
        selectAllFiltered();
      }
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        const el = document.getElementById("drive-search") as HTMLInputElement | null;
        if (el && !el.disabled) { e.preventDefault(); el.focus(); el.select(); }
      }
      const targetId = (e.target as HTMLElement)?.id ?? "";
      if (e.key === "/" && !targetId.startsWith("drive-search")) {
        const tag = (e.target as HTMLElement)?.tagName;
        if (tag !== "INPUT" && tag !== "TEXTAREA" && tag !== "SELECT" && !(e.target as HTMLElement)?.isContentEditable) {
          const el = (document.getElementById("drive-search") ?? document.getElementById("drive-search-mobile")) as HTMLInputElement | null;
          if (el && !el.disabled) { e.preventDefault(); el.focus(); }
        }
      }
      if (e.key === "Escape" && targetId.startsWith("drive-search") && query) {
        setQuery("");
        setHits(null);
      }
      if (e.key === "Escape" && selectedCount) clearSelection();
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [displayed, selectedCount, query]);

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
          ? searchError ? "" : `${displayed.length} result${displayed.length === 1 ? "" : "s"}`
          : `${displayed.length} item${displayed.length === 1 ? "" : "s"}`;

  function goDrive() {
    onSectionChange("drive");
    onCrumb(0);
    setQuery("");
    setHits(null);
  }

  function goTrash() {
    onSectionChange("trash");
    setQuery("");
    setHits(null);
  }

  function goHome() {
    onSectionChange("dashboard");
    setQuery("");
    setHits(null);
  }


  return (
    <TooltipProvider>
      <div className="flex min-h-dvh flex-col bg-background">
        {/* Personal OS top bar */}
        <header className="sticky top-0 z-40 border-b bg-background/80 backdrop-blur-md">
          <div className="mx-auto flex h-16 w-full max-w-[1180px] items-center gap-3 px-4 sm:px-6">
            <button
              type="button"
              onClick={goHome}
              aria-label="Nimbus home"
              className="shrink-0 rounded-xl focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <BrandMark />
            </button>
            {(section === "drive" || section === "trash") && (
              <div className="relative mx-auto hidden w-full max-w-xl flex-1 md:block">
                <Search className="pointer-events-none absolute left-3.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                <Input
                  id="drive-search"
                  placeholder={trashMode ? "Trash isn’t searchable" : "Search Nimbus…"}
                  value={query}
                  disabled={trashMode}
                  onChange={(e) => setQuery(e.target.value)}
                  className="h-11 rounded-full bg-muted/60 pl-10 pr-14 shadow-none transition-colors focus-visible:bg-card"
                  aria-label="Search your drive"
                />
                {!query && (
                  <kbd aria-hidden className="pointer-events-none absolute right-3.5 top-1/2 hidden -translate-y-1/2 items-center gap-0.5 rounded-md border bg-background/70 px-1.5 py-0.5 font-mono text-[10px] font-medium text-muted-foreground xl:flex">
                    ⌘K
                  </kbd>
                )}
                {query && (
                  <button
                    type="button"
                    aria-label="Clear search"
                    onClick={() => { setQuery(""); setHits(null); }}
                    className="absolute right-1.5 top-1/2 grid h-7 w-7 -translate-y-1/2 place-items-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>
            )}
            <div className="ml-auto flex shrink-0 items-center gap-2">
              <Button disabled={busy || searchingMode || trashMode} onClick={() => fileInput.current?.click()}>
                <Upload /> <span className="hidden sm:inline">Upload</span>
              </Button>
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
              <UserMenu token={token} user={user} onLogout={onLogout} />
            </div>
          </div>
        </header>

        <div className="mx-auto flex w-full max-w-[1180px] flex-1 flex-col px-4 pb-[calc(9rem+env(safe-area-inset-bottom))] pt-5 sm:px-6">
          <div key={section} className="animate-in fade-in duration-200">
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
                onNavigate([{ id: "root", name: "My Drive" }, { id: n.id, name: n.name }]);
                setQuery("");
                setHits(null);
              }}
              onOpenDrive={goDrive}
              onPreview={setPreview}
              onUpload={onUpload}
              onMkdir={onMkdir}
              onFetch={() => setFetchOpen(true)}
              onNote={() => setNoteOpen(true)}
            />
          ) : (
          <>
          <div className="relative mb-3 md:hidden">
            <Search className="pointer-events-none absolute left-3.5 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              id="drive-search-mobile"
              placeholder={trashMode ? "Trash isn’t searchable" : "Search Nimbus…"}
              value={query}
              disabled={trashMode}
              onChange={(e) => setQuery(e.target.value)}
              className="h-11 rounded-full bg-muted/50 pl-10 pr-10 shadow-none focus-visible:bg-card"
              aria-label="Search your drive"
            />
            {query && (
              <button
                type="button"
                aria-label="Clear search"
                onClick={() => { setQuery(""); setHits(null); }}
                className="absolute right-1.5 top-1/2 grid h-7 w-7 -translate-y-1/2 place-items-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>


          {!searchingMode && !trashMode && trail.length > 1 && (
            <nav className="mb-2 flex max-w-full items-center gap-0.5 overflow-x-auto pb-1" aria-label="Breadcrumb">
              {trail.map((c, i) => (
                <span key={c.id} className="flex shrink-0 items-center gap-0.5">
                  {i > 0 && <ChevronRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground/60" />}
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
                      "rounded-lg px-2 py-1 text-sm font-medium transition-colors",
                      i === trail.length - 1 ? "text-foreground" : "text-muted-foreground hover:bg-muted hover:text-foreground",
                      crumbDrop === i && "bg-primary/20 text-primary",
                    )}
                  >
                    {c.name}
                  </button>
                </span>
              ))}
            </nav>
          )}

          <div className="mb-3 flex flex-wrap items-end justify-between gap-2.5">
            <div>
              <h1 className="font-display text-[clamp(1.9rem,3vw,2.6rem)] font-extrabold leading-none tracking-tight">{pageTitle}</h1>
              <p className="mt-1.5 text-sm text-muted-foreground">
                {pageMeta}
              </p>
            </div>
            {trashMode && displayed.length > 0 && (
              <Button variant="destructive" size="sm" disabled={busy} onClick={onEmptyTrash}>
                <Trash2 /> Empty trash
              </Button>
            )}
          </div>

          <div className="mb-4 flex flex-wrap items-center gap-1.5">
            <div className="inline-flex rounded-full border bg-muted/60 p-0.5" role="group" aria-label="View mode">
              <button
                type="button"
                aria-label="Grid view"
                aria-pressed={view === "grid"}
                onClick={() => setView("grid")}
                className={cn(
                  "flex items-center gap-1.5 rounded-full px-3 py-1.5 text-[13px] font-medium transition-colors",
                  view === "grid" ? "bg-primary text-primary-foreground shadow" : "text-muted-foreground hover:text-foreground",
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
                  "flex items-center gap-1.5 rounded-full px-3 py-1.5 text-[13px] font-medium transition-colors",
                  view === "list" ? "bg-primary text-primary-foreground shadow" : "text-muted-foreground hover:text-foreground",
                )}
              >
                <ListIcon className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">List</span>
              </button>
            </div>
            <Button variant="outline" aria-label="New folder" disabled={busy || searchingMode || trashMode} onClick={onMkdir}>
              <FolderPlus />
              <span className="hidden sm:inline">New folder</span>
            </Button>
            <Button variant="outline" aria-label="Quick note" disabled={busy || searchingMode || trashMode} onClick={() => setNoteOpen(true)}>
              <StickyNote />
              <span className="hidden sm:inline">Note</span>
            </Button>
            <Button variant="outline" aria-label="Fetch link" disabled={busy || searchingMode || trashMode} onClick={() => setFetchOpen(true)}>
              <CloudDownload />
              <span className="hidden sm:inline">Fetch</span>
            </Button>
          </div>

          {error && (
            <Alert variant="destructive" className="mb-3">
              <AlertDescription className="flex w-full items-center justify-between gap-2">
                <span>{error}</span>
                <Button variant="ghost" size="sm" onClick={onClearError} className="shrink-0">
                  Dismiss
                </Button>
              </AlertDescription>
            </Alert>
          )}

          <section className={cn("relative min-h-[280px] flex-1 rounded-2xl transition-colors", dragOver && "bg-primary/10 ring-2 ring-primary/50")}>
            {dragOver && !searchingMode && (
              <div className="pointer-events-none absolute inset-0 z-10 grid place-content-center gap-2 rounded-2xl border-2 border-dashed border-primary bg-background/85 text-center backdrop-blur-sm">
                <CloudUpload className="mx-auto h-7 w-7 text-primary" />
                <strong className="font-display tracking-tight">Drop files to upload</strong>
              </div>
            )}
            {(busy && items.length === 0 && !searchingMode) ||
            (searching && searchingMode && hits === null) ? (
              <div className="grid grid-cols-[repeat(auto-fill,minmax(185px,1fr))] gap-3" aria-busy="true">
                {Array.from({ length: 8 }).map((_, i) => (
                  <div key={i} className="grid gap-2">
                    <Skeleton className="h-[150px] w-full" />
                    <Skeleton className="h-3.5 w-3/4" />
                  </div>
                ))}
              </div>
            ) : displayed.length === 0 ? (
              <Card className="grid gap-2 p-8">
                <span className="vault-glow grid h-12 w-12 place-items-center rounded-xl bg-primary/15 text-primary">
                  {searchingMode ? <SearchX className="h-5 w-5" /> : <FolderOpen className="h-5 w-5" />}
                </span>
                <h2 className="text-lg font-semibold tracking-tight">
                  {trashMode ? "Trash is empty" : searchingMode ? (searchError ? "Search unavailable" : "No results") : "This folder is empty"}
                </h2>
                <p className="text-sm text-muted-foreground">
                  {trashMode
                    ? "Deleted files and folders stay here until you clear them."
                    : searchingMode
                    ? searchError || `Nothing matched “${query.trim()}”. Try another word?`
                    : "Upload files, create a folder, or fetch a link to get started."}
                </p>
                {searchingMode && !trashMode && searchError && (
                  <Button variant="outline" className="w-fit" onClick={() => setSearchAttempt((n) => n + 1)}>
                    Try again
                  </Button>
                )}
                {!searchingMode && !trashMode && (
                  <div className="mt-2 flex flex-wrap gap-2">
                    <Button onClick={() => fileInput.current?.click()}>
                      <Upload /> Upload
                    </Button>
                    <Button variant="outline" onClick={onMkdir}>
                      New folder
                    </Button>
                    <Button variant="outline" onClick={() => setNoteOpen(true)}>
                      Quick note
                    </Button>
                    <Button variant="outline" onClick={() => setFetchOpen(true)}>
                      Fetch link
                    </Button>
                  </div>
                )}
              </Card>
            ) : view === "grid" ? (
              <ul className="grid grid-cols-[repeat(auto-fill,minmax(185px,1fr))] gap-3">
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
                      <span className={cn("block transition-opacity", selectionMode ? "opacity-100" : "opacity-0 focus-within:opacity-100 hover:opacity-100")}>
                        <Checkbox
                          checked={allFilteredSelected}
                          onCheckedChange={() => (allFilteredSelected ? clearSelection() : selectAllFiltered())}
                          aria-label="Select all"
                        />
                      </span>
                    </TableHead>
                    <TableHead>Name</TableHead>
                    {searchingMode && <TableHead className="hidden md:table-cell">Location</TableHead>}
                    <TableHead className="hidden md:table-cell">Size</TableHead>
                    <TableHead className="text-right">Actions</TableHead>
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
                          <span className={cn("block transition-opacity", selectionMode || isSelected ? "opacity-100" : "opacity-0 focus-within:opacity-100 group-hover:opacity-100")}>
                            <Checkbox
                              checked={isSelected}
                              onCheckedChange={() => toggleSelect(n.id)}
                              aria-label={`Select ${n.name}`}
                            />
                          </span>
                        </TableCell>
                        <TableCell>
                          <button type="button" onClick={() => openNode(n)} className="flex min-w-0 max-w-[380px] items-center gap-2.5 rounded-lg text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
                            <FileThumb
                              token={token}
                              id={n.id}
                              name={n.name}
                              mime={n.mime_type}
                              isFolder={n.type === "folder"}
                              compact
                            />
                            <span className="truncate text-sm font-medium" title={n.name}>
                              {n.name}
                            </span>
                          </button>
                        </TableCell>
                        {searchingMode && (
                          <TableCell className="hidden max-w-[180px] truncate text-muted-foreground md:table-cell" title={locationLabel(pathById.get(n.id) ?? [])}>
                            {locationLabel(pathById.get(n.id) ?? [])}
                          </TableCell>
                        )}
                        
                        <TableCell className="hidden text-muted-foreground md:table-cell">{n.type === "folder" ? "—" : formatBytes(n.size)}</TableCell>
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
                                  <DropdownMenuItem className="text-destructive focus:text-destructive" onClick={() => onPurge(n.id)}>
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
                                  <DropdownMenuItem onClick={() => openMove(isSelected && selectionMode ? Array.from(selected) : [n.id])}>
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
                                  <DropdownMenuItem className="text-destructive focus:text-destructive" onClick={() => onDelete(n.id)}>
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

          <div className="mt-3 hidden items-center gap-2 text-xs text-muted-foreground lg:flex">
            <Settings2 className="h-3.5 w-3.5" />
            Drop files anywhere to upload · Ctrl/⌘+A selects all · ← → browses previews.
          </div>
          </>
          )}
          </div>
        </div>

        {selectionMode && !trashMode && (
          <div
            role="toolbar"
            aria-label="Selection actions"
            className="animate-in fade-in slide-in-from-bottom-2 fixed bottom-[92px] left-1/2 z-40 flex -translate-x-1/2 items-center gap-1 rounded-full bg-foreground p-1.5 text-background shadow-xl duration-200"
          >
            <span className="px-2.5 text-sm font-semibold tabular-nums">{selectedCount} selected</span>
            <button type="button" onClick={clearSelection} className="rounded-full px-3 py-1.5 text-sm font-medium transition-colors hover:bg-background/15">
              Clear
            </button>
            <button
              type="button"
              onClick={allFilteredSelected ? clearSelection : selectAllFiltered}
              className="rounded-full px-3 py-1.5 text-sm font-medium transition-colors hover:bg-background/15"
            >
              {allFilteredSelected ? "Deselect all" : "Select all"}
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={() => openMove(Array.from(selected))}
              className="flex items-center gap-1.5 rounded-full bg-background/15 px-3 py-1.5 text-sm font-semibold transition-colors hover:bg-background/25 disabled:opacity-50"
            >
              <FolderInput className="h-4 w-4" /> Move
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={() => onDeleteMany(Array.from(selected))}
              className="flex items-center gap-1.5 rounded-full bg-destructive px-3 py-1.5 text-sm font-semibold text-destructive-foreground transition-colors hover:bg-destructive/90 disabled:opacity-50"
            >
              <Trash2 className="h-4 w-4" /> Delete
            </button>
          </div>
        )}

        <div aria-hidden className="pointer-events-none fixed inset-x-0 bottom-[76px] z-30 h-12 bg-gradient-to-t from-background to-transparent" />

        {/* Personal OS floating dock */}
        <nav
          aria-label="Primary"
          className={cn(
            "fixed bottom-[max(1rem,env(safe-area-inset-bottom))] left-1/2 z-40 flex -translate-x-1/2 items-center gap-1 rounded-full border bg-card/90 p-1.5 shadow-xl backdrop-blur-md transition-transform duration-200",
            dockHidden && !dockSheet && "translate-y-[180%]",
          )}
        >
          <button
            type="button"
            aria-label="Home"
            aria-current={section === "dashboard" ? "page" : undefined}
            onClick={() => { setDockSheet(null); goHome(); }}
            className={cn(
              "flex items-center gap-1.5 rounded-full px-3 py-2 text-[13px] font-semibold transition-colors",
              section === "dashboard" ? "bg-primary text-primary-foreground shadow" : "text-muted-foreground hover:text-foreground",
            )}
          >
            <Home className="h-4.5 w-4.5" />
            <span className="hidden min-[480px]:inline">Home</span>
          </button>
          <button
            type="button"
            aria-label="Drive"
            aria-current={section === "drive" ? "page" : undefined}
            onClick={() => { setDockSheet(null); goDrive(); }}
            className={cn(
              "flex items-center gap-1.5 rounded-full px-3 py-2 text-[13px] font-semibold transition-colors",
              section === "drive" ? "bg-primary text-primary-foreground shadow" : "text-muted-foreground hover:text-foreground",
            )}
          >
            <HardDrive className="h-4.5 w-4.5" />
            <span className="hidden min-[480px]:inline">Drive</span>
          </button>
          <button
            type="button"
            aria-expanded={dockSheet === "create"}
            aria-label={dockSheet === "create" ? "Close create menu" : "Create or upload"}
            onClick={() => setDockSheet((s) => (s === "create" ? null : "create"))}
            className={cn(
              "grid h-10 w-10 place-items-center rounded-full shadow-md transition-all",
              dockSheet === "create" ? "rotate-90 bg-primary text-primary-foreground" : "bg-primary text-primary-foreground hover:scale-105",
            )}
          >
            {dockSheet === "create" ? <X className="h-5 w-5" /> : <Plus className="h-5 w-5" />}
          </button>
          <button
            type="button"
            aria-label="Trash"
            aria-current={section === "trash" ? "page" : undefined}
            onClick={() => { setDockSheet(null); goTrash(); }}
            className={cn(
              "flex items-center gap-1.5 rounded-full px-3 py-2 text-[13px] font-semibold transition-colors",
              section === "trash" ? "bg-primary text-primary-foreground shadow" : "text-muted-foreground hover:text-foreground",
            )}
          >
            <Trash2 className="h-4.5 w-4.5" />
            <span className="hidden min-[480px]:inline">Trash</span>
          </button>
          <button
            type="button"
            aria-label="More"
            aria-expanded={dockSheet === "more"}
            aria-current={section === "settings" || section === "buckets" ? "page" : undefined}
            onClick={() => setDockSheet((s) => (s === "more" ? null : "more"))}
            className={cn(
              "flex items-center gap-1.5 rounded-full px-3 py-2 text-[13px] font-semibold transition-colors",
              dockSheet === "more" || section === "settings" || section === "buckets" ? "bg-primary text-primary-foreground shadow" : "text-muted-foreground hover:text-foreground",
            )}
          >
            <Ellipsis className="h-4.5 w-4.5" />
            <span className="hidden min-[480px]:inline">More</span>
          </button>
        </nav>

        {dockSheet && (
          <div className="fixed inset-0 z-50">
            <button type="button" className="absolute inset-0 bg-black/30" aria-label="Close menu" onClick={() => setDockSheet(null)} />
            <div className="absolute inset-x-3 bottom-[92px] mx-auto grid max-w-[420px] gap-1 rounded-2xl border bg-card p-2 shadow-xl" role="menu">
              {dockSheet === "create" ? (
                <>
                  {[
                    { id: "upload", title: "Upload", sub: "Photos, videos, files", icon: CloudUpload, run: () => { fileInput.current?.click(); setDockSheet(null); } },
                    { id: "folder", title: "New folder", sub: "Organize your drive", icon: FolderPlus, run: () => { setDockSheet(null); onMkdir(); } },
                    { id: "note", title: "Note", sub: "Quick text file", icon: StickyNote, run: () => { setDockSheet(null); setNoteOpen(true); } },
                    { id: "fetch", title: "Fetch link", sub: "From the web", icon: CloudDownload, run: () => { setDockSheet(null); setFetchOpen(true); } },
                  ].map((a) => (
                    <button key={a.id} type="button" role="menuitem" onClick={a.run} className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-left hover:bg-muted">
                      <span className="grid h-9 w-9 place-items-center rounded-xl bg-muted">
                        <a.icon className="h-4 w-4" />
                      </span>
                      <span className="grid">
                        <strong className="text-sm">{a.title}</strong>
                        <small className="text-xs text-muted-foreground">{a.sub}</small>
                      </span>
                    </button>
                  ))}
                </>
              ) : (
                <>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setDockSheet(null);
                      onSectionChange("dashboard");
                      setQuery("");
                      setHits(null);
                    }}
                    className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-left hover:bg-muted"
                  >
                    <span className="grid h-9 w-9 place-items-center rounded-xl bg-muted">
                      <LayoutDashboard className="h-4 w-4" />
                    </span>
                    <span className="grid">
                      <strong className="text-sm">Home</strong>
                      <small className="text-xs text-muted-foreground">Your cloud at a glance</small>
                    </span>
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setDockSheet(null);
                      onSectionChange("trash");
                      setQuery("");
                      setHits(null);
                    }}
                    className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-left hover:bg-muted"
                  >
                    <span className="grid h-9 w-9 place-items-center rounded-xl bg-muted">
                      <Trash2 className="h-4 w-4" />
                    </span>
                    <span className="grid">
                      <strong className="text-sm">Trash</strong>
                      <small className="text-xs text-muted-foreground">Deleted files</small>
                    </span>
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setDockSheet(null);
                      onSectionChange("buckets");
                      setQuery("");
                      setHits(null);
                    }}
                    className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-left hover:bg-muted"
                  >
                    <span className="grid h-9 w-9 place-items-center rounded-xl bg-muted">
                      <Boxes className="h-4 w-4" />
                    </span>
                    <span className="grid">
                      <strong className="text-sm">S3 Buckets</strong>
                      <small className="text-xs text-muted-foreground">Object storage</small>
                    </span>
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setDockSheet(null);
                      onSectionChange("settings");
                      setQuery("");
                      setHits(null);
                    }}
                    className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-left hover:bg-muted"
                  >
                    <span className="grid h-9 w-9 place-items-center rounded-xl bg-muted">
                      <Settings2 className="h-4 w-4" />
                    </span>
                    <span className="grid">
                      <strong className="text-sm">Settings</strong>
                      <small className="text-xs text-muted-foreground">Storage API & key</small>
                    </span>
                  </button>
                  <Separator />
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setDockSheet(null);
                      onLogout();
                    }}
                    className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-left text-destructive hover:bg-destructive/10"
                  >
                    <span className="grid h-9 w-9 place-items-center rounded-xl bg-destructive/10">
                      <LogOut className="h-4 w-4" />
                    </span>
                    <span className="grid">
                      <strong className="text-sm">Sign out</strong>
                      <small className="text-xs opacity-70">End this session</small>
                    </span>
                  </button>
                </>
              )}
            </div>
          </div>
        )}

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
