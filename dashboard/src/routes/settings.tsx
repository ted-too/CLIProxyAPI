import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { createFileRoute } from "@tanstack/react-router";
import { Check, Copy, Eye, EyeOff, RefreshCw } from "lucide-react";
import { useId, useState, type CSSProperties, type ReactNode } from "react";

import { Modal } from "@/components/modal";
import { PageHeader } from "@/components/page-header";
import { Shell } from "@/components/shell";
import { StatusBar } from "@/components/status-bar";
import { Empty } from "@/components/ui";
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

/** One thing to paste into a client, with a button that copies the real value. */
function Snippet({ label, shown, value }: { label: string; shown: string; value: string }) {
  return (
    <div>
      <div className="mb-1.5 text-xs text-ink-subtle">{label}</div>
      <div className="flex items-center gap-2 rounded-lg bg-fill px-3 py-2">
        <code className="min-w-0 flex-1 truncate font-mono text-xs text-ink">{shown}</code>
        <CopyButton text={value} label={`Copy ${label}`} />
      </div>
    </div>
  );
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-6 py-2.5 text-[13px]">
      <dt className="text-ink-muted">{label}</dt>
      <dd className="min-w-0 truncate text-right font-medium text-ink">{children}</dd>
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
  const [confirming, setConfirming] = useState(false);
  const rotate = useMutation({
    mutationFn: (key: string) => api.setAccessKeys([key]),
    onSuccess: () => {
      setConfirming(false);
      setRevealed(true);
      void client.invalidateQueries({ queryKey: ["access-keys"] });
    },
  });

  const key = keys.data?.[0] ?? "";
  const shownKey = revealed ? key : mask(key);
  const origin = window.location.origin;

  return (
    <Shell title="Settings">
      <div className="page-content">
        <PageHeader title="Settings" sub="The key clients use, and what to paste into them" />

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
                Access key
              </h2>
              <button type="button" className="btn press" onClick={() => setConfirming(true)}>
                <span className="inline-flex items-center gap-1.5">
                  <RefreshCw aria-hidden size={14} />
                  Rotate
                </span>
              </button>
            </div>
            <div className="mt-4 flex items-center gap-2 rounded-lg bg-fill px-3 py-2">
              <code className="min-w-0 flex-1 truncate font-mono text-[13px] text-ink">
                {key ? shownKey : "No key set"}
              </code>
              <button
                type="button"
                className="icon-btn press shrink-0"
                aria-label={revealed ? "Hide the key" : "Show the key"}
                aria-pressed={revealed}
                onClick={() => setRevealed((value) => !value)}
              >
                {revealed ? <EyeOff aria-hidden size={15} /> : <Eye aria-hidden size={15} />}
              </button>
              <CopyButton text={key} label="Copy the key" />
            </div>
            {keys.data.length > 1 && (
              <p className="mt-2 text-xs text-ink-subtle">
                {keys.data.length - 1} more keys are set in the hub's config. Rotating replaces them
                all.
              </p>
            )}

            <h3 className="mt-6 text-[13px] font-medium text-ink">Connect a client</h3>
            <div className="mt-3 grid gap-4 lg:grid-cols-2">
              <Snippet
                label="Antigravity: CLOUD_CODE_URL"
                shown={`${origin}/ag/${shownKey}`}
                value={`${origin}/ag/${key}`}
              />
              <Snippet label="Claude Code: ANTHROPIC_BASE_URL" shown={origin} value={origin} />
              <Snippet label="Claude Code: ANTHROPIC_AUTH_TOKEN" shown={shownKey} value={key} />
              <Snippet
                label="OpenAI-compatible base URL"
                shown={`${origin}/v1`}
                value={`${origin}/v1`}
              />
            </div>
          </section>
        )}

        <section
          className="card enter mb-4 p-6!"
          style={{ "--i": 3 } as CSSProperties}
          aria-labelledby={`${id}-hub`}
        >
          <h2 id={`${id}-hub`} className="text-[15px] font-semibold text-ink">
            Hub
          </h2>
          <dl className="mt-2 divide-y divide-line">
            <Row label="Version">{hub.version || "Unknown"}</Row>
            <Row label="Commit">{hub.commit || "Unknown"}</Row>
            <Row label="Built">{hub.built ? new Date(hub.built).toLocaleString() : "Unknown"}</Row>
            <Row label="Routing">{quota.data?.strategy ?? "Unknown"}</Row>
            <Row label="Address">{origin}</Row>
          </dl>
        </section>

        <StatusBar />
      </div>

      <Modal
        open={confirming}
        onClose={() => setConfirming(false)}
        title="Rotate the access key?"
        description="Every client stops working until it has the new key, including anything running through the hub right now."
      >
        {rotate.isError && (
          <p role="alert" className="mb-3 text-[13px] text-critical">
            {rotate.error.message}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <button type="button" className="btn press" onClick={() => setConfirming(false)}>
            Cancel
          </button>
          <button
            type="button"
            className="btn btn-primary press"
            disabled={rotate.isPending}
            onClick={() => rotate.mutate(newKey())}
          >
            {rotate.isPending ? "Rotating…" : "Rotate key"}
          </button>
        </div>
      </Modal>
    </Shell>
  );
}
