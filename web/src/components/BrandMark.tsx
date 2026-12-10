import { cn } from "@/lib/utils";

type Props = {
  large?: boolean;
  showWordmark?: boolean;
  sub?: string;
};

export function BrandMark({ large = false, showWordmark = true, sub }: Props) {
  return (
    <div className="flex items-center gap-2.5">
      <svg
        aria-hidden
        viewBox="0 0 24 24"
        className={cn("shrink-0 shadow-sm", large ? "h-10 w-10" : "h-7 w-7")}
      >
        <rect x="1" y="1" width="22" height="22" rx="6" fill="#5546d8" />
        <g fill="#ffffff">
          <circle cx="8" cy="14" r="3.2" />
          <circle cx="12.8" cy="10.2" r="4.4" />
          <circle cx="17.2" cy="13.6" r="3.1" />
          <rect x="5.2" y="13.4" width="15" height="4.1" rx="2.05" />
        </g>
      </svg>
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
