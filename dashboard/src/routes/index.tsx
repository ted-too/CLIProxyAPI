import { useQuery } from "@tanstack/react-query";
import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { ChevronLeft, ChevronRight, RefreshCw } from "lucide-react";
import { useMemo } from "react";

import { ActionLabel, AppShell } from "@/components/app-shell";
import { DashboardButton, DashboardFilterMenu } from "@/components/block/dashboard-shell";
import { Advice } from "@/components/quota/advice";
import { ProviderCard, type QuotaView } from "@/components/quota/provider-card";
import { Empty, Segmented } from "@/components/ui";
import { formatDate, providerName } from "@/lib/format";
import { historyByAccount, providersOf } from "@/lib/pool";
import { historyQuery, useQuota, useRefreshQuota } from "@/lib/queries";
import { useSession } from "@/lib/session";
import { useNow } from "@/lib/use-now";

const DAY = 86_400_000;
/** Days of the past and of the whole range the chart shows. */
const DAYS_BACK = 3;
const DAYS_SHOWN = 14;
const MAX_HISTORY_DAYS = 35;

const BURN_HOURS = ["1", "3", "6"] as const;
const FUTURES = [
  { value: "1", label: "Same as now" },
  { value: "0.5", label: "Half as much" },
  { value: "2", label: "Twice as much" },
  { value: "0", label: "No use" },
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
    ...(FUTURES.some((option) => option.value === search["future"]) && search["future"] !== "1"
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
  const shown = providers.filter((group) => !search.provider || group.provider === search.provider);
  const accountCount = report?.accounts.length ?? 0;
  const unread = report?.accounts.filter((account) => account.error).length ?? 0;

  return (
    <AppShell
      title="Quota"
      {...(report
        ? {
            status:
              unread > 0
                ? `${accountCount} accounts · ${unread} unread`
                : `${accountCount} accounts`,
            statusTone: unread > 0 ? ("warning" as const) : ("success" as const),
          }
        : {})}
      tabs={[
        { value: "all", label: `All · ${accountCount}` },
        ...providers.map((group) => ({
          value: group.provider,
          label: `${providerName(group.provider)} · ${group.accounts.length}`,
        })),
      ]}
      tab={
        search.provider && providers.some((group) => group.provider === search.provider)
          ? search.provider
          : "all"
      }
      onTabChange={(value) =>
        void navigate({
          search: ({ provider: _provider, ...rest }) =>
            value === "all" ? rest : { ...rest, provider: value },
          replace: true,
        })
      }
      actions={
        <DashboardButton
          variant="primary"
          size="md"
          disabled={refresh.isPending}
          onClick={() => refresh.mutate()}
        >
          <RefreshCw aria-hidden className={refresh.isPending ? "animate-spin" : undefined} />
          <ActionLabel>{refresh.isPending ? "Reading…" : "Refresh all"}</ActionLabel>
        </DashboardButton>
      }
      filters={
        <>
          <Segmented
            label="What the chart shows"
            value={view}
            onChange={(value) => set(value === "drain" ? { view: "drain" } : { view: "remaining" })}
            options={[
              { value: "remaining", label: "Remaining" },
              { value: "drain", label: "Drain rate" },
            ]}
          />
          <span className="pl-2 text-[13px] text-(--obsidian-dashboard-shell-text-muted)">
            Burn rate
          </span>
          <Segmented
            label="Hours the burn rate is measured over"
            value={burn}
            onChange={(value) => set({ burn: value })}
            options={BURN_HOURS.map((hours) => ({ value: hours, label: `${hours}h` }))}
          />
          <DashboardFilterMenu
            label="Future usage"
            value={future}
            options={FUTURES}
            onValueChange={(value) => set({ future: value })}
          />
          <DashboardButton
            variant={search.accounts ? "secondary" : "muted"}
            size="md"
            aria-pressed={search.accounts === true}
            disabled={view === "drain"}
            onClick={() => set({ accounts: !search.accounts })}
          >
            Per account
          </DashboardButton>
        </>
      }
      toolbarActions={
        <>
          <span className="pr-2 text-[13px] tabular-nums text-(--obsidian-dashboard-shell-text-muted)">
            {formatDate(from)} to {formatDate(to - DAY)}
          </span>
          <DashboardButton
            variant="ghost"
            size="icon"
            aria-label="Earlier week"
            disabled={week <= -4}
            onClick={() => set({ week: week - 1 })}
          >
            <ChevronLeft aria-hidden />
          </DashboardButton>
          <DashboardButton
            variant="secondary"
            size="md"
            disabled={week === 0}
            onClick={() => set({ week: 0 })}
          >
            Today
          </DashboardButton>
          <DashboardButton
            variant="ghost"
            size="icon"
            aria-label="Later week"
            disabled={week >= 4}
            onClick={() => set({ week: week + 1 })}
          >
            <ChevronRight aria-hidden />
          </DashboardButton>
        </>
      }
    >
      <div className="mx-auto flex w-full max-w-[1500px] flex-col gap-4 p-4 pt-0">
        {quota.isError && !report && (
          <Empty title="The hub could not be reached">{quota.error.message}</Empty>
        )}
        {refresh.isError && (
          <p role="alert" className="text-[13px] text-critical">
            Refresh failed: {refresh.error.message}
          </p>
        )}
        {report && (
          <>
            <Advice recommendations={report.recommendations} now={now} showEmails={showEmails} />
            {shown.length === 0 && (
              <Empty title="No accounts report quota yet">
                Add an account, or wait for the first request to pass through the hub.
              </Empty>
            )}
            {/* While newer history loads, the charts keep what they had. */}
            <div
              className={
                history.isPlaceholderData
                  ? "flex flex-col gap-4 opacity-60 transition-opacity"
                  : "flex flex-col gap-4 transition-opacity"
              }
            >
              {shown.map((group) => (
                <ProviderCard
                  key={group.provider}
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
            <p className="px-1 pb-2 text-xs leading-5 text-ink-subtle">
              Routing is {report.strategy}. The hub reads a provider when a conversation uses an
              account or when you open this page, at most every{" "}
              {Math.round(report.min_refresh_interval_seconds / 60)} minutes per account, and never
              while idle. Projections assume a steady burn rate and leave banked resets unredeemed.
            </p>
          </>
        )}
      </div>
    </AppShell>
  );
}
