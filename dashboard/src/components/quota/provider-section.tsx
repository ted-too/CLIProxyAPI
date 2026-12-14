import { Link } from "@tanstack/react-router";
import {
  ArrowRight,
  Ban,
  Gauge,
  Clock3,
  Lock,
  Pause,
  PiggyBank,
  RotateCw,
  ShieldAlert,
} from "lucide-react";
import { useId, useMemo, useState, type CSSProperties, type ReactNode } from "react";

import { Digits, Segmented } from "@/components/analytics-dashboard/ui";
import {
  LimitsTable,
  familyName,
  holdSentence,
  limitName,
  type LimitsRow,
} from "@/components/limits";
import {
  ChartLegend,
  TimeChart,
  type ChartMarker,
  type ChartSeries,
} from "@/components/time-chart";
import { BrandIcon, Pill, SmallButton, Tip, TipRows, providerColor } from "@/components/ui";
import {
  ago,
  formatDate,
  maskLabel,
  parseTime,
  percent,
  providerName,
  relative,
  shortWhen,
  span,
} from "@/lib/format";
import {
  accountSeries,
  burnRate,
  drainSeries,
  familiesOf,
  poolAccounts,
  poolSeries,
  project,
  shortLimits,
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
  QuotaHold,
  QuotaReport,
  QuotaWindow,
} from "@/lib/types";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
/** Figures such as "pool empty" look this far ahead, however little of it the chart shows. */
const OUTLOOK = 14 * DAY;
const MINUTE = 60_000;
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
    const sizes = accounts.map((account) => account.size);
    const pool = poolSeries(series, from, Math.min(now, to), sizes);
    const burn = burnRate(series, now, burnHours * HOUR, sizes);
    const rate = burn.perHour * future;
    const limits = shortLimits(accounts, series, history, now);
    const projection = project(accounts, rate, now, Math.max(to, now + OUTLOOK), limits);
    const drain = drainSeries(series, from, Math.min(now, to), sizes);
    return { listed, accounts, series, pool, burn, rate, projection, drain };
  }, [report, provider, family, now, history, credentials, from, to, burnHours, future]);

  const { listed, accounts, series, pool, burn, rate, projection, drain } = model;
  const capacity = accounts.reduce((sum, account) => sum + account.size * 100, 0);
  const remaining = accounts.reduce((sum, account) => sum + account.size * (100 - account.used), 0);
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
      : [{ t: projection.poolEmpty, v: 0, label: `Empty ${shortWhen(projection.poolEmpty, now)}` }];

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
  const notYet = burn.known ? "14d+" : "–";
  // A stall under way is on the rows and in the line of limits coming back.
  const stall = projection.stalls.find((candidate) => candidate.t > now + MINUTE);
  const paused = listed.filter((account) => credentials.get(account.authIndex)?.disabled === true);
  const pausedLeft = paused.reduce(
    (sum, account) => sum + (account.weekly.length > 0 ? account.size * (100 - account.used) : 0),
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
    const holding = live.filter((window) => window.hold);

    const lastUsed: Record<string, number> = {};
    for (const window of history.get(account.authIndex)?.windows ?? []) {
      const last = window.ended?.at(-1);
      if (last) lastUsed[window.id] = last.u;
    }

    return {
      key: account.authIndex,
      windows: account.windows,
      lastUsed,
      note: account.action?.message ?? account.error ?? "Not read yet",
      lead: (
        <div className="flex min-w-0 items-center gap-3">
          <span
            aria-hidden
            className="w-4 shrink-0 text-right text-[13px] tabular-nums text-ink-subtle"
          >
            {state?.disabled ? "–" : (account.rank?.rank ?? "–")}
          </span>
          <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1.5">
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
            {account.size !== 1 && (
              <Tip
                text={`${account.size}x plan: counts ${account.size} times in the pool`}
                className="text-xs tabular-nums text-ink-subtle"
              >
                {account.size}×
              </Tip>
            )}
            {state?.disabled && (
              <Pill
                tone="neutral"
                icon={<Pause aria-hidden size={11} />}
                tip="No new conversations until resumed"
              >
                Paused
              </Pill>
            )}
            {!state?.disabled && firstUp?.authIndex === account.authIndex && (
              <Pill
                tone="info"
                icon={<ArrowRight aria-hidden size={12} />}
                tip={
                  basis === "unstarted"
                    ? "Next new conversation goes here, to start its week"
                    : basis === "account_ends"
                      ? "Next new conversation goes here: the account ends first"
                      : "Next new conversation goes here"
                }
              >
                Next
              </Pill>
            )}
            {usedUp.length > 0 && (
              <Pill
                tone="bad"
                icon={<Ban aria-hidden size={11} />}
                {...(usedUp.length > 1
                  ? {
                      tip: `Used up: ${usedUp.map((window) => limitName(window, provider)).join(" and ")}`,
                    }
                  : {})}
              >
                {usedUp.length === 1
                  ? limitName(usedUp[0] as QuotaWindow, provider)
                  : `${usedUp.length} limits`}
              </Pill>
            )}
            {basis === "on_pace" && (
              <Pill
                tone="neutral"
                icon={<Gauge aria-hidden size={12} />}
                tip="Runs out before it refills at this pace"
              >
                On pace
              </Pill>
            )}
            {basis === "near_limit" && (
              <Pill
                tone="warning"
                icon={<ShieldAlert aria-hidden size={12} />}
                tip="In reserve: used only when others are full"
              >
                Reserve
              </Pill>
            )}
            {holding.length > 0 && (
              <Pill
                tone={basis === "held" ? "warning" : "neutral"}
                icon={<Lock aria-hidden size={11} />}
                tip={
                  <span className="flex flex-col gap-1.5">
                    <TipRows
                      rows={holding.map((window) => ({
                        label: limitName(window, provider),
                        value: holdSentence(window.hold as QuotaHold),
                      }))}
                    />
                    <span>
                      {basis === "held"
                        ? "Other models go elsewhere now"
                        : "Other models leave below it"}
                    </span>
                  </span>
                }
              >
                {basis === "held" ? "Held" : "Holding"}
              </Pill>
            )}
            {!readable && account.action?.kind === "verify_account" && (
              <Pill
                tone="warning"
                icon={<ShieldAlert aria-hidden size={12} />}
                tip={account.action.message}
              >
                Verify
              </Pill>
            )}
            {!readable && account.action?.kind === "verify_account" && account.action.url && (
              <SmallButton href={account.action.url}>Open Google</SmallButton>
            )}
            {account.allBanked.map((reset) => (
              <BankedBadge
                key={reset.id}
                reset={reset}
                windows={account.windows}
                provider={provider}
              />
            ))}
            {readable && account.usageAt !== null && (
              <Tip
                text={`Limits last read ${relative(account.usageAt, now)}.`}
                className="inline-flex items-center gap-1 text-[11px] tabular-nums text-ink-subtle"
              >
                <Clock3 aria-hidden size={11} />
                {ago(account.usageAt, now)}
              </Tip>
            )}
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
              ` · ${unreadable} ${needsVerifying === unreadable ? "to verify" : "unread"}`}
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
            of {capacity}% {scope === "All models" ? "" : `${scope} `}left
          </span>
          {pausedLeft > 0 && (
            <span className="text-sm text-ink-subtle">· +{Math.round(pausedLeft)}% paused</span>
          )}
        </div>
        <dl
          className={`grid grid-cols-2 gap-x-10 gap-y-3 ${stall ? "sm:grid-cols-3 lg:grid-cols-5" : "sm:grid-cols-4"}`}
        >
          <Stat
            label={`Burn · ${burn.known && burn.spanMs < burnHours * HOUR - 5 * 60_000 ? span(burn.spanMs) : `${burnHours}h`}`}
            title="Pool use per hour, in one account's weeks"
          >
            {burn.known ? `${percent(burn.perHour, 1)}/h` : "–"}
          </Stat>
          {stall && (
            <Stat
              label="Next stall"
              title={
                stall.until === null
                  ? "Every account waits on a 5-hour limit, at this burn"
                  : `Every account waits on a 5-hour limit until ${shortWhen(stall.until, now)}, at this burn`
              }
            >
              {shortWhen(stall.t, now)}
            </Stat>
          )}
          <Stat label="Reserves hit" title="When every account is down to its reserve">
            {projection.reserveReached === null
              ? notYet
              : shortWhen(projection.reserveReached, now)}
          </Stat>
          <Stat label="Pool empty" title="When all accounts run out, at this burn">
            {projection.poolEmpty === null ? notYet : shortWhen(projection.poolEmpty, now)}
          </Stat>
          <Stat
            label="Next refill"
            title={
              projection.nextReset === null
                ? "No weekly refill within 14 days"
                : `${name(byIndex(projection.nextReset.authIndex))} weekly refill, projected`
            }
          >
            {projection.nextReset === null
              ? "14d+"
              : `+${Math.round(projection.nextReset.gain)}% · ${shortWhen(projection.nextReset.t, now)}`}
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
            <Tip text={item.message} className="text-ink-muted">
              <span>
                <span className="font-medium text-ink">Redeem banked reset</span> ·{" "}
                {maskLabel(item.label, showEmails)}
                {redeemBy !== null && (
                  <>
                    {" "}
                    · by <span className="font-medium text-ink">{shortWhen(redeemBy, now)}</span>
                  </>
                )}
              </span>
            </Tip>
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
          <Tip
            text="Where the next new conversation goes."
            className="inline-flex items-center gap-1.5 text-[13px] text-ink-muted"
          >
            <ArrowRight aria-hidden size={13} />
            <Link
              to="/accounts"
              search={{ focus: firstUp.authIndex }}
              className="font-medium text-ink no-underline hover:underline"
            >
              {name(firstUp)}
            </Link>
          </Tip>
        )}
      </div>

      {comingBack.length > 0 && (
        <p className="mt-4 text-[13px] leading-6 text-ink-muted" style={{ textWrap: "pretty" }}>
          <RotateCw
            aria-label="Coming back"
            size={12}
            className="mr-1.5 inline align-[-1px] text-ink-subtle"
          />
          {comingBack.map((item, position) => (
            <span key={item.key}>
              {position > 0 && <span className="text-ink-subtle"> · </span>}
              {name(item.account)} {item.limits.join(" and ").toLowerCase()}{" "}
              <span className="font-medium text-ink">{shortWhen(item.t, now)}</span>
            </span>
          ))}
        </p>
      )}

      <div className="mt-6">
        <LimitsTable provider={provider} rows={rows} now={now} heading="Account" color={color} />
      </div>
    </section>
  );
}

function BankedBadge({
  reset,
  windows,
  provider,
}: {
  reset: BankedReset;
  windows: QuotaWindow[];
  provider: string;
}) {
  const expires = parseTime(reset.expires_at);
  const refills = (reset.clears ?? [])
    .map((id) => windows.find((window) => window.id === id))
    .filter((window) => window !== undefined)
    .map((window) => limitName(window, provider).toLowerCase());
  return (
    <Pill
      tone="banked"
      icon={<PiggyBank aria-hidden size={12} />}
      tip={`${reset.count} banked ${refills.length > 0 ? `${refills.join(" and ")} ` : ""}reset${reset.count === 1 ? "" : "s"}${reset.usable ? "" : ". Not redeemable now"}`}
    >
      {reset.count}
      {expires !== null && <span className="opacity-75">· {formatDate(expires)}</span>}
    </Pill>
  );
}
