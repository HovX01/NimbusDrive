import { useEffect, useState } from "react";
import { listFiles, type Node } from "../api";
import { isPreviewable } from "../lib/files";
import { FileThumb } from "./FileThumb";

// One listing per folder per session — Home tiles and grid tiles share it.
const coverCache = new Map<string, Promise<Node[]>>();

/**
 * Cover imagery for a folder tile: the first previewable descendant file's
 * thumbnail when one exists, otherwise the folder glyph fallback.
 */
export function FolderCover({ token, folderId, folderName }: { token: string; folderId: string; folderName: string }) {
  const [cover, setCover] = useState<Node | null>(null);
  const [done, setDone] = useState(false);

  useEffect(() => {
    let cancelled = false;
    let pending = coverCache.get(folderId);
    if (!pending) {
      pending = listFiles(token, folderId, { limit: 24 })
        .then((r) => r.items ?? [])
        .catch(() => []);
      coverCache.set(folderId, pending);
    }
    pending.then((items) => {
      if (cancelled) return;
      const found = items.find((n) => n.type === "file" && isPreviewable(n.name, n.mime_type, false)) ?? null;
      if (!found) coverCache.delete(folderId); // retry next mount: a later upload may become the cover
      setCover(found);
      setDone(true);
    });
    return () => {
      cancelled = true;
    };
  }, [token, folderId]);

  if (cover) {
    return <FileThumb token={token} id={cover.id} name={cover.name} mime={cover.mime_type} isFolder={false} />;
  }
  if (!done) {
    return <div aria-hidden className="aspect-[16/10] w-full animate-pulse bg-muted/70" />;
  }
  return <FileThumb token={token} id={folderId} name={folderName} mime="" isFolder />;
}
