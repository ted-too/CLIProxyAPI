import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, createFileRoute } from "@tanstack/react-router";
import {
  Check,
  CircleAlert,
  ExternalLink,
  LogIn,
  Moon,
  Pause,
  Plus,
  ShieldAlert,
} from "lucide-react";
import { useCallback, useEffect, useId, useState, type CSSProperties, type FormEvent } from "react";

import { LimitsTable, type LimitsRow } from "@/components/limits";
import { Modal } from "@/components/modal";
import { PageHeader } from "@/components/page-header";
import { Shell } from "@/components/shell";
import { BrandIcon, Empty, Pill, SmallButton, Tip } from "@/components/ui";
import { api } from "@/lib/api";
import { ago, maskLabel, parseTime, providerName } from "@/lib/format";
import { credentialsQuery, quotaQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import type { Credential, QuotaAccount } from "@/lib/types";
import { useNow } from "@/lib/use-now";

type Search = { focus?: string };

export const Route = createFileRoute("/accounts")({
  validateSearch: (search: Record<string, unknown>): Search =>
    typeof search["focus"] === "string" ? { focus: search["focus"] } : {},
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
  const [pausing, setPausing] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const { focus } = Route.useSearch();
  const reload = useCallback(
    () => client.invalidateQueries({ queryKey: credentialsQuery.queryKey }),
    [client],
  );

  // Arriving from a link to one account brings it into view.
  useEffect(() => {
    if (focus && credentials.data)
      document.querySelector(`#account-${CSS.escape(focus)}`)?.scrollIntoView({ block: "center" });
  }, [focus, credentials.data]);

  const setDisabled = useMutation({
    mutationFn: ({ name, disabled }: { name: string; disabled: boolean }) =>
      api.setCredentialDisabled(name, disabled),
    onSettled: () => {
      setPausing(null);
      void reload();
    },
  });
  const clearCooldown = useMutation({ mutationFn: api.clearCooldown, onSettled: reload });
  const setSize = useMutation({
    mutationFn: ({ authIndex, size }: { authIndex: string; size: number }) =>
      api.setSize(authIndex, size),
    onSettled: () => client.invalidateQueries({ queryKey: quotaQuery.queryKey }),
  });

  const files = credentials.data?.files ?? [];
  const readings = new Map(
    (quota.data?.accounts ?? []).map((account) => [account.auth_index, account]),
  );
  const providers = [...new Set(files.map((file) => file.provider ?? "unknown"))].toSorted();

  const rowFor = (credential: Credential): LimitsRow => {
    const created = parseTime(credential.created_at);
    const reading = readings.get(credential.auth_index);
    const resting = (credential.cooldowns ?? []).length > 0 || credential.quota_blocked === true;
    const requests = (credential.success ?? 0) + (credential.failed ?? 0);
    const label = maskLabel(labelOf(credential), showEmails);
    return {
      key: credential.id,
      id: `account-${credential.auth_index}`,
      highlighted: focus === credential.auth_index,
      windows: reading?.windows ?? [],
      note: reading?.action?.message ?? reading?.error ?? "No limits read yet.",
      lead: (
        <div className="min-w-0 pl-2">
          <div className="flex items-center gap-2">
            <span className="truncate text-sm font-medium text-ink">{label}</span>
            <State credential={credential} resting={resting} reading={reading} />
          </div>
          <p className="mt-1 truncate text-xs text-ink-subtle">
            {created !== null &&
              `added ${ago(created, now) === "now" ? "just now" : `${ago(created, now)} ago`} · `}
            {requests.toLocaleString()} req
            {(credential.failed ?? 0) > 0 && ` · ${credential.failed} failed`}
          </p>
        </div>
      ),
      trail: (
        <>
          <PlanSize
            value={reading?.size ?? 1}
            label={label}
            disabled={!reading || setSize.isPending}
            onChange={(size) => setSize.mutate({ authIndex: credential.auth_index, size })}
          />
          {reading?.action?.url && <SmallButton href={reading.action.url}>Open Google</SmallButton>}
          {resting && (
            <SmallButton
              title="Stops waiting out the limit the provider reported and tries this account again."
              disabled={clearCooldown.isPending}
              onClick={() => clearCooldown.mutate(credential.auth_index)}
            >
              Retry now
            </SmallButton>
          )}
          {credential.disabled ? (
            <SmallButton
              disabled={setDisabled.isPending}
              onClick={() => setDisabled.mutate({ name: credential.name, disabled: false })}
            >
              Resume
            </SmallButton>
          ) : pausing === credential.id ? (
            <>
              <SmallButton
                aria-label={`Confirm pausing ${label}`}
                disabled={setDisabled.isPending}
                onClick={() => setDisabled.mutate({ name: credential.name, disabled: true })}
              >
                Confirm
              </SmallButton>
              <SmallButton onClick={() => setPausing(null)}>Cancel</SmallButton>
            </>
          ) : (
            <SmallButton onClick={() => setPausing(credential.id)}>Pause</SmallButton>
          )}
        </>
      ),
    };
  };

  return (
    <Shell title="Accounts">
      <div className="page-content">
        <PageHeader
          title="Accounts"
          sub={
            credentials.data
              ? `${files.length} accounts · request counts since the hub last started`
              : "Accounts signed in to the hub"
          }
          actions={
            <button type="button" className="btn btn-primary press" onClick={() => setAdding(true)}>
              <span className="inline-flex items-center gap-1.5">
                <Plus aria-hidden size={14} />
                Add account
              </span>
            </button>
          }
        />

        {credentials.isError && !credentials.data && (
          <Empty title="The hub could not be reached">{credentials.error.message}</Empty>
        )}
        {(setDisabled.isError || clearCooldown.isError) && (
          <p role="alert" className="mb-3 text-[13px] text-critical">
            {(setDisabled.error ?? clearCooldown.error)?.message}
          </p>
        )}
        {credentials.data && files.length === 0 && (
          <Empty title="No accounts yet">
            Add one below to start routing requests through the hub.
          </Empty>
        )}

        {providers.map((provider, index) => {
          const group = files
            .filter((file) => (file.provider ?? "unknown") === provider)
            .toSorted((a, b) => labelOf(a).localeCompare(labelOf(b)));
          return (
            <section
              key={provider}
              className="card enter mb-4 p-6!"
              style={{ "--i": 2 + index } as CSSProperties}
              aria-labelledby={`${id}-${provider}`}
            >
              <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
                <h2
                  id={`${id}-${provider}`}
                  className="flex items-center gap-2.5 text-[15px] font-semibold text-ink"
                >
                  <BrandIcon provider={provider} size={18} />
                  {providerName(provider)}
                  <span className="text-[13px] font-normal text-ink-subtle">
                    {group.length} {group.length === 1 ? "account" : "accounts"}
                  </span>
                </h2>
                <Link to="/" search={{ provider }} className="link-more no-underline">
                  View quota
                </Link>
              </div>
              <LimitsTable
                provider={provider}
                rows={group.map(rowFor)}
                now={now}
                heading="Account"
              />
            </section>
          );
        })}
        {pausing !== null && (
          <p className="mb-4 text-xs text-ink-subtle">
            A paused account takes no new requests until you resume it. Conversations running on it
            move to another account.
          </p>
        )}
        <AddAccount open={adding} onClose={() => setAdding(false)} onAdded={reload} />
      </div>
    </Shell>
  );
}

const PLAN_SIZES = [1, 5, 10, 20];

/** How big this account's plan is, so accounts of different plans add up in one unit. */
function PlanSize({
  value,
  label,
  disabled,
  onChange,
}: {
  value: number;
  label: string;
  disabled: boolean;
  onChange: (size: number) => void;
}) {
  const sizes = PLAN_SIZES.includes(value)
    ? PLAN_SIZES
    : [...PLAN_SIZES, value].toSorted((a, b) => a - b);
  return (
    <Tip text="Plan size. A 5x plan counts five times a base plan in the pool.">
      <select
        aria-label={`Plan size of ${label}`}
        value={value}
        disabled={disabled}
        onChange={(event) => onChange(Number(event.target.value))}
        className="h-[35px] cursor-pointer rounded-[10px] border border-line bg-transparent px-2.5 text-[13.5px] font-medium tabular-nums text-ink outline-none hover:border-line-strong focus-visible:ring-2 focus-visible:ring-line-strong disabled:cursor-default disabled:opacity-50"
      >
        {sizes.map((size) => (
          <option key={size} value={size}>
            {size}×
          </option>
        ))}
      </select>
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
        tip="Takes no new conversations until you resume it."
      >
        Paused
      </Pill>
    );
  }
  if (credential.requires_sign_in) {
    return (
      <Pill
        tone="bad"
        icon={<LogIn aria-hidden size={11} />}
        tip="The provider wants this account signed in again."
      >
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
        tip={credential.status_message || "Resting after the provider reported a limit."}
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
        tip={credential.status_message || "The hub cannot use this account right now."}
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
  onClose,
  onAdded,
}: {
  open: boolean;
  onClose: () => void;
  onAdded: () => void;
}) {
  const [provider, setProvider] = useState<string | null>(null);
  const [redirect, setRedirect] = useState("");
  const start = useMutation({ mutationFn: api.startSignIn });
  const finish = useMutation({
    mutationFn: ({ provider, url }: { provider: string; url: string }) =>
      api.finishSignIn(provider, url),
  });
  const state = start.data?.state;
  const status = useQuery({
    queryKey: ["sign-in-status", state],
    queryFn: () => api.signInStatus(state ?? ""),
    enabled: open && Boolean(state),
    refetchInterval: (query) => (query.state.data?.status === "wait" ? 2000 : false),
  });
  const signedIn =
    Boolean(state) &&
    status.data?.status === "ok" &&
    (finish.isSuccess || status.dataUpdatedAt > start.submittedAt);

  useEffect(() => {
    if (signedIn) onAdded();
  }, [signedIn, onAdded]);

  const reset = () => {
    setProvider(null);
    setRedirect("");
    start.reset();
    finish.reset();
  };
  const close = () => {
    reset();
    onClose();
  };
  const choose = (name: string) => {
    setProvider(name);
    start.mutate(name);
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (provider && redirect.trim()) finish.mutate({ provider, url: redirect.trim() });
  };

  const failure =
    start.error?.message ??
    finish.error?.message ??
    (status.data?.status === "error" ? status.data.error : undefined);

  if (signedIn) {
    return (
      <Modal
        open={open}
        onClose={close}
        title="Account added"
        description="It joins the rotation on the next request."
      >
        <div className="flex justify-end gap-2">
          <button type="button" className="btn press" onClick={reset}>
            Add another
          </button>
          <button type="button" className="btn btn-primary press" onClick={close}>
            Done
          </button>
        </div>
      </Modal>
    );
  }

  if (!provider) {
    return (
      <Modal
        open={open}
        onClose={close}
        title="Add an account"
        description="Choose the provider to sign in to."
      >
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
      title={`Sign in to ${providerName(provider)}`}
      description="Two steps. The hub never sees your password."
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
            <span className="text-[13px] text-ink-subtle">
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
              Paste the address the browser lands on, even if the page fails to load.
            </span>
          </label>
          <input
            id="sign-in-redirect"
            value={redirect}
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
        <div className="flex justify-between gap-2">
          <button type="button" className="btn press" onClick={reset}>
            Back
          </button>
          <button
            type="submit"
            className="btn btn-primary press"
            disabled={!redirect.trim() || finish.isPending || !start.data?.url}
          >
            {finish.isPending ? "Finishing…" : "Finish"}
          </button>
        </div>
      </form>
    </Modal>
  );
}
