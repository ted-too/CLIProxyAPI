import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { Plus } from "lucide-react";
import { useCallback, useEffect, useState, type FormEvent } from "react";

import { ActionLabel, AppShell } from "@/components/app-shell";
import {
  DashboardButton,
  DashboardConfirmDialog,
  DashboardPopover,
  DashboardPopoverContent,
  DashboardPopoverTrigger,
} from "@/components/block/dashboard-shell";
import { Badge, Card, Empty, ProviderMark, Td, Th } from "@/components/ui";
import { api } from "@/lib/api";
import { maskLabel, parseTime, providerName, relative } from "@/lib/format";
import { credentialsQuery } from "@/lib/queries";
import { useSession } from "@/lib/session";
import type { Credential } from "@/lib/types";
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
  const client = useQueryClient();
  const credentials = useQuery(credentialsQuery);
  const [stopping, setStopping] = useState<Credential | null>(null);
  const reload = useCallback(
    () => client.invalidateQueries({ queryKey: credentialsQuery.queryKey }),
    [client],
  );

  const setDisabled = useMutation({
    mutationFn: ({ name, disabled }: { name: string; disabled: boolean }) =>
      api.setCredentialDisabled(name, disabled),
    onSettled: reload,
  });
  const clearCooldown = useMutation({ mutationFn: api.clearCooldown, onSettled: reload });

  const files = (credentials.data?.files ?? []).toSorted(
    (a, b) =>
      (a.provider ?? "").localeCompare(b.provider ?? "") || labelOf(a).localeCompare(labelOf(b)),
  );

  return (
    <AppShell
      title="Accounts"
      {...(credentials.data ? { status: `${files.length} signed in` } : {})}
      actions={<AddAccount onAdded={reload} />}
    >
      <div className="mx-auto flex w-full max-w-[1500px] flex-col gap-4 p-4 pt-1">
        {credentials.isError && !credentials.data && (
          <Empty title="The hub could not be reached">{credentials.error.message}</Empty>
        )}
        {(setDisabled.isError || clearCooldown.isError) && (
          <p role="alert" className="text-[13px] text-critical">
            {(setDisabled.error ?? clearCooldown.error)?.message}
          </p>
        )}
        {credentials.data && (
          <Card aria-label="Accounts">
            <div className="overflow-x-auto">
              <table className="w-full min-w-[820px] border-collapse">
                <thead>
                  <tr className="border-b border-line">
                    <Th>Account</Th>
                    <Th>State</Th>
                    <Th className="text-right">Requests</Th>
                    <Th className="text-right">Failed</Th>
                    <Th>Sign-in expires</Th>
                    <Th>Added</Th>
                    <Th className="text-right">Actions</Th>
                  </tr>
                </thead>
                <tbody>
                  {files.map((credential) => {
                    const expires = parseTime(credential.access_token_expires_at);
                    const created = parseTime(credential.created_at);
                    const resting =
                      (credential.cooldowns ?? []).length > 0 || credential.quota_blocked === true;
                    return (
                      <tr key={credential.id} className="border-b border-line last:border-b-0">
                        <Td>
                          <div className="flex items-center gap-2.5">
                            <ProviderMark
                              provider={credential.provider ?? ""}
                              className="shrink-0"
                            />
                            <div className="min-w-0">
                              <div className="truncate font-medium">
                                {maskLabel(labelOf(credential), showEmails)}
                              </div>
                              <div className="text-xs text-ink-subtle">
                                {providerName(credential.provider ?? "unknown")}
                                {credential.account_type ? ` · ${credential.account_type}` : ""}
                              </div>
                            </div>
                          </div>
                        </Td>
                        <Td>
                          <State credential={credential} resting={resting} />
                        </Td>
                        <Td className="text-right tabular-nums">
                          {((credential.success ?? 0) + (credential.failed ?? 0)).toLocaleString()}
                        </Td>
                        <Td className="text-right tabular-nums">
                          {(credential.failed ?? 0).toLocaleString()}
                        </Td>
                        <Td
                          className="whitespace-nowrap text-ink-muted"
                          title="The hub renews this by itself."
                        >
                          {expires === null ? "Unknown" : relative(expires, now)}
                        </Td>
                        <Td className="whitespace-nowrap text-ink-muted">
                          {created === null ? "Unknown" : relative(created, now)}
                        </Td>
                        <Td>
                          <div className="flex justify-end gap-2">
                            {resting && (
                              <DashboardButton
                                variant="muted"
                                size="sm"
                                disabled={clearCooldown.isPending}
                                onClick={() => clearCooldown.mutate(credential.auth_index)}
                              >
                                Use again now
                              </DashboardButton>
                            )}
                            {credential.disabled ? (
                              <DashboardButton
                                variant="secondary"
                                size="sm"
                                disabled={setDisabled.isPending}
                                onClick={() =>
                                  setDisabled.mutate({ name: credential.name, disabled: false })
                                }
                              >
                                Resume
                              </DashboardButton>
                            ) : (
                              <DashboardButton
                                variant="muted"
                                size="sm"
                                onClick={() => setStopping(credential)}
                              >
                                Pause
                              </DashboardButton>
                            )}
                          </div>
                        </Td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            {files.length === 0 && (
              <Empty title="No accounts yet">
                Add one to start routing requests through the hub.
              </Empty>
            )}
          </Card>
        )}
      </div>
      <DashboardConfirmDialog
        open={stopping !== null}
        onOpenChange={(open) => !open && setStopping(null)}
        title="Pause this account?"
        description={
          stopping
            ? `${maskLabel(labelOf(stopping), showEmails)} will take no new requests until you resume it. Conversations running on it move to another account.`
            : ""
        }
        confirmLabel="Pause account"
        onConfirm={() => {
          if (stopping) setDisabled.mutate({ name: stopping.name, disabled: true });
          setStopping(null);
        }}
      />
    </AppShell>
  );
}

function State({ credential, resting }: { credential: Credential; resting: boolean }) {
  if (credential.disabled) return <Badge>Paused</Badge>;
  if (credential.requires_sign_in) return <Badge tone="critical">Needs sign-in</Badge>;
  if (resting) {
    return (
      <Badge
        tone="warning"
        title={credential.status_message || "Resting after the provider reported a limit."}
      >
        Resting
      </Badge>
    );
  }
  if (credential.unavailable || credential.status === "error") {
    return (
      <Badge tone="serious" title={credential.status_message}>
        Unavailable
      </Badge>
    );
  }
  return <Badge tone="good">Active</Badge>;
}

/** Signs a new account in: open the provider's page, then paste back the address it lands on. */
function AddAccount({ onAdded }: { onAdded: () => void }) {
  const [open, setOpen] = useState(false);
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
    <DashboardPopover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) reset();
      }}
    >
      <DashboardPopoverTrigger asChild>
        <DashboardButton variant="primary" size="md">
          <Plus aria-hidden />
          <ActionLabel>Add account</ActionLabel>
        </DashboardButton>
      </DashboardPopoverTrigger>
      <DashboardPopoverContent align="end" className="w-[22rem] p-4">
        {signedIn ? (
          <div className="text-[13px] leading-5">
            <p className="font-medium">Account added</p>
            <p className="mt-1 text-(--obsidian-dashboard-shell-text-muted)">
              It joins the rotation on the next request.
            </p>
          </div>
        ) : !provider ? (
          <div>
            <p className="text-[13px] font-medium">Which provider?</p>
            <div className="mt-3 flex flex-col gap-1.5">
              {SIGN_IN_PROVIDERS.map((name) => (
                <DashboardButton
                  key={name}
                  variant="secondary"
                  size="md"
                  className="justify-start"
                  onClick={() => choose(name)}
                >
                  <ProviderMark provider={name} />
                  {providerName(name)}
                </DashboardButton>
              ))}
            </div>
          </div>
        ) : (
          <form onSubmit={submit} className="text-[13px] leading-5">
            <p className="font-medium">Sign in to {providerName(provider)}</p>
            <ol className="mt-2 list-decimal space-y-2 pl-4 text-(--obsidian-dashboard-shell-text-muted)">
              <li>
                {start.data?.url ? (
                  <a
                    href={start.data.url}
                    target="_blank"
                    rel="noreferrer"
                    className="font-medium text-(--obsidian-dashboard-shell-foreground) underline underline-offset-2"
                  >
                    Open the sign-in page
                  </a>
                ) : (
                  "Preparing the sign-in page…"
                )}{" "}
                and approve access.
              </li>
              <li>
                The browser then lands on a page that may not load. Copy its full address and paste
                it here.
              </li>
            </ol>
            <label htmlFor="sign-in-redirect" className="mt-3 block font-medium">
              Address the browser landed on
            </label>
            <input
              id="sign-in-redirect"
              value={redirect}
              onChange={(event) => setRedirect(event.target.value)}
              placeholder="http://localhost:…/callback?code=…"
              className="mt-1.5 h-8 w-full rounded-md border border-(--obsidian-dashboard-shell-border-strong) bg-(--obsidian-dashboard-shell-control) px-2.5 font-mono text-xs outline-none focus-visible:ring-2 focus-visible:ring-(--obsidian-dashboard-shell-ring)"
            />
            {failure && (
              <p role="alert" className="mt-2 text-(--obsidian-dashboard-shell-danger)">
                {failure}
              </p>
            )}
            <div className="mt-3 flex justify-end gap-2">
              <DashboardButton variant="ghost" size="md" onClick={reset}>
                Back
              </DashboardButton>
              <DashboardButton
                type="submit"
                variant="primary"
                size="md"
                disabled={!redirect.trim() || finish.isPending || !start.data?.url}
              >
                {finish.isPending ? "Finishing…" : "Finish sign-in"}
              </DashboardButton>
            </div>
          </form>
        )}
      </DashboardPopoverContent>
    </DashboardPopover>
  );
}
