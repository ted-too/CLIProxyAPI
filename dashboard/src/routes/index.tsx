import { useQuery } from "@tanstack/react-query";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { ChevronLeft, ChevronRight, RefreshCw } from "lucide-react";
import { useMemo, type CSSProperties } from "react";

import { Segmented } from "@/components/analytics-dashboard/ui";
import { ProviderSection, type QuotaView } from "@/components/quota/provider-section";
import { Shell } from "@/components/shell";
import { BrandAvatar, Empty, Pill } from "@/components/ui";
import { formatDate, maskLabel, parseTime, providerName, when } from "@/lib/format";
import { historyByAccount, providersOf } from "@/lib/pool";
import { historyQuery, useQuota, useRefreshQuota } from "@/lib/queries";
import { useSession } from "@/lib/session";
import type { Recommendation } from "@/lib/types";
import { useNow } from "@/lib/use-now";

const DAY = 86_400_000;
/** Days of the past and of the whole range the chart shows. */
const DAYS_BACK = 3;
const DAYS_SHOWN = 14;
const MAX_HISTORY_DAYS = 35;

const BURN_HOURS = ["1", "3", "6"] as const;
const FUTURES = [
  { id: "0", label: "None" },
  { id: "0.5", label: "Half" },
  { id: "1", label: "Same" },
  { id: "2", label: "Double" },
];

type Search = {
  provider?: string;
  view?: QuotaView;
  burn?: (typeof BURN_HOURS)[number];
  future?: string;
  accounts?: boolean;
  /** Weeks the range is moved from today; negative looks back. */
  week?: number;
};

export const Route = createFileRoute("/")({
  validateSearch: (search: Record<string, unknown>): Search => ({
    ...(typeof search["provider"] === "string" ? { provider: search["provider"] } : {}),
    ...(search["view"] === "drain" ? { view: "drain" as const } : {}),
    ...(BURN_HOURS.includes(search["burn"] as (typeof BURN_HOURS)[number]) && search["burn"] !== "3"
      ? { burn: search["burn"] as (typeof BURN_HOURS)[number] }
      : {}),
    ...(FUTURES.some((option) => option.id === search["future"]) && search["future"] !== "1"
      ? { future: search["future"] as string }
      : {}),
    ...(search["accounts"] === true ? { accounts: true } : {}),
    ...(typeof search["week"] === "number" &&
    Number.isInteger(search["week"]) &&
    search["week"] !== 0
      ? { week: search["week"] }
      : {}),
  }),
  component: QuotaPage,
});

function startOfDay(ms: number): number {
  const date = new Date(ms);
  date.setHours(0, 0, 0, 0);
  return date.getTime();
}

const ADVICE_TITLES: Record<Recommendation["action"], string> = {
  redeem_now: "Redeem a banked reset now",
  redeem_before_expiry: "Redeem a banked reset before it expires",
  let_expire: "A banked reset can be left to expire",
  hold: "Keep this banked reset",
};

function QuotaPage() {
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const set = (patch: Search) =>
    void navigate({ search: (previous) => ({ ...previous, ...patch }), replace: true });
  const { showEmails } = useSession();
  const now = useNow();

  const view = search.view ?? "remaining";
  const burn = search.burn ?? "3";
  const future = search.future ?? "1";
  const week = Math.max(-4, Math.min(4, search.week ?? 0));
  const from = startOfDay(now) - DAYS_BACK * DAY + week * 7 * DAY;
  const to = from + DAYS_SHOWN * DAY;
  const historyDays = Math.min(
    MAX_HISTORY_DAYS,
    Math.max(DAYS_BACK + 1, Math.ceil((now - from) / DAY) + 1),
  );

  const quota = useQuota();
  const history = useQuery(historyQuery(historyDays));
  const refresh = useRefreshQuota();
  const byAccount = useMemo(() => historyByAccount(history.data?.accounts), [history.data]);

  const report = quota.data;
  const providers = useMemo(() => (report ? providersOf(report) : []), [report]);
  const filter =
    search.provider && providers.some((group) => group.provider === search.provider)
      ? search.provider
      : "all";
  const shown = providers.filter((group) => filter === "all" || group.provider === filter);
  const advice = (report?.recommendations ?? []).filter((item) => item.action !== "hold");

  return (
    <Shell
      title="Quota"
      actions={
        <button
          type="button"
          className="btn btn-primary press"
          disabled={refresh.isPending}
          onClick={() => refresh.mutate()}
        >
          <span className="inline-flex items-center gap-1.5">
            <RefreshCw
              aria-hidden
              size={14}
              className={refresh.isPending ? "animate-spin" : undefined}
            />
            {refresh.isPending ? "Reading…" : "Refresh"}
          </span>
        </button>
      }
    >
      <div className="page-content">
        <header className="page-head enter" style={{ "--i": 1 } as CSSProperties}>
          <div className="page-head-text">
            <h1 className="page-title">Quota</h1>
            <p className="page-sub">
              {formatDate(from)} – {formatDate(to - DAY)}
              {report && ` · routing: ${report.strategy}`}
            </p>
          </div>
          {providers.length > 1 && (
            <Segmented
              label="Provider"
              value={filter}
              onChange={(value) =>
                void navigate({
                  search: ({ provider: _provider, ...rest }) =>
                    value === "all" ? rest : { ...rest, provider: value },
                  replace: true,
                })
              }
              options={[
                { id: "all", label: "All" },
                ...providers.map((group) => ({
                  id: group.provider,
                  label: providerName(group.provider),
                })),
              ]}
            />
          )}
        </header>

        <div className="toolbar enter flex-wrap" style={{ "--i": 1.5 } as CSSProperties}>
          <Segmented
            label="What the chart shows"
            value={view}
            onChange={(value) => set({ view: value })}
            options={[
              { id: "remaining", label: "Remaining" },
              { id: "drain", label: "Drain rate" },
            ]}
          />
          <span className="pl-2 text-[13px] text-ink-subtle">Burn over</span>
          <Segmented
            label="Hours the burn rate is measured over"
            value={burn}
            onChange={(value) => set({ burn: value })}
            options={BURN_HOURS.map((hours) => ({ id: hours, label: `${hours}h` }))}
          />
          <span className="pl-2 text-[13px] text-ink-subtle">Future use</span>
          <Segmented
            label="Future use, compared with now"
            value={future}
            onChange={(value) => set({ future: value })}
            options={FUTURES}
          />
          <button
            type="button"
            className="btn press"
            aria-pressed={search.accounts === true}
            disabled={view === "drain"}
            onClick={() => set({ accounts: !search.accounts })}
          >
            {search.accounts ? "Per account: on" : "Per account"}
          </button>
          <span className="ml-auto flex items-center gap-1">
            <button
              type="button"
              className="icon-btn press"
              aria-label="Earlier week"
              disabled={week <= -4}
              onClick={() => set({ week: week - 1 })}
            >
              <ChevronLeft aria-hidden size={16} />
            </button>
            <button
              type="button"
              className="btn press"
              disabled={week === 0}
              onClick={() => set({ week: 0 })}
            >
              Today
            </button>
            <button
              type="button"
              className="icon-btn press"
              aria-label="Later week"
              disabled={week >= 4}
              onClick={() => set({ week: week + 1 })}
            >
              <ChevronRight aria-hidden size={16} />
            </button>
          </span>
        </div>

        {quota.isError && !report && (
          <Empty title="The hub could not be reached">{quota.error.message}</Empty>
        )}
        {refresh.isError && (
          <p role="alert" className="mb-3 text-[13px] text-critical">
            Refresh failed: {refresh.error.message}
          </p>
        )}

        {report && advice.length > 0 && (
          <section
            className="block enter"
            style={{ "--i": 2 } as CSSProperties}
            aria-label="Banked reset advice"
          >
            <ul className="pr-list">
              {advice.map((item) => {
                const redeemBy = parseTime(item.redeem_by);
                return (
                  <li key={`${item.auth_index}:${item.reset_id}`} className="pr-row">
                    <BrandAvatar provider={item.provider} />
                    <div className="pr-text">
                      <p className="pr-title">{ADVICE_TITLES[item.action]}</p>
                      <p className="pr-sub">
                        {maskLabel(item.label, showEmails)} · {item.message}
                        {redeemBy !== null && ` Redeem by ${when(redeemBy, now)}.`}
                      </p>
                    </div>
                    <Pill tone={item.urgency === "urgent" ? "bad" : "warning"}>
                      {item.urgency === "urgent" ? "Urgent" : "Soon"}
                    </Pill>
                  </li>
                );
              })}
            </ul>
          </section>
        )}

        {report && shown.length === 0 && (
          <Empty title="No accounts report quota yet">
            Add an account, or wait for the first request to pass through the hub.
          </Empty>
        )}

        {/* While newer history loads, the charts keep what they had. */}
        <div
          className={
            history.isPlaceholderData ? "opacity-60 transition-opacity" : "transition-opacity"
          }
        >
          {report &&
            shown.map((group, index) => (
              <ProviderSection
                key={group.provider}
                index={index}
                report={report}
                history={byAccount}
                provider={group.provider}
                now={now}
                showEmails={showEmails}
                view={view}
                burnHours={Number(burn)}
                future={Number(future)}
                perAccount={search.accounts === true}
                from={from}
                to={to}
              />
            ))}
        </div>

        {report && (
          <p className="pb-2 pt-4 text-xs leading-5 text-ink-subtle">
            The hub reads a provider when a conversation uses an account or when you open this page,
            at most every {Math.round(report.min_refresh_interval_seconds / 60)} minutes per
            account, and never while idle. Projections assume a steady burn rate and leave banked
            resets unredeemed.
          </p>
        )}
      </div>
    </Shell>
  );
}
