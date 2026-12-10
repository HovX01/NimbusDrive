import { useEffect, useRef, useState } from "react";
import {
  Archive,
  File as FileIcon,
  FileImage,
  FileText,
  FileVideo,
  Folder,
  Music,
  Play,
} from "lucide-react";
import { fetchThumbBlob } from "../api";
import { previewKind, type PreviewKind } from "../lib/files";
import { cn } from "@/lib/utils";

const ICON: Record<PreviewKind, typeof FileIcon> = {
  folder: Folder,
  image: FileImage,
  video: FileVideo,
  audio: Music,
  pdf: FileText,
  text: FileText,
  archive: Archive,
  file: FileIcon,
};

export function FileThumb({
  token,
  id,
  name,
  mime,
  isFolder,
  compact = false,
}: {
  token: string;
  id: string;
  name: string;
  mime: string;
  isFolder: boolean;
  compact?: boolean;
}) {
  const kind = previewKind(name, mime, isFolder);
  const [src, setSrc] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (isFolder || (kind !== "image" && kind !== "video")) return;

    let cancelled = false;
    let objectUrl: string | null = null;
    let started = false;

    const load = () => {
      if (started || cancelled) return;
      started = true;
      fetchThumbBlob(token, id)
        .then((blob) => {
          if (cancelled) return;
          objectUrl = URL.createObjectURL(blob);
          setSrc(objectUrl);
          setFailed(false);
        })
        .catch(() => {
          if (!cancelled) setFailed(true);
        });
    };

    const el = ref.current;
    if (!el || typeof IntersectionObserver === "undefined") {
      load();
      return () => {
        cancelled = true;
        if (objectUrl) URL.revokeObjectURL(objectUrl);
      };
    }

    const io = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) {
          io.disconnect();
          load();
        }
      },
      { rootMargin: "200px" },
    );
    io.observe(el);

    const rect = el.getBoundingClientRect();
    if (rect.bottom > -200 && rect.top < window.innerHeight + 200) {
      io.disconnect();
      load();
    }

    return () => {
      cancelled = true;
      io.disconnect();
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [token, id, isFolder, kind]);

  const showMedia = (kind === "image" || kind === "video") && !!src && !failed;
  const Icon = ICON[kind];

  // Midnight tint per kind: the tile glows in its own colour over ink navy.
  const kindTint: Record<PreviewKind, string> = {
    folder: "bg-amber-400/10 text-amber-300",
    image: "bg-cyan-400/10 text-cyan-300",
    video: "bg-violet-400/10 text-violet-300",
    audio: "bg-teal-400/10 text-teal-300",
    pdf: "bg-rose-400/10 text-rose-300",
    text: "bg-sky-400/10 text-sky-300",
    archive: "bg-orange-400/10 text-orange-300",
    file: "bg-slate-400/10 text-slate-300",
  };

  return (
    <div
      ref={ref}
      aria-hidden
      className={cn(
        "relative grid w-full place-items-center overflow-hidden bg-muted/40 text-muted-foreground",
        compact ? "h-10 w-10 shrink-0 rounded-lg" : "aspect-[16/10] rounded-none",
        showMedia && "bg-zinc-950 text-white",
        !showMedia && kindTint[kind],
      )}
    >
      {showMedia ? (
        <>
          <img src={src!} alt="" className="h-full w-full object-cover" loading="lazy" />
          {kind === "video" && (
            <span className="absolute bottom-1.5 left-1.5 grid h-7 w-7 place-items-center rounded-full bg-black/70 text-white ring-1 ring-white/25 backdrop-blur">
              <Play className="h-3 w-3 fill-current" />
            </span>
          )}
        </>
      ) : (
        <>
          {/* soft moonlight pool behind the glyph */}
          <span
            aria-hidden
            className="absolute h-20 w-20 rounded-full opacity-60"
            style={{ background: "radial-gradient(closest-side, currentColor, transparent 72%)", opacity: 0.14 }}
          />
          <Icon className={cn("relative", compact ? "h-4 w-4" : "h-9 w-9")} strokeWidth={1.5} />
        </>
      )}
    </div>
  );
}

export function KindIcon({ kind, className }: { kind: PreviewKind; className?: string }) {
  const Icon = ICON[kind];
  return <Icon aria-hidden className={cn("h-3.5 w-3.5 text-muted-foreground", className)} />;
}
