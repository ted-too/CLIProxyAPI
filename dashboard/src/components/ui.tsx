import Claude from "@thesvg/react/claude";
import Codex from "@thesvg/react/codex";
import Gemini from "@thesvg/react/gemini";
import Antigravity from "@thesvg/react/google-antigravity";
import type { ComponentProps, CSSProperties, ReactNode } from "react";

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

type PillTone = "good" | "warning" | "info" | "bad" | "neutral" | "banked";

/** Extra words for something terse, shown on hover and on keyboard focus. */
export function Tip({
  text,
  children,
  side = "top",
  className,
}: {
  text: string;
  children: ReactNode;
  side?: "top" | "below";
  className?: string;
}) {
  return (
    <span
      className={cn(
        "has-tip outline-none",
        side === "top" ? "tip-top" : "tip-below",
        text.length > 36 && "tip-wrap",
        className,
      )}
      data-tip={text}
      tabIndex={0}
    >
      {children}
    </span>
  );
}

const PILL_CLASS: Record<PillTone, string> = {
  bad: "badge badge-del",
  banked: "badge badge-add",
  neutral: "tag",
  good: "pill",
  warning: "pill",
  info: "pill",
};
const PILL_KIND: Partial<Record<PillTone, string>> = {
  good: "merged",
  warning: "review",
  info: "open",
};

/** A short state label: an icon and a word or two. Anything longer goes in its tip. */
export function Pill({
  tone,
  icon,
  children,
  tip,
}: {
  tone: PillTone;
  icon?: ReactNode;
  children?: ReactNode;
  tip?: string;
}) {
  return (
    <span
      className={cn(
        PILL_CLASS[tone],
        "inline-flex items-center gap-1 whitespace-nowrap",
        tip && "has-tip tip-top outline-none",
        tip && tip.length > 36 && "tip-wrap",
      )}
      data-kind={PILL_KIND[tone]}
      data-tip={tip}
      tabIndex={tip ? 0 : undefined}
    >
      {icon}
      {children}
    </span>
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
