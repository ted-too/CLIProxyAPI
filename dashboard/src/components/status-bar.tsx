import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  CircleAlert,
  CircleHelp,
  LoaderCircle,
  LogIn,
  PackageSearch,
  PiggyBank,
  RotateCw,
  ServerCrash,
  ShieldAlert,
  TriangleAlert,
  Unplug,
  Zap,
  type LucideIcon,
} from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";

import { familyName } from "@/components/limits";
import { problemKind } from "@/components/problems";
import { BrandIcon, Tip } from "@/components/ui";
import { failingNow } from "@/lib/activity";
import { ApiError } from "@/lib/api";
import { maskLabel, parseTime, providerName, shortWhen } from "@/lib/format";
import { useHubInfo } from "@/lib/hub-info";
import { unknownModels } from "@/lib/providers";
import { activityQuery, credentialsQuery, quotaQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import { useNow } from "@/lib/use-now";

type Tone = "warning" | "critical";

type Item = {
  key: string;
  tone: Tone;
  /** A status icon, or the provider whose logo stands for it. */
  Icon?: LucideIcon;
  brand?: string;
  /** One or two words; the rest is in the tip. */
  label: string;
  /** What the tip opens with. */
  what: string;
  /** Who or what it is about, listed in the tip and counted on the chip. */
  detail: string[];
  /** Where it is dealt with: one account, a provider's quota, the provider's own page, or the Activity page. */
  account?: string;
  provider?: string;
  href?: string;
  activity?: boolean;
  /** Dealt with by looking at what the providers offer. */
  models?: boolean;
};

// The same height and type as the page's other buttons. In a narrow bar a chip is its icon and count.
const CHIP =
  "inline-flex h-10 items-center gap-2 rounded-[10px] bg-fill px-3 text-sm font-medium text-ink no-underline outline-none transition-colors hover:bg-fill-strong focus-visible:ring-2 focus-visible:ring-line-strong @3xl:px-3.5";

const TONE_TEXT: Record<Tone, string> = { warning: "text-warning", critical: "text-critical" };
const TONE_TILE: Record<Tone, string> = {
  warning: "bg-warning/15 text-warning",
  critical: "bg-critical/15 text-critical",
};

/**
 * What needs the owner. It is only there when something does, or when the
 * hub is down. While there is more page to scroll it floats over the bottom;
 * at the end it settles into place as the last card.
 */
export function StatusBar() {
  const { showEmails } = useSession();
  const now = useNow();
  const hub = useHubInfo();
  const quota = useQuery(quotaQuery);
  const credentials = useQuery(credentialsQuery);
  const activity = useQuery(activityQuery());
  const report = quota.data;
  const name = (label: string) => maskLabel(label, showEmails);

  // The end of the page coming into view is the bar reaching its place.
  const end = useRef<HTMLDivElement>(null);
  const [floating, setFloating] = useState(false);
  useEffect(() => {
    const mark = end.current;
    if (!mark) return;
    const observer = new IntersectionObserver(([entry]) => setFloating(!entry?.isIntersecting));
    observer.observe(mark);
    return () => observer.disconnect();
  });

  const items = new Map<string, Item>();
  const add = (item: Omit<Item, "detail">, detail: string) => {
    const existing = items.get(item.key);
    if (existing) {
      existing.detail.push(detail);
      // Several accounts are dealt with on the Accounts page, not on one of them.
      delete existing.account;
      delete existing.href;
    } else items.set(item.key, { ...item, detail: [detail] });
  };

  // The hub answering with an error of its own is not the hub being gone.
  const hubError = [quota.error, credentials.error].find(
    (error) => error && !(error instanceof ApiError && error.status < 500),
  );
  const down = hub.reachable === false;
  if (hubError && !down) {
    add(
      {
        key: "error",
        tone: "critical",
        Icon: ServerCrash,
        label: "Hub error",
        what: "Page may be stale",
      },
      hubError.message,
    );
  }

  // Tries that keep failing right now and have not been seen to go through.
  for (const [kind, count] of failingNow(activity.data?.failing)) {
    add(
      {
        key: "failing",
        tone: "critical",
        Icon: Zap,
        label: "Failing",
        what: "Not recovered in 10 min",
        activity: true,
      },
      `${count} ${problemKind(kind).plural}`,
    );
  }

  // A model a client keeps asking for that no account offers.
  for (const model of unknownModels(activity.data?.problems ?? [], now)) {
    add(
      {
        key: "unknown-model",
        tone: "warning",
        Icon: PackageSearch,
        label: "Unknown model",
        what: "Asked for, not offered",
        models: true,
      },
      model,
    );
  }

  // An account is named once, under the most pressing thing about it.
  const named = new Set<string>();
  const paused = new Set<string>();
  for (const file of credentials.data?.files ?? []) {
    const resting = (file.cooldowns ?? []).length > 0 || file.quota_blocked === true;
    if (file.disabled) {
      // Paused is the owner's own choice.
      named.add(file.auth_index);
      paused.add(file.auth_index);
    } else if (file.requires_sign_in) {
      named.add(file.auth_index);
      add(
        {
          key: "signin",
          tone: "critical",
          Icon: LogIn,
          label: "Sign in",
          what: "Needs a new sign-in",
          account: file.auth_index,
        },
        name(file.email || file.name),
      );
    } else if (!resting && (file.unavailable || file.status === "error")) {
      // An account resting after a limit is the hub working, not an account down.
      named.add(file.auth_index);
      add(
        {
          key: "down",
          tone: "critical",
          Icon: CircleAlert,
          label: "Down",
          what: "Unusable",
          account: file.auth_index,
        },
        name(file.email || file.name),
      );
    }
  }
  for (const account of report?.accounts ?? []) {
    if (named.has(account.auth_index)) continue;
    if (account.action?.kind === "verify_account") {
      add(
        {
          key: "verify",
          tone: "warning",
          Icon: ShieldAlert,
          label: "Verify",
          what: "Google wants verification",
          account: account.auth_index,
          ...(account.action.url ? { href: account.action.url } : {}),
        },
        name(account.label),
      );
    } else if (account.error) {
      add(
        {
          key: "unread",
          tone: "warning",
          Icon: CircleHelp,
          label: "Unread",
          what: "Limits unreadable",
          account: account.auth_index,
        },
        name(account.label),
      );
    }
  }
  for (const advice of report?.recommendations ?? []) {
    if (advice.action !== "redeem_now" && advice.action !== "redeem_before_expiry") continue;
    const by = parseTime(advice.redeem_by);
    add(
      {
        key: "banked",
        tone: advice.urgency === "urgent" ? "critical" : "warning",
        Icon: PiggyBank,
        label: "Redeem",
        what: "Worth redeeming",
        provider: advice.provider,
      },
      `${name(advice.label)}${by === null ? "" : ` by ${shortWhen(by, now)}`}`,
    );
  }
  // A group of models whose every account is used up: requests for it fail.
  // An account in its reserve still takes them, a paused one is not in play,
  // and one that has not been read is not known to be full.
  for (const routing of report?.routing ?? []) {
    const order = routing.order.filter((entry) => !paused.has(entry.auth_index));
    if (order.length === 0 || !order.every((entry) => entry.basis === "exhausted")) continue;
    const models = routing.models ?? [];
    const family = models.length > 0 ? familyName(models, routing.provider) : "";
    add(
      {
        key: `full:${routing.provider}:${models.join(",")}`,
        tone: "critical",
        brand: routing.provider,
        label: family ? `${family} full` : "Full",
        what: "Requests fail until a refill",
        provider: routing.provider,
      },
      family
        ? `${providerName(routing.provider)}, ${family} models`
        : providerName(routing.provider),
    );
  }

  const list = [...items.values()];
  // Nothing wrong, nothing shown.
  if (!down && list.length === 0) return null;

  const needing = list.reduce((sum, item) => sum + item.detail.length, 0);
  const tone: Tone = down || list.some((item) => item.tone === "critical") ? "critical" : "warning";
  const LeadIcon = down ? Unplug : TriangleAlert;
  const retrying = quota.isFetching || credentials.isFetching;

  return (
    <>
      <div
        className={`sticky bottom-0 z-[2] -mx-2 px-2 ${floating ? "pb-4 pt-10" : "pb-0 pt-0"}`}
        style={
          // Rows fade out before they reach the floating bar, so none is cut at its edge.
          floating
            ? { background: "linear-gradient(to bottom, transparent, var(--hub-bg-flat) 40px)" }
            : undefined
        }
      >
        <aside
          aria-label={down ? "Hub down" : "Needs you"}
          className={`@container flex min-h-[72px] items-center gap-4 py-3.5 pl-4 pr-4 transition-[box-shadow,border-color] ${
            floating
              ? "rounded-2xl border border-line-strong bg-panel shadow-[0_16px_40px_-12px_rgb(0_0_0/0.55)]"
              : "card"
          }`}
        >
          <span
            aria-hidden
            className={`flex size-10 shrink-0 items-center justify-center rounded-xl ${TONE_TILE[tone]}`}
          >
            <LeadIcon size={18} />
          </span>
          <span className="whitespace-nowrap text-[15px] font-semibold text-ink">
            {down ? "Hub down" : `${needing} ${needing === 1 ? "needs" : "need"} you`}
          </span>
          {down ? (
            <button
              type="button"
              className={`${CHIP} press ml-auto`}
              disabled={retrying}
              onClick={() => {
                void quota.refetch();
                void credentials.refetch();
              }}
            >
              {retrying ? (
                <LoaderCircle aria-hidden size={16} className="animate-spin text-ink-muted" />
              ) : (
                <RotateCw aria-hidden size={16} className="text-ink-muted" />
              )}
              {retrying ? "Retrying" : "Retry"}
            </button>
          ) : (
            <ul className="flex min-w-0 flex-1 items-center justify-end gap-2">
              {list.map((item) => (
                <li key={item.key} className="min-w-0">
                  <Tip text={`${item.what}: ${item.detail.join(", ")}`} tabStop={false}>
                    <Chip item={item}>
                      {item.brand ? (
                        <BrandIcon provider={item.brand} size={16} />
                      ) : (
                        item.Icon && (
                          <item.Icon aria-hidden size={16} className={TONE_TEXT[item.tone]} />
                        )
                      )}
                      <span className="sr-only whitespace-nowrap @3xl:not-sr-only">
                        {item.label}
                      </span>
                      {item.detail.length > 1 && (
                        <span className="rounded-md bg-fill-strong px-1.5 text-xs leading-5 tabular-nums text-ink-muted">
                          {item.detail.length}
                        </span>
                      )}
                    </Chip>
                  </Tip>
                </li>
              ))}
            </ul>
          )}
        </aside>
      </div>
      <div ref={end} aria-hidden className="h-px" />
    </>
  );
}

function Chip({ item, children }: { item: Item; children: ReactNode }) {
  if (item.href) {
    return (
      <a href={item.href} target="_blank" rel="noreferrer" className={CHIP}>
        {children}
      </a>
    );
  }
  if (item.provider) {
    return (
      <Link to="/" search={{ provider: item.provider }} className={CHIP}>
        {children}
      </Link>
    );
  }
  if (item.key === "error") return <span className={CHIP}>{children}</span>;
  if (item.activity) {
    return (
      <Link to="/activity" search={{ show: "failures", since: 1 }} className={CHIP}>
        {children}
      </Link>
    );
  }
  if (item.models) {
    return (
      <Link to="/accounts" search={{ models: "open" }} className={CHIP}>
        {children}
      </Link>
    );
  }
  return (
    <Link to="/accounts" search={item.account ? { focus: item.account } : {}} className={CHIP}>
      {children}
    </Link>
  );
}
