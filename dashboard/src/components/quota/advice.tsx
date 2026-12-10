import { CircleAlert, Clock3 } from "lucide-react";

import { Card } from "@/components/ui";
import { maskLabel, parseTime, providerName, when } from "@/lib/format";
import type { Recommendation } from "@/lib/types";

const ACTION_TITLES: Record<Recommendation["action"], string> = {
  redeem_now: "Redeem a banked reset now",
  redeem_before_expiry: "Redeem a banked reset before it expires",
  let_expire: "A banked reset can be left to expire",
  hold: "Keep this banked reset",
};

/** The hub's advice on banked resets that need a decision. It never redeems one itself. */
export function Advice({
  recommendations,
  now,
  showEmails,
}: {
  recommendations: Recommendation[];
  now: number;
  showEmails: boolean;
}) {
  const actionable = recommendations.filter((item) => item.action !== "hold");
  if (actionable.length === 0) return null;
  return (
    <Card aria-label="Banked reset advice" className="divide-y divide-line">
      {actionable.map((item) => {
        const redeemBy = parseTime(item.redeem_by);
        const urgent = item.urgency === "urgent";
        const Icon = urgent ? CircleAlert : Clock3;
        return (
          <div
            key={`${item.auth_index}:${item.reset_id}`}
            className="flex items-start gap-3 px-5 py-3.5"
          >
            <Icon
              aria-hidden
              className={
                urgent
                  ? "mt-0.5 size-4 shrink-0 text-critical"
                  : "mt-0.5 size-4 shrink-0 text-warning"
              }
            />
            <div className="min-w-0 text-[13px] leading-5">
              <div className="font-medium text-ink">
                {ACTION_TITLES[item.action]}
                <span className="ml-2 font-normal text-ink-muted">
                  {providerName(item.provider)} · {maskLabel(item.label, showEmails)}
                </span>
              </div>
              <p className="text-ink-muted">
                {item.message}
                {redeemBy !== null && <> Redeem by {when(redeemBy, now)}.</>}
              </p>
            </div>
          </div>
        );
      })}
    </Card>
  );
}
