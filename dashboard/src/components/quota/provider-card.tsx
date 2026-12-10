import NumberFlow from "@number-flow/react";
import { useMemo, useState } from "react";

import {
  ChartLegend,
  TimeChart,
  type ChartMarker,
  type ChartSeries,
} from "@/components/time-chart";
import {
  Badge,
  Card,
  Meter,
  ProviderMark,
  Segmented,
  Stat,
  Td,
  Th,
  providerColor,
} from "@/components/ui";
import {
  duration,
  formatDate,
  maskLabel,
  parseTime,
  percent,
  providerName,
  relative,
  when,
} from "@/lib/format";
import {
  accountSeries,
  burnRate,
  drainSeries,
  familiesOf,
  poolAccounts,
  poolSeries,
  project,
  valueAt,
  type Family,
  type PoolAccount,
  type Step,
  type Vertex,
} from "@/lib/pool";
import type { AccountHistory, QuotaReport, QuotaWindow } from "@/lib/types";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
/** Figures such as "pool empty" look this far ahead, however little of it the chart shows. */
const OUTLOOK = 14 * DAY;
const SERIES_COLORS = Array.from({ length: 8 }, (_, index) => `var(--series-${index + 1})`);

export type QuotaView = "remaining" | "drain";

export type QuotaControls = {
  view: QuotaView;
  burnHours: number;
  /** Multiplies today's burn rate for the projection. */
  future: number;
  perAccount: boolean;
  from: number;
  to: number;
};

type ProviderCardProps = QuotaControls & {
  report: QuotaReport;
  history: Map<string, AccountHistory>;
  provider: string;
  now: number;
  showEmails: boolean;
};

function familyLabel(family: Family): string {
  if (family.models.length === 0) return "All models";
  return family.models
    .map((name) => (name === "gpt" ? "GPT" : name.charAt(0).toUpperCase() + name.slice(1)))
    .join(" and ");
}

/** A step series from `from` on, opening with the value it held then. */
function remainingFrom(steps: Step[], from: number): Vertex[] {
  const out: Vertex[] = [];
  const opening = valueAt(steps, from);
  if (opening !== null) out.push({ t: from, v: 100 - opening });
  for (const step of steps) if (step.t > from) out.push({ t: step.t, v: 100 - step.v });
  return out;
}

function niceCeiling(value: number): number {
  if (value <= 0) return 1;
  const magnitude = 10 ** Math.floor(Math.log10(value));
  for (const factor of [1, 2, 5, 10]) if (value <= factor * magnitude) return factor * magnitude;
  return 10 * magnitude;
}

/** One provider's pool for one model family: where it stands, how it got there, where it is heading. */
export function ProviderCard({
  report,
  history,
  provider,
  now,
  showEmails,
  view,
  burnHours,
  future,
  perAccount,
  from,
  to,
}: ProviderCardProps) {
  const families = useMemo(() => familiesOf(report, provider), [report, provider]);
  const [familyKey, setFamilyKey] = useState("");
  const family =
    families.find((candidate) => candidate.key === familyKey) ?? (families[0] as Family);

  const model = useMemo(() => {
    const listed = poolAccounts(report, provider, family, now);
    // An account the hub has no weekly reading for cannot be counted on, so
    // it is listed below but left out of the pool.
    const accounts = listed.filter((account) => account.weekly.length > 0);
    const series = accounts.map((account) =>
      accountSeries(history.get(account.authIndex), account, family, now),
    );
    const pool = poolSeries(series, from, Math.min(now, to));
    const burn = burnRate(series, now, burnHours * HOUR);
    const rate = burn.perHour * future;
    const projection = project(accounts, rate, now, Math.max(to, now + OUTLOOK));
    return { listed, accounts, series, pool, burn, rate, projection };
  }, [report, provider, family, now, history, from, to, burnHours, future]);

  const { listed, accounts, series, pool, burn, rate, projection } = model;
  const capacity = accounts.length * 100;
  const remaining = accounts.reduce((sum, account) => sum + (100 - account.used), 0);
  const color = providerColor(provider);
  const name = (account: PoolAccount | undefined) =>
    account ? maskLabel(account.label, showEmails) : "";
  const byIndex = (authIndex: string) =>
    accounts.find((account) => account.authIndex === authIndex);

  // An account keeps its color whatever its rank: colors follow the address.
  const colorOf = useMemo(() => {
    const ordered = accounts.map((account) => account.authIndex).toSorted();
    return (authIndex: string) =>
      SERIES_COLORS[ordered.indexOf(authIndex) % SERIES_COLORS.length] as string;
  }, [accounts]);

  let chart: {
    series: ChartSeries[];
    yMax: number;
    unit: string;
    format: (value: number) => string;
    markers: ChartMarker[];
    title: string;
  };
  if (view === "drain") {
    const bins = drainSeries(series, from, Math.min(now, to));
    const peak = Math.max(rate, ...bins.map((bin) => bin.v));
    chart = {
      title: `${providerName(provider)} pool, percent used per hour`,
      series: [
        {
          id: "pool",
          label: "Pool",
          color,
          recorded: bins,
          projected: [
            { t: now, v: rate },
            { t: to, v: rate },
          ],
        },
      ],
      yMax: niceCeiling(peak),
      unit: "per hour",
      format: (value) => percent(value),
      markers: [],
    };
  } else if (perAccount) {
    chart = {
      title: `${providerName(provider)} accounts, percent of weekly limit left`,
      series: accounts.map((account, index) => ({
        id: account.authIndex,
        label: name(account),
        color: colorOf(account.authIndex),
        recorded: remainingFrom(series[index] ?? [], from),
        projected: projection.accounts[account.authIndex] ?? [],
      })),
      yMax: 100,
      unit: "left",
      format: (value) => percent(value, 0),
      markers: [],
    };
  } else {
    chart = {
      title: `${providerName(provider)} pool, percent of weekly limits left`,
      series: [
        {
          id: "pool",
          label: "Pool",
          color,
          recorded: pool.points.map((point) => ({ t: point.t, v: point.remaining })),
          projected: projection.line,
        },
      ],
      yMax: Math.max(capacity, 100),
      unit: "left",
      format: (value) => percent(value, 0),
      markers:
        projection.poolEmpty === null
          ? []
          : [{ t: projection.poolEmpty, v: 0, label: `Empty ${when(projection.poolEmpty, now)}` }],
    };
  }

  const outlookEnd = formatDate(now + OUTLOOK);
  const burnLabel =
    burn.known && burn.spanMs < burnHours * HOUR - 5 * 60_000
      ? `Burn, last ${duration(burn.spanMs)}`
      : `Burn, last ${burnHours}h`;
  const firstUp = accounts.find((account) => account.rank?.rank === 1);

  return (
    <Card aria-label={`${providerName(provider)} quota`}>
      <div className="flex flex-wrap items-start justify-between gap-x-10 gap-y-4 px-6 pt-5 xl:flex-nowrap">
        <div className="shrink-0">
          <div className="flex flex-wrap items-center gap-2.5">
            <ProviderMark provider={provider} />
            <h2 className="text-[15px] font-semibold text-ink">{providerName(provider)}</h2>
            <span className="text-[13px] text-ink-subtle">
              {listed.length} {listed.length === 1 ? "account" : "accounts"}
              {listed.length > accounts.length && ` · ${listed.length - accounts.length} unread`}
            </span>
            {families.length > 1 && (
              <Segmented
                label="Model group"
                value={family.key}
                onChange={setFamilyKey}
                options={families.map((candidate) => ({
                  value: candidate.key,
                  label: familyLabel(candidate),
                }))}
              />
            )}
          </div>
          <div className="mt-2 flex items-baseline gap-2">
            <NumberFlow
              value={Math.round(remaining)}
              suffix="%"
              className="text-5xl font-semibold tracking-tight text-ink"
            />
            <span className="text-sm text-ink-subtle">of {capacity}% left this week</span>
          </div>
        </div>
        <div className="grid min-w-0 grid-cols-2 gap-x-8 gap-y-3 pt-1 sm:grid-cols-4">
          <Stat
            label="Pool empty"
            title="When every account is out at once, at the current burn rate."
          >
            {projection.poolEmpty !== null
              ? when(projection.poolEmpty, now)
              : burn.known
                ? `Not by ${outlookEnd}`
                : "Measuring"}
          </Stat>
          <Stat
            label="First empty"
            title="The first account to run out, at the current burn rate."
            detail={
              projection.firstEmpty === null
                ? undefined
                : name(byIndex(projection.firstEmpty.authIndex))
            }
          >
            {projection.firstEmpty !== null
              ? `in ${duration(projection.firstEmpty.t - now)}`
              : burn.known
                ? `Not by ${outlookEnd}`
                : "Measuring"}
          </Stat>
          <Stat label="Next reset" title="The next weekly limit to reset and what it gives back.">
            {projection.nextReset === null
              ? "None in 14 days"
              : `+${Math.round(projection.nextReset.gain)}% ${when(projection.nextReset.t, now)}`}
          </Stat>
          <Stat
            label={burnLabel}
            title="Percent of one account's weekly limit used per hour, across the pool."
            detail={burn.known ? undefined : "needs an hour of history"}
          >
            {burn.known ? `${percent(burn.perHour, 1)}/h` : "Measuring"}
          </Stat>
        </div>
      </div>

      <div className="px-3 pt-3">
        <TimeChart
          title={chart.title}
          from={from}
          to={to}
          now={now}
          yMax={chart.yMax}
          formatValue={chart.format}
          unit={chart.unit}
          series={chart.series}
          events={view === "remaining" && !perAccount ? [...pool.events, ...projection.events] : []}
          markers={chart.markers}
        />
      </div>
      <div className="flex flex-wrap items-center justify-between gap-3 px-6 pb-4 pt-1">
        <ChartLegend series={chart.series} />
        {firstUp && (
          <p className="text-[13px] text-ink-muted">
            New conversations go to <span className="text-ink">{name(firstUp)}</span> first.
          </p>
        )}
      </div>

      <div className="overflow-x-auto border-t border-line">
        <table className="w-full min-w-[720px] border-collapse">
          <thead>
            <tr className="border-b border-line">
              <Th className="w-10">#</Th>
              <Th>Account</Th>
              <Th className="w-[24%]">Weekly limit</Th>
              <Th className="w-[20%]">5-hour limit</Th>
              <Th>Routing</Th>
              <Th>Banked resets</Th>
            </tr>
          </thead>
          <tbody>
            {listed.map((account) => (
              <tr key={account.authIndex} className="border-b border-line last:border-b-0">
                <Td className="tabular-nums text-ink-subtle">{account.rank?.rank ?? "–"}</Td>
                <Td>
                  <div className="flex items-center gap-2">
                    {view === "remaining" && perAccount && (
                      <span
                        aria-hidden
                        className="h-0.5 w-3 shrink-0 rounded-full"
                        style={{ background: colorOf(account.authIndex) }}
                      />
                    )}
                    <span className="truncate font-medium">{name(account)}</span>
                  </div>
                  <div className="mt-0.5 text-xs text-ink-subtle">
                    {account.error ? (
                      <span className="text-critical">Could not be read: {account.error}</span>
                    ) : account.usageAt ? (
                      `Read ${relative(account.usageAt, now)}`
                    ) : (
                      "Not read yet"
                    )}
                  </div>
                </Td>
                <Td>
                  <Limits
                    windows={account.weekly}
                    now={now}
                    empty={account.usageAt === null ? "Unknown" : "No weekly limit"}
                  />
                </Td>
                <Td>
                  <Limits
                    windows={account.session}
                    now={now}
                    empty={account.usageAt === null ? "Unknown" : "None"}
                  />
                </Td>
                <Td>
                  <Routing account={account} now={now} />
                </Td>
                <Td>
                  {account.banked.length === 0 ? (
                    <span className="text-ink-subtle">None</span>
                  ) : (
                    <div className="flex flex-col items-start gap-1">
                      {account.banked.map((reset) => {
                        const expires = parseTime(reset.expires_at);
                        return (
                          <Badge
                            key={reset.id}
                            title={reset.label}
                            tone={reset.usable ? "good" : "neutral"}
                          >
                            {reset.count} {reset.usable ? "ready" : "held"}
                            {expires !== null && (
                              <span className="text-ink-muted">· until {formatDate(expires)}</span>
                            )}
                          </Badge>
                        );
                      })}
                    </div>
                  )}
                </Td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </Card>
  );
}

function Limits({ windows, now, empty }: { windows: QuotaWindow[]; now: number; empty: string }) {
  if (windows.length === 0) return <span className="text-ink-subtle">{empty}</span>;
  return (
    <div className="flex flex-col gap-2">
      {windows.map((window) => {
        const reset = parseTime(window.resets_at);
        const rolledOver = reset !== null && reset <= now;
        const used = rolledOver ? 0 : window.used_percent;
        return (
          <div key={window.id} title={window.label}>
            <div className="mb-1 flex items-baseline justify-between gap-3 text-xs">
              <span className="whitespace-nowrap font-medium tabular-nums text-ink">
                {percent(used)} used
                {windows.length > 1 && (
                  <span className="ml-1.5 font-normal text-ink-subtle">
                    {window.models?.length ? window.models.join(", ") : "all"}
                  </span>
                )}
              </span>
              <span className="whitespace-nowrap text-ink-subtle">
                {reset === null || rolledOver || used === 0
                  ? "not started"
                  : `resets ${when(reset, now)}`}
              </span>
            </div>
            <Meter
              value={used}
              reserve={window.reserve_percent ?? 0}
              label={`${window.label}, percent used`}
            />
          </div>
        );
      })}
    </div>
  );
}

function Routing({ account, now }: { account: PoolAccount; now: number }) {
  const rank = account.rank;
  if (!rank) return <span className="text-ink-subtle">Not in rotation</span>;
  const deadline = parseTime(rank.deadline);
  switch (rank.basis) {
    case "exhausted":
      return <Badge tone="critical">Used up</Badge>;
    case "near_limit":
      return (
        <Badge tone="warning" title="Inside its reserve: only used when no other account has room.">
          Nearly full
        </Badge>
      );
    case "banked_reset_expiry":
      return (
        <span>
          Banked reset expires{" "}
          <span className="whitespace-nowrap">
            {deadline === null ? "soon" : when(deadline, now)}
          </span>
        </span>
      );
    case "window_reset":
      return (
        <span className="text-ink-muted">
          Resets{" "}
          <span className="whitespace-nowrap">
            {deadline === null ? "soon" : relative(deadline, now)}
          </span>
        </span>
      );
    case "no_deadline":
      return <span className="text-ink-muted">Nothing to lose yet</span>;
    default:
      return <span className="text-ink-subtle">No reading</span>;
  }
}
