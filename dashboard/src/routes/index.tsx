import { useQuery } from "@tanstack/react-query";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { ChevronLeft, ChevronRight, Info, RefreshCw } from "lucide-react";
import { useMemo, type CSSProperties, type ReactNode } from "react";

import { Segmented } from "@/components/analytics-dashboard/ui";
import { PageHeader } from "@/components/page-header";
import { ProviderTabs } from "@/components/provider-tabs";
import { ProviderSection, type QuotaView } from "@/components/quota/provider-section";
import { Shell } from "@/components/shell";
import { Empty, Tip } from "@/components/ui";
import { ago, formatDate, parseTime } from "@/lib/format";
import { historyByAccount, providersOf } from "@/lib/pool";
import { credentialsQuery, historyQuery, useQuota, useRefreshQuota } from "@/lib/queries";
import { useSession } from "@/lib/session";
import { useNow } from "@/lib/use-now";

const DAY = 86_400_000;
/** Days of the past and of the whole range the chart shows. */
const DAYS_BACK = 3;
const DAYS_SHOWN = 14;
const MAX_HISTORY_DAYS = 35;

const VIEWS: { id: QuotaView; label: string }[] = [
  { id: "pool", label: "Pool" },
  { id: "accounts", label: "Accounts" },
  { id: "drain", label: "Drain" },
];
const BURN_HOURS = ["1", "3", "6"] as const;
const FUTURES = [
  { id: "0", label: "0×" },
  { id: "0.5", label: "½×" },
  { id: "1", label: "1×" },
  { id: "2", label: "2×" },
];

type Search = {
  provider?: string;
  view?: QuotaView;
  burn?: (typeof BURN_HOURS)[number];
  future?: string;
  /** Weeks the range is moved from today; negative looks back. */
  week?: number;
};

export const Route = createFileRoute("/")({
  validateSearch: (search: Record<string, unknown>): Search => ({
    ...(typeof search["provider"] === "string" ? { provider: search["provider"] } : {}),
    ...(search["view"] === "accounts" || search["view"] === "drain"
      ? { view: search["view"] }
      : {}),
    ...(BURN_HOURS.includes(search["burn"] as (typeof BURN_HOURS)[number]) && search["burn"] !== "3"
      ? { burn: search["burn"] as (typeof BURN_HOURS)[number] }
      : {}),
    ...(FUTURES.some((option) => option.id === search["future"]) && search["future"] !== "1"
      ? { future: search["future"] as string }
      : {}),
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

/** A control with its label, kept together when the row wraps. */
function Control({ label, tip, children }: { label: string; tip: string; children: ReactNode }) {
  return (
    <span className="inline-flex items-center gap-2 whitespace-nowrap">
      <Tip text={tip} side="below" className="text-[13px] text-ink-subtle">
        {label}
      </Tip>
      {children}
    </span>
  );
}

function QuotaPage() {
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const set = (patch: Search) =>
    void navigate({ search: (previous) => ({ ...previous, ...patch }), replace: true });
  const { showEmails } = useSession();
  const now = useNow();

  const view = search.view ?? "pool";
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
  const credentials = useQuery(credentialsQuery);
  const refresh = useRefreshQuota();
  const byAccount = useMemo(() => historyByAccount(history.data?.accounts), [history.data]);
  const states = useMemo(
    () => new Map((credentials.data?.files ?? []).map((file) => [file.auth_index, file])),
    [credentials.data],
  );

  const report = quota.data;
  const providers = useMemo(() => (report ? providersOf(report) : []), [report]);
  const filter =
    search.provider && providers.some((group) => group.provider === search.provider)
      ? search.provider
      : "all";
  const shown = providers.filter((group) => filter === "all" || group.provider === filter);
  const lastRead = Math.max(
    0,
    ...(report?.accounts ?? []).map((account) => parseTime(account.usage_at) ?? 0),
  );

  return (
    <Shell title="Quota">
      <div className="page-content">
        <PageHeader
          title="Quota"
          sub={
            report
              ? `${report.accounts.length} accounts · ${report.strategy}${lastRead > 0 ? ` · read ${ago(lastRead, now) === "now" ? "just now" : `${ago(lastRead, now)} ago`}` : ""}`
              : "Weekly allowance across your accounts"
          }
          actions={
            <button
              type="button"
              className="btn press"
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
        />

        <div className="enter mb-3" style={{ "--i": 1.3 } as CSSProperties}>
          <ProviderTabs
            providers={providers.map((group) => ({
              provider: group.provider,
              count: group.accounts.length,
            }))}
            value={filter}
            onChange={(value) =>
              void navigate({
                search: ({ provider: _provider, ...rest }) =>
                  value === "all" ? rest : { ...rest, provider: value },
                replace: true,
              })
            }
          />
        </div>

        <div
          className="enter mb-4 flex flex-wrap items-center gap-x-5 gap-y-2"
          style={{ "--i": 1.5 } as CSSProperties}
        >
          <Segmented
            label="What the chart shows"
            value={view}
            onChange={(value) => set({ view: value })}
            options={VIEWS}
          />
          <Control label="Burn" tip="Hours the burn rate is measured over.">
            <Segmented
              label="Hours the burn rate is measured over"
              value={burn}
              onChange={(value) => set({ burn: value })}
              options={BURN_HOURS.map((hours) => ({ id: hours, label: `${hours}h` }))}
            />
          </Control>
          <Control
            label="Future"
            tip="Use from now on, compared with the measured burn rate: none, half, the same, or double."
          >
            <Segmented
              label="Future use, compared with now"
              value={future}
              onChange={(value) => set({ future: value })}
              options={FUTURES}
            />
          </Control>
          <span className="ml-auto inline-flex items-center gap-1 whitespace-nowrap">
            <span className="pr-2 text-[13px] tabular-nums text-ink-subtle">
              {formatDate(from)} – {formatDate(to - DAY)}
            </span>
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
                credentials={states}
                provider={group.provider}
                now={now}
                showEmails={showEmails}
                view={view}
                burnHours={Number(burn)}
                future={Number(future)}
                from={from}
                to={to}
              />
            ))}
        </div>

        {report && (
          <details className="pb-2 pt-1 text-xs leading-5 text-ink-subtle">
            <summary className="inline-flex cursor-pointer items-center gap-1.5 hover:text-ink-muted">
              <Info aria-hidden size={13} />
              How these numbers work
            </summary>
            <p className="mt-2 max-w-[90ch]">
              Each account's weekly limit counts as 100%. The hub reads a provider when a
              conversation uses an account or when you open this page, at most every{" "}
              {Math.round(report.min_refresh_interval_seconds / 60)} minutes per account, never
              while idle. Projections assume a steady burn rate, follow the routing order, and leave
              out banked resets and 5-hour limits.
            </p>
          </details>
        )}
      </div>
    </Shell>
  );
}
