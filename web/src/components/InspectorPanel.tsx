import {
  Download,
  ExternalLink,
  Film,
  FolderInput,
  FolderOpen,
  Link2,
  MousePointerClick,
  PenLine,
  Scissors,
  Send,
  Trash2,
  X,
} from "lucide-react";
import type { Node as DriveNode } from "../api";
import { formatBytes, previewKind } from "../lib/files";
import { FileThumb } from "./FileThumb";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";

type Props = {
  token: string;
  node: DriveNode | null;
  selectedCount: number;
  trashMode: boolean;
  onOpen: () => void;
  onDownload: () => void;
  onShare: () => void;
  onSendTelegram: () => void;
  onRename: () => void;
  onMove: () => void;
  onDelete: () => void;
  onPurge: () => void;
  onMediaStudio: () => void;
  onEditVideo: () => void;
  onMoveSelected: () => void;
  onDeleteSelected: () => void;
  onClear: () => void;
};

/**
 * Right-hand inspector pane (3-Pane Pro layout). Shows the last clicked or
 * single-selected item with a large preview surface, metadata, and the full
 * action set — without leaving the file list. Rendered at xl widths; below
 * that the existing preview modal carries the same job.
 */
export function InspectorPanel(props: Props) {
  const { node, selectedCount, trashMode } = props;

  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between">
        <p className="font-mono text-[11px] font-medium uppercase tracking-[0.22em] text-muted-foreground">
          Inspector
        </p>
        {node && (
          <Button variant="ghost" size="icon-sm" aria-label="Clear inspector" onClick={props.onClear}>
            <X className="h-4 w-4" />
          </Button>
        )}
      </div>

      {selectedCount > 1 ? (
        <div className="grid gap-3 rounded-xl border bg-muted/30 p-4">
          <p className="font-display text-lg font-bold leading-tight">{selectedCount} items selected</p>
          <p className="text-sm text-muted-foreground">Act on the whole selection from here, or narrow it to one item.</p>
          {!trashMode && (
            <div className="grid gap-2">
              <Button variant="outline" className="justify-start" onClick={props.onMoveSelected}>
                <FolderInput /> Move ({selectedCount})
              </Button>
              <Button variant="destructive" className="justify-start" onClick={props.onDeleteSelected}>
                <Trash2 /> Move to trash ({selectedCount})
              </Button>
            </div>
          )}
        </div>
      ) : !node ? (
        <div className="grid place-items-center gap-2.5 rounded-xl border border-dashed px-5 py-12 text-center">
          <span className="vault-glow grid h-11 w-11 place-items-center rounded-xl bg-primary/15 text-primary">
            <MousePointerClick className="h-5 w-5" />
          </span>
          <p className="font-display text-base font-bold">Nothing inspected</p>
          <p className="max-w-[240px] text-sm leading-relaxed text-muted-foreground">
            Click a file or folder to preview it here — details and actions without leaving the list.
          </p>
        </div>
      ) : (
        <InspectorBody {...props} node={node} />
      )}
    </div>
  );
}

function InspectorBody(props: Props & { node: DriveNode }) {
  const { node, trashMode } = props;
  const kind = previewKind(node.name, node.mime_type, node.type === "folder");
  const isFile = node.type === "file";
  const canEdit = isFile && (kind === "video" || kind === "image");

  const meta: [string, string][] = [
    ["Type", node.type === "folder" ? "Folder" : kind[0].toUpperCase() + kind.slice(1)],
    ...(isFile ? [["Size", formatBytes(node.size)] as [string, string]] : []),
    ["Status", node.status || "ready"],
  ];

  return (
    <div className="grid gap-4">
      <div className="overflow-hidden rounded-xl border bg-muted/30">
        <FileThumb token={props.token} id={node.id} name={node.name} mime={node.mime_type} isFolder={node.type === "folder"} />
      </div>

      <div className="grid gap-1.5">
        <h2 className="font-display break-words text-xl font-extrabold leading-tight">{node.name}</h2>
        <div className="flex flex-wrap gap-1.5">
          <Badge variant="secondary" className="font-mono text-[10px] uppercase tracking-[0.14em]">
            {node.type === "folder" ? "Folder" : kind}
          </Badge>
          {node.duplicate && <Badge variant="outline">Duplicate</Badge>}
        </div>
      </div>

      <dl className="grid gap-2 rounded-xl border bg-card p-3.5 text-sm">
        {meta.map(([k, v]) => (
          <div key={k} className="flex items-center justify-between gap-3">
            <dt className="font-mono text-[11px] uppercase tracking-[0.16em] text-muted-foreground">{k}</dt>
            <dd className="truncate font-medium capitalize">{v}</dd>
          </div>
        ))}
      </dl>

      <div className="grid gap-2">
        {!trashMode && (
          <Button className="w-full" onClick={props.onOpen}>
            {node.type === "folder" ? <FolderOpen /> : <ExternalLink />}
            {node.type === "folder" ? "Open folder" : "Open preview"}
          </Button>
        )}
        {trashMode ? (
          <Button variant="destructive" className="w-full" onClick={props.onPurge}>
            <Trash2 /> Delete forever
          </Button>
        ) : (
          <>
            {isFile && (
              <>
                <Button variant="outline" className="justify-start" onClick={props.onDownload}>
                  <Download /> Download
                </Button>
                <Button variant="outline" className="justify-start" onClick={props.onShare}>
                  <Link2 /> Share link
                </Button>
                <Button variant="outline" className="justify-start" onClick={props.onSendTelegram}>
                  <Send /> Send to Telegram
                </Button>
                <Button variant="outline" className="justify-start" onClick={props.onMediaStudio}>
                  <Film /> Media Studio
                </Button>
                {canEdit && (
                  <Button variant="outline" className="justify-start" onClick={props.onEditVideo}>
                    <Scissors /> Edit media
                  </Button>
                )}
              </>
            )}
            <Button variant="outline" className="justify-start" onClick={props.onRename}>
              <PenLine /> Rename
            </Button>
            <Button variant="outline" className="justify-start" onClick={props.onMove}>
              <FolderInput /> Move to…
            </Button>
            <Button variant="destructive" className="justify-start" onClick={props.onDelete}>
              <Trash2 /> Move to trash
            </Button>
          </>
        )}
      </div>
    </div>
  );
}
