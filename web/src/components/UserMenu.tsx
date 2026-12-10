import { LogOut, Monitor, Moon, Sun } from "lucide-react";
import type { User } from "../api";
import type { ThemePreference } from "../lib/theme";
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
  themePreference?: ThemePreference;
  onThemeChange?: (pref: ThemePreference) => void;
};

export function UserMenu({
  token,
  user,
  onLogout,
  collapsed = false,
  themePreference,
  onThemeChange,
}: Props) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          aria-label="Account menu"
          className={cn(
            "flex h-9 shrink-0 items-center rounded-xl border border-transparent px-1.5 text-left transition-colors hover:border-border/80 hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring sm:px-2",
            collapsed && "lg:grid lg:place-items-center",
          )}
        >
          <UserBadge token={token} user={user} compact={collapsed} trigger />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" sideOffset={8} className="w-60">
        <DropdownMenuLabel className="p-2 font-normal">
          <UserBadge token={token} user={user} />
        </DropdownMenuLabel>
        {onThemeChange && (
          <>
            <DropdownMenuSeparator />
            <div className="px-2 py-1.5">
              <p className="mb-1.5 text-xs font-medium text-muted-foreground">Appearance</p>
              <div className="grid grid-cols-3 gap-1 rounded-lg bg-muted p-1">
                {(
                  [
                    { id: "light", label: "Light", icon: Sun },
                    { id: "dark", label: "Dark", icon: Moon },
                    { id: "system", label: "Auto", icon: Monitor },
                  ] as const
                ).map((opt) => (
                  <button
                    key={opt.id}
                    type="button"
                    onClick={() => onThemeChange(opt.id)}
                    className={cn(
                      "flex items-center justify-center gap-1 rounded-md py-1.5 text-xs font-medium transition-colors",
                      themePreference === opt.id
                        ? "bg-card text-foreground shadow-xs"
                        : "text-muted-foreground hover:text-foreground",
                    )}
                  >
                    <opt.icon className="h-3.5 w-3.5" />
                    {opt.label}
                  </button>
                ))}
              </div>
            </div>
          </>
        )}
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
