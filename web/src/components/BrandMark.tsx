import { cn } from "@/lib/utils";

/**
 * Nimbus cloud mark — overlapping circles over a pill bar, one silhouette.
 * Fill follows currentColor so it works on indigo tiles and inverse panels.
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
    <div className="flex items-center gap-2.5">
      <span
        aria-hidden
        className={cn(
          "grid shrink-0 place-items-center bg-[#5546d8] text-white shadow-sm",
          large ? "h-10 w-10 rounded-xl" : "h-7 w-7 rounded-lg",
        )}
      >
        <LogoMark className={large ? "h-6 w-6" : "h-4 w-4"} />
      </span>
      {showWordmark && (
        <span className="flex flex-col leading-none">
          <span
            className={cn(
              "font-display font-extrabold tracking-tight text-foreground",
              large ? "text-[21px]" : "text-[16px]",
            )}
          >
            Nimbus
          </span>
          {sub ? (
            <span className="mt-1 font-mono text-[10px] uppercase tracking-[0.18em] text-muted-foreground">{sub}</span>
          ) : null}
        </span>
      )}
    </div>
  );
}
