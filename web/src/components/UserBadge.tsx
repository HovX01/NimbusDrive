import { useEffect, useState } from "react";
import { ChevronDown } from "lucide-react";
import { cn } from "@/lib/utils";
import { fetchAvatarBlob, type User } from "../api";
import { Avatar, AvatarFallback, AvatarImage } from "./ui/avatar";

type Props = {
  token: string;
  user: User | null;
  compact?: boolean;
  /** Single-line sleek header trigger variant (avatar + first name + chevron). */
  trigger?: boolean;
};

export function UserBadge({ token, user, compact = false, trigger = false }: Props) {
  const [src, setSrc] = useState<string | null>(null);
  const name = user?.first_name || user?.username || "Account";
  const handle = user?.username ? `@${user.username}` : user?.phone || "Telegram";
  const initial = (name.trim()[0] || "?").toUpperCase();

  useEffect(() => {
    if (!user?.has_avatar) {
      setSrc(null);
      return;
    }
    let objectUrl: string | null = null;
    let cancelled = false;
    fetchAvatarBlob(token)
      .then((blob) => {
        if (cancelled) return;
        objectUrl = URL.createObjectURL(blob);
        setSrc(objectUrl);
      })
      .catch(() => {
        if (!cancelled) setSrc(null);
      });
    return () => {
      cancelled = true;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [token, user?.has_avatar, user?.telegram_id]);

  if (trigger) {
    return (
      <div className="flex min-w-0 items-center gap-2">
        <Avatar className="h-7 w-7 shrink-0 ring-1 ring-border">
          {src && <AvatarImage src={src} alt="" />}
          <AvatarFallback className="text-xs font-semibold">{initial}</AvatarFallback>
        </Avatar>
        {!compact && (
          <span className="hidden max-w-[110px] truncate text-sm font-medium text-foreground sm:inline">
            {name}
          </span>
        )}
        <ChevronDown className="hidden h-3.5 w-3.5 shrink-0 text-muted-foreground sm:block" />
      </div>
    );
  }

  return (
    <div
      className={cn(
        "flex min-w-0 items-center gap-2.5",
        compact && "lg:min-w-0 lg:gap-0 lg:justify-center",
      )}
    >
      <Avatar className="h-9 w-9 shrink-0 ring-1 ring-border">
        {src && <AvatarImage src={src} alt="" />}
        <AvatarFallback>{initial}</AvatarFallback>
      </Avatar>
      {!compact && (
        <div className="grid min-w-0 gap-0.5 text-left">
          <span className="truncate text-[13px] font-semibold leading-tight tracking-tight text-foreground">
            {name}
          </span>
          <span className="truncate text-xs leading-tight text-muted-foreground">{handle}</span>
        </div>
      )}
    </div>
  );
}
