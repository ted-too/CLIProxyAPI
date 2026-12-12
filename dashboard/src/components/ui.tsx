import Claude from "@thesvg/react/claude";
import Codex from "@thesvg/react/codex";
import Gemini from "@thesvg/react/gemini";
import Antigravity from "@thesvg/react/google-antigravity";
import { LoaderCircle } from "lucide-react";
import {
  useId,
  useRef,
  useState,
  type ComponentProps,
  type CSSProperties,
  type ReactNode,
  type ComponentType,
  type SVGProps,
} from "react";
import { createPortal } from "react-dom";

import { useSession } from "@/lib/session";
import { cn } from "@/lib/utils";

const BRANDS = { claude: Claude, antigravity: Antigravity, codex: Codex, gemini: Gemini } as const;

/** Logos drawn in one ink have a light and a dark version; the rest are in their own colors. */
const INK_LOGOS = new Set(["codex"]);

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
  const { theme } = useSession();
  const Icon = BRANDS[provider as keyof typeof BRANDS] as
    | ComponentType<SVGProps<SVGSVGElement> & { variant?: string }>
    | undefined;
  if (!Icon) {
    return (
      <span
        aria-hidden
        className={cn("inline-block shrink-0 rounded-full bg-ink-subtle", className)}
        style={{ width: size * 0.6, height: size * 0.6 }}
      />
    );
  }
  return (
    <Icon
      aria-hidden
      width={size}
      height={size}
      className={cn("shrink-0", className)}
      {...(INK_LOGOS.has(provider) ? { variant: theme === "dark" ? "dark" : "light" } : {})}
    />
  );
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

const TIP_STYLE: CSSProperties = {
  position: "fixed",
  zIndex: 1000,
  maxWidth: 280,
  padding: "6px 9px",
  borderRadius: 8,
  font: '500 12.5px/1.4 "Geist Variable", ui-sans-serif, system-ui, sans-serif',
  color: "rgba(255, 255, 255, 0.92)",
  background: "rgba(30, 32, 38, 0.98)",
  boxShadow: "0 0 0 1px rgba(255, 255, 255, 0.08), 0 4px 14px rgba(0, 0, 0, 0.35)",
  pointerEvents: "none",
  textAlign: "left",
  whiteSpace: "normal",
};

/**
 * Extra words for something terse, shown on hover and on keyboard focus. The
 * bubble is drawn at the top of the page, not inside its trigger, so a
 * scrolling table or a card's edge cannot cut it off; it sits above the
 * trigger, or below when there is no room above.
 */
export function Tip({
  text,
  children,
  className,
  style,
  tabStop = true,
}: {
  /** A sentence, or a few short lines. */
  text: ReactNode;
  children: ReactNode;
  className?: string;
  style?: CSSProperties;
  /** False when what is inside can take focus itself, such as a link. */
  tabStop?: boolean;
}) {
  const trigger = useRef<HTMLSpanElement>(null);
  const [box, setBox] = useState<DOMRect | null>(null);
  // A tip inside a dialog is drawn inside it: a modal dialog sits above the rest of the page.
  const [into, setInto] = useState<Element | null>(null);
  const id = useId();
  const show = () => {
    setBox(trigger.current?.getBoundingClientRect() ?? null);
    // Else inside the dashboard's root, where its colors are defined, so a tip can draw a series color.
    setInto(
      trigger.current?.closest("dialog") ??
        trigger.current?.closest(".obsidian-analytics-dashboard") ??
        document.body,
    );
  };
  const hide = () => setBox(null);
  const below = box !== null && box.top < 90;
  return (
    <>
      <span
        ref={trigger}
        tabIndex={tabStop ? 0 : undefined}
        aria-describedby={box ? id : undefined}
        className={cn(
          "inline-flex outline-none focus-visible:ring-2 focus-visible:ring-line-strong",
          className,
        )}
        style={style}
        onPointerEnter={show}
        onPointerLeave={hide}
        onFocus={show}
        onBlur={hide}
        onKeyDown={(event) => event.key === "Escape" && hide()}
      >
        {children}
      </span>
      {box &&
        into &&
        createPortal(
          <span
            id={id}
            role="tooltip"
            style={{
              ...TIP_STYLE,
              // Kept on screen: the bubble's centre never comes within half its widest width of an edge.
              left: `clamp(152px, ${box.left + box.width / 2}px, calc(100vw - 152px))`,
              top: below ? box.bottom + 8 : box.top - 8,
              transform: below ? "translateX(-50%)" : "translate(-50%, -100%)",
            }}
          >
            {text}
          </span>,
          into,
        )}
    </>
  );
}

/** A tip's figures as label and value rows: the label muted on the left, the value on the right. */
export function TipRows({
  rows,
}: {
  rows: { label: string; value: ReactNode; mark?: ReactNode }[];
}) {
  // When any row has a mark, every row keeps its place, so the labels line up.
  const marked = rows.some((row) => row.mark);
  return (
    <span className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-0.5 leading-[1.35] tabular-nums">
      {rows.map((row) => (
        <span key={row.label} className="contents">
          <span className="flex items-center gap-2 text-white/55">
            {marked && <span className="flex w-1.5 shrink-0 justify-center">{row.mark}</span>}
            {row.label}
          </span>
          <span className="text-right">{row.value}</span>
        </span>
      ))}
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
  tip?: ReactNode;
}) {
  const pill = (
    <span
      className={cn(PILL_CLASS[tone], "inline-flex items-center gap-1 whitespace-nowrap")}
      data-kind={PILL_KIND[tone]}
    >
      {icon}
      {children}
    </span>
  );
  return tip ? <Tip text={tip}>{pill}</Tip> : pill;
}

/** One figure in a card's headline row: a small label over its value. */
export function Figure({
  label,
  title,
  children,
}: {
  label: string;
  title?: string;
  children: ReactNode;
}) {
  return (
    <div className="min-w-0" title={title}>
      <dt className="text-xs text-ink-subtle">{label}</dt>
      <dd className="mt-0.5 text-[15px] font-medium leading-6 text-ink">{children}</dd>
    </div>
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

/** A turning ring: something was asked for and has not come back yet. */
export function Spinner({ size = 14, className }: { size?: number; className?: string }) {
  return (
    <LoaderCircle aria-hidden size={size} className={cn("shrink-0 animate-spin", className)} />
  );
}

/**
 * A button's label. While the button's action runs a spinner stands where its
 * icon does, so a press that takes a moment is seen to be working.
 */
export function ButtonLabel({
  busy,
  icon,
  children,
}: {
  busy: boolean;
  icon?: ReactNode;
  children: ReactNode;
}) {
  return (
    <span className="inline-flex items-center justify-center gap-1.5">
      {busy ? <Spinner /> : icon}
      {children}
    </span>
  );
}

/**
 * Stands where a page's content will be while its first read is on the way.
 * It waits a moment before showing, so a quick read does not flash it.
 */
export function Loading({ what }: { what: string }) {
  return (
    <div
      role="status"
      className="late flex h-48 items-center justify-center gap-2 text-[13px] text-ink-subtle"
    >
      <Spinner />
      Loading {what}…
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
