import Claude from "@thesvg/react/claude";
import Codex from "@thesvg/react/codex";
import Gemini from "@thesvg/react/gemini";
import Antigravity from "@thesvg/react/google-antigravity";
import type { ComponentProps, CSSProperties, ReactNode } from "react";

import { Digits, Sparkline } from "@/components/analytics-dashboard/ui";
import { cn } from "@/lib/utils";

const BRANDS = { claude: Claude, antigravity: Antigravity, codex: Codex, gemini: Gemini } as const;

/** A provider's own logo, from theSVG. Unknown providers get a neutral dot. */
export function BrandIcon({
  provider,
  size = 16,
  className,
}: {
  provider: string;
  size?: number;
  className?: string;
}) {
  const Icon = BRANDS[provider as keyof typeof BRANDS];
  if (!Icon) {
    return (
      <span
        aria-hidden
        className={cn("inline-block shrink-0 rounded-full bg-ink-subtle", className)}
        style={{ width: size * 0.6, height: size * 0.6 }}
      />
    );
  }
  return <Icon aria-hidden width={size} height={size} className={cn("shrink-0", className)} />;
}

/** A provider's logo on a round tile, where the block puts a person's avatar. */
export function BrandAvatar({ provider, size = 40 }: { provider: string; size?: 32 | 40 }) {
  return (
    <span
      aria-hidden
      className="flex shrink-0 items-center justify-center rounded-full bg-fill"
      style={{ width: size, height: size, boxShadow: "var(--ring)" }}
    >
      <BrandIcon provider={provider} size={size * 0.48} />
    </span>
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

type PillTone = "good" | "warning" | "info" | "bad" | "neutral";

/** A short state label in the block's pill and badge styles. The words carry the meaning. */
export function Pill({
  tone,
  children,
  title,
}: {
  tone: PillTone;
  children: ReactNode;
  title?: string;
}) {
  if (tone === "bad") {
    return (
      <span className="badge badge-del" title={title}>
        {children}
      </span>
    );
  }
  if (tone === "neutral") {
    return (
      <span className="tag" title={title}>
        {children}
      </span>
    );
  }
  const kind = tone === "good" ? "merged" : tone === "warning" ? "review" : "open";
  return (
    <span className="pill" data-kind={kind} title={title}>
      {children}
    </span>
  );
}

type KpiProps = {
  label: string;
  icon: ReactNode;
  /** The figure. Numbers roll into place; words are shown as they are. */
  value: string | number;
  format?: (value: number) => string;
  /** A short note beside the figure, such as what it is out of. */
  note?: ReactNode;
  /** Recent values, oldest first, drawn under the figure. */
  spark?: number[];
  sparkTone?: "good" | "bad";
  index: number;
  title?: string;
};

/** One figure in the row of cards at the top of a section. */
export function Kpi({
  label,
  icon,
  value,
  format,
  note,
  spark,
  sparkTone = "good",
  index,
  title,
}: KpiProps) {
  return (
    <li className="stat enter" style={{ "--i": 2 + index * 0.4 } as CSSProperties} title={title}>
      <span className="stat-label">
        <span className="stat-icon inline-flex">{icon}</span>
        {label}
      </span>
      <div className="stat-row">
        {typeof value === "number" ? (
          <Digits value={value} format={format} delay={200 + index * 70} className="stat-value" />
        ) : (
          <span className="stat-value">{value}</span>
        )}
        {note && (
          <span className="truncate text-right text-xs leading-4 text-ink-subtle">{note}</span>
        )}
      </div>
      {spark && spark.length > 1 ? (
        <Sparkline data={spark} tone={sparkTone} />
      ) : (
        <div aria-hidden className="h-[34px]" />
      )}
    </li>
  );
}

/** Shown in place of content that has nothing to show yet, in the block's empty style. */
export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="empty enter" style={{ "--i": 2 } as CSSProperties}>
      <p className="empty-title">{title}</p>
      {children && <p className="empty-sub">{children}</p>}
    </div>
  );
}

/** The block's small outlined button, as a button or a link. */
export function SmallButton({
  href,
  className,
  ...props
}: ComponentProps<"button"> & { href?: string }) {
  if (href) {
    return (
      <a
        href={href}
        target="_blank"
        rel="noreferrer"
        className={cn(
          "btn-details press inline-flex w-auto! items-center whitespace-nowrap px-3! no-underline",
          className,
        )}
      >
        {props.children}
      </a>
    );
  }
  return (
    <button
      type="button"
      className={cn("btn-details press w-auto! whitespace-nowrap px-3!", className)}
      {...props}
    />
  );
}
