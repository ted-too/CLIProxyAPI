import { Link } from "@tanstack/react-router";
import { Clock3 } from "lucide-react";
import { useId, useMemo, useState, type CSSProperties, type ReactNode } from "react";

import { Digits, Segmented } from "@/components/analytics-dashboard/ui";
import { LimitsTable, familyName, limitName, type LimitsRow } from "@/components/limits";
import {
  ChartLegend,
  TimeChart,
  type ChartMarker,
  type ChartSeries,
} from "@/components/time-chart";
import { BrandIcon, Pill, SmallButton, providerColor } from "@/components/ui";
import {
  duration,
  formatDate,
  formatMoment,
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
import type {
  AccountHistory,
  BankedReset,
  Credential,
  QuotaReport,
  Recommendation,
} from "@/lib/types";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
/** Figures such as "pool empty" look this far ahead, however little of it the chart shows. */
const OUTLOOK = 14 * DAY;
const SERIES_COLORS = Array.from({ length: 8 }, (_, index) => `var(--series-${index + 1})`);

export type QuotaView = "pool" | "accounts" | "drain";

type ProviderSectionProps = {
  report: QuotaReport;
  history: Map<string, AccountHistory>;
  /** The hub's own state for each account, by auth index. */
  credentials: Map<string, Credential>;
  provider: string;
  now: number;
  showEmails: boolean;
  index: number;
  view: QuotaView;
  burnHours: number;
  /** Multiplies today's burn rate for the projection. */
  future: number;
  from: number;
  to: number;
};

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

const ADVICE_TITLES: Record<Recommendation["action"], string> = {
  redeem_now: "Redeem a banked reset now",
  redeem_before_expiry: "Redeem a banked reset before it expires",
  let_expire: "A banked reset can be left to expire",
  hold: "Keep this banked reset",
};

function Stat({
  label,
  title,
  children,
  detail,
}: {
  label: string;
  title: string;
  children: ReactNode;
  detail?: ReactNode;
}) {
  return (
    <div className="min-w-0" title={title}>
      <dt className="text-xs text-ink-subtle">{label}</dt>
      <dd className="mt-0.5 text-[15px] font-medium leading-6 text-ink">{children}</dd>
      {detail && <dd className="truncate text-xs leading-4 text-ink-muted">{detail}</dd>}
    </div>
  );
}

/** One provider's pool for one group of models: where it stands, how it got there, where it is heading. */
export function ProviderSection({
  report,
  history,
  credentials,
  provider,
  now,
  showEmails,
  index,
  view,
  burnHours,
  future,
  from,
  to,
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
    const accounts = listed.filter(
      (account) =>
        account.weekly.length > 0 && credentials.get(account.authIndex)?.disabled !== true,
    );
    const series = accounts.map((account) =>
      accountSeries(history.get(account.authIndex), account, family, now),
    );
    const pool = poolSeries(series, from, Math.min(now, to));
    const burn = burnRate(series, now, burnHours * HOUR);
    const rate = burn.perHour * future;
    const projection = project(accounts, rate, now, Math.max(to, now + OUTLOOK));
    const drain = drainSeries(series, from, Math.min(now, to));
    return { listed, accounts, series, pool, burn, rate, projection, drain };
  }, [report, provider, family, now, history, credentials, from, to, burnHours, future]);

  const { listed, accounts, series, pool, burn, rate, projection, drain } = model;
  const capacity = accounts.length * 100;
  const remaining = accounts.reduce((sum, account) => sum + (100 - account.used), 0);
  const color = providerColor(provider);
  const name = (account: PoolAccount | undefined) =>
    account ? maskLabel(account.label, showEmails) : "";
  const byIndex = (authIndex: string) => listed.find((account) => account.authIndex === authIndex);
  const scope = familyName(family.models, provider);

  // An account keeps its color whatever its rank: colors follow the address.
  const colorOf = useMemo(() => {
    const ordered = accounts.map((account) => account.authIndex).toSorted();
    return (authIndex: string) =>
      SERIES_COLORS[ordered.indexOf(authIndex) % SERIES_COLORS.length] as string;
  }, [accounts]);

  const poolSeriesForChart: ChartSeries = {
    id: "pool",
    label: "Pool",
    color,
    recorded: pool.points.map((point) => ({ t: point.t, v: point.remaining })),
    projected: projection.line,
  };
  const markers: ChartMarker[] =
    projection.poolEmpty === null
      ? []
      : [{ t: projection.poolEmpty, v: 0, label: `Empty ${when(projection.poolEmpty, now)}` }];

  // Limits that are used up or inside their reserve, and when each comes back.
  const comingBack = [
    ...listed
      .flatMap((account) =>
        account.windows.flatMap((window) => {
          const reset = parseTime(window.resets_at);
          const left = 100 - window.used_percent;
          if (reset === null || reset <= now || left > (window.reserve_percent ?? 0)) return [];
          return [
            {
              key: `${account.authIndex}:${Math.round(reset / 60_000)}`,
              t: reset,
              account,
              limit: limitName(window, provider),
            },
          ];
        }),
      )
      // Limits of one account that return together are one entry.
      .reduce((groups, item) => {
        const group = groups.get(item.key);
        if (group) group.limits.push(item.limit);
        else
          groups.set(item.key, {
            key: item.key,
            t: item.t,
            account: item.account,
            limits: [item.limit],
          });
        return groups;
      }, new Map<string, { key: string; t: number; account: PoolAccount; limits: string[] }>())
      .values(),
  ]
    .toSorted((a, b) => a.t - b.t)
    .slice(0, 4);

  const outlookEnd = formatDate(now + OUTLOOK);
  const notYet = burn.known ? `Not by ${outlookEnd}` : "Measuring";
  const paused = listed.filter((account) => credentials.get(account.authIndex)?.disabled === true);
  const pausedLeft = paused.reduce(
    (sum, account) => sum + (account.weekly.length > 0 ? 100 - account.used : 0),
    0,
  );
  const unreadable = listed.filter((account) => account.weekly.length === 0).length;
  const needsVerifying = listed.filter(
    (account) => account.weekly.length === 0 && account.action?.kind === "verify_account",
  ).length;
  const firstUp = accounts.find((account) => account.rank?.rank === 1 && !account.rank.blocked);
  const advice = report.recommendations.filter(
    (item) => item.provider === provider && item.action !== "hold",
  );

  const rows: LimitsRow[] = listed.map((account) => {
    const readable = account.windows.length > 0;
    const basis = account.rank?.basis;
    const state = credentials.get(account.authIndex);
    const live = account.windows.filter((window) => {
      const reset = parseTime(window.resets_at);
      return reset === null || reset > now;
    });
    const usedUp = live.filter((window) => window.used_percent >= 100);
    // The limit with the least left, when it is low enough to matter soon.
    const tightest = live
      .filter((window) => window.used_percent < 100 && window.used_percent >= 75)
      .toSorted((a, b) => b.used_percent - a.used_percent)[0];
    const tightestReset = tightest ? parseTime(tightest.resets_at) : null;
    return {
      key: account.authIndex,
      windows: account.windows,
      note: account.action?.message ?? account.error ?? "The hub has not read this account yet.",
      lead: (
        <div className="flex min-w-0 items-start gap-3">
          <span
            aria-hidden
            className="w-4 shrink-0 pt-0.5 text-right text-[13px] tabular-nums text-ink-subtle"
          >
            {state?.disabled ? "–" : (account.rank?.rank ?? "–")}
          </span>
          <div className="min-w-0">
            {/* The name, then its state beside it; the quieter details sit on one line below. */}
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
              <Link
                to="/accounts"
                search={{ focus: account.authIndex }}
                className="flex min-w-0 items-center gap-2 text-sm font-medium text-ink no-underline hover:underline"
              >
                {view === "accounts" && readable && (
                  <span
                    aria-hidden
                    className="h-0.5 w-3 shrink-0 rounded-full"
                    style={{ background: colorOf(account.authIndex) }}
                  />
                )}
                <span className="truncate">{name(account)}</span>
              </Link>
              {state?.disabled && <Pill tone="neutral">Paused</Pill>}
              {!state?.disabled && firstUp?.authIndex === account.authIndex && (
                <Pill tone="info">Next conversation</Pill>
              )}
              {usedUp.length > 0 && (
                <Pill tone="bad">
                  {usedUp.map((window) => limitName(window, provider)).join(" and ")} used up
                </Pill>
              )}
              {basis === "near_limit" && (
                <Pill
                  tone="warning"
                  title="Inside its reserve: only used when no other account has room."
                >
                  In reserve
                </Pill>
              )}
              {!readable && account.action?.kind === "verify_account" && (
                <Pill tone="warning">Needs verification</Pill>
              )}
              {account.allBanked.map((reset) => (
                <BankedBadge key={reset.id} reset={reset} />
              ))}
            </div>
            <div className="mt-1 flex items-center gap-2 text-[11px] leading-4 text-ink-subtle">
              <span className="truncate">
                {readable && account.usageAt !== null && `read ${relative(account.usageAt, now)}`}
                {tightest &&
                  ` · tightest: ${limitName(tightest, provider).toLowerCase()}, ${percent(100 - tightest.used_percent, 0)} left${tightestReset !== null ? `, back ${formatMoment(tightestReset)}` : ""}`}
              </span>
              {!readable && account.action?.kind === "verify_account" && account.action.url && (
                <SmallButton href={account.action.url}>Verify account</SmallButton>
              )}
            </div>
          </div>
        </div>
      ),
    };
  });

  return (
    <section
      className="card enter mb-4 p-6!"
      style={{ "--i": 2 + index } as CSSProperties}
      aria-labelledby={`${id}-title`}
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2
          id={`${id}-title`}
          className="flex items-center gap-2.5 text-[15px] font-semibold text-ink"
        >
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
            label="Which models' allowance"
            value={family.key}
            onChange={setFamilyKey}
            options={families.map((candidate) => ({
              id: candidate.key,
              label: familyName(candidate.models, provider),
            }))}
          />
        )}
      </div>

      <div className="mt-3 flex flex-wrap items-end justify-between gap-x-12 gap-y-4">
        <div className="flex items-baseline gap-2.5">
          <Digits
            value={Math.round(remaining)}
            format={(value) => `${Math.round(value)}%`}
            className="text-5xl font-semibold tracking-tight text-ink"
          />
          <span className="text-sm text-ink-muted">
            of {capacity}% {scope === "All models" ? "" : `${scope} `}weekly allowance left
          </span>
          {pausedLeft > 0 && (
            <span className="text-sm text-ink-subtle">
              · +{Math.round(pausedLeft)}% on {paused.length} paused
            </span>
          )}
        </div>
        <dl className="grid grid-cols-2 gap-x-10 gap-y-3 sm:grid-cols-4">
          <Stat
            label={`Burn, last ${burn.known && burn.spanMs < burnHours * HOUR - 5 * 60_000 ? duration(burn.spanMs) : `${burnHours}h`}`}
            title="Percent of one account's week used per hour, across the pool."
          >
            {burn.known ? `${percent(burn.perHour, 1)}/h` : "Measuring"}
          </Stat>
          <Stat
            label="Reserves reached"
            title="When no account has room above its reserve and work starts eating into reserves."
          >
            {projection.reserveReached === null ? notYet : when(projection.reserveReached, now)}
          </Stat>
          <Stat label="Pool empty" title="When every account is out at once, at this burn rate.">
            {projection.poolEmpty === null ? notYet : when(projection.poolEmpty, now)}
          </Stat>
          <Stat
            label="Next weekly refill"
            title={
              projection.nextReset === null
                ? "No weekly limit resets in the next 14 days."
                : `${name(byIndex(projection.nextReset.authIndex))}: what its weekly limit is projected to give back when it resets.`
            }
          >
            {projection.nextReset === null
              ? "None in 14 days"
              : `+${Math.round(projection.nextReset.gain)}% ${when(projection.nextReset.t, now)}`}
          </Stat>
        </dl>
      </div>

      {advice.map((item) => {
        const redeemBy = parseTime(item.redeem_by);
        return (
          <div
            key={`${item.auth_index}:${item.reset_id}`}
            className="mt-4 flex items-start gap-3 rounded-xl bg-warning/10 px-4 py-2.5 text-[13px] leading-5"
          >
            <Clock3 aria-hidden size={16} className="mt-0.5 shrink-0 text-warning" />
            <p className="text-ink-muted" title={item.message}>
              <span className="font-medium text-ink">
                {ADVICE_TITLES[item.action]} on {maskLabel(item.label, showEmails)}
              </span>
              {item.refills.length > 0 &&
                `. It refills the ${item.refills.map((refill) => refill.label.toLowerCase()).join(" and the ")}`}
              {redeemBy !== null ? (
                <>
                  ; redeem by <span className="font-medium text-ink">{formatMoment(redeemBy)}</span>
                  , as late as you can.
                </>
              ) : (
                "."
              )}
            </p>
          </div>
        );
      })}

      <div className="-mx-2 mt-5">
        {view === "accounts" ? (
          <div
            role="group"
            aria-label={`${providerName(provider)} accounts, percent of ${scope} weekly allowance left`}
          >
            {accounts.map((account, position) => (
              <div
                key={account.authIndex}
                className="grid grid-cols-[minmax(0,200px)_1fr] items-start gap-2 pl-2"
              >
                <div className="min-w-0 pt-2">
                  <div className="flex items-center gap-2 truncate text-[13px] text-ink">
                    <span
                      aria-hidden
                      className="h-0.5 w-3 shrink-0 rounded-full"
                      style={{ background: colorOf(account.authIndex) }}
                    />
                    <span className="truncate">{name(account)}</span>
                  </div>
                  <div className="pl-5 text-xs tabular-nums text-ink-subtle">
                    {percent(100 - account.used, 0)} left
                  </div>
                </div>
                <TimeChart
                  compact
                  axis={position === accounts.length - 1}
                  height={position === accounts.length - 1 ? 78 : 58}
                  title={`${name(account)}, percent of weekly limit left`}
                  from={from}
                  to={to}
                  now={now}
                  yMax={100}
                  formatValue={(value) => percent(value, 0)}
                  unit="left"
                  series={[
                    {
                      id: account.authIndex,
                      label: name(account),
                      color: colorOf(account.authIndex),
                      recorded: remainingFrom(series[position] ?? [], from),
                      projected: projection.accounts[account.authIndex] ?? [],
                    },
                  ]}
                />
              </div>
            ))}
          </div>
        ) : view === "drain" ? (
          <TimeChart
            title={`${providerName(provider)} pool, percent used per hour`}
            from={from}
            to={to}
            now={now}
            yMax={niceCeiling(Math.max(rate, ...drain.map((bin) => bin.v)))}
            formatValue={(value) => `${percent(value)}/h`}
            unit=""
            series={[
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
            ]}
            height={300}
          />
        ) : (
          <TimeChart
            title={`${providerName(provider)} pool, percent of weekly limits left`}
            from={from}
            to={to}
            now={now}
            yMax={Math.max(capacity, 100)}
            formatValue={(value) => percent(value, 0)}
            unit="left"
            series={[poolSeriesForChart]}
            events={[...pool.events, ...projection.events]}
            markers={markers}
            height={300}
          />
        )}
      </div>

      <div
        className={`${view === "accounts" ? "mt-4" : "mt-1"} flex flex-wrap items-center justify-between gap-x-6 gap-y-2`}
      >
        <ChartLegend series={[poolSeriesForChart]} />
        {firstUp && (
          <p className="text-[13px] text-ink-muted">
            Next conversation goes to{" "}
            <Link
              to="/accounts"
              search={{ focus: firstUp.authIndex }}
              className="font-medium text-ink no-underline hover:underline"
            >
              {name(firstUp)}
            </Link>
          </p>
        )}
      </div>

      {comingBack.length > 0 && (
        <p className="mt-4 text-[13px] leading-6 text-ink-muted" style={{ textWrap: "pretty" }}>
          <span className="text-ink-subtle">Coming back: </span>
          {comingBack.map((item, position) => (
            <span key={item.key}>
              {position > 0 && <span className="text-ink-subtle"> · </span>}
              {name(item.account)} {item.limits.join(" and ").toLowerCase()}{" "}
              <span className="font-medium text-ink">{formatMoment(item.t)}</span>
            </span>
          ))}
        </p>
      )}

      <div className="mt-6">
        <LimitsTable
          provider={provider}
          rows={rows}
          now={now}
          heading="Account · routing order"
          color={color}
        />
      </div>
    </section>
  );
}

function BankedBadge({ reset }: { reset: BankedReset }) {
  const expires = parseTime(reset.expires_at);
  const refills = (reset.clears ?? []).join(", ");
  return (
    <span
      className="badge badge-add"
      title={`${reset.label}${refills ? `. Refills: ${refills}` : ""}${reset.usable ? "" : ". The provider is not accepting it right now"}.`}
    >
      {reset.count} banked reset{reset.count === 1 ? "" : "s"}
      {expires !== null && ` · until ${formatDate(expires)}`}
    </span>
  );
}
