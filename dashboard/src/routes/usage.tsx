import { useQuery } from "@tanstack/react-query";
import { Link, createFileRoute, stripSearchParams, useNavigate } from "@tanstack/react-router";
import { ChevronRight, Plus } from "lucide-react";
import { useId, useMemo, useState, type CSSProperties, type ReactNode } from "react";

import { Digits, Segmented } from "@/components/analytics-dashboard/ui";
import { ModelPriceDialog } from "@/components/model-price";
import { PageHeader } from "@/components/page-header";
import { Shell } from "@/components/shell";
import { StatusBar } from "@/components/status-bar";
import { BrandIcon, Empty, Figure, Loading, Tip, TipRows, providerColor } from "@/components/ui";
import { UsageDayChart } from "@/components/usage-chart";
import { compact, maskLabel, money, percent, price, providerName, rate } from "@/lib/format";
import { usageQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import type { UsageAccount, UsageFigures, UsageModel, UsageReport } from "@/lib/types";
import {
  KIND_LABELS,
  USAGE_KINDS,
  accountReturn,
  amounts,
  foldRows,
  multiple,
  pooledReturn,
  sumFigures,
  unpriced,
  type UsageKind,
  type UsageMode,
} from "@/lib/usage";

const RANGES = [
  { id: "7", label: "7 days" },
  { id: "14", label: "14 days" },
  { id: "30", label: "30 days" },
  { id: "90", label: "90 days" },
];
const DAY_CHOICES = new Set([7, 14, 30, 90]);
// Nothing here was billed, so the money is called a value, never a cost.
const MODES: { id: UsageMode; label: string }[] = [
  { id: "cost", label: "Value" },
  { id: "tokens", label: "Tokens" },
];
type View = "model" | "account" | "day";
const VIEWS: { id: View; label: string }[] = [
  { id: "model", label: "Model" },
  { id: "account", label: "Account" },
  { id: "day", label: "Day" },
];

type Search = { days?: number; mode?: UsageMode; view?: View };

export const Route = createFileRoute("/usage")({
  validateSearch: (search: Record<string, unknown>): Search => ({
    ...(DAY_CHOICES.has(Number(search["days"])) ? { days: Number(search["days"]) } : {}),
    ...(search["mode"] === "tokens" ? { mode: "tokens" as const } : {}),
    ...(search["view"] === "account" || search["view"] === "day" ? { view: search["view"] } : {}),
  }),
  search: { middlewares: [stripSearchParams({ days: 7, mode: "cost", view: "model" })] },
  component: UsagePage,
});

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

/**
 * How dark each kind is drawn, stepping up in the order they are shown. Kinds
 * are not providers, so they are shades of ink, not series colors.
 */
const KIND_SHADE: Record<UsageKind, number> = {
  input: 40,
  cache_read: 60,
  cache_write: 80,
  output: 100,
};
const shade = (kind: UsageKind) =>
  `color-mix(in oklab, var(--hub-fg) ${KIND_SHADE[kind]}%, transparent)`;

/** A share of the whole as a percent, without calling a sliver nothing. */
function share(part: number, whole: number): string {
  if (!(whole > 0) || part <= 0) return "0%";
  const value = (part / whole) * 100;
  return value < 0.5 ? "<1%" : percent(value, 0);
}

/** Under a figure that leaves out tokens no price is known for. Its tip says how many. */
const PARTIAL = "underline decoration-dotted decoration-ink-subtle underline-offset-4";

function UsagePage() {
  const search = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const id = useId();
  const days = search.days ?? 7;
  const view = search.view ?? "model";
  const usage = useQuery(usageQuery(days));
  const report = usage.data;
  // With no price list there is nothing to count in dollars.
  const priced = Boolean(report?.prices.fetched_at);
  const mode: UsageMode = report && !priced ? "tokens" : (search.mode ?? "cost");
  const pooled = useMemo(() => (report ? pooledReturn(report.accounts) : null), [report]);
  const set = (next: Search) =>
    void navigate({ search: (previous) => ({ ...previous, ...next }), replace: true });
  /** Shows the accounts, where each one's return is. */
  const toAccounts = () => {
    set({ view: "account" });
    document.getElementById(`${id}-breakdown`)?.scrollIntoView({ behavior: "smooth" });
  };

  const used = (report?.total.requests ?? 0) > 0;
  const fetched = Date.parse(report?.prices.fetched_at ?? "");
  const stale = Boolean(report?.prices.error) && Number.isFinite(fetched);
  const none = report?.total.unpriced_tokens ?? 0;
  const guessed = report?.total.estimated_cost ?? 0;
  const estimated = (report?.accounts ?? []).filter(
    (account) => account.estimated && accountReturn(account) !== null,
  ).length;

  return (
    <Shell title="Usage">
      <div className="page-content" style={usage.isPlaceholderData ? { opacity: 0.6 } : undefined}>
        <PageHeader
          title="Usage"
          sub={
            report ? (
              <>
                {shortDay.format(Date.parse(report.from_date))} –{" "}
                {shortDay.format(Date.parse(report.to_date))}
                {stale && (
                  <>
                    {" · "}
                    <Tip text="Price list not refreshed" className="text-warning">
                      Prices from {shortDay.format(fetched)}
                    </Tip>
                  </>
                )}
              </>
            ) : undefined
          }
          actions={
            <>
              {priced && (
                <Segmented
                  label="Count in"
                  value={mode}
                  onChange={(value) => set({ mode: value })}
                  options={MODES}
                />
              )}
              <Segmented
                label="Period"
                value={String(days)}
                onChange={(value) => set({ days: Number(value) })}
                options={RANGES}
              />
            </>
          }
        />

        {usage.isPending && <Loading what="usage" />}
        {usage.isError && !report && (
          <Empty title="The hub could not be reached">{usage.error.message}</Empty>
        )}
        {report && !used && <Empty title={`No use in ${days} days`} />}

        {report && used && (
          <>
            <section
              className="card enter mb-4 p-6!"
              style={{ "--i": 2 } as CSSProperties}
              aria-label="Use over the period"
            >
              <div className="flex flex-wrap items-end justify-between gap-x-12 gap-y-4">
                <div className="flex flex-wrap items-baseline gap-x-2.5 gap-y-1">
                  <Digits
                    value={amounts(report.total, mode).total}
                    format={mode === "cost" ? money : compact}
                    className="text-5xl font-semibold tracking-tight text-ink"
                  />
                  <span className="text-sm text-ink-muted">
                    {mode === "cost" ? "at list prices" : "tokens"}
                  </span>
                  {mode === "cost" && guessed > 0 && (
                    <Tip
                      text="No model on record, valued at provider averages"
                      className="text-sm text-ink-subtle"
                    >
                      · incl. {money(guessed)} estimated
                    </Tip>
                  )}
                  {mode === "cost" && none > 0 && (
                    <Tip text="No list price" className="text-sm text-ink-subtle">
                      · {compact(none)} tokens unpriced
                    </Tip>
                  )}
                </div>
                <dl className="flex flex-wrap gap-x-10 gap-y-3">
                  <Figure label="Requests">{report.total.requests.toLocaleString()}</Figure>
                  {priced && (
                    <Figure label="Return">
                      {pooled ? (
                        <Tip
                          tabStop={false}
                          text={
                            <TipRows
                              rows={[
                                { label: "Value", value: money(pooled.value) },
                                { label: "Plans", value: money(pooled.plans) },
                                {
                                  label: "Accounts",
                                  value: `${pooled.counted} of ${report.accounts.length}`,
                                },
                                ...(estimated > 0
                                  ? [{ label: "Estimated", value: `${estimated} accounts` }]
                                  : []),
                              ]}
                            />
                          }
                        >
                          <button
                            type="button"
                            className={`rounded outline-none hover:underline focus-visible:ring-2 focus-visible:ring-line-strong ${
                              pooled.ratio < 1 ? "text-warning" : ""
                            }`}
                            onClick={toAccounts}
                          >
                            {pooled.estimated && <Approx />}
                            {multiple(pooled.ratio)}
                          </button>
                        </Tip>
                      ) : (
                        <button
                          type="button"
                          className="rounded text-ink-muted underline decoration-line-strong underline-offset-4 outline-none hover:text-ink focus-visible:ring-2 focus-visible:ring-line-strong"
                          onClick={toAccounts}
                        >
                          Set prices
                        </button>
                      )}
                    </Figure>
                  )}
                </dl>
              </div>
              <KindSplit figures={report.total} mode={mode} days={days} />
            </section>

            <section
              className="card enter mb-4 p-6!"
              style={{ "--i": 3 } as CSSProperties}
              aria-labelledby={`${id}-days`}
            >
              <div className="mb-6 flex items-baseline justify-between gap-4">
                <h2 id={`${id}-days`} className="text-[15px] font-semibold text-ink">
                  By day
                </h2>
                <span className="text-xs text-ink-subtle">UTC days</span>
              </div>
              <UsageDayChart days={report.days} providers={report.providers} mode={mode} />
            </section>

            <section
              id={`${id}-breakdown`}
              className="card enter mb-4 scroll-mt-6 p-6!"
              style={{ "--i": 3.8 } as CSSProperties}
              aria-labelledby={`${id}-breakdown-title`}
            >
              <div className="mb-3 flex flex-wrap items-center justify-between gap-x-6 gap-y-2">
                <h2 id={`${id}-breakdown-title`} className="text-[15px] font-semibold text-ink">
                  Breakdown
                </h2>
                <Segmented
                  label="Break down by"
                  value={view}
                  onChange={(value) => set({ view: value })}
                  options={VIEWS}
                />
              </div>
              <div className="overflow-x-auto">
                <Breakdown report={report} mode={mode} view={view} priced={priced} />
              </div>
            </section>
          </>
        )}
        <StatusBar />
      </div>
    </Shell>
  );
}

/** The mark before a figure that is partly estimated. */
function Approx() {
  return (
    <span aria-label="about" className="mr-0.5 font-normal text-ink-muted">
      ≈
    </span>
  );
}

/** The total split by how it is charged: one bar, and what each part comes to. */
function KindSplit({
  figures,
  mode,
  days,
}: {
  figures: UsageFigures;
  mode: UsageMode;
  days: number;
}) {
  const values = amounts(figures, mode);
  if (!(values.total > 0)) return null;
  const show = (value: number, as: UsageMode) => (as === "cost" ? money(value) : compact(value));
  const other: UsageMode = mode === "cost" ? "tokens" : "cost";
  return (
    <div className="mt-6">
      <div
        className="flex h-2 gap-0.5 overflow-hidden rounded-full"
        role="img"
        aria-label={USAGE_KINDS.map(
          (kind) => `${KIND_LABELS[kind]} ${share(values[kind], values.total)}`,
        ).join(", ")}
      >
        {USAGE_KINDS.filter((kind) => values[kind] > 0).map((kind) => (
          <span
            key={kind}
            className="min-w-[3px]"
            style={{ flex: `${values[kind]} 1 0`, background: shade(kind) }}
          />
        ))}
      </div>
      <ul className="mt-3 flex flex-wrap gap-x-7 gap-y-1.5 text-[13px]">
        {USAGE_KINDS.map((kind) => (
          <li key={kind}>
            <Tip
              tabStop={!kind.startsWith("cache")}
              className="items-center gap-2 rounded"
              text={
                <TipRows
                  rows={[
                    {
                      label: other === "cost" ? "Value" : "Tokens",
                      value: show(amounts(figures, other)[kind], other),
                    },
                  ]}
                />
              }
            >
              <span
                aria-hidden
                className="size-2 shrink-0 rounded-[2px]"
                style={{ background: shade(kind) }}
              />
              {kind.startsWith("cache") ? (
                <Link
                  to="/cache"
                  search={{ days }}
                  className="text-ink-muted no-underline hover:underline"
                >
                  {KIND_LABELS[kind]}
                </Link>
              ) : (
                <span className="text-ink-muted">{KIND_LABELS[kind]}</span>
              )}
              <span className="tabular-nums text-ink">{show(values[kind], mode)}</span>
              <span className="tabular-nums text-ink-subtle">
                {share(values[kind], values.total)}
              </span>
            </Tip>
          </li>
        ))}
      </ul>
    </div>
  );
}

const TH = "py-2 pr-4 text-right font-normal";
const TD = "py-2.5 pr-4 text-right tabular-nums";
const dash = <span className="text-ink-subtle">–</span>;

/** A share of the whole as a percent and a bar, as the Cache page draws a hit rate. */
function ShareCell({ part, whole, color }: { part: number; whole: number; color: string }) {
  return (
    <span className="flex items-center gap-3">
      <span className="w-9 shrink-0 tabular-nums text-ink">{share(part, whole)}</span>
      <span className="relative h-1.5 flex-1 rounded-full" style={{ color }}>
        <span aria-hidden className="absolute inset-0 rounded-full bg-current opacity-15" />
        <span
          aria-hidden
          className="absolute inset-y-0 left-0 rounded-full bg-current"
          style={{ width: `${whole > 0 ? Math.min(100, (part / whole) * 100) : 0}%` }}
        />
      </span>
    </span>
  );
}

/** A row's tokens that no list price covers, as a tip row; nothing when all of it is priced. */
function unpricedRow(figures: UsageFigures) {
  const none = figures.unpriced_tokens ?? 0;
  return none > 0 ? [{ label: "Unpriced", value: `${compact(none)} tokens` }] : [];
}

/** A row's tokens, with each kind in its tip. */
function Tokens({ figures }: { figures: UsageFigures }) {
  return (
    <Tip
      className="justify-end"
      text={
        <TipRows
          rows={USAGE_KINDS.map((kind) => ({
            label: KIND_LABELS[kind],
            value: compact(figures.tokens[kind]),
          }))}
        />
      }
    >
      {compact(figures.tokens.total)}
    </Tip>
  );
}

/** What a row's use would have cost at list prices, with each kind in its tip. */
function Value({
  figures,
  note,
}: {
  figures: UsageFigures & { estimated?: boolean };
  note?: string;
}) {
  if (unpriced(figures)) return dash;
  const partial = (figures.unpriced_tokens ?? 0) > 0;
  const guessed = figures.estimated_cost ?? 0;
  // All of it an estimate: the tip says what it rests on, not how much of it is one.
  const all = guessed > 0 && guessed >= figures.cost.total - 0.005;
  const basis = note ?? (all ? "Provider average rates" : undefined);
  return (
    <Tip
      className="justify-end"
      text={
        <span className="flex flex-col gap-1.5">
          {basis && <span>{basis}</span>}
          <TipRows
            rows={[
              ...USAGE_KINDS.map((kind) => ({
                label: KIND_LABELS[kind],
                value: money(figures.cost[kind]),
              })),
              ...(guessed > 0 && !all ? [{ label: "incl. estimated", value: money(guessed) }] : []),
              ...unpricedRow(figures),
            ]}
          />
        </span>
      }
    >
      {(figures.estimated || guessed > 0) && <Approx />}
      <span className={partial ? PARTIAL : undefined}>{money(figures.cost.total)}</span>
    </Tip>
  );
}

type Row = {
  key: string;
  name: ReactNode;
  figures: UsageFigures & { estimated?: boolean };
  color: string;
  account?: UsageAccount;
  /** A model with a name, which the owner can price themselves. */
  model?: UsageModel;
  /** What the row's value rests on when it is an estimate, for its tip. */
  note?: string;
};

/** A quiet way to say a price: there when wanted, never asking. */
const SET_PRICE =
  "inline-flex items-baseline gap-1 rounded text-ink-subtle no-underline outline-none hover:text-ink focus-visible:ring-2 focus-visible:ring-line-strong";

/** The owner's price for a model, as a tip's rows. */
function ownPriceRows(price: NonNullable<UsageModel["own_price"]>) {
  // The order the prices are typed in.
  return (["input", "output", "cache_read", "cache_write"] as const).map((kind) => ({
    label: KIND_LABELS[kind],
    value: `${rate(price[kind])} / M`,
  }));
}

/**
 * The breakdown by model, account or day. Every view has the same columns, so
 * switching keeps the eye in place; accounts add what each costs and returns.
 */
function Breakdown({
  report,
  mode,
  view,
  priced,
}: {
  report: UsageReport;
  mode: UsageMode;
  view: View;
  priced: boolean;
}) {
  const { showEmails } = useSession();
  const [open, setOpen] = useState(false);
  // The model whose price is being typed, by its key.
  const [pricing, setPricing] = useState<string | null>(null);
  const whole = amounts(report.total, mode).total;
  const unpricedTag = (
    <Tip text="No list price" className="items-center">
      <span className="tag">Unpriced</span>
    </Tip>
  );

  let shown: Row[];
  let folded: Row[] = [];
  let unranked: Row[] = [];
  if (view === "model") {
    const row = (model: UsageReport["models"][number]): Row => ({
      key: `${model.provider}:${model.model}`,
      figures: model,
      color: providerColor(model.provider),
      ...(model.model
        ? { model }
        : model.priced
          ? { note: `${providerName(model.provider)} average rates` }
          : {}),
      name: (
        <span className="flex h-5 items-center gap-2">
          <BrandIcon provider={model.provider} size={14} />
          {model.model ? (
            <span className="truncate font-medium text-ink">{model.model}</span>
          ) : (
            // Use from before the hub kept tallies by model.
            <span className="truncate text-ink-muted">Model not recorded</span>
          )}
          {/* A named model says so where its value would be, with the way to price it. */}
          {mode === "cost" && !model.priced && !model.model && unpricedTag}
          {model.own_price && (
            <Tip text={<TipRows rows={ownPriceRows(model.own_price)} />} className="items-center">
              <button
                type="button"
                className="tag press cursor-pointer outline-none hover:text-ink focus-visible:ring-2 focus-visible:ring-line-strong"
                onClick={() => setPricing(`${model.provider}:${model.model}`)}
              >
                Your price
              </button>
            </Tip>
          )}
        </span>
      ),
    });
    const parts = foldRows(report.models, whole, mode);
    shown = parts.shown.map(row);
    folded = parts.folded.map(row);
    unranked = parts.unranked.map(row);
  } else if (view === "day") {
    shown = report.days
      .filter((day) => day.requests > 0)
      .toReversed()
      .map((day) => ({
        key: day.date,
        figures: day,
        color: "var(--hub-text-muted)",
        name: (
          <span className="flex h-5 items-center gap-2">
            <span className="font-medium text-ink">{weekDay.format(Date.parse(day.date))}</span>
            {mode === "cost" && unpriced(day) && unpricedTag}
          </span>
        ),
      }));
  } else {
    shown = report.accounts
      .toSorted(
        (a, b) =>
          amounts(b, mode).total - amounts(a, mode).total || b.tokens.total - a.tokens.total,
      )
      .map((account) => ({
        key: account.auth_index,
        figures: account,
        account,
        ...(account.estimated
          ? { note: `Priced at ${providerName(account.provider)}'s model mix` }
          : {}),
        color: providerColor(account.provider),
        name: (
          <span className="flex h-5 items-center gap-2">
            <BrandIcon provider={account.provider} size={14} />
            <Link
              to="/accounts"
              search={{ focus: account.auth_index }}
              className="truncate font-medium text-ink no-underline hover:underline"
            >
              {maskLabel(account.label, showEmails)}
            </Link>
          </span>
        ),
      }));
  }

  // The figure the mode is about is the dark one; the other steps back.
  const lead = "font-medium text-ink";
  const follow = "text-ink-muted";
  const cells = (row: Row) => (
    <>
      <td className={`${TD} text-ink-muted`}>{row.figures.requests.toLocaleString()}</td>
      <td className={`${TD} ${mode === "tokens" ? lead : follow}`}>
        <Tokens figures={row.figures} />
      </td>
      {priced && (
        <td className={`${TD} ${mode === "cost" ? lead : follow}`}>
          {row.model && !row.model.priced ? (
            <button type="button" className={SET_PRICE} onClick={() => setPricing(row.key)}>
              <Plus aria-hidden size={12} className="self-center" />
              Set price
            </button>
          ) : (
            <Value figures={row.figures} {...(row.note ? { note: row.note } : {})} />
          )}
        </td>
      )}
      {view === "account" && (
        <>
          <td className={`${TD} whitespace-nowrap text-ink-muted`}>
            {row.account && <Plan account={row.account} />}
          </td>
          {priced && (
            <td className={`${TD} font-medium text-ink`}>
              {row.account && <Return account={row.account} />}
            </td>
          )}
        </>
      )}
    </>
  );
  const line = (row: Row, nested = false) => (
    <tr key={row.key} className="border-b border-line last:border-b-0">
      <td className={`py-2.5 pr-4 ${nested ? "pl-[22px]" : ""}`}>{row.name}</td>
      {cells(row)}
      <td className="py-2.5 pl-6">
        {mode === "cost" && unpriced(row.figures) ? (
          dash
        ) : (
          <ShareCell part={amounts(row.figures, mode).total} whole={whole} color={row.color} />
        )}
      </td>
    </tr>
  );
  const rest: Row = {
    key: "rest",
    name: null,
    figures: sumFigures(folded.map((row) => row.figures)),
    color: "var(--hub-text-subtle)",
  };

  const pricedModel = report.models.find(
    (model) => model.model && `${model.provider}:${model.model}` === pricing,
  );

  return (
    <>
      {pricedModel && (
        <ModelPriceDialog key={pricing} model={pricedModel} onClose={() => setPricing(null)} />
      )}
      <table className="w-full min-w-[760px] border-collapse text-[13px]">
        <thead>
          <tr className="border-b border-line text-left text-xs text-ink-subtle">
            <th scope="col" className="py-2 pr-4 font-normal">
              {VIEWS.find((option) => option.id === view)?.label}
            </th>
            <th scope="col" className={`w-28 ${TH}`}>
              Requests
            </th>
            <th scope="col" className={`w-28 ${TH}`}>
              Tokens
            </th>
            {priced && (
              <th scope="col" className={`w-32 ${TH}`}>
                Value
              </th>
            )}
            {view === "account" && (
              <>
                <th scope="col" className={`w-36 ${TH}`}>
                  Plan
                </th>
                {priced && (
                  <th scope="col" className={`w-24 ${TH}`}>
                    Return
                  </th>
                )}
              </>
            )}
            <th scope="col" className="w-[260px] py-2 pl-6 font-normal">
              Share
            </th>
          </tr>
        </thead>
        <tbody>
          {shown.map((row) => line(row))}
          {/* What has no value yet comes before the fold, so the fold's rows end the table. */}
          {unranked.map((row) => line(row))}
          {folded.length > 0 && (
            <tr className="border-b border-line last:border-b-0">
              <td className="py-2.5 pr-4">
                <button
                  type="button"
                  className="flex h-5 items-center gap-2 rounded text-ink-muted outline-none hover:text-ink focus-visible:ring-2 focus-visible:ring-line-strong"
                  aria-expanded={open}
                  onClick={() => setOpen(!open)}
                >
                  <ChevronRight
                    aria-hidden
                    size={14}
                    className={`transition-transform ${open ? "rotate-90" : ""}`}
                  />
                  {folded.length} more
                </button>
              </td>
              {cells(rest)}
              <td className="py-2.5 pl-6">
                <ShareCell
                  part={amounts(rest.figures, mode).total}
                  whole={whole}
                  color={rest.color}
                />
              </td>
            </tr>
          )}
          {open && folded.map((row) => line(row, true))}
        </tbody>
      </table>
    </>
  );
}

/** What the owner pays for the account a month and the days it is set against, or the way to say it. */
function Plan({ account }: { account: UsageAccount }) {
  if (account.monthly_cost === undefined) {
    return (
      <Link
        to="/accounts"
        search={{ focus: account.auth_index, manage: "price" }}
        className={SET_PRICE}
      >
        <Plus aria-hidden size={12} className="self-center" />
        Set price
      </Link>
    );
  }
  if (account.monthly_cost === 0) return <span className="tag inline-block">Free</span>;
  return (
    <>
      {price(account.monthly_cost)}
      <span className="text-ink-subtle">/mo · {account.plan_days}d</span>
    </>
  );
}

/** How many times over the account's use covered its price for the days it was used. */
function Return({ account }: { account: UsageAccount }) {
  const ratio = accountReturn(account);
  if (ratio === null || unpriced(account)) return dash;
  return (
    <Tip
      className={`justify-end ${ratio < 1 ? "text-warning" : ""}`}
      text={
        <span className="flex flex-col gap-1.5">
          {account.estimated && <span>Priced at {providerName(account.provider)}'s model mix</span>}
          <TipRows
            rows={[
              { label: "Value", value: money(account.cost.total) },
              {
                label: account.plan_days === 1 ? "Plan, 1 day" : `Plan, ${account.plan_days} days`,
                value: money(account.plan_cost ?? 0),
              },
              ...unpricedRow(account),
            ]}
          />
        </span>
      }
    >
      {account.estimated && <Approx />}
      {multiple(ratio)}
    </Tip>
  );
}
