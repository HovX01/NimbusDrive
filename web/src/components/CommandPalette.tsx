import { useEffect, useRef, useState } from "react";
import { Command } from "cmdk";
import {
  Boxes,
  CloudDownload,
  FileText,
  Folder,
  FolderPlus,
  HardDrive,
  Home,
  Loader2,
  Moon,
  Search,
  Settings2,
  StickyNote,
  Sun,
  Trash2,
  Upload,
} from "lucide-react";
import { searchFiles, type SearchHit } from "../api";
import { formatBytes } from "../lib/files";
import { Dialog, DialogContent, DialogTitle } from "./ui/dialog";

type Section = "drive" | "trash" | "settings" | "buckets" | "dashboard";

type Props = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  token: string;
  isDark: boolean;
  onToggleTheme: () => void;
  onNavigateSection: (section: Section) => void;
  onSelectHit: (hit: SearchHit) => void;
  onUpload: () => void;
  onMkdir: () => void;
  onNote: () => void;
  onFetch: () => void;
};

export function CommandPalette({
  open,
  onOpenChange,
  token,
  isDark,
  onToggleTheme,
  onNavigateSection,
  onSelectHit,
  onUpload,
  onMkdir,
  onNote,
  onFetch,
}: Props) {
  const [search, setSearch] = useState("");
  const [hits, setHits] = useState<SearchHit[]>([]);
  const [loading, setLoading] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!open) {
      setSearch("");
      setHits([]);
      return;
    }
  }, [open]);

  useEffect(() => {
    const q = search.trim();
    if (!open || q.length < 2) {
      setHits([]);
      setLoading(false);
      return;
    }
    let cancelled = false;
    setLoading(true);
    const timer = window.setTimeout(() => {
      searchFiles(token, q)
        .then((res) => {
          if (!cancelled) setHits(res.items ?? []);
        })
        .catch(() => {
          if (!cancelled) setHits([]);
        })
        .finally(() => {
          if (!cancelled) setLoading(false);
        });
    }, 160);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [open, search, token]);

  function runAndClose(fn: () => void) {
    onOpenChange(false);
    fn();
  }

  const isFileQuery = search.trim().length >= 2;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        className="overflow-hidden border-border p-0 sm:max-w-[580px] [&>button]:hidden"
        onOpenAutoFocus={(e) => {
          e.preventDefault();
          inputRef.current?.focus();
        }}
      >
        <DialogTitle className="sr-only">Command Palette and Quick Search</DialogTitle>
        <Command
          shouldFilter={!isFileQuery}
          className="flex h-full w-full flex-col overflow-hidden bg-popover text-popover-foreground"
        >
          <div className="flex items-center gap-2.5 border-b border-border px-4 py-3">
            {loading ? (
              <Loader2 className="h-4 w-4 shrink-0 animate-spin text-muted-foreground" />
            ) : (
              <Search className="h-4 w-4 shrink-0 text-muted-foreground" />
            )}
            <Command.Input
              ref={inputRef}
              autoFocus
              value={search}
              onValueChange={setSearch}
              placeholder="Search files, folders, or run a command…"
              className="flex h-6 w-full bg-transparent text-sm text-foreground outline-none placeholder:text-muted-foreground"
            />
            <kbd className="hidden rounded-md border border-border bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground sm:inline-block">
              ESC
            </kbd>
          </div>

          <Command.List className="max-h-[380px] overflow-y-auto p-2">
            <Command.Empty className="py-10 text-center text-sm text-muted-foreground">
              {loading ? "Searching Nimbus…" : "No matching files or commands."}
            </Command.Empty>

            {hits.length > 0 && (
              <Command.Group
                heading="Files & Folders"
                className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-xs [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-muted-foreground"
              >
                {hits.map((hit) => (
                  <Command.Item
                    key={hit.id}
                    value={`${hit.name} ${hit.id}`}
                    onSelect={() => runAndClose(() => onSelectHit(hit))}
                    className="flex cursor-pointer items-center gap-3 rounded-xl px-2.5 py-2.5 text-sm outline-none transition-colors aria-selected:bg-accent aria-selected:text-accent-foreground"
                  >
                    <span className="grid h-8 w-8 shrink-0 place-items-center rounded-lg bg-muted text-muted-foreground">
                      {hit.type === "folder" ? (
                        <Folder className="h-4 w-4 text-amber-500" />
                      ) : (
                        <FileText className="h-4 w-4" />
                      )}
                    </span>
                    <div className="min-w-0 flex-1">
                      <p className="truncate font-medium text-foreground">{hit.name}</p>
                      <p className="truncate text-xs text-muted-foreground">
                        {hit.path.slice(0, -1).map((c) => c.name).join(" / ") || "My Drive"}
                      </p>
                    </div>
                    {hit.type === "file" && (
                      <span className="shrink-0 font-mono text-xs tabular-nums text-muted-foreground">
                        {formatBytes(hit.size)}
                      </span>
                    )}
                  </Command.Item>
                ))}
              </Command.Group>
            )}

            {(!isFileQuery || hits.length === 0) && (
              <>
                <Command.Group
                  heading="Quick Actions"
                  className="mt-1 [&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-xs [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-muted-foreground"
                >
              <Command.Item
                value="Upload files"
                onSelect={() => runAndClose(onUpload)}
                className="flex cursor-pointer items-center gap-3 rounded-xl px-2.5 py-2 text-sm outline-none transition-colors aria-selected:bg-accent aria-selected:text-accent-foreground"
              >
                <Upload className="h-4 w-4 text-primary" />
                <span>Upload files</span>
              </Command.Item>
              <Command.Item
                value="New folder create"
                onSelect={() => runAndClose(onMkdir)}
                className="flex cursor-pointer items-center gap-3 rounded-xl px-2.5 py-2 text-sm outline-none transition-colors aria-selected:bg-accent aria-selected:text-accent-foreground"
              >
                <FolderPlus className="h-4 w-4 text-amber-500" />
                <span>Create new folder</span>
              </Command.Item>
              <Command.Item
                value="Quick note write markdown"
                onSelect={() => runAndClose(onNote)}
                className="flex cursor-pointer items-center gap-3 rounded-xl px-2.5 py-2 text-sm outline-none transition-colors aria-selected:bg-accent aria-selected:text-accent-foreground"
              >
                <StickyNote className="h-4 w-4 text-teal-500" />
                <span>New quick note</span>
              </Command.Item>
              <Command.Item
                value="Fetch link url import media"
                onSelect={() => runAndClose(onFetch)}
                className="flex cursor-pointer items-center gap-3 rounded-xl px-2.5 py-2 text-sm outline-none transition-colors aria-selected:bg-accent aria-selected:text-accent-foreground"
              >
                <CloudDownload className="h-4 w-4 text-sky-500" />
                <span>Fetch from URL</span>
              </Command.Item>
              <Command.Item
                value="Toggle theme dark light appearance"
                onSelect={() => runAndClose(onToggleTheme)}
                className="flex cursor-pointer items-center gap-3 rounded-xl px-2.5 py-2 text-sm outline-none transition-colors aria-selected:bg-accent aria-selected:text-accent-foreground"
              >
                {isDark ? <Sun className="h-4 w-4 text-amber-400" /> : <Moon className="h-4 w-4 text-indigo-500" />}
                <span>Switch to {isDark ? "light" : "dark"} mode</span>
              </Command.Item>
            </Command.Group>

            <Command.Group
              heading="Navigation"
              className="mt-1 [&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-xs [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-muted-foreground"
            >
              <Command.Item
                value="Go to Home Dashboard"
                onSelect={() => runAndClose(() => onNavigateSection("dashboard"))}
                className="flex cursor-pointer items-center gap-3 rounded-xl px-2.5 py-2 text-sm outline-none transition-colors aria-selected:bg-accent aria-selected:text-accent-foreground"
              >
                <Home className="h-4 w-4 text-muted-foreground" />
                <span>Home</span>
              </Command.Item>
              <Command.Item
                value="Go to My Drive files"
                onSelect={() => runAndClose(() => onNavigateSection("drive"))}
                className="flex cursor-pointer items-center gap-3 rounded-xl px-2.5 py-2 text-sm outline-none transition-colors aria-selected:bg-accent aria-selected:text-accent-foreground"
              >
                <HardDrive className="h-4 w-4 text-muted-foreground" />
                <span>My Drive</span>
              </Command.Item>
              <Command.Item
                value="Go to S3 Buckets object storage"
                onSelect={() => runAndClose(() => onNavigateSection("buckets"))}
                className="flex cursor-pointer items-center gap-3 rounded-xl px-2.5 py-2 text-sm outline-none transition-colors aria-selected:bg-accent aria-selected:text-accent-foreground"
              >
                <Boxes className="h-4 w-4 text-muted-foreground" />
                <span>S3 Buckets</span>
              </Command.Item>
              <Command.Item
                value="Go to Trash deleted items"
                onSelect={() => runAndClose(() => onNavigateSection("trash"))}
                className="flex cursor-pointer items-center gap-3 rounded-xl px-2.5 py-2 text-sm outline-none transition-colors aria-selected:bg-accent aria-selected:text-accent-foreground"
              >
                <Trash2 className="h-4 w-4 text-muted-foreground" />
                <span>Trash</span>
              </Command.Item>
              <Command.Item
                value="Go to Settings keys security backup"
                onSelect={() => runAndClose(() => onNavigateSection("settings"))}
                className="flex cursor-pointer items-center gap-3 rounded-xl px-2.5 py-2 text-sm outline-none transition-colors aria-selected:bg-accent aria-selected:text-accent-foreground"
              >
                <Settings2 className="h-4 w-4 text-muted-foreground" />
                <span>Settings</span>
              </Command.Item>
            </Command.Group>
              </>
            )}
          </Command.List>
        </Command>
      </DialogContent>
    </Dialog>
  );
}
