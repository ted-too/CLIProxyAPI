import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  Ban,
  CircleAlert,
  EyeOff,
  LoaderCircle,
  LogIn,
  PiggyBank,
  ShieldAlert,
  TriangleAlert,
  Unplug,
  type LucideIcon,
} from "lucide-react";
import type { ReactNode } from "react";

import { familyName } from "@/components/limits";
import { Tip } from "@/components/ui";
import { ApiError } from "@/lib/api";
import { maskLabel, parseTime, providerName, shortWhen } from "@/lib/format";
import { useHubInfo } from "@/lib/hub-info";
import { credentialsQuery, quotaQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import { useNow } from "@/lib/use-now";

type Tone = "warning" | "critical";

type Item = {
  key: string;
  tone: Tone;
  Icon: LucideIcon;
  /** One or two words; the rest is in the tip. */
  label: string;
  /** What the tip opens with. */
  what: string;
  /** Who or what it is about, listed in the tip and counted on the chip. */
  detail: string[];
  /** Where it is dealt with: one account, a provider's quota, or the provider's own page. */
  account?: string;
  provider?: string;
  href?: string;
};

const CHIP =
  "inline-flex h-9 items-center gap-2 rounded-[10px] bg-fill px-3 text-[13px] font-medium text-ink no-underline outline-none transition-colors hover:bg-fill-strong focus-visible:ring-2 focus-visible:ring-line-strong";

const TONE_TEXT: Record<Tone, string> = { warning: "text-warning", critical: "text-critical" };
const TONE_TILE: Record<Tone, string> = {
  warning: "bg-warning/15 text-warning",
  critical: "bg-critical/15 text-critical",
};

/**
 * What needs the owner. It is only there when something does, or when the
 * hub is down; it floats at the bottom of the page while there is more to
 * scroll and settles into place at the end.
 */
export function StatusBar() {
  const { showEmails } = useSession();
  const now = useNow();
  const hub = useHubInfo();
  const quota = useQuery(quotaQuery);
  const credentials = useQuery(credentialsQuery);
  const report = quota.data;
  const name = (label: string) => maskLabel(label, showEmails);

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

  // An account is named once, under the most pressing thing about it.
  const named = new Set<string>();
  for (const file of credentials.data?.files ?? []) {
    if (file.disabled) {
      // Paused is the owner's own choice.
      named.add(file.auth_index);
    } else if (file.requires_sign_in) {
      named.add(file.auth_index);
      add(
        {
          key: "signin",
          tone: "critical",
          Icon: LogIn,
          label: "Sign in",
          what: "The provider wants a new sign-in",
          account: file.auth_index,
        },
        name(file.email || file.name),
      );
    } else if (file.unavailable || file.status === "error") {
      named.add(file.auth_index);
      add(
        {
          key: "down",
          tone: "critical",
          Icon: CircleAlert,
          label: "Down",
          what: "The hub cannot use",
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
          what: "Google wants the account verified",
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
          Icon: EyeOff,
          label: "Unread",
          what: "The hub cannot read the limits of",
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
        what: "A banked reset is worth redeeming",
        provider: advice.provider,
      },
      `${name(advice.label)}${by === null ? "" : ` by ${shortWhen(by, now)}`}`,
    );
  }
  // A group of models none of whose accounts has room: requests for it fail.
  // An account that has not been read yet is not known to be full.
  for (const routing of report?.routing ?? []) {
    if (routing.order.length === 0 || !routing.order.every((entry) => entry.blocked)) continue;
    const models = routing.models ?? [];
    const family =
      models.length > 0 ? familyName(models, routing.provider) : providerName(routing.provider);
    add(
      {
        key: `full:${routing.provider}:${models.join(",")}`,
        tone: "critical",
        Icon: Ban,
        label: `${family} full`,
        what: "Requests fail until a limit refills. Every account is used up or in reserve",
        provider: routing.provider,
      },
      models.length > 0 ? `${providerName(routing.provider)}, ${family} models` : family,
    );
  }

  // The hub is down when nothing answers, or the last read of it failed for a reason that is not ours.
  const failed = quota.isError && !(quota.error instanceof ApiError && quota.error.status < 500);
  const down = hub.reachable === false || failed;
  const list = [...items.values()];
  // Nothing wrong, nothing shown.
  if (!down && list.length === 0) return null;

  const needing = list.reduce((sum, item) => sum + item.detail.length, 0);
  const tone: Tone = down || list.some((item) => item.tone === "critical") ? "critical" : "warning";
  const LeadIcon = down ? Unplug : TriangleAlert;

  return (
    // The fade keeps rows from showing under and through the bar while it floats.
    <div
      className="sticky bottom-0 z-[2] -mx-2 mt-4 px-2 pb-4 pt-8"
      style={{ background: "linear-gradient(to bottom, transparent, var(--hub-bg-flat) 55%)" }}
    >
      <aside
        aria-label={down ? "Hub down" : "Needs you"}
        className="flex min-h-[68px] flex-wrap items-center gap-x-4 gap-y-3 rounded-2xl border border-line-strong bg-panel py-3.5 pl-3.5 pr-4 shadow-[0_16px_40px_-12px_rgb(0_0_0/0.55)]"
      >
        <span
          aria-hidden
          className={`flex size-10 shrink-0 items-center justify-center rounded-xl ${TONE_TILE[tone]}`}
        >
          <LeadIcon size={18} />
        </span>
        <span className="mr-2 whitespace-nowrap text-[15px] font-semibold text-ink">
          {down ? "Hub down" : `${needing} ${needing === 1 ? "needs" : "need"} you`}
        </span>
        {down ? (
          <span className="ml-auto inline-flex items-center gap-2 pr-1 text-[13px] text-ink-muted">
            <LoaderCircle aria-hidden size={14} className="animate-spin" />
            Retrying
          </span>
        ) : (
          <ul className="flex min-w-0 flex-1 flex-wrap items-center justify-end gap-2">
            {list.map((item) => (
              <li key={item.key}>
                <Tip text={`${item.what}: ${item.detail.join(", ")}.`} tabStop={false}>
                  <Chip item={item}>
                    <item.Icon aria-hidden size={15} className={TONE_TEXT[item.tone]} />
                    {item.label}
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
  return (
    <Link to="/accounts" search={item.account ? { focus: item.account } : {}} className={CHIP}>
      {children}
    </Link>
  );
}
