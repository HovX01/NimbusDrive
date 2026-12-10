import { LogOut } from "lucide-react";
import type { User } from "../api";
import { cn } from "@/lib/utils";
import { UserBadge } from "./UserBadge";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu";

type Props = {
  token: string;
  user: User | null;
  onLogout: () => void;
  collapsed?: boolean;
};

/**
 * Clickable user chip that opens an account menu. Renders icon-only when the
 * sidebar is collapsed on large screens; the mobile drawer stays full-width.
 */
export function UserMenu({ token, user, onLogout, collapsed = false }: Props) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          aria-label="Account menu"
          className={cn(
            "shrink-0 rounded-full text-left transition-colors hover:bg-muted/70 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
            collapsed && "lg:grid lg:place-items-center",
          )}
        >
          <UserBadge token={token} user={user} compact={collapsed} />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" side="top" className="w-56">
        <DropdownMenuLabel className="font-normal">
          <UserBadge token={token} user={user} />
        </DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          className="text-destructive focus:text-destructive"
          onSelect={onLogout}
        >
          <LogOut className="h-4 w-4" />
          Sign out
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
