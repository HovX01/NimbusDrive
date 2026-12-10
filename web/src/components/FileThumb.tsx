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
  className,
}: {
  token: string;
  id: string;
  name: string;
  mime: string;
  isFolder: boolean;
  compact?: boolean;
  className?: string;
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

  const kindTint: Record<PreviewKind, string> = {
    folder: "bg-amber-500/12 text-amber-600 dark:bg-amber-500/15 dark:text-amber-400",
    image: "bg-sky-500/12 text-sky-600 dark:bg-sky-500/15 dark:text-sky-400",
    video: "bg-indigo-500/12 text-indigo-600 dark:bg-indigo-500/15 dark:text-indigo-400",
    audio: "bg-teal-500/12 text-teal-600 dark:bg-teal-500/15 dark:text-teal-400",
    pdf: "bg-rose-500/12 text-rose-600 dark:bg-rose-500/15 dark:text-rose-400",
    text: "bg-blue-500/12 text-blue-600 dark:bg-blue-500/15 dark:text-blue-400",
    archive: "bg-orange-500/12 text-orange-600 dark:bg-orange-500/15 dark:text-orange-400",
    file: "bg-muted text-muted-foreground",
  };

  return (
    <div
      ref={ref}
      aria-hidden
      className={cn(
        "relative grid w-full place-items-center overflow-hidden bg-muted/60 text-muted-foreground",
        compact ? "h-9 w-9 shrink-0 rounded-lg" : "aspect-[16/10] rounded-none",
        showMedia && "bg-zinc-950 text-white",
        !showMedia && kindTint[kind],
        className,
      )}
    >
      {showMedia ? (
        <>
          <img
            src={src!}
            alt=""
            referrerPolicy="no-referrer"
            className="h-full w-full object-cover transition-transform duration-300 ease-out group-hover:scale-[1.03]"
            loading="lazy"
          />
          {kind === "video" && (
            <>
              <div className="pointer-events-none absolute inset-0 bg-gradient-to-t from-black/45 via-transparent to-transparent" />
              <span className="absolute bottom-2 left-2 grid h-7 w-7 place-items-center rounded-full bg-black/65 text-white ring-1 ring-white/25 backdrop-blur-sm">
                <Play className="h-3 w-3 translate-x-px fill-current" />
              </span>
            </>
          )}
        </>
      ) : (
        <Icon className={cn(compact ? "h-4 w-4" : "h-8 w-8")} strokeWidth={1.6} />
      )}
    </div>
  );
}

export function KindIcon({ kind, className }: { kind: PreviewKind; className?: string }) {
  const Icon = ICON[kind];
  return <Icon aria-hidden className={cn("h-3.5 w-3.5 text-muted-foreground", className)} />;
}
