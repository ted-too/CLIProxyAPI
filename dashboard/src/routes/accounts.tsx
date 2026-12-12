import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, createFileRoute, useNavigate } from "@tanstack/react-router";
import {
  CalendarX2,
  Check,
  CircleAlert,
  ExternalLink,
  KeyRound,
  LogIn,
  Moon,
  Pause,
  Plus,
  RefreshCwOff,
  Scale,
  ShieldAlert,
  Trash2,
  Wallet,
  X,
  type LucideIcon,
} from "lucide-react";
import {
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type CSSProperties,
  type FormEvent,
  type ReactNode,
} from "react";

import { Segmented } from "@/components/analytics-dashboard/ui";

import { limitName } from "@/components/limits";
import { Modal } from "@/components/modal";
import { PageHeader } from "@/components/page-header";
import { problemKind } from "@/components/problems";
import { ProviderModels } from "@/components/provider-models";
import { Shell } from "@/components/shell";
import { StatusBar } from "@/components/status-bar";
import {
  BrandIcon,
  ButtonLabel,
  Empty,
  Loading,
  Pill,
  SmallButton,
  Spinner,
  Tip,
  TipRows,
  providerColor,
} from "@/components/ui";
import { api } from "@/lib/api";
import {
  compact,
  dayOf,
  endOfDay,
  listOf,
  maskLabel,
  modelName,
  parseTime,
  percent,
  price,
  providerName,
  shortWhen,
} from "@/lib/format";
import { tightestWindow } from "@/lib/pool";
import { providerIssues, type ProviderIssue } from "@/lib/providers";
import { activityQuery, credentialsQuery, providersQuery, quotaQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import type { Credential, QuotaAccount, QuotaWindow } from "@/lib/types";
import { useNow } from "@/lib/use-now";

/** `manage` opens the focused account's dialog at one of its settings. */
type Search = { focus?: string; manage?: "price" };

export const Route = createFileRoute("/accounts")({
  validateSearch: (search: Record<string, unknown>): Search => ({
    ...(typeof search["focus"] === "string" ? { focus: search["focus"] } : {}),
    ...(search["manage"] === "price" ? { manage: "price" as const } : {}),
  }),
  component: AccountsPage,
});

/** Providers the hub can sign in to from this page. */
const SIGN_IN_PROVIDERS = ["claude", "antigravity", "codex"];

function labelOf(credential: Credential): string {
  return credential.email || credential.account || credential.label || credential.name;
}

function AccountsPage() {
  const { showEmails } = useSession();
  const now = useNow();
  const id = useId();
  const client = useQueryClient();
  const credentials = useQuery(credentialsQuery);
  const quota = useQuery(quotaQuery);
  const arrival = Route.useSearch();
  const [managing, setManaging] = useState<string | null>(
    arrival.manage === "price" ? (arrival.focus ?? null) : null,
  );
  /** A sign-in in progress: the accounts there before it, and the one being signed in again, if any. */
  const [signIn, setSignIn] = useState<{ before: string[]; renewing?: Credential } | null>(null);
  const { focus, manage } = arrival;
  const navigate = useNavigate({ from: Route.fullPath });
  /** Set when the dialog was opened by a link to the price, so the price takes the cursor. */
  const [pricing, setPricing] = useState(arrival.manage === "price");
  const offered = useQuery(providersQuery);
  const activity = useQuery(activityQuery());
  /** The providers whose model list is open. Every list starts closed. */
  const [openModels, setOpenModels] = useState<Set<string>>(new Set());
  const reload = useCallback(
    () => client.invalidateQueries({ queryKey: credentialsQuery.queryKey }),
    [client],
  );

  // Arriving from a link to one account brings it into view.
  useEffect(() => {
    if (focus && credentials.data)
      document.querySelector(`#account-${CSS.escape(focus)}`)?.scrollIntoView({ block: "center" });
  }, [focus, credentials.data]);

  // A link to an account's price arrives with the dialog open there. The
  // address then drops the request, so going back does not open it again.
  useEffect(() => {
    if (manage === "price") void navigate({ search: focus ? { focus } : {}, replace: true });
  }, [manage, focus, navigate]);

  const setDisabled = useMutation({
    mutationFn: ({ name, disabled }: { name: string; disabled: boolean }) =>
      api.setCredentialDisabled(name, disabled),
    onSettled: reload,
  });
  const clearCooldown = useMutation({ mutationFn: api.clearCooldown, onSettled: reload });
  const remove = useMutation({
    mutationFn: (name: string) => api.removeCredential(name),
    onSuccess: () => {
      setManaging(null);
      void reload();
      void client.invalidateQueries({ queryKey: quotaQuery.queryKey });
    },
  });
  const setEnd = useMutation({
    mutationFn: ({ authIndex, endsAt }: { authIndex: string; endsAt: string | null }) =>
      api.setEnd(authIndex, endsAt),
    onSettled: () => client.invalidateQueries({ queryKey: quotaQuery.queryKey }),
  });
  const setCost = useMutation({
    mutationFn: ({ authIndex, cost }: { authIndex: string; cost: number | null }) =>
      api.setCost(authIndex, cost),
    onSettled: () =>
      Promise.all([
        client.invalidateQueries({ queryKey: quotaQuery.queryKey }),
        client.invalidateQueries({ queryKey: ["usage"] }),
      ]),
  });
  const setSize = useMutation({
    mutationFn: ({ authIndex, size }: { authIndex: string; size: number }) =>
      api.setSize(authIndex, size),
    onSettled: () => client.invalidateQueries({ queryKey: quotaQuery.queryKey }),
  });

  const files = credentials.data?.files ?? [];
  const readings = new Map(
    (quota.data?.accounts ?? []).map((account) => [account.auth_index, account]),
  );
  const managed = files.find((file) => file.auth_index === managing);
  const providers = [...new Set(files.map((file) => file.provider ?? "unknown"))].toSorted();
  const offeredBy = new Map(
    (offered.data?.providers ?? []).map((report) => [report.provider, report]),
  );
  /** Accounts whose limits the hub has read. */
  const read = new Set(
    [...readings.values()]
      .filter((reading) => reading.checked_at && !reading.checked_at.startsWith("0001"))
      .map((reading) => reading.auth_index),
  );
  const accountName = (authIndex: string) => {
    const file = files.find((candidate) => candidate.auth_index === authIndex);
    return file ? maskLabel(labelOf(file), showEmails) : "another account";
  };

  const rowFor = (credential: Credential, provider: string) => {
    const reading = readings.get(credential.auth_index);
    const resting = (credential.cooldowns ?? []).length > 0 || credential.quota_blocked === true;
    const label = maskLabel(labelOf(credential), showEmails);
    const failed = credential.failed ?? 0;
    return (
      <li
        key={credential.id}
        id={`account-${credential.auth_index}`}
        className={`flex scroll-mt-6 flex-wrap items-center gap-x-6 gap-y-2 py-3.5 ${
          focus === credential.auth_index ? "-mx-3 rounded-xl bg-fill px-3" : ""
        }`}
      >
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <span className="truncate text-sm font-medium text-ink">{label}</span>
            <State credential={credential} resting={resting} reading={reading} />
          </div>
          <p className="mt-1 flex min-w-0 items-center gap-1 truncate text-xs text-ink-subtle">
            {/* A provider the hub cannot read says so once, in its header. */}
            {reading
              ? `${reading.size ?? 1}×${
                  reading.monthly_cost
                    ? ` · ${price(reading.monthly_cost)}/mo`
                    : reading.monthly_cost === 0 && !reading.subscription?.free_until
                      ? " · Free"
                      : ""
                }`
              : offeredBy.get(provider)?.reads_limits === false
                ? ""
                : "Not read yet"}
            {failed > 0 && `${reading ? " · " : ""}${failed.toLocaleString()} failed`}
            <EndNote reading={reading} lead={Boolean(reading) || failed > 0} />
          </p>
        </div>
        {/* The limits themselves are on Quota. Here, only the one that will stop the account first. */}
        <Tightest
          windows={reading?.windows ?? []}
          // A provider the hub cannot read has no limit to show, which is not a blank.
          note={
            reading?.action?.message ??
            reading?.error ??
            (offeredBy.get(provider)?.reads_limits === false ? "–" : "")
          }
          provider={provider}
          now={now}
        />
        <div className="flex shrink-0 items-center justify-end gap-2">
          {reading?.action?.url && <SmallButton href={reading.action.url}>Open Google</SmallButton>}
          <SmallButton
            aria-label={`Manage ${label}`}
            onClick={() => {
              // An error from the last account is not this one's.
              for (const action of [setDisabled, clearCooldown, setSize, setEnd, setCost, remove])
                action.reset();
              setManaging(credential.auth_index);
            }}
          >
            Manage
          </SmallButton>
        </div>
      </li>
    );
  };

  return (
    <Shell title="Accounts">
      <div className="page-content">
        <PageHeader
          title="Accounts"
          sub={credentials.data ? `${files.length} accounts` : "Accounts signed in to the hub"}
          actions={
            <button
              type="button"
              className="btn btn-primary press"
              onClick={() => setSignIn({ before: files.map((file) => file.name) })}
            >
              <span className="inline-flex items-center gap-1.5">
                <Plus aria-hidden size={14} />
                Add account
              </span>
            </button>
          }
        />

        {credentials.isPending && <Loading what="accounts" />}
        {credentials.isError && !credentials.data && (
          <Empty title="The hub could not be reached">{credentials.error.message}</Empty>
        )}
        {(setDisabled.isError || clearCooldown.isError) && (
          <p role="alert" className="mb-3 text-[13px] text-critical">
            {(setDisabled.error ?? clearCooldown.error)?.message}
          </p>
        )}
        {credentials.data && files.length === 0 && <Empty title="No accounts yet" />}

        {providers.map((provider, index) => {
          const group = files
            .filter((file) => (file.provider ?? "unknown") === provider)
            .toSorted((a, b) => labelOf(a).localeCompare(labelOf(b)));
          const report = offeredBy.get(provider);
          const issues = report
            ? providerIssues(report, activity.data?.problems ?? [], read, now)
            : [];
          const modelsOpen = openModels.has(provider);
          return (
            <section
              key={provider}
              className={`card enter mb-4 p-6! ${report && report.models.length > 0 ? "pb-3!" : ""}`}
              style={{ "--i": 2 + index } as CSSProperties}
              aria-labelledby={`${id}-${provider}`}
            >
              <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
                <h2
                  id={`${id}-${provider}`}
                  className="flex items-center gap-2.5 text-[15px] font-semibold text-ink"
                >
                  <BrandIcon provider={provider} size={18} />
                  {providerName(provider)}
                  <span className="text-[13px] font-normal text-ink-subtle">
                    {group.length} {group.length === 1 ? "account" : "accounts"}
                  </span>
                  {issues.map((issue) => (
                    <IssuePill
                      key={issue.kind === "failing" ? issue.problem : issue.kind}
                      issue={issue}
                      provider={provider}
                      name={accountName}
                    />
                  ))}
                </h2>
                {report?.reads_limits !== false && (
                  <Link to="/" search={{ provider }} className="link-more no-underline">
                    Limits
                  </Link>
                )}
              </div>
              <ul className="divide-y divide-line border-t border-line">
                {group.map((credential) => rowFor(credential, provider))}
              </ul>
              {report && report.models.length > 0 && (
                <ProviderModels
                  provider={report}
                  name={accountName}
                  now={now}
                  open={modelsOpen}
                  onToggle={() => {
                    const next = new Set(openModels);
                    if (modelsOpen) next.delete(provider);
                    else next.add(provider);
                    setOpenModels(next);
                  }}
                />
              )}
            </section>
          );
        })}
        <AddAccount
          key={signIn?.renewing?.auth_index ?? "new"}
          open={signIn !== null}
          {...(signIn?.renewing
            ? {
                renewing: {
                  provider: signIn.renewing.provider ?? "",
                  label: maskLabel(labelOf(signIn.renewing), showEmails),
                },
              }
            : {})}
          // A sign-in can save the same account under a new file name, so it is
          // the account that is compared, not the file.
          others={
            signIn?.renewing
              ? files
                  .filter(
                    (file) =>
                      !signIn.before.includes(file.name) &&
                      labelOf(file).toLowerCase() !==
                        labelOf(signIn.renewing as Credential).toLowerCase(),
                  )
                  .map((file) => maskLabel(labelOf(file), showEmails))
              : []
          }
          onClose={() => setSignIn(null)}
          onAdded={reload}
        />
        {managed && (
          <ManageAccount
            credential={managed}
            label={maskLabel(labelOf(managed), showEmails)}
            reading={readings.get(managed.auth_index)}
            suggested={suggestedSize(managed.auth_index, [...readings.values()], (label) =>
              maskLabel(label, showEmails),
            )}
            working={
              setSize.isPending
                ? "size"
                : setEnd.isPending
                  ? "end"
                  : setCost.isPending
                    ? "price"
                    : setDisabled.isPending
                      ? "pause"
                      : clearCooldown.isPending
                        ? "retry"
                        : remove.isPending
                          ? "remove"
                          : null
            }
            {...(setSize.isPending ? { sizing: setSize.variables.size } : {})}
            error={
              (
                setDisabled.error ??
                clearCooldown.error ??
                setSize.error ??
                setEnd.error ??
                setCost.error ??
                remove.error
              )?.message
            }
            onClose={() => {
              setManaging(null);
              setPricing(false);
            }}
            pricing={pricing}
            onPrice={(cost) => setCost.mutate({ authIndex: managed.auth_index, cost })}
            onPause={(disabled) => setDisabled.mutate({ name: managed.name, disabled })}
            onRetry={() => clearCooldown.mutate(managed.auth_index)}
            onSize={(size) => setSize.mutate({ authIndex: managed.auth_index, size })}
            onEnd={(endsAt) => setEnd.mutate({ authIndex: managed.auth_index, endsAt })}
            onSignIn={() => {
              setManaging(null);
              setSignIn({ before: files.map((file) => file.name), renewing: managed });
            }}
            onRemove={() => remove.mutate(managed.name)}
          />
        )}
        <StatusBar />
      </div>
    </Shell>
  );
}

/** One thing wrong with a provider, in its card's header. A failure links to where failures are listed. */
function IssuePill({
  issue,
  provider,
  name,
}: {
  issue: ProviderIssue;
  provider: string;
  name: (authIndex: string) => string;
}) {
  if (issue.kind === "limits") {
    return (
      <Pill
        tone="neutral"
        icon={<CircleAlert aria-hidden size={11} className="text-warning" />}
        tip={`The hub cannot read ${providerName(provider)} limits`}
      >
        Limits unreadable
      </Pill>
    );
  }
  if (issue.kind === "models") {
    return (
      <Pill
        tone="neutral"
        icon={<RefreshCwOff aria-hidden size={11} className="text-warning" />}
        tip={`No list from ${listOf(issue.accounts.map(name))}`}
      >
        Model list failing
      </Pill>
    );
  }
  const kind = problemKind(issue.problem);
  return (
    <Link
      to="/activity"
      search={{ show: "failures", since: 1 }}
      className="no-underline outline-none focus-visible:ring-2 focus-visible:ring-line-strong"
    >
      <Pill
        tone="neutral"
        icon={
          <kind.Icon
            aria-hidden
            size={11}
            className={kind.tone === "critical" ? "text-critical" : "text-warning"}
          />
        }
        tip="Not recovered in the last hour"
      >
        {issue.count} {kind.plural}
      </Pill>
    </Link>
  );
}

const shortDay = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" });

/** On an account's row: the day it ends, or the day a free period turns into a paid renewal. */
function EndNote({ reading, lead }: { reading: QuotaAccount | undefined; lead: boolean }) {
  const ends = parseTime(reading?.ends_at);
  const free = parseTime(reading?.subscription?.free_until);
  if (ends === null && free === null) return null;
  return (
    <>
      {lead && <span aria-hidden>·</span>}
      {ends !== null ? (
        <Tip text="What is left is lost then, so it is used first" className="text-warning">
          Ends {shortDay.format(ends)}
        </Tip>
      ) : (
        <Tip text="Renews at full price then">Free until {shortDay.format(free ?? 0)}</Tip>
      )}
    </>
  );
}

const PLAN_SIZES = [1, 5, 10, 20];

/**
 * The plan size an account's measured tokens per percent point to, with the
 * best-measured other account of its provider as the yardstick. It is rough:
 * what the accounts were used for differs, and use outside the hub counts
 * against an account. So it is one of the sizes plans come in, and it is
 * given only when it is well away from the size that is set.
 */
function suggestedSize(
  authIndex: string,
  accounts: QuotaAccount[],
  name: (label: string) => string,
): { size: number; against: string } | null {
  const self = accounts.find((account) => account.auth_index === authIndex);
  if (!self?.measured) return null;
  const yardstick = accounts
    .filter(
      (account) =>
        account.provider === self.provider &&
        account.auth_index !== authIndex &&
        account.measured &&
        account.size_set,
    )
    .toSorted((a, b) => (b.measured?.percent ?? 0) - (a.measured?.percent ?? 0))[0];
  if (!yardstick?.measured) return null;
  const raw =
    (self.measured.tokens_per_percent / yardstick.measured.tokens_per_percent) *
    (yardstick.size ?? 1);
  const size = PLAN_SIZES.toSorted(
    (a, b) => Math.abs(Math.log(a / raw)) - Math.abs(Math.log(b / raw)),
  )[0];
  const set = self.size ?? 1;
  if (size === undefined || Math.max(size / set, set / size) < 1.5) return null;
  return { size, against: name(yardstick.label) };
}

type ManageAccountProps = {
  /** The plan size the measurements point to, when it disagrees with the one set. */
  suggested: { size: number; against: string } | null;
  credential: Credential;
  label: string;
  reading: QuotaAccount | undefined;
  /** The change being saved, if one is. Nothing else can be started until it is in. */
  working: "size" | "end" | "price" | "pause" | "retry" | "remove" | null;
  /** The dialog was opened to set the price. */
  pricing: boolean;
  /** Sets what the account costs a month in US dollars; null clears it. */
  onPrice: (cost: number | null) => void;
  /** The plan size being saved, shown as chosen before the hub confirms it. */
  sizing?: number;
  error: string | undefined;
  onClose: () => void;
  onPause: (disabled: boolean) => void;
  onRetry: () => void;
  onSize: (size: number) => void;
  /** Sets the day the account stops for good, as an ISO time; null clears it. */
  onEnd: (endsAt: string | null) => void;
  onSignIn: () => void;
  onRemove: () => void;
};

/** One line of the account dialog: an icon, a word or two, and the control. The detail is in the tip. */
function ManageRow({
  Icon,
  title,
  note,
  tip,
  tone,
  children,
}: {
  Icon: LucideIcon;
  title: string;
  note?: string;
  tip: ReactNode;
  /** Colours the icon: a state that is fine, one worth a look, or a dangerous step. */
  tone?: "good" | "warning" | "critical";
  children: ReactNode;
}) {
  const tile = {
    good: "bg-good/15 text-good",
    warning: "bg-warning/15 text-warning",
    critical: "bg-critical/15 text-critical",
  };
  return (
    <div className="flex h-[60px] items-center justify-between gap-4">
      <Tip text={tip} className="min-w-0 items-center gap-3 rounded-lg">
        <span
          className={`flex size-8 shrink-0 items-center justify-center rounded-lg ${
            tone ? tile[tone] : "bg-fill text-ink-muted"
          }`}
        >
          <Icon aria-hidden size={15} />
        </span>
        {/* Not the "block" class: the dashboard's stylesheet gives that one a top margin. */}
        <span className="flex min-w-0 flex-col">
          <span className="text-[13px] font-medium text-ink">{title}</span>
          {note && (
            <span
              className={`truncate text-xs ${tone === "warning" ? "text-warning" : "text-ink-subtle"}`}
            >
              {note}
            </span>
          )}
        </span>
      </Tip>
      <span className="flex shrink-0 items-center justify-end gap-2">{children}</span>
    </div>
  );
}

/** A monthly price in dollars. It is saved on Enter or on leaving the field; zero is a free account. */
function PriceInput({
  value,
  disabled,
  focus,
  onSave,
  onClear,
}: {
  value: number | undefined;
  disabled: boolean;
  focus: boolean;
  onSave: (cost: number) => void;
  onClear: () => void;
}) {
  const held = value === undefined ? "" : String(value);
  const [text, setText] = useState(held);
  // The field follows the saved price whenever that changes.
  const [seen, setSeen] = useState(held);
  if (seen !== held) {
    setSeen(held);
    setText(held);
  }
  const field = useRef<HTMLInputElement>(null);
  // The dialog takes focus as it opens, so the field asks for it just after.
  useEffect(() => {
    if (!focus) return;
    const timer = setTimeout(() => field.current?.focus(), 80);
    return () => clearTimeout(timer);
  }, [focus]);
  const save = () => {
    const typed = text.trim().replace(/^\$/, "");
    const cost = Number(typed);
    if (typed === "" || !Number.isFinite(cost) || cost < 0 || cost > 100_000) {
      setText(held);
      return;
    }
    const rounded = Math.round(cost * 100) / 100;
    if (rounded !== value) onSave(rounded);
    else setText(held);
  };
  return (
    <span className="flex h-9 w-[150px] items-center gap-1.5 rounded-lg border border-line bg-panel px-2.5 text-[13px] focus-within:border-line-strong focus-within:ring-2 focus-within:ring-line-strong">
      <span aria-hidden className="text-ink-subtle">
        $
      </span>
      <input
        ref={field}
        inputMode="decimal"
        aria-label="Monthly price in dollars"
        placeholder="–"
        className="w-0 min-w-0 flex-1 bg-transparent tabular-nums text-ink outline-none placeholder:text-ink-subtle disabled:opacity-60"
        disabled={disabled}
        value={text}
        onChange={(event) => setText(event.target.value)}
        onBlur={save}
        onKeyDown={(event) => {
          if (event.key === "Enter") event.currentTarget.blur();
        }}
      />
      {value !== undefined && (
        <button
          type="button"
          aria-label="Clear the price"
          className="-mr-0.5 flex size-5 shrink-0 items-center justify-center rounded text-ink-subtle outline-none hover:text-ink focus-visible:ring-2 focus-visible:ring-line-strong disabled:opacity-60"
          disabled={disabled}
          onClick={onClear}
        >
          <X aria-hidden size={13} />
        </button>
      )}
      <span aria-hidden className="shrink-0 text-ink-subtle">
        / mo
      </span>
    </span>
  );
}

/** Everything you can do to one account: size it, pause it, sign it in again, remove it. */
function ManageAccount({
  credential,
  label,
  reading,
  working,
  sizing,
  error,
  onClose,
  onPause,
  onRetry,
  onSize,
  onEnd,
  pricing,
  onPrice,
  onSignIn,
  onRemove,
  suggested,
}: ManageAccountProps) {
  const [removing, setRemoving] = useState(false);
  const now = useNow();
  const busy = working !== null;
  const resting = (credential.cooldowns ?? []).length > 0 || credential.quota_blocked === true;
  const size = sizing ?? reading?.size ?? 1;
  const sizes = PLAN_SIZES.includes(size)
    ? PLAN_SIZES
    : [...PLAN_SIZES, size].toSorted((a, b) => a - b);
  const measured = reading?.measured;
  const onlyHere = reading?.exclusive_models ?? [];
  const sizeNote = suggested
    ? `Looks like ${suggested.size}×`
    : reading && !reading.size_set
      ? "Not set"
      : measured
        ? `≈ ${compact(measured.tokens_per_percent)} tokens per 1%`
        : undefined;
  // When it stops for good, and where that is known from when the owner did not say.
  const ends = parseTime(reading?.ends_at);
  const renews = parseTime(reading?.subscription?.renews_at);
  const free = parseTime(reading?.subscription?.free_until);
  const day = (ms: number) => shortDay.format(ms);
  const endNote =
    ends !== null
      ? `${day(ends)}${reading?.ends_set ? "" : `, per ${providerName(credential.provider ?? "")}`}`
      : renews !== null
        ? `Renews ${day(renews)}${free !== null ? ", free until then" : ""}`
        : undefined;
  const wide = "min-w-[96px] justify-center";
  return (
    <Modal
      open
      onClose={onClose}
      title={label}
      description={providerName(credential.provider ?? "unknown")}
    >
      <div className="-mb-2 divide-y divide-line border-t border-line">
        <ManageRow
          Icon={Scale}
          title="Plan size"
          {...(suggested ? { tone: "warning" as const } : {})}
          {...(sizeNote ? { note: sizeNote } : {})}
          tip={
            <TipRows
              rows={[
                { label: "Counts", value: `${size}× in the pool` },
                ...(suggested
                  ? [
                      {
                        label: "Per 1%",
                        value: `${compact(measured?.tokens_per_percent ?? 0)} tokens`,
                      },
                      { label: "Against", value: suggested.against },
                    ]
                  : measured
                    ? [{ label: "Measured over", value: `${measured.percent}% of use` }]
                    : []),
              ]}
            />
          }
        >
          {reading ? (
            <>
              {working === "size" && <Spinner className="text-ink-subtle" />}
              <Segmented
                label="Plan size"
                value={String(size)}
                onChange={(value) => !busy && Number(value) !== size && onSize(Number(value))}
                options={sizes.map((option) => ({ id: String(option), label: `${option}×` }))}
              />
            </>
          ) : (
            <span className="text-xs text-ink-subtle">Not read yet</span>
          )}
        </ManageRow>
        {reading && (
          <ManageRow
            Icon={CalendarX2}
            title="Ends"
            {...(ends !== null ? { tone: "warning" as const } : {})}
            {...(endNote ? { note: endNote } : {})}
            tip="What is left is lost then, so it is used first"
          >
            {working === "end" && <Spinner className="text-ink-subtle" />}
            {reading.ends_set && (
              <SmallButton
                disabled={busy}
                aria-label="Clear the end date"
                onClick={() => onEnd(null)}
              >
                Clear
              </SmallButton>
            )}
            <input
              type="date"
              aria-label="The day this account ends"
              className="h-9 w-[150px] rounded-lg border border-line bg-panel px-2.5 text-[13px] tabular-nums text-ink outline-none [color-scheme:light_dark] focus-visible:border-line-strong focus-visible:ring-2 focus-visible:ring-line-strong disabled:opacity-60"
              disabled={busy}
              min={dayOf(now)}
              value={reading.ends_set && ends !== null ? dayOf(ends) : ""}
              onChange={(event) => {
                const day = endOfDay(event.target.value);
                if (day) onEnd(day);
                else if (reading.ends_set) onEnd(null);
              }}
            />
          </ManageRow>
        )}
        {reading && (
          <ManageRow
            Icon={Wallet}
            title="Price"
            {...(reading.monthly_cost === 0 ? { note: "Free" } : {})}
            tip="What you pay a month"
          >
            {working === "price" && <Spinner className="text-ink-subtle" />}
            <PriceInput
              value={reading.monthly_cost}
              disabled={busy}
              focus={pricing}
              onSave={onPrice}
              onClear={() => onPrice(null)}
            />
          </ManageRow>
        )}
        {onlyHere.length > 0 && (
          <ManageRow
            Icon={KeyRound}
            title="Only on this account"
            note={listOf(onlyHere.map(modelName))}
            tip={
              <span className="flex flex-col">
                <span>All requests for these come here</span>
                <span>Holds quota while one is live</span>
              </span>
            }
          >
            <span className="text-xs tabular-nums text-ink-subtle">
              {onlyHere.length === 1 ? "1 model" : `${onlyHere.length} models`}
            </span>
          </ManageRow>
        )}
        <ManageRow
          Icon={credential.disabled ? Pause : Check}
          title={credential.disabled ? "Paused" : "Active"}
          {...(credential.disabled ? {} : { tone: "good" as const })}
          tip={
            credential.disabled
              ? "Takes nothing new until resumed"
              : "Pause stops new ones and moves running ones"
          }
        >
          <SmallButton
            className={wide}
            disabled={busy}
            aria-busy={working === "pause"}
            onClick={() => onPause(!credential.disabled)}
          >
            <ButtonLabel busy={working === "pause"}>
              {credential.disabled ? "Resume" : "Pause"}
            </ButtonLabel>
          </SmallButton>
        </ManageRow>
        {resting && (
          <ManageRow
            Icon={Moon}
            title="Resting"
            tip={`${credential.status_message || "Waiting out a provider limit."} Retry skips the wait.`}
          >
            <SmallButton
              className={wide}
              disabled={busy}
              aria-busy={working === "retry"}
              onClick={onRetry}
            >
              <ButtonLabel busy={working === "retry"}>Retry</ButtonLabel>
            </SmallButton>
          </ManageRow>
        )}
        <ManageRow Icon={LogIn} title="Access" tip="Sign in again if the provider dropped access">
          <SmallButton className={wide} disabled={busy} onClick={onSignIn}>
            Sign in
          </SmallButton>
        </ManageRow>
        <ManageRow
          Icon={Trash2}
          title={removing ? "Remove it?" : "Account"}
          {...(removing ? { tone: "critical" as const } : {})}
          {...(removing ? { note: "Sign in to add it back" } : {})}
          tip={
            <span className="flex flex-col">
              <span>Deletes its sign-in</span>
              <span>Its conversations move and resend uncached</span>
            </span>
          }
        >
          {removing ? (
            // Keep sits where "Remove…" was, so a double click does not remove.
            <>
              <SmallButton
                className={`${wide} border-transparent! bg-critical! text-white!`}
                disabled={busy}
                aria-busy={working === "remove"}
                onClick={onRemove}
              >
                <ButtonLabel busy={working === "remove"}>Remove</ButtonLabel>
              </SmallButton>
              <SmallButton className={wide} disabled={busy} onClick={() => setRemoving(false)}>
                Keep
              </SmallButton>
            </>
          ) : (
            <SmallButton
              className={`${wide} text-critical!`}
              disabled={busy}
              onClick={() => setRemoving(true)}
            >
              Remove…
            </SmallButton>
          )}
        </ManageRow>
      </div>
      {error && (
        <p role="alert" className="mt-3 text-[13px] text-critical">
          {error}
        </p>
      )}
    </Modal>
  );
}

/** An account's tightest limit in one line: how much is left, which limit, and when it refills. */
function Tightest({
  windows,
  note,
  provider,
  now,
}: {
  windows: QuotaWindow[];
  /** What to say when there are no limits to show. */
  note: string;
  provider: string;
  now: number;
}) {
  const found = tightestWindow(windows, now);
  if (!found) {
    return <p className="w-[300px] max-w-full truncate text-xs text-ink-subtle">{note}</p>;
  }
  const { window, left } = found;
  const reset = parseTime(window.resets_at);
  const empty = left <= 0;
  const tight = !empty && left <= (window.reserve_percent ?? 0);
  const tone = empty ? "text-critical" : tight ? "text-warning" : "";
  return (
    <Tip text="First limit to run out" className="w-[300px] max-w-full flex-col gap-1.5">
      <span className="flex items-baseline gap-2 text-xs">
        <span className={`text-[13px] font-medium tabular-nums ${tone || "text-ink"}`}>
          {empty ? "Used up" : `${percent(left, 0)} left`}
        </span>
        <span className="truncate text-ink-subtle">
          {limitName(window, provider)}
          {reset !== null && reset > now && left < 100 && ` · ${shortWhen(reset, now)}`}
        </span>
      </span>
      <span
        role="meter"
        aria-label={`${limitName(window, provider)} limit, percent left`}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(left)}
        className={`relative h-1.5 w-full rounded-full ${tone}`}
        style={tone ? undefined : { color: providerColor(provider) }}
      >
        <span aria-hidden className="absolute inset-0 rounded-full bg-current opacity-15" />
        <span
          aria-hidden
          className="absolute inset-y-0 left-0 rounded-full bg-current"
          style={{ width: `${left}%` }}
        />
      </span>
    </Tip>
  );
}

function State({
  credential,
  resting,
  reading,
}: {
  credential: Credential;
  resting: boolean;
  reading: QuotaAccount | undefined;
}) {
  if (credential.disabled) {
    return (
      <Pill
        tone="neutral"
        icon={<Pause aria-hidden size={11} />}
        tip="No new conversations until resumed"
      >
        Paused
      </Pill>
    );
  }
  if (credential.requires_sign_in) {
    return (
      <Pill tone="bad" icon={<LogIn aria-hidden size={11} />} tip="Provider wants a new sign-in">
        Sign in
      </Pill>
    );
  }
  if (reading?.action?.kind === "verify_account") {
    return (
      <Pill
        tone="warning"
        icon={<ShieldAlert aria-hidden size={12} />}
        tip={reading.action.message}
      >
        Verify
      </Pill>
    );
  }
  if (resting) {
    return (
      <Pill
        tone="warning"
        icon={<Moon aria-hidden size={11} />}
        tip={credential.status_message || "Waiting out a provider limit"}
      >
        Resting
      </Pill>
    );
  }
  if (credential.unavailable || credential.status === "error") {
    return (
      <Pill
        tone="bad"
        icon={<CircleAlert aria-hidden size={11} />}
        tip={credential.status_message || "Hub cannot use it right now"}
      >
        Down
      </Pill>
    );
  }
  return (
    <Pill tone="good" icon={<Check aria-hidden size={11} />}>
      Active
    </Pill>
  );
}

/** Signs a new account in: pick the provider, approve access on its page, paste back the address it lands on. */
function AddAccount({
  open,
  renewing,
  others,
  onClose,
  onAdded,
}: {
  open: boolean;
  /** The account being signed in again, when it is not a new one. */
  renewing?: { provider: string; label: string };
  /** Accounts other than that one that appeared since the sign-in began. */
  others: string[];
  onClose: () => void;
  /** Reads the accounts again; done when the new list is in. */
  onAdded: () => Promise<unknown>;
}) {
  // The result is told once the new list of accounts is in, so it does not change after being read.
  const [listed, setListed] = useState(false);
  const [provider, setProvider] = useState<string | null>(renewing?.provider ?? null);
  // Asking again gets a fresh sign-in page.
  const [attempt, setAttempt] = useState(0);
  const [redirect, setRedirect] = useState("");
  const start = useQuery({
    queryKey: ["sign-in-start", provider, attempt],
    queryFn: () => api.startSignIn(provider ?? ""),
    enabled: open && provider !== null,
    staleTime: Infinity,
    gcTime: 0,
    retry: false,
  });
  const finish = useMutation({
    mutationFn: ({ provider, url }: { provider: string; url: string }) =>
      api.finishSignIn(provider, url),
  });
  const state = start.data?.state;
  const status = useQuery({
    queryKey: ["sign-in-status", state],
    queryFn: () => api.signInStatus(state ?? ""),
    enabled: open && Boolean(state),
    // Once the address is handed over the answer is seconds away, so it is asked for more often.
    refetchInterval: (query) =>
      query.state.data?.status === "wait" ? (finish.isSuccess ? 700 : 2000) : false,
  });
  const signedIn =
    Boolean(state) &&
    status.data?.status === "ok" &&
    (finish.isSuccess || status.dataUpdatedAt > start.dataUpdatedAt);
  // The hub takes the address at once and then trades it for access with the
  // provider, which takes a few seconds more. All of that is "finishing".
  const finishing =
    finish.isPending || signedIn || (finish.isSuccess && status.data?.status !== "error");

  useEffect(() => {
    if (signedIn) void onAdded().finally(() => setListed(true));
  }, [signedIn, onAdded]);

  const reset = () => {
    setProvider(null);
    setRedirect("");
    setAttempt((value) => value + 1);
    setListed(false);
    finish.reset();
  };
  const close = () => {
    reset();
    onClose();
  };
  const choose = (name: string) => setProvider(name);
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (provider && redirect.trim() && !finishing)
      finish.mutate({ provider, url: redirect.trim() });
  };

  const failure =
    start.error?.message ??
    finish.error?.message ??
    (status.data?.status === "error" ? status.data.error : undefined);

  if (signedIn && listed) {
    // Signing in again as someone else adds an account and leaves the old one as it was.
    const other = renewing ? others.join(", ") : "";
    return (
      <Modal
        open={open}
        onClose={close}
        title={other ? "A different account signed in" : renewing ? "Signed in" : "Account added"}
        description={
          other
            ? `${other} was added instead. Retry in a browser signed in to ${renewing?.label}.`
            : renewing
              ? `${renewing.label} has fresh access.`
              : "In use from the next request"
        }
      >
        <div className="flex justify-end gap-2">
          {!renewing && (
            <button type="button" className="btn press" onClick={reset}>
              Add another
            </button>
          )}
          <button type="button" className="btn btn-primary press" onClick={close}>
            Done
          </button>
        </div>
      </Modal>
    );
  }

  if (!provider) {
    return (
      <Modal open={open} onClose={close} title="Add an account">
        <div className="grid grid-cols-3 gap-2.5">
          {SIGN_IN_PROVIDERS.map((name) => (
            <button
              key={name}
              type="button"
              onClick={() => choose(name)}
              className="press flex flex-col items-center gap-2.5 rounded-xl border border-line bg-fill px-3 py-5 text-[13px] font-medium text-ink outline-none transition-colors hover:border-line-strong hover:bg-fill-strong focus-visible:ring-2 focus-visible:ring-line-strong"
            >
              <BrandIcon provider={name} size={26} />
              {providerName(name)}
            </button>
          ))}
        </div>
      </Modal>
    );
  }

  return (
    <Modal
      open={open}
      onClose={close}
      title={renewing ? `Sign in as ${renewing.label}` : `Sign in to ${providerName(provider)}`}
      {...(renewing ? { description: "Use a browser signed in to this account." } : {})}
    >
      <form onSubmit={submit} className="flex flex-col gap-4">
        <div className="flex items-center gap-3 rounded-xl bg-fill p-3">
          <span
            aria-hidden
            className="flex size-6 shrink-0 items-center justify-center rounded-full bg-fill-strong text-xs font-medium tabular-nums text-ink-muted"
          >
            1
          </span>
          <span className="min-w-0 flex-1 text-[13px] text-ink-muted">
            Approve access on {providerName(provider)}'s page.
          </span>
          {start.data?.url ? (
            <a
              href={start.data.url}
              target="_blank"
              rel="noreferrer"
              className="btn btn-primary press inline-flex items-center gap-1.5 no-underline"
            >
              Open
              <ExternalLink aria-hidden size={13} />
            </a>
          ) : (
            <span className="inline-flex items-center gap-1.5 text-[13px] text-ink-subtle">
              {!start.isError && <Spinner />}
              {start.isError ? "Failed" : "Preparing…"}
            </span>
          )}
        </div>
        <div className="rounded-xl bg-fill p-3">
          <label htmlFor="sign-in-redirect" className="flex items-center gap-3">
            <span
              aria-hidden
              className="flex size-6 shrink-0 items-center justify-center rounded-full bg-fill-strong text-xs font-medium tabular-nums text-ink-muted"
            >
              2
            </span>
            <span className="text-[13px] text-ink-muted">
              Paste the address you land on, even an error page
            </span>
          </label>
          <input
            id="sign-in-redirect"
            value={redirect}
            readOnly={finishing}
            onChange={(event) => setRedirect(event.target.value)}
            placeholder="http://localhost:…/callback?code=…"
            autoComplete="off"
            spellCheck={false}
            className="mt-3 h-9 w-full rounded-lg border border-line bg-panel px-3 font-mono text-xs text-ink outline-none placeholder:text-ink-subtle focus-visible:border-line-strong focus-visible:ring-2 focus-visible:ring-line-strong"
          />
        </div>
        {failure && (
          <p role="alert" className="text-[13px] text-critical">
            {failure}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <button type="button" className="btn press" onClick={renewing ? close : reset}>
            {renewing ? "Cancel" : "Back"}
          </button>
          <button
            type="submit"
            className="btn btn-primary press"
            disabled={!redirect.trim() || finishing || !start.data?.url}
            aria-busy={finishing}
          >
            <ButtonLabel busy={finishing}>{finishing ? "Finishing…" : "Finish"}</ButtonLabel>
          </button>
        </div>
      </form>
    </Modal>
  );
}
