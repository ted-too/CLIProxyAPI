import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { useCallback, useEffect, useId, useState, type CSSProperties, type FormEvent } from "react";

import { Shell } from "@/components/shell";
import { BrandAvatar, BrandIcon, Empty, Pill, SmallButton } from "@/components/ui";
import { api } from "@/lib/api";
import { maskLabel, parseTime, providerName, relative } from "@/lib/format";
import { credentialsQuery, quotaQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import type { Credential, QuotaAccount } from "@/lib/types";
import { useNow } from "@/lib/use-now";

export const Route = createFileRoute("/accounts")({ component: AccountsPage });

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
  const reload = useCallback(
    () => client.invalidateQueries({ queryKey: credentialsQuery.queryKey }),
    [client],
  );

  const setDisabled = useMutation({
    mutationFn: ({ name, disabled }: { name: string; disabled: boolean }) =>
      api.setCredentialDisabled(name, disabled),
    onSettled: () => {
      setPausing(null);
      void reload();
    },
  });
  const clearCooldown = useMutation({ mutationFn: api.clearCooldown, onSettled: reload });

  const files = (credentials.data?.files ?? []).toSorted(
    (a, b) =>
      (a.provider ?? "").localeCompare(b.provider ?? "") || labelOf(a).localeCompare(labelOf(b)),
  );
  const readings = new Map(
    (quota.data?.accounts ?? []).map((account) => [account.auth_index, account]),
  );

  return (
    <Shell title="Accounts">
      <div className="page-content">
        <header className="page-head enter" style={{ "--i": 1 } as CSSProperties}>
          <div className="page-head-text">
            <h1 className="page-title">Accounts</h1>
            <p className="page-sub">
              {credentials.data
                ? `${files.length} signed in to the hub. Request counts are since it last started.`
                : "Signed in to the hub"}
            </p>
          </div>
        </header>

        {credentials.isError && !credentials.data && (
          <Empty title="The hub could not be reached">{credentials.error.message}</Empty>
        )}
        {(setDisabled.isError || clearCooldown.isError) && (
          <p role="alert" className="mb-3 text-[13px] text-critical">
            {(setDisabled.error ?? clearCooldown.error)?.message}
          </p>
        )}

        {credentials.data && (
          <section
            className="block enter"
            style={{ "--i": 2 } as CSSProperties}
            aria-label="Accounts"
          >
            {files.length === 0 ? (
              <Empty title="No accounts yet">
                Add one below to start routing requests through the hub.
              </Empty>
            ) : (
              <ul className="pr-list">
                {files.map((credential) => {
                  const created = parseTime(credential.created_at);
                  const reading = readings.get(credential.auth_index);
                  const resting =
                    (credential.cooldowns ?? []).length > 0 || credential.quota_blocked === true;
                  const requests = (credential.success ?? 0) + (credential.failed ?? 0);
                  return (
                    <li key={credential.id} className="pr-row">
                      <BrandAvatar provider={credential.provider ?? ""} />
                      <div className="pr-text">
                        <p className="pr-title">{maskLabel(labelOf(credential), showEmails)}</p>
                        <p className="pr-sub">
                          {providerName(credential.provider ?? "unknown")}
                          {created !== null && ` · added ${relative(created, now)}`}
                          {` · ${requests.toLocaleString()} requests`}
                          {(credential.failed ?? 0) > 0 && `, ${credential.failed} failed`}
                        </p>
                      </div>
                      <State credential={credential} resting={resting} reading={reading} />
                      {reading?.action?.url && (
                        <SmallButton href={reading.action.url}>Verify account</SmallButton>
                      )}
                      {resting && (
                        <SmallButton
                          disabled={clearCooldown.isPending}
                          onClick={() => clearCooldown.mutate(credential.auth_index)}
                        >
                          Use again now
                        </SmallButton>
                      )}
                      {credential.disabled ? (
                        <SmallButton
                          disabled={setDisabled.isPending}
                          onClick={() =>
                            setDisabled.mutate({ name: credential.name, disabled: false })
                          }
                        >
                          Resume
                        </SmallButton>
                      ) : pausing === credential.id ? (
                        <>
                          <SmallButton
                            aria-label={`Confirm pausing ${maskLabel(labelOf(credential), showEmails)}`}
                            disabled={setDisabled.isPending}
                            onClick={() =>
                              setDisabled.mutate({ name: credential.name, disabled: true })
                            }
                          >
                            Confirm pause
                          </SmallButton>
                          <SmallButton onClick={() => setPausing(null)}>Cancel</SmallButton>
                        </>
                      ) : (
                        <SmallButton onClick={() => setPausing(credential.id)}>Pause</SmallButton>
                      )}
                    </li>
                  );
                })}
              </ul>
            )}
            {pausing !== null && (
              <p className="px-2.5 pt-2 text-xs text-ink-subtle">
                A paused account takes no new requests until you resume it. Conversations running on
                it move to another account.
              </p>
            )}
          </section>
        )}

        <AddAccount headingId={`${id}-add`} onAdded={reload} />
      </div>
    </Shell>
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
  if (credential.disabled) return <Pill tone="neutral">Paused</Pill>;
  if (credential.requires_sign_in) return <Pill tone="bad">Needs sign-in</Pill>;
  if (reading?.action?.kind === "verify_account") {
    return (
      <Pill tone="warning" title={reading.action.message}>
        Needs verification
      </Pill>
    );
  }
  if (resting) {
    return (
      <Pill
        tone="warning"
        title={credential.status_message || "Resting after the provider reported a limit."}
      >
        Resting
      </Pill>
    );
  }
  if (credential.unavailable || credential.status === "error") {
    return (
      <Pill tone="bad" title={credential.status_message}>
        Unavailable
      </Pill>
    );
  }
  return <Pill tone="good">Active</Pill>;
}

/** Signs a new account in: open the provider's page, then paste back the address it lands on. */
function AddAccount({ headingId, onAdded }: { headingId: string; onAdded: () => void }) {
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
    enabled: Boolean(state),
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

  return (
    <section
      className="card settings-card enter"
      style={{ "--i": 3 } as CSSProperties}
      aria-labelledby={headingId}
    >
      <header className="card-head">
        <h2 id={headingId} className="card-title">
          Add an account
        </h2>
        {provider && (
          <button type="button" className="btn press" onClick={reset}>
            {signedIn ? "Add another" : "Start over"}
          </button>
        )}
      </header>
      {signedIn ? (
        <p className="text-[13px] leading-5 text-ink-muted">
          Account added. It joins the rotation on the next request.
        </p>
      ) : !provider ? (
        <div className="flex flex-wrap gap-2">
          {SIGN_IN_PROVIDERS.map((name) => (
            <button key={name} type="button" className="btn press" onClick={() => choose(name)}>
              <span className="inline-flex items-center gap-2">
                <BrandIcon provider={name} size={15} />
                {providerName(name)}
              </span>
            </button>
          ))}
        </div>
      ) : (
        <form onSubmit={submit} className="settings-form">
          <ol className="list-decimal space-y-1.5 pl-5 text-[13px] leading-5 text-ink-muted">
            <li>
              {start.data?.url ? (
                <a
                  href={start.data.url}
                  target="_blank"
                  rel="noreferrer"
                  className="font-medium text-ink underline underline-offset-2"
                >
                  Open the {providerName(provider)} sign-in page
                </a>
              ) : (
                "Preparing the sign-in page…"
              )}{" "}
              and approve access.
            </li>
            <li>
              The browser then lands on a page that may not load. Copy its full address and paste it
              below.
            </li>
          </ol>
          <div className="fields mt-4">
            <label className="field">
              <span className="field-label">Address the browser landed on</span>
              <input
                value={redirect}
                onChange={(event) => setRedirect(event.target.value)}
                placeholder="http://localhost:…/callback?code=…"
                autoComplete="off"
                spellCheck={false}
              />
              {failure && (
                <span className="field-hint" data-error role="alert">
                  {failure}
                </span>
              )}
            </label>
          </div>
          <div className="mt-4">
            <button
              type="submit"
              className="btn btn-primary press"
              disabled={!redirect.trim() || finish.isPending || !start.data?.url}
            >
              {finish.isPending ? "Finishing…" : "Finish sign-in"}
            </button>
          </div>
        </form>
      )}
    </section>
  );
}
