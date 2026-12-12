import { Link } from "@tanstack/react-router";

import { BrandIcon, Tip, TipRows, providerColor } from "@/components/ui";
import { compact, money, percent, providerName, roundMoney } from "@/lib/format";
import type { UsageDay, UsageProvider } from "@/lib/types";
import { amounts, axisTicks, type UsageMode } from "@/lib/usage";

const shortDay = new Intl.DateTimeFormat(undefined, {
  month: "short",
  day: "numeric",
  timeZone: "UTC",
});
const weekDay = new Intl.DateTimeFormat(undefined, {
  weekday: "short",
  month: "short",
  day: "numeric",
  timeZone: "UTC",
});

/** Where each provider sits in a day's stack, from the bottom. It never follows size. */
const STACK = ["claude", "antigravity", "codex", "gemini"];
const place = (provider: string) => {
  const at = STACK.indexOf(provider);
  return at < 0 ? STACK.length : at;
};

/** The plot's height in pixels. */
const PLOT = 220;

/**
 * Each day's use as one bar, stacked by provider. Days are totals, so they are
 * bars: a line would draw use between days that the hub never measured. Every
 * day of the range has its slot and its date, used or not, as on any time axis.
 */
export function UsageDayChart({
  days,
  providers,
  mode,
}: {
  /** Every day of the range, oldest first. */
  days: UsageDay[];
  providers: UsageProvider[];
  mode: UsageMode;
}) {
  const order = providers
    .map((entry) => entry.provider)
    .toSorted((a, b) => place(a) - place(b) || a.localeCompare(b));
  const of = (day: UsageDay, provider: string) => {
    const entry = day.providers.find((candidate) => candidate.provider === provider);
    return entry ? amounts(entry, mode).total : 0;
  };
  const total = (day: UsageDay) => amounts(day, mode).total;
  const exact = (value: number) => (mode === "cost" ? money(value) : compact(value));
  // A round figure for an axis or a bar's label: 3B, not 3.0B.
  const round = (value: number) =>
    mode === "cost" ? roundMoney(value) : compact(value).replace(/\.0(?=[KMB])/, "");
  const other: UsageMode = mode === "cost" ? "tokens" : "cost";
  const slots = days.length;
  // With a figure above each bar, the tallest bar stops short of the top line.
  const ticks = axisTicks(Math.max(0, ...days.map(total)) * (slots <= 14 ? 1.12 : 1));
  const top = ticks[ticks.length - 1] || 1;
  const every = Math.ceil(slots / 10);
  const whole = providers.reduce((sum, entry) => sum + amounts(entry, mode).total, 0);
  const slot = { flex: `0 0 ${100 / slots}%` };
  // The space between bars is inside each slot, so slots stay an even share of the plot.
  const inset = slots > 45 ? "px-px" : "px-[3px]";
  const dot = (provider: string) => (
    <span className="size-1.5 rounded-full" style={{ background: providerColor(provider) }} />
  );

  return (
    <figure aria-label={mode === "cost" ? "Value at list prices by day" : "Tokens by day"}>
      <div className="flex gap-3">
        <div
          aria-hidden
          className="relative w-9 shrink-0 text-right text-[11px] tabular-nums text-ink-subtle"
          style={{ height: PLOT }}
        >
          {ticks.map((tick) => (
            <span
              key={tick}
              className="absolute right-0 translate-y-1/2 leading-none"
              style={{ bottom: `${(tick / top) * 100}%` }}
            >
              {round(tick)}
            </span>
          ))}
        </div>
        <div className="min-w-0 flex-1">
          <div className="relative" style={{ height: PLOT }}>
            {ticks.map((tick) => (
              <span
                key={tick}
                aria-hidden
                className={`absolute inset-x-0 border-t ${tick === 0 ? "border-line-strong" : "border-line"}`}
                style={{ bottom: `${(tick / top) * 100}%` }}
              />
            ))}
            <div className="absolute inset-0 flex items-end justify-end">
              {days.map((day) => {
                const value = total(day);
                // Any use is drawn, however little; a part too thin to draw is left to the tip.
                const height = value > 0 ? Math.max(2, (value / top) * PLOT) : 0;
                const all = order.map((provider) => ({ provider, value: of(day, provider) }));
                const thick = all.filter((part) => (part.value / top) * PLOT >= 1);
                const parts =
                  thick.length > 0 ? thick : all.toSorted((a, b) => b.value - a.value).slice(0, 1);
                // Used, with nothing to count in this mode: tokens no price is known for.
                const blank = value === 0 && day.requests > 0;
                const none = day.unpriced_tokens ?? 0;
                // The part of the day's value that is use with no model on record.
                const guessed = mode === "cost" ? (day.estimated_cost ?? 0) : 0;
                return (
                  <div
                    key={day.date}
                    className={`flex h-full min-w-0 items-end justify-center ${inset}`}
                    style={slot}
                  >
                    <Tip
                      tabStop={slots <= 14}
                      className="group relative w-full max-w-12 flex-col justify-end rounded-sm"
                      style={{ height: Math.max(height, 24) }}
                      text={
                        <span className="flex flex-col gap-1.5">
                          <span>{weekDay.format(Date.parse(day.date))}</span>
                          {value > 0 && (
                            <TipRows
                              rows={[
                                ...all
                                  .filter((part) => part.value > 0)
                                  .map((part) => ({
                                    label: providerName(part.provider),
                                    value: exact(part.value),
                                    mark: dot(part.provider),
                                  })),
                                {
                                  label: "Total",
                                  value: (
                                    <span className="font-semibold">
                                      {guessed > 0 && "≈"}
                                      {exact(value)}
                                    </span>
                                  ),
                                  mark: <span />,
                                },
                                // What the total rests on, and what it leaves out, sit with it.
                                ...(guessed > 0
                                  ? [
                                      {
                                        label: "incl. estimated",
                                        value: exact(guessed),
                                        mark: <span />,
                                      },
                                    ]
                                  : []),
                                ...(mode === "cost" && none > 0
                                  ? [
                                      {
                                        label: "Unpriced",
                                        value: `${compact(none)} tokens`,
                                        mark: <span />,
                                      },
                                    ]
                                  : []),
                              ]}
                            />
                          )}
                          <span className={value > 0 ? "border-t border-white/10 pt-1.5" : ""}>
                            <TipRows
                              rows={[
                                ...(mode === "cost" && none > 0 && value === 0
                                  ? [{ label: "Unpriced", value: `${compact(none)} tokens` }]
                                  : []),
                                {
                                  label: other === "cost" ? "Value" : "Tokens",
                                  value:
                                    other === "cost"
                                      ? money(day.cost.total)
                                      : compact(day.tokens.total),
                                },
                                { label: "Requests", value: day.requests.toLocaleString() },
                              ]}
                            />
                          </span>
                        </span>
                      }
                    >
                      <span className="sr-only">
                        {weekDay.format(Date.parse(day.date))}, {blank ? "unpriced" : exact(value)}
                      </span>
                      {slots <= 14 && (value > 0 || blank) && (
                        <span
                          aria-hidden
                          className="absolute left-1/2 -translate-x-1/2 whitespace-nowrap text-[11px] tabular-nums text-ink-muted"
                          style={{ bottom: Math.max(height, 2) + 6 }}
                        >
                          {blank ? (
                            "Unpriced"
                          ) : (
                            <span
                              className={
                                mode === "cost" && none > 0
                                  ? "underline decoration-dotted decoration-ink-subtle underline-offset-4"
                                  : undefined
                              }
                            >
                              {guessed > 0 && "≈"}
                              {round(value)}
                            </span>
                          )}
                        </span>
                      )}
                      {value > 0 ? (
                        <span
                          aria-hidden
                          className="flex w-full flex-col-reverse gap-0.5 opacity-90 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100"
                          style={{ height }}
                        >
                          {parts.map((part, index) => (
                            <span
                              key={part.provider}
                              className={index === parts.length - 1 ? "rounded-t-[4px]" : ""}
                              style={{
                                flex: `${part.value} 1 0`,
                                background: providerColor(part.provider),
                              }}
                            />
                          ))}
                        </span>
                      ) : (
                        blank && (
                          <span
                            aria-hidden
                            className="h-0.5 w-full rounded-t-[2px] bg-ink-subtle"
                          />
                        )
                      )}
                    </Tip>
                  </div>
                );
              })}
            </div>
          </div>
          <div aria-hidden className="mt-2 flex justify-end">
            {days.map((day, index) => (
              <span
                key={day.date}
                className="min-w-0 truncate text-center text-[11px] text-ink-subtle"
                style={slot}
              >
                {/* Counted from the end, so the latest day always has its date. */}
                {(days.length - 1 - index) % every === 0
                  ? shortDay.format(Date.parse(day.date))
                  : ""}
              </span>
            ))}
          </div>
        </div>
      </div>
      <ul className="mt-5 flex flex-wrap gap-x-7 gap-y-1.5 text-[13px]">
        {order.map((provider) => {
          const entry = providers.find((candidate) => candidate.provider === provider);
          const value = entry ? amounts(entry, mode).total : 0;
          const part = whole > 0 ? (value / whole) * 100 : 0;
          return (
            <li key={provider}>
              <Tip
                tabStop={false}
                className="items-center gap-2"
                text={
                  <TipRows
                    rows={[
                      {
                        label: other === "cost" ? "Value" : "Tokens",
                        value: entry
                          ? other === "cost"
                            ? money(entry.cost.total)
                            : compact(entry.tokens.total)
                          : "–",
                      },
                      { label: "Requests", value: (entry?.requests ?? 0).toLocaleString() },
                    ]}
                  />
                }
              >
                <span
                  aria-hidden
                  className="size-2 shrink-0 rounded-[2px]"
                  style={{ background: providerColor(provider) }}
                />
                <BrandIcon provider={provider} size={14} />
                <Link
                  to="/"
                  search={{ provider }}
                  className="text-ink-muted no-underline hover:underline"
                >
                  {providerName(provider)}
                </Link>
                <span className="tabular-nums text-ink">{exact(value)}</span>
                <span className="tabular-nums text-ink-subtle">
                  {part > 0 && part < 0.5 ? "<1%" : percent(part, 0)}
                </span>
              </Tip>
            </li>
          );
        })}
      </ul>
    </figure>
  );
}
