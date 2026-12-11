import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { Check, Copy, Eye, EyeOff, Plus, Trash2 } from "lucide-react";
import { useId, useState, type CSSProperties } from "react";

import { Modal } from "@/components/modal";
import { PageHeader } from "@/components/page-header";
import { Shell } from "@/components/shell";
import { StatusBar } from "@/components/status-bar";
import { BrandIcon, ButtonLabel, Empty, Loading, Pill, Tip } from "@/components/ui";
import { api } from "@/lib/api";
import { useHubInfo } from "@/lib/hub-info";
import { quotaQuery } from "@/lib/queries";

export const Route = createFileRoute("/settings")({ component: SettingsPage });

const KEY_ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789";

/** A new access key: "sk-" and 45 random letters and digits, the shape the hub's keys already have. */
function newKey(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(45));
  return `sk-${[...bytes].map((byte) => KEY_ALPHABET[byte % KEY_ALPHABET.length]).join("")}`;
}

const mask = (key: string) => `${key.slice(0, 3)}${"•".repeat(12)}${key.slice(-4)}`;

function CopyButton({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      className="icon-btn press shrink-0"
      aria-label={copied ? "Copied" : label}
      onClick={() =>
        void navigator.clipboard.writeText(text).then(() => {
          setCopied(true);
          window.setTimeout(() => setCopied(false), 1500);
        })
      }
    >
      {copied ? (
        <Check aria-hidden size={15} className="text-good" />
      ) : (
        <Copy aria-hidden size={15} />
      )}
    </button>
  );
}

/** One setting to paste into a client: its name, its value, and a button that copies the real value. */
function Setting({ name, shown, value }: { name: string; shown: string; value: string }) {
  return (
    <div>
      <div className="mb-1 font-mono text-[11px] text-ink-subtle">{name}</div>
      <div className="flex h-9 items-center gap-1 rounded-lg bg-fill pl-3 pr-1">
        <code className="min-w-0 flex-1 truncate font-mono text-xs text-ink">{shown}</code>
        <CopyButton text={value} label={`Copy ${name}`} />
      </div>
    </div>
  );
}

function Fact({ label, value }: { label: string; value: string }) {
  return (
    <div className="min-w-0">
      <dt className="text-xs text-ink-subtle">{label}</dt>
      <dd className="mt-1 truncate text-sm font-medium text-ink">{value}</dd>
    </div>
  );
}

function SettingsPage() {
  const id = useId();
  const client = useQueryClient();
  const hub = useHubInfo();
  const keys = useQuery({ queryKey: ["access-keys"], queryFn: api.accessKeys });
  const quota = useQuery(quotaQuery);
  const [revealed, setRevealed] = useState(false);
  const [retiring, setRetiring] = useState<string | null>(null);
  /** Keys added on this visit, so the new one stands out from the one to retire. */
  const [fresh, setFresh] = useState<string[]>([]);
  const save = useMutation({
    mutationFn: (next: string[]) => api.setAccessKeys(next),
    onSuccess: (_, next) => {
      setRetiring(null);
      // The list that was saved is the list, whether or not it can be read back,
      // so the next change is never built on an old one.
      client.setQueryData(["access-keys"], next);
    },
    // The hub may have changed even when it reports a failure.
    onSettled: () => client.invalidateQueries({ queryKey: ["access-keys"] }),
  });

  const list = keys.data ?? [];
  // Clients are set up with the newest key: the one that outlives a rotation.
  const key = list.at(-1) ?? "";
  const show = (value: string) => (revealed ? value : mask(value));
  const origin = window.location.origin;
  const facts = [
    { label: "Version", value: hub.version },
    { label: "Commit", value: hub.commit },
    { label: "Built", value: hub.built ? new Date(hub.built).toLocaleDateString() : "" },
    { label: "Routing", value: quota.data?.strategy ?? "" },
    { label: "Address", value: origin.replace(/^https?:\/\//, "") },
  ].filter((fact) => fact.value);

  return (
    <Shell title="Settings">
      <div className="page-content">
        <PageHeader title="Settings" sub="Keys and client setup" />

        {keys.isPending && <Loading what="settings" />}
        {keys.isError && !keys.data && (
          <Empty title="The hub could not be reached">{keys.error.message}</Empty>
        )}

        {keys.data && (
          <section
            className="card enter mb-4 p-6!"
            style={{ "--i": 2 } as CSSProperties}
            aria-labelledby={`${id}-key`}
          >
            <div className="flex flex-wrap items-center justify-between gap-3">
              <h2 id={`${id}-key`} className="text-[15px] font-semibold text-ink">
                Access {list.length === 1 ? "key" : "keys"}
              </h2>
              <span className="flex items-center gap-1">
                <button
                  type="button"
                  className="icon-btn press"
                  aria-label={revealed ? "Hide keys" : "Show keys"}
                  aria-pressed={revealed}
                  onClick={() => setRevealed((value) => !value)}
                >
                  {revealed ? <EyeOff aria-hidden size={16} /> : <Eye aria-hidden size={16} />}
                </button>
                <Tip
                  text="Adds a key beside the current one, so nothing is cut off. Move your clients to it, then retire the old key."
                  tabStop={false}
                >
                  <button
                    type="button"
                    className="btn press"
                    disabled={save.isPending}
                    aria-busy={save.isPending && retiring === null}
                    onClick={() => {
                      const added = newKey();
                      setFresh((value) => [...value, added]);
                      save.mutate([...list, added]);
                    }}
                  >
                    <ButtonLabel
                      busy={save.isPending && retiring === null}
                      icon={<Plus aria-hidden size={14} />}
                    >
                      New key
                    </ButtonLabel>
                  </button>
                </Tip>
              </span>
            </div>
            <ul className="mt-4 flex flex-col gap-2">
              {list.length === 0 && <li className="text-[13px] text-ink-muted">No key set.</li>}
              {list.map((entry) => (
                <li
                  key={entry}
                  className="flex h-11 items-center gap-2 rounded-lg bg-fill pl-3.5 pr-1.5"
                >
                  <code className="min-w-0 truncate font-mono text-[13px] text-ink">
                    {show(entry)}
                  </code>
                  {fresh.includes(entry) && (
                    <Pill tone="good" tip="Added just now. Clients below are set up with it.">
                      New
                    </Pill>
                  )}
                  <span className="flex-1" />
                  <CopyButton text={entry} label="Copy the key" />
                  <Tip
                    text={
                      list.length === 1
                        ? "The only key. Add a new one before retiring it."
                        : "Retire: clients still using it stop at once."
                    }
                    tabStop={false}
                  >
                    <button
                      type="button"
                      className="icon-btn press shrink-0"
                      aria-label="Retire the key"
                      disabled={list.length === 1}
                      onClick={() => {
                        save.reset();
                        setRetiring(entry);
                      }}
                    >
                      <Trash2 aria-hidden size={15} />
                    </button>
                  </Tip>
                </li>
              ))}
            </ul>
            {keys.isError && (
              <p role="alert" className="mt-3 text-[13px] text-warning">
                The keys could not be read again: {keys.error.message}
              </p>
            )}
            {save.isError && retiring === null && (
              <p role="alert" className="mt-3 text-[13px] text-critical">
                {save.error.message}
              </p>
            )}
          </section>
        )}

        {keys.data && key && (
          <section
            className="card enter mb-4 p-6!"
            style={{ "--i": 3 } as CSSProperties}
            aria-labelledby={`${id}-clients`}
          >
            <div className="flex flex-wrap items-baseline justify-between gap-3">
              <h2 id={`${id}-clients`} className="text-[15px] font-semibold text-ink">
                Connect a client
              </h2>
              {list.length > 1 && (
                <span className="font-mono text-xs text-ink-subtle">key {mask(key).slice(-8)}</span>
              )}
            </div>
            <div className="mt-4 grid gap-x-6 gap-y-5 lg:grid-cols-3">
              <div className="flex flex-col gap-3">
                <h3 className="flex items-center gap-2 text-[13px] font-medium text-ink">
                  <BrandIcon provider="claude" size={16} />
                  Claude Code
                </h3>
                <Setting name="ANTHROPIC_BASE_URL" shown={origin} value={origin} />
                <Setting name="ANTHROPIC_AUTH_TOKEN" shown={show(key)} value={key} />
              </div>
              <div className="flex flex-col gap-3">
                <h3 className="flex items-center gap-2 text-[13px] font-medium text-ink">
                  <BrandIcon provider="antigravity" size={16} />
                  Antigravity
                </h3>
                <Setting
                  name="CLOUD_CODE_URL"
                  shown={`${origin}/ag/${show(key)}`}
                  value={`${origin}/ag/${key}`}
                />
              </div>
              <div className="flex flex-col gap-3">
                <h3 className="flex items-center gap-2 text-[13px] font-medium text-ink">
                  <BrandIcon provider="codex" size={16} />
                  OpenAI-compatible
                </h3>
                <Setting name="Base URL" shown={`${origin}/v1`} value={`${origin}/v1`} />
                <Setting name="API key" shown={show(key)} value={key} />
              </div>
            </div>
          </section>
        )}

        {facts.length > 0 && (
          <section
            className="card enter mb-4 p-6!"
            style={{ "--i": 4 } as CSSProperties}
            aria-labelledby={`${id}-hub`}
          >
            <h2 id={`${id}-hub`} className="text-[15px] font-semibold text-ink">
              Hub
            </h2>
            <dl className="mt-4 grid grid-cols-[repeat(auto-fit,minmax(150px,1fr))] gap-x-8 gap-y-4">
              {facts.map((fact) => (
                <Fact key={fact.label} label={fact.label} value={fact.value} />
              ))}
            </dl>
          </section>
        )}

        <StatusBar />
      </div>

      <Modal
        open={retiring !== null}
        onClose={() => setRetiring(null)}
        title={`Retire ${retiring ? mask(retiring).slice(-8) : "the key"}?`}
        description="Clients still using it stop at once, mid-task. This dashboard keeps working."
      >
        {save.isError && (
          <p role="alert" className="mb-3 text-[13px] text-critical">
            {save.error.message}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <button type="button" className="btn press" onClick={() => setRetiring(null)}>
            Keep
          </button>
          <button
            type="button"
            className="btn press border-transparent! bg-critical! text-white!"
            disabled={save.isPending}
            aria-busy={save.isPending}
            onClick={() => save.mutate(list.filter((entry) => entry !== retiring))}
          >
            <ButtonLabel busy={save.isPending}>
              {save.isPending ? "Retiring…" : "Retire"}
            </ButtonLabel>
          </button>
        </div>
      </Modal>
    </Shell>
  );
}
