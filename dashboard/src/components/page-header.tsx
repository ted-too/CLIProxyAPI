import { Eye, EyeOff } from "lucide-react";
import type { CSSProperties, ReactNode } from "react";

import { updateSession, useSession } from "@/lib/session";

/** A page's title row: what the page is on the left, what you can do on the right, on the title's line. */
export function PageHeader({
  title,
  sub,
  actions,
}: {
  title: string;
  sub?: ReactNode;
  actions?: ReactNode;
}) {
  const { showEmails } = useSession();
  return (
    <header
      className="enter mb-5 flex flex-wrap items-start justify-between gap-x-6 gap-y-3"
      style={{ "--i": 1 } as CSSProperties}
    >
      <div className="min-w-0">
        <h1 className="page-title">{title}</h1>
        {sub && <p className="page-sub">{sub}</p>}
      </div>
      <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
        <button
          type="button"
          className="icon-btn press has-tip tip-below tip-end"
          data-tip={showEmails ? "Hide emails" : "Show emails"}
          aria-label={showEmails ? "Hide emails" : "Show emails"}
          aria-pressed={showEmails}
          onClick={() => updateSession({ showEmails: !showEmails })}
        >
          {showEmails ? <EyeOff aria-hidden size={16} /> : <Eye aria-hidden size={16} />}
        </button>
        {actions}
      </div>
    </header>
  );
}
