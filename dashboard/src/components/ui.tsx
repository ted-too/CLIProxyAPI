import type { ComponentProps, ReactNode } from "react";

import { cn } from "@/lib/utils";

/** A bordered surface that groups one subject. */
export function Card({ className, ...props }: ComponentProps<"section">) {
  return <section className={cn("rounded-xl border border-line bg-panel", className)} {...props} />;
}

type SegmentedProps<T extends string> = {
  label: string;
  value: T;
  options: { value: T; label: string }[];
  onChange: (value: T) => void;
};

/** A row of mutually exclusive choices, for two to four short options. */
export function Segmented<T extends string>({
  label,
  value,
  options,
  onChange,
}: SegmentedProps<T>) {
  return (
    <div
      role="radiogroup"
      aria-label={label}
      className="inline-flex h-8 items-center rounded-lg bg-muted p-0.5"
    >
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          role="radio"
          aria-checked={option.value === value}
          onClick={() => onChange(option.value)}
          className={cn(
            "h-7 rounded-md px-2.5 text-[13px] font-medium leading-none text-ink-muted outline-none transition-colors focus-visible:ring-2 focus-visible:ring-line-strong",
            option.value === value
              ? "bg-control text-ink shadow-[0_0_0_1px_var(--hub-border-strong)]"
              : "hover:text-ink",
          )}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}

type Tone = "neutral" | "good" | "warning" | "serious" | "critical";

const TONE_TEXT: Record<Tone, string> = {
  neutral: "text-ink-muted",
  good: "text-good",
  warning: "text-warning",
  serious: "text-serious",
  critical: "text-critical",
};

/** A short state label. The dot carries the color; the words carry the meaning. */
export function Badge({
  tone = "neutral",
  children,
  title,
}: {
  tone?: Tone;
  children: ReactNode;
  title?: string | undefined;
}) {
  return (
    <span
      title={title}
      className="inline-flex h-5 items-center gap-1.5 whitespace-nowrap rounded-md border border-line bg-muted px-1.5 text-xs leading-none text-ink"
    >
      {tone !== "neutral" && (
        <span aria-hidden className={cn("size-1.5 rounded-full bg-current", TONE_TEXT[tone])} />
      )}
      {children}
    </span>
  );
}

type MeterProps = {
  /** 0 to 100. */
  value: number;
  label: string;
  /** Percent kept free before new conversations avoid the account. */
  reserve?: number;
  className?: string;
};

/** How full one limit is. The fill turns amber inside the reserve and red when used up. */
export function Meter({ value, label, reserve = 0, className }: MeterProps) {
  const clamped = Math.max(0, Math.min(100, value));
  const tone =
    clamped >= 100
      ? "text-critical"
      : clamped >= 100 - reserve
        ? "text-warning"
        : "text-(--series-1)";
  return (
    <div
      role="meter"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(clamped)}
      className={cn("relative h-1.5 w-full overflow-hidden rounded-full", tone, className)}
    >
      <span aria-hidden className="absolute inset-0 bg-current opacity-15" />
      <span
        aria-hidden
        className="absolute inset-y-0 left-0 rounded-full bg-current"
        style={{ width: `${clamped}%` }}
      />
    </div>
  );
}

/** A labelled figure in a card header, with an optional second line saying what it refers to. */
export function Stat({
  label,
  children,
  detail,
  title,
}: {
  label: string;
  children: ReactNode;
  detail?: ReactNode;
  title?: string;
}) {
  return (
    <div className="min-w-0" title={title}>
      <div className="text-[13px] leading-5 text-ink-subtle">{label}</div>
      <div className="truncate text-[15px] font-medium leading-6 text-ink">{children}</div>
      {detail && <div className="truncate text-xs leading-4 text-ink-muted">{detail}</div>}
    </div>
  );
}

const PROVIDER_COLORS: Record<string, string> = {
  claude: "var(--series-2)",
  antigravity: "var(--series-1)",
  codex: "var(--series-7)",
  gemini: "var(--series-3)",
};

/** The color a provider's pool is drawn in. It follows the provider, never its position on the page. */
export function providerColor(provider: string): string {
  return PROVIDER_COLORS[provider] ?? "var(--series-3)";
}

/** A small mark in the provider's color, beside its name. */
export function ProviderMark({ provider, className }: { provider: string; className?: string }) {
  const color = providerColor(provider);
  if (provider === "claude") {
    return (
      <svg viewBox="0 0 16 16" aria-hidden className={cn("size-4", className)} style={{ color }}>
        <g stroke="currentColor" strokeWidth="1.8" strokeLinecap="round">
          <path d="M8 1.5v13M1.5 8h13M3.4 3.4l9.2 9.2M12.6 3.4l-9.2 9.2" />
        </g>
      </svg>
    );
  }
  if (provider === "antigravity") {
    return (
      <svg viewBox="0 0 16 16" aria-hidden className={cn("size-4", className)} style={{ color }}>
        <path
          d="M2.5 13.5 8 2.5l5.5 11"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
    );
  }
  return (
    <span
      aria-hidden
      className={cn("inline-block size-2.5 rounded-full", className)}
      style={{ background: color }}
    />
  );
}

/** Shown in place of content that has nothing to show yet. */
export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="flex flex-col items-center gap-1 px-6 py-14 text-center">
      <div className="text-sm font-medium text-ink">{title}</div>
      {children && <div className="max-w-md text-[13px] leading-5 text-ink-muted">{children}</div>}
    </div>
  );
}

export function Th({ className, ...props }: ComponentProps<"th">) {
  return (
    <th
      scope="col"
      className={cn(
        "h-9 px-3 text-left text-xs font-medium text-ink-subtle first:pl-5 last:pr-5",
        className,
      )}
      {...props}
    />
  );
}

export function Td({ className, ...props }: ComponentProps<"td">) {
  return (
    <td
      className={cn(
        "px-3 py-2.5 align-middle text-[13px] text-ink first:pl-5 last:pr-5",
        className,
      )}
      {...props}
    />
  );
}
