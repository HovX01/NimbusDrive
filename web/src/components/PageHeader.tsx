import { createContext, useContext, type ReactNode } from "react";
import { cn } from "@/lib/utils";

type Props = {
  title: string;
  description?: string;
  actions?: ReactNode;
  className?: string;
};

export const HeaderLeadingContext = createContext<ReactNode | null>(null);

export function PageHeader({ title, description, actions, className }: Props) {
  const leading = useContext(HeaderLeadingContext);
  return (
    <header className={cn("flex flex-wrap items-end justify-between gap-4 border-b border-border pb-5", className)}>
      <div className="min-w-0">
        <div className="flex items-center gap-2">
          {leading}
          <h1 className="font-display text-balance truncate text-2xl font-bold tracking-tight text-foreground sm:text-[28px]">
            {title}
          </h1>
        </div>
        {description && (
          <p className="mt-1.5 max-w-2xl text-sm leading-relaxed text-muted-foreground">
            {description}
          </p>
        )}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2 shrink-0">{actions}</div>}
    </header>
  );
}
