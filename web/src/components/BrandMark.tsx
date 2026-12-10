import { cn } from "@/lib/utils";

/**
 * Nimbus cloud mark — overlapping circles over a pill bar, one silhouette.
 */
export function LogoMark({ className }: { className?: string }) {
  return (
    <svg aria-hidden viewBox="0 0 24 24" className={className} fill="currentColor">
      <circle cx="8" cy="14" r="3.2" />
      <circle cx="12.8" cy="10.2" r="4.4" />
      <circle cx="17.2" cy="13.6" r="3.1" />
      <rect x="5.2" y="13.4" width="15" height="4.1" rx="2.05" />
    </svg>
  );
}

type Props = {
  large?: boolean;
  showWordmark?: boolean;
  sub?: string;
};

export function BrandMark({ large = false, showWordmark = true, sub }: Props) {
  return (
    <div className="flex items-center gap-2.5 whitespace-nowrap shrink-0">
      <span
        aria-hidden
        className={cn(
          "grid shrink-0 place-items-center bg-primary text-primary-foreground shadow-xs ring-1 ring-inset ring-white/15",
          large ? "h-10 w-10 rounded-xl" : "h-8 w-8 rounded-lg",
        )}
      >
        <LogoMark className={large ? "h-6 w-6" : "h-4.5 w-4.5"} />
      </span>
      {showWordmark && (
        <span className="flex flex-col leading-none">
          <span
            className={cn(
              "font-display font-bold tracking-tight text-foreground whitespace-nowrap",
              large ? "text-xl" : "text-[16px]",
            )}
          >
            Nimbus
          </span>
          {sub ? (
            <span className="mt-1 text-xs text-muted-foreground">{sub}</span>
          ) : null}
        </span>
      )}
    </div>
  );
}
