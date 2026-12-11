import { Hourglass, RotateCw, ShieldAlert } from "lucide-react";
import type { CSSProperties, ReactNode } from "react";

import {
  formatMoment,
  listOf,
  modelName,
  parseTime,
  percent,
  relative,
  shortWhen,
  span,
} from "@/lib/format";
import type { QuotaHold, QuotaWindow } from "@/lib/types";
import { cn } from "@/lib/utils";

import { Tip } from "./ui";

/** What a provider's own models are called when a limit covers "everything but" some others. */
const OWN_MODELS: Record<string, string> = { antigravity: "Gemini" };

function scopeOf(window: Pick<QuotaWindow, "models" | "except_models">, provider: string): string {
  const models = window.models ?? [];
  if (models.length > 0)
    return models
      .map((name) => (name === "gpt" ? "GPT" : name.charAt(0).toUpperCase() + name.slice(1)))
      .join(" & ");
  return (window.except_models ?? []).length > 0 ? (OWN_MODELS[provider] ?? "") : "";
}

/** "5-hour", "Weekly", "Fable weekly", "Claude & GPT 5-hour": what a limit is, in a few words. */
export function limitName(window: QuotaWindow, provider: string): string {
  const span = window.kind === "session" ? "5-hour" : "Weekly";
  const scope = scopeOf(window, provider);
  return scope ? `${scope} ${span.toLowerCase()}` : span;
}

/** The name of a group of models that share limits: "Gemini", "Claude & GPT", "Fable", or "All models". */
export function familyName(models: string[], provider: string): string {
  return (
    scopeOf({ models, except_models: models.length === 0 ? ["other"] : [] }, provider) ||
    "All models"
  );
}

/** What a hold keeps and for whom, as one sentence. */
export function holdSentence(hold: QuotaHold): string {
  const count = hold.conversations === 1 ? "a live" : `${hold.conversations} live`;
  const noun = hold.conversations === 1 ? "conversation" : "conversations";
  return `The last ${percent(hold.percent, 0)} is kept for ${count} ${listOf(hold.models.map(modelName))} ${noun}, which no other account can serve.`;
}

/** One line of a bar's legend: the tick as it is drawn on the bar, and what it marks. */
function Mark({
  tone,
  pin = false,
  children,
}: {
  tone: string;
  /** The hold's tick has a head, so it is not taken for the reserve's. */
  pin?: boolean;
  children: ReactNode;
}) {
  return (
    <span className="flex items-start gap-2.5">
      <span aria-hidden className={cn("relative mt-1 h-3 w-0.5 shrink-0 rounded-full", tone)}>
        {pin && (
          <span
            className={cn("absolute -top-1 left-1/2 size-1.5 -translate-x-1/2 rounded-full", tone)}
          />
        )}
      </span>
      <span>{children}</span>
    </span>
  );
}

const HOUR = 3_600_000;

/** Where a weekly limit is heading at the pace of the last day: empty before it refills, or with some of it unused. */
type Forecast = { pace: number } & ({ emptyAt: number } | { unused: number });

function forecastOf(window: QuotaWindow, used: number, now: number): Forecast | null {
  const pace = window.pace_percent_per_hour;
  const heading = window.heading_percent;
  if (window.kind !== "weekly" || pace === undefined || heading === undefined) return null;
  if (heading >= 100 && pace > 0) return { pace, emptyAt: now + ((100 - used) / pace) * HOUR };
  return { pace, unused: Math.max(0, 100 - heading) };
}

/** What a limit's bar shows: how much is left, where it is heading, and what each tick on it marks. */
function LimitTip({
  window,
  left,
  hold,
  forecast,
  reset,
  lastUsed,
  now,
}: {
  window: QuotaWindow;
  left: number;
  hold: QuotaHold | undefined;
  forecast: Forecast | null;
  reset: number | null;
  /** The percent used when its last week ended, when one has. */
  lastUsed: number | undefined;
  now: number;
}) {
  const reserve = window.reserve_percent ?? 0;
  return (
    <span className="flex flex-col gap-1.5">
      <span>
        {window.label}: {percent(left, 0)} left
      </span>
      {forecast && (
        <span>
          Filling at {percent(forecast.pace, 1)} an hour over the last day.{" "}
          {"emptyAt" in forecast
            ? `At that pace it runs out ${shortWhen(forecast.emptyAt, now)}${
                reset !== null && reset > forecast.emptyAt
                  ? `, ${span(reset - forecast.emptyAt)} before it refills`
                  : ""
              }. New conversations go to accounts that would be left with quota.`
            : `At that pace ${percent(forecast.unused, 0)} is unused when it refills, and lost.`}
        </span>
      )}
      {lastUsed !== undefined && (
        <span>Its last week ended with {percent(Math.max(0, 100 - lastUsed), 0)} unused.</span>
      )}
      {reserve > 0 && (
        <Mark tone="bg-white/50">
          Reserve {percent(reserve, 0)}. Below it, new conversations go to other accounts
          {window.pace_from ? ". Sized from another account's pace" : ""}.
        </Mark>
      )}
      {hold && (
        <Mark tone="bg-white" pin>
          Hold {percent(hold.percent, 0)}. Kept for {listOf(hold.models.map(modelName))}, which only
          this account has. Below it, other models move away.
        </Mark>
      )}
    </span>
  );
}

type Column = { id: string; name: string };

/** The limits a provider's accounts have between them, short ones first, so every row lines up. */
function columnsOf(rows: { windows: QuotaWindow[] }[], provider: string): Column[] {
  const seen = new Map<string, QuotaWindow>();
  for (const row of rows)
    for (const window of row.windows) if (!seen.has(window.id)) seen.set(window.id, window);
  const rank = (window: QuotaWindow) =>
    ((window.models ?? []).length > 0 ? 2 : 0) + (window.kind === "weekly" ? 1 : 0);
  return [...seen.values()]
    .toSorted((a, b) => rank(a) - rank(b) || a.id.localeCompare(b.id))
    .map((window) => ({ id: window.id, name: limitName(window, provider) }));
}

/** One limit: how much is left, as a bar that drains, and when it refills. */
function LimitCell({
  window,
  name,
  now,
  color,
  lastUsed,
}: {
  window: QuotaWindow | undefined;
  name: string;
  now: number;
  color: string;
  lastUsed: number | undefined;
}) {
  if (!window)
    return (
      <span className="text-[13px] text-ink-subtle" title="This account has no such limit.">
        –
      </span>
    );
  const reset = parseTime(window.resets_at);
  const rolledOver = reset !== null && reset <= now;
  const used = rolledOver ? 0 : Math.max(0, Math.min(100, window.used_percent));
  const left = 100 - used;
  const reserve = window.reserve_percent ?? 0;
  const hold = rolledOver ? undefined : window.hold;
  const empty = left <= 0;
  const tight = !empty && left <= reserve;
  const started = reset !== null && !rolledOver && used > 0;
  const forecast = rolledOver || empty ? null : forecastOf(window, used, now);
  return (
    <div className="min-w-0">
      <div className="flex items-center gap-1.5">
        <span
          className={cn(
            "text-[13px] font-medium tabular-nums",
            empty ? "text-critical" : tight ? "text-warning" : "text-ink",
          )}
        >
          {empty ? "Used up" : percent(left, 0)}
        </span>
        {tight && <ShieldAlert aria-label="In reserve" size={12} className="text-warning" />}
        {forecast &&
          ("emptyAt" in forecast ? (
            <span className="ml-auto inline-flex items-center gap-1 truncate text-[11px] tabular-nums text-warning">
              <Hourglass aria-hidden size={11} strokeWidth={2} />
              out in {span(forecast.emptyAt - now)}
            </span>
          ) : (
            forecast.unused >= 1 && (
              <span className="ml-auto truncate text-[11px] tabular-nums text-ink-subtle">
                {percent(forecast.unused, 0)} unused at reset
              </span>
            )
          ))}
      </div>
      {/* The padding gives the thin bar a taller place to point at. */}
      <Tip
        text={
          <LimitTip
            window={window}
            left={left}
            hold={hold}
            forecast={forecast}
            reset={reset}
            lastUsed={lastUsed}
            now={now}
          />
        }
        className="mt-0.5 flex w-full rounded-full py-1"
      >
        <span
          role="meter"
          aria-label={`${name} limit, percent left`}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Math.round(left)}
          className={cn(
            "relative h-1.5 w-full rounded-full",
            empty ? "text-critical" : tight ? "text-warning" : "",
          )}
          style={empty || tight ? undefined : { color }}
        >
          <span aria-hidden className="absolute inset-0 rounded-full bg-current opacity-15" />
          <span
            aria-hidden
            className="absolute inset-y-0 left-0 rounded-full bg-current"
            style={{ width: `${left}%` }}
          />
          {/* Where the hub stops sending new conversations here. */}
          {reserve > 0 && !empty && (
            <span
              aria-hidden
              className="absolute -inset-y-1 w-0.5 rounded-full bg-ink-muted"
              style={{ left: `${reserve}%` }}
            />
          )}
          {/* Where models other accounts can serve stop coming here. */}
          {hold && !empty && (
            <span
              aria-hidden
              className="absolute -inset-y-1 w-0.5 rounded-full bg-ink"
              style={{ left: `${hold.percent}%` }}
            >
              <span className="absolute -top-0.5 left-1/2 size-1.5 -translate-x-1/2 rounded-full bg-ink" />
            </span>
          )}
        </span>
      </Tip>
      <div
        className="flex items-center gap-1 truncate text-[11px] tabular-nums text-ink-subtle"
        title={
          started && reset !== null
            ? `Refills ${formatMoment(reset)}, ${relative(reset, now)}`
            : "Full. Its clock starts on first use."
        }
      >
        {started && reset !== null ? (
          <>
            <RotateCw aria-hidden size={11} strokeWidth={2} />
            <span className="text-ink-muted">{span(reset - now)}</span>
            <span>· {shortWhen(reset, now)}</span>
          </>
        ) : (
          "Full"
        )}
      </div>
    </div>
  );
}

export type LimitsRow = {
  key: string;
  /** Who this row is: name, state, links. */
  lead: ReactNode;
  windows: QuotaWindow[];
  /** By limit, the percent used when its last finished week ended. */
  lastUsed?: Record<string, number>;
  /** Shown across the limit columns when there are no limits to show. */
  note?: ReactNode;
  /** Actions at the end of the row. */
  trail?: ReactNode;
  id?: string;
  highlighted?: boolean;
};

/** A provider's accounts with every limit each one has, one limit per column. */
export function LimitsTable({
  provider,
  rows,
  now,
  heading,
  color = "var(--series-1)",
}: {
  provider: string;
  rows: LimitsRow[];
  now: number;
  heading: string;
  /** The color of a healthy bar: the provider's own. */
  color?: string;
}) {
  const columns = columnsOf(rows, provider);
  const hasTrail = rows.some((row) => row.trail);
  const template = `minmax(230px, 1.25fr) repeat(${Math.max(columns.length, 1)}, minmax(150px, 1fr))${hasTrail ? " 290px" : ""}`;
  const style = { gridTemplateColumns: template } as CSSProperties;
  return (
    <div className="overflow-x-auto">
      <div
        role="table"
        aria-label={heading}
        style={{ minWidth: 230 + Math.max(columns.length, 1) * 158 + (hasTrail ? 300 : 0) }}
      >
        <div role="row" className="grid items-end gap-x-7 border-b border-line pb-2" style={style}>
          <span role="columnheader" className="text-xs text-ink-subtle">
            {heading}
          </span>
          {columns.map((column) => (
            <span role="columnheader" key={column.id} className="text-xs text-ink-subtle">
              {column.name}
            </span>
          ))}
          {columns.length === 0 && (
            <span role="columnheader" className="text-xs text-ink-subtle">
              Limits
            </span>
          )}
          {hasTrail && (
            <span role="columnheader" className="sr-only">
              Actions
            </span>
          )}
        </div>
        {rows.map((row) => (
          <div
            role="row"
            key={row.key}
            id={row.id}
            data-highlighted={row.highlighted === true}
            className="grid scroll-mt-6 items-center gap-x-7 border-b border-line py-3.5 transition-colors last:border-b-0 data-[highlighted=true]:bg-fill"
            style={style}
          >
            <div role="cell" className="min-w-0">
              {row.lead}
            </div>
            {row.windows.length === 0 ? (
              <div
                role="cell"
                className="text-[13px] text-ink-subtle"
                style={{ gridColumn: `span ${Math.max(columns.length, 1)}` }}
              >
                {row.note ?? "No limits read yet."}
              </div>
            ) : (
              columns.map((column) => (
                <div role="cell" key={column.id} className="min-w-0">
                  <LimitCell
                    window={row.windows.find((window) => window.id === column.id)}
                    name={column.name}
                    now={now}
                    color={color}
                    lastUsed={row.lastUsed?.[column.id]}
                  />
                </div>
              ))
            )}
            {hasTrail && (
              <div role="cell" className="flex items-center justify-end gap-2">
                {row.trail}
              </div>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}
