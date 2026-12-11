import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Ban, Check, CircleAlert, LogIn, Pause, PiggyBank, ShieldAlert } from "lucide-react";
import type { ReactNode } from "react";

import { Tip } from "@/components/ui";
import { ago, maskLabel, parseTime, providerName, shortWhen } from "@/lib/format";
import { useHubInfo } from "@/lib/hub-info";
import { credentialsQuery, quotaQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import { useNow } from "@/lib/use-now";
import { cn } from "@/lib/utils";

type Item = {
  key: string;
  tone: "warning" | "critical" | "neutral";
  icon: ReactNode;
  text: string;
  tip: string;
  /** Where it can be dealt with: one account, or a provider's quota. */
  account?: string;
  provider?: string;
};

const LINK =
  "inline-flex items-center gap-1.5 rounded text-[13px] text-ink no-underline outline-none hover:underline focus-visible:ring-2 focus-visible:ring-line-strong";

const TONES: Record<Item["tone"], string> = {
  warning: "text-warning",
  critical: "text-critical",
  neutral: "text-ink-subtle",
};

/**
 * What needs the owner, and whether the hub is up. It floats at the bottom of
 * the page while there is more to scroll and settles into place at the end.
 */
export function StatusBar() {
  const { showEmails } = useSession();
  const now = useNow();
  const hub = useHubInfo();
  const quota = useQuery(quotaQuery);
  const credentials = useQuery(credentialsQuery);
  const report = quota.data;
  const files = credentials.data?.files ?? [];
  const name = (label: string) => maskLabel(label, showEmails);
  const items: Item[] = [];

  for (const file of files) {
    if (file.requires_sign_in && !file.disabled) {
      items.push({
        key: `signin:${file.auth_index}`,
        tone: "critical",
        icon: <LogIn aria-hidden size={13} />,
        text: `Sign in · ${name(file.email || file.name)}`,
        tip: "The provider wants this account signed in again.",
        account: file.auth_index,
      });
    }
  }
  for (const account of report?.accounts ?? []) {
    if (account.action?.kind === "verify_account") {
      items.push({
        key: `verify:${account.auth_index}`,
        tone: "warning",
        icon: <ShieldAlert aria-hidden size={13} />,
        text: `Verify · ${name(account.label)}`,
        tip: account.action.message,
        account: account.auth_index,
      });
    } else if (account.error) {
      items.push({
        key: `error:${account.auth_index}`,
        tone: "critical",
        icon: <CircleAlert aria-hidden size={13} />,
        text: `Unread · ${name(account.label)}`,
        tip: `The hub could not read this account's limits: ${account.error}`,
        account: account.auth_index,
      });
    }
  }
  for (const advice of report?.recommendations ?? []) {
    if (advice.action === "hold") continue;
    const by = parseTime(advice.redeem_by);
    items.push({
      key: `banked:${advice.auth_index}:${advice.reset_id}`,
      tone: advice.urgency === "urgent" ? "critical" : "warning",
      icon: <PiggyBank aria-hidden size={13} />,
      text: `Banked reset${by === null ? "" : ` · by ${shortWhen(by, now)}`}`,
      tip: `${name(advice.label)}: ${advice.message}`,
      provider: advice.provider,
    });
  }
  // A provider with no account that has room: the default group of models only.
  for (const routing of report?.routing ?? []) {
    if ((routing.models ?? []).length > 0 || routing.order.length === 0) continue;
    if (routing.order.every((entry) => entry.blocked || entry.basis === "unknown")) {
      items.push({
        key: `blocked:${routing.provider}`,
        tone: "critical",
        icon: <Ban aria-hidden size={13} />,
        text: `${providerName(routing.provider)} · no room`,
        tip: "Every account of this provider is used up, in reserve or unread.",
        provider: routing.provider,
      });
    }
  }
  const paused = files.filter((file) => file.disabled).length;
  if (paused > 0) {
    items.push({
      key: "paused",
      tone: "neutral",
      icon: <Pause aria-hidden size={12} />,
      text: `${paused} paused`,
      tip: "Paused accounts take no new conversations until you resume them.",
    });
  }

  const down = hub.reachable === false || (quota.isError && !report);
  const lastRead = Math.max(
    0,
    ...(report?.accounts ?? []).map((account) => parseTime(account.usage_at) ?? 0),
  );

  return (
    <aside
      className="save-bar mt-4! flex-wrap gap-x-3! gap-y-2! py-2.5! pr-4!"
      aria-label="Hub status"
    >
      <Tip
        text={
          down
            ? "The hub did not answer the last request."
            : `Hub ${hub.version || "version unknown"}${hub.commit ? `, commit ${hub.commit}` : ""}.`
        }
        className="items-center gap-2 text-[13px] font-medium text-ink"
      >
        <span
          aria-hidden
          className={cn("relative flex size-2 rounded-full", down ? "bg-critical" : "bg-good")}
        />
        {down ? "Hub unreachable" : "Hub up"}
      </Tip>
      <span aria-hidden className="h-4 w-px bg-line-strong" />
      {items.length === 0 ? (
        <span className="inline-flex items-center gap-1.5 text-[13px] text-ink-muted">
          <Check aria-hidden size={14} className="text-good" />
          Nothing needs you
        </span>
      ) : (
        <ul className="flex min-w-0 flex-1 flex-wrap items-center gap-x-4 gap-y-1.5">
          {items.map((item) => (
            <li key={item.key}>
              <Tip text={item.tip} tabStop={false}>
                {item.provider ? (
                  <Link to="/" search={{ provider: item.provider }} className={LINK}>
                    <span className={TONES[item.tone]}>{item.icon}</span>
                    {item.text}
                  </Link>
                ) : (
                  <Link
                    to="/accounts"
                    search={item.account ? { focus: item.account } : {}}
                    className={LINK}
                  >
                    <span className={TONES[item.tone]}>{item.icon}</span>
                    {item.text}
                  </Link>
                )}
              </Tip>
            </li>
          ))}
        </ul>
      )}
      <span className="ml-auto whitespace-nowrap text-xs tabular-nums text-ink-subtle">
        {hub.version && <span>{hub.version.replace(/^.*-/, "")}</span>}
        {lastRead > 0 && (
          <span>
            {" "}
            · read {ago(lastRead, now) === "now" ? "just now" : `${ago(lastRead, now)} ago`}
          </span>
        )}
      </span>
    </aside>
  );
}
