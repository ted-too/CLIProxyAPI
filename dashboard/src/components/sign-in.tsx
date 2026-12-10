import { useMutation } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";

import "@/components/block/analytics-dashboard.css";
import { useTheme } from "@/components/shell";
import { api } from "@/lib/api";
import { updateSession } from "@/lib/session";

/** Asks for the hub's management key and keeps it in this browser. */
export function SignIn() {
  useTheme();
  const [key, setKey] = useState("");
  const verify = useMutation({
    mutationFn: (candidate: string) => api.verifyKey(candidate),
    onSuccess: (_report, candidate) => updateSession({ key: candidate }),
  });

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (key.trim()) verify.mutate(key.trim());
  };

  return (
    <div className="h-dvh">
      <div className="obsidian-analytics-dashboard" data-variant="fill" data-compact={false}>
        <main className="flex size-full items-center justify-center p-6">
          <form onSubmit={submit} className="card w-full max-w-sm">
            <header className="card-head">
              <h1 className="card-title">Sign in to the hub</h1>
            </header>
            <p className="text-[13px] leading-5 text-ink-muted">
              Enter the management key. It is kept in this browser only.
            </p>
            <div className="fields mt-4">
              <label className="field">
                <span className="field-label">Management key</span>
                <input
                  type="password"
                  autoComplete="current-password"
                  autoFocus
                  value={key}
                  onChange={(event) => setKey(event.target.value)}
                  aria-invalid={verify.isError}
                />
                {verify.isError && (
                  <span className="field-hint" data-error role="alert">
                    {verify.error.message}
                  </span>
                )}
              </label>
            </div>
            <div className="mt-4">
              <button
                type="submit"
                className="btn btn-primary press"
                disabled={verify.isPending || !key.trim()}
              >
                {verify.isPending ? "Checking…" : "Sign in"}
              </button>
            </div>
          </form>
        </main>
      </div>
    </div>
  );
}
