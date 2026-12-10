import { Flame, Gauge, Hourglass, RotateCcw } from "lucide-react";
import { useId, useMemo, useState, type CSSProperties } from "react";

import { Segmented } from "@/components/analytics-dashboard/ui";
import {
  ChartLegend,
  TimeChart,
  type ChartMarker,
  type ChartSeries,
} from "@/components/time-chart";
import { BrandIcon, Kpi, Pill, SmallButton, providerColor } from "@/components/ui";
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
import type { AccountHistory, BankedReset, QuotaReport } from "@/lib/types";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
/** Figures such as "first empty" look this far ahead, however little of it the chart shows. */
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

type ProviderSectionProps = QuotaControls & {
  report: QuotaReport;
  history: Map<string, AccountHistory>;
  provider: string;
  now: number;
  showEmails: boolean;
  index: number;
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

/** At most `count` evenly spaced values, for the small line under a figure. */
function sample(values: number[], count = 28): number[] {
  if (values.length <= count) return values;
  return Array.from(
    { length: count },
    (_, index) => values[Math.round((index * (values.length - 1)) / (count - 1))] as number,
  );
}

/** One provider's pool for one model family: where it stands, how it got there, where it is heading. */
export function ProviderSection({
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
  index,
}: ProviderSectionProps) {
  const id = useId();
  const families = useMemo(() => familiesOf(report, provider), [report, provider]);
  const [familyKey, setFamilyKey] = useState("");
  const family =
    families.find((candidate) => candidate.key === familyKey) ?? (families[0] as Family);

  const model = useMemo(() => {
    const listed = poolAccounts(report, provider, family, now);
    // An account the hub has no weekly reading for cannot be counted on, so
    // it is listed but left out of the pool.
    const accounts = listed.filter((account) => account.weekly.length > 0);
    const series = accounts.map((account) =>
      accountSeries(history.get(account.authIndex), account, family, now),
    );
    const pool = poolSeries(series, from, Math.min(now, to));
    const burn = burnRate(series, now, burnHours * HOUR);
    const rate = burn.perHour * future;
    const projection = project(accounts, rate, now, Math.max(to, now + OUTLOOK));
    const drain = drainSeries(series, from, Math.min(now, to));
    return { listed, accounts, series, pool, burn, rate, projection, drain };
  }, [report, provider, family, now, history, from, to, burnHours, future]);

  const { listed, accounts, series, pool, burn, rate, projection, drain } = model;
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
    title: string;
    heading: string;
    series: ChartSeries[];
    yMax: number;
    unit: string;
    format: (value: number) => string;
    markers: ChartMarker[];
  };
  if (view === "drain") {
    chart = {
      heading: "Used per hour",
      title: `${providerName(provider)} pool, percent used per hour`,
      series: [
        {
          id: "pool",
          label: "Pool",
          color,
          recorded: drain,
          projected: [
            { t: now, v: rate },
            { t: to, v: rate },
          ],
        },
      ],
      yMax: niceCeiling(Math.max(rate, ...drain.map((bin) => bin.v))),
      unit: "per hour",
      format: (value) => percent(value),
      markers: [],
    };
  } else if (perAccount) {
    chart = {
      heading: "Weekly allowance left, by account",
      title: `${providerName(provider)} accounts, percent of weekly limit left`,
      series: accounts.map((account, position) => ({
        id: account.authIndex,
        label: name(account),
        color: colorOf(account.authIndex),
        recorded: remainingFrom(series[position] ?? [], from),
        projected: projection.accounts[account.authIndex] ?? [],
      })),
      yMax: 100,
      unit: "left",
      format: (value) => percent(value, 0),
      markers: [],
    };
  } else {
    chart = {
      heading: "Weekly allowance left",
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
  const unreadable = listed.length - accounts.length;
  const firstEmpty = projection.firstEmpty;
  const needsVerifying = listed.filter(
    (account) => account.weekly.length === 0 && account.action?.kind === "verify_account",
  ).length;

  return (
    <section
      className="block enter"
      style={{ "--i": 2 + index } as CSSProperties}
      aria-labelledby={`${id}-title`}
    >
      <div className="block-head">
        <h2 id={`${id}-title`} className="block-title flex items-center gap-2.5">
          <BrandIcon provider={provider} size={18} />
          {providerName(provider)}
          <span className="text-[13px] font-normal text-ink-subtle">
            {listed.length} {listed.length === 1 ? "account" : "accounts"}
            {unreadable > 0 &&
              `, ${unreadable} ${needsVerifying === unreadable ? "needs verification" : "can't be read"}`}
          </span>
        </h2>
        {families.length > 1 && (
          <Segmented
            label="Model group"
            value={family.key}
            onChange={setFamilyKey}
            options={families.map((candidate) => ({
              id: candidate.key,
              label: familyLabel(candidate),
            }))}
          />
        )}
      </div>

      <ul className="stats" aria-label={`${providerName(provider)} key figures`}>
        <Kpi
          index={0}
          label="Left this week"
          icon={<Gauge size={16} strokeWidth={1.7} />}
          value={Math.round(remaining)}
          format={(value) => `${Math.round(value)}%`}
          note={`of ${capacity}%`}
          spark={sample(pool.points.map((point) => point.remaining))}
          sparkTone={remaining < capacity * 0.15 ? "bad" : "good"}
          title="What the accounts have left between them, each account's weekly limit counting as 100%."
        />
        <Kpi
          index={1}
          label="Burn rate"
          icon={<Flame size={16} strokeWidth={1.7} />}
          value={burn.known ? `${percent(burn.perHour, 1)}/h` : "Measuring"}
          note={
            burn.known
              ? `last ${burn.spanMs < burnHours * HOUR - 5 * 60_000 ? duration(burn.spanMs) : `${burnHours}h`}`
              : "needs an hour of history"
          }
          spark={sample(drain.map((bin) => bin.v))}
          title="Percent of one account's weekly limit used per hour, across the pool."
        />
        <Kpi
          index={2}
          label="First empty"
          icon={<Hourglass size={16} strokeWidth={1.7} />}
          value={
            firstEmpty !== null
              ? `in ${duration(firstEmpty.t - now)}`
              : burn.known
                ? `Not by ${outlookEnd}`
                : "Measuring"
          }
          note={
            firstEmpty !== null
              ? name(byIndex(firstEmpty.authIndex))
              : projection.poolEmpty !== null
                ? `pool empty ${when(projection.poolEmpty, now)}`
                : undefined
          }
          title="The first account to run out at the current burn rate."
        />
        <Kpi
          index={3}
          label="Next reset"
          icon={<RotateCcw size={16} strokeWidth={1.7} />}
          value={
            projection.nextReset === null
              ? "None in 14 days"
              : `+${Math.round(projection.nextReset.gain)}%`
          }
          note={projection.nextReset === null ? undefined : when(projection.nextReset.t, now)}
          title="The next weekly limit to reset and what it gives back."
        />
      </ul>

      <div className="overview-grid">
        <section className="card" aria-labelledby={`${id}-chart`}>
          <header className="card-head">
            <h3 id={`${id}-chart`} className="card-title">
              {chart.heading}
            </h3>
            {chart.series.length === 1 && <ChartLegend series={chart.series} />}
          </header>
          <TimeChart
            title={chart.title}
            from={from}
            to={to}
            now={now}
            yMax={chart.yMax}
            formatValue={chart.format}
            unit={chart.unit}
            series={chart.series}
            events={
              view === "remaining" && !perAccount ? [...pool.events, ...projection.events] : []
            }
            markers={chart.markers}
            height={Math.max(300, Math.min(560, listed.length * 88 - 30))}
          />
          {chart.series.length > 1 && (
            <div className="pt-2">
              <ChartLegend series={chart.series} />
            </div>
          )}
        </section>

        <section className="card" aria-labelledby={`${id}-accounts`}>
          <header className="card-head">
            <h3 id={`${id}-accounts`} className="card-title">
              Accounts
            </h3>
            <span className="text-xs text-ink-subtle">in the order new conversations use them</span>
          </header>
          <ol className="leaders">
            {listed.map((account, row) => (
              <AccountRow
                key={account.authIndex}
                account={account}
                row={row}
                now={now}
                name={name(account)}
                color={
                  view === "remaining" && perAccount && account.weekly.length > 0
                    ? colorOf(account.authIndex)
                    : color
                }
              />
            ))}
          </ol>
        </section>
      </div>
    </section>
  );
}

function bankedTitle(reset: BankedReset): string {
  const expires = parseTime(reset.expires_at);
  const refills = (reset.clears ?? []).join(", ");
  return `${reset.label}${expires === null ? "" : `. Expires ${formatDate(expires)}`}${refills ? `. Refills: ${refills}` : ""}${reset.usable ? "" : ". The provider is not accepting it right now"}.`;
}

function AccountRow({
  account,
  row,
  now,
  name,
  color,
}: {
  account: PoolAccount;
  row: number;
  now: number;
  name: string;
  color: string;
}) {
  const readable = account.weekly.length > 0;
  const left = 100 - account.used;
  const basis = account.rank?.basis;
  const fill = !readable
    ? "transparent"
    : basis === "exhausted"
      ? "var(--status-critical)"
      : basis === "near_limit"
        ? "var(--status-warning)"
        : color;
  const session = account.session.find((window) => {
    const reset = parseTime(window.resets_at);
    return reset === null || reset > now;
  });
  return (
    <li className="leader" style={{ "--row": row, "--c": fill } as CSSProperties}>
      <span
        aria-hidden
        className="flex size-8 shrink-0 items-center justify-center rounded-full bg-fill text-[13px] font-medium tabular-nums text-ink-muted"
      >
        {account.rank?.rank ?? "–"}
      </span>
      <div className="leader-main">
        <div className="leader-line">
          <span className="leader-name">{name}</span>
          <span className="leader-count">
            {readable ? `${percent(left, 0)} left` : "Not readable"}
          </span>
        </div>
        <div className="share" aria-hidden="true">
          <span
            className="share-fill"
            style={{ "--share": readable ? left / 100 : 0 } as CSSProperties}
          />
        </div>
        <div className="leader-meta">
          {!readable && account.action?.kind === "verify_account" && (
            <>
              <Pill tone="warning">Needs verification</Pill>
              {account.action.url && (
                <SmallButton href={account.action.url}>Verify account</SmallButton>
              )}
            </>
          )}
          {!readable && account.action?.kind !== "verify_account" && (
            <span className="text-xs text-critical">
              {account.error ?? "The hub has not read this account yet."}
            </span>
          )}
          {basis === "exhausted" && <Pill tone="bad">Used up</Pill>}
          {basis === "near_limit" && (
            <Pill
              tone="warning"
              title="Inside its reserve: only used when no other account has room."
            >
              Nearly full
            </Pill>
          )}
          {session && session.used_percent > 0 && (
            <Pill tone="neutral" title={`${session.label}: ${percent(session.used_percent)} used`}>
              5h {percent(session.used_percent, 0)}
            </Pill>
          )}
          {account.allBanked.map((reset) => (
            <span key={reset.id} className="badge badge-add" title={bankedTitle(reset)}>
              {reset.count} banked reset{reset.count === 1 ? "" : "s"}
            </span>
          ))}
          {readable && (
            <span className="leader-pct">
              {account.resetsAt === null || account.used === 0
                ? "week not started"
                : `resets ${relative(account.resetsAt, now)}`}
            </span>
          )}
        </div>
      </div>
    </li>
  );
}
