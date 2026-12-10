import { cn } from "@/lib/utils";

type Props = {
  large?: boolean;
  showWordmark?: boolean;
  sub?: string;
};

export function BrandMark({ large = false, showWordmark = true, sub }: Props) {
  return (
    <div className="flex items-center gap-2.5">
      <img
        className={cn(
          "object-cover ring-1 ring-primary/40 shadow-[0_0_18px_-4px_oklch(0.72_0.135_222/0.7)]",
          large ? "h-10 w-10 rounded-xl" : "h-7 w-7 rounded-lg",
        )}
        src="/logo.png"
        alt="Nimbus"
        width={large ? 40 : 28}
        height={large ? 40 : 28}
      />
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
