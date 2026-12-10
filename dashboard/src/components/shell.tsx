import { useNavigate, useRouterState } from "@tanstack/react-router";
import {
  DatabaseZap,
  Eye,
  EyeOff,
  Gauge,
  LogOut,
  Moon,
  Sun,
  UsersRound,
  type LucideIcon,
} from "lucide-react";
import { useEffect, useId, useState, type CSSProperties, type ReactNode } from "react";

import { PanelIcon } from "@/components/analytics-dashboard/icons";
import "@/components/block/analytics-dashboard.css";
import { updateSession, useSession } from "@/lib/session";

// The frame follows the Obsidian UI analytics-dashboard block: an icon rail,
// a rounded window and a title bar. The block's own pages and its details
// panel are not used; this app's pages are drawn inside with its styles.

const NAV: { to: "/" | "/cache" | "/accounts"; label: string; Icon: LucideIcon }[] = [
  { to: "/", label: "Quota", Icon: Gauge },
  { to: "/cache", label: "Cache", Icon: DatabaseZap },
  { to: "/accounts", label: "Accounts", Icon: UsersRound },
];

/** Sets the page theme for anything drawn in the block's styles, signed in or not. */
export function useTheme() {
  const { theme } = useSession();
  useEffect(() => {
    document.documentElement.classList.toggle("dark", theme === "dark");
  }, [theme]);
}

type ShellProps = {
  title: string;
  /** Buttons at the right of the title bar. */
  actions?: ReactNode;
  children: ReactNode;
};

/** The frame every signed-in page sits in. */
export function Shell({ title, actions, children }: ShellProps) {
  useTheme();
  const session = useSession();
  const navigate = useNavigate();
  const path = useRouterState({ select: (state) => state.location.pathname });
  const [navOpen, setNavOpen] = useState(false);
  const [booted, setBooted] = useState(false);
  const navId = useId();
  const activeIndex = NAV.findIndex((item) => item.to === path);

  // The block staggers its first entrance until the window has landed.
  useEffect(() => {
    const timer = window.setTimeout(() => setBooted(true), 500);
    return () => window.clearTimeout(timer);
  }, []);

  const railButton = (label: string, Icon: LucideIcon, onClick: () => void, pressed?: boolean) => (
    <button
      type="button"
      className="rail-btn press has-tip tip-right"
      data-tip={label}
      aria-label={label}
      aria-pressed={pressed}
      onClick={onClick}
    >
      <Icon size={19} strokeWidth={1.7} className="rail-icon" />
      <span className="rail-label" aria-hidden="true">
        {label}
      </span>
    </button>
  );

  return (
    <div className="h-dvh">
      <div className="obsidian-analytics-dashboard" data-variant="fill" data-compact={false}>
        <div
          className="window"
          data-panel-open={false}
          data-collapsed
          data-nav-open={navOpen}
          data-scrim={false}
          data-booted={booted}
        >
          <nav id={navId} className="rail" aria-label="Primary" data-expanded={navOpen}>
            <button
              type="button"
              className="rail-brand press"
              aria-label="Hub, quota"
              onClick={() => void navigate({ to: "/" })}
            >
              <span className="rail-logo">
                <span className="rail-logo-shine" />
              </span>
              <span className="rail-label rail-brand-name" aria-hidden="true">
                Hub
              </span>
            </button>

            <div
              className="rail-nav"
              style={{ "--active": Math.max(0, activeIndex) } as CSSProperties}
            >
              <span className="rail-indicator" aria-hidden="true" data-hidden={activeIndex < 0} />
              <ul className="rail-list">
                {NAV.map(({ to, label, Icon }, index) => (
                  <li key={to}>
                    <button
                      type="button"
                      className="rail-btn press has-tip tip-right"
                      data-tip={label}
                      aria-label={label}
                      aria-current={index === activeIndex ? "page" : undefined}
                      data-active={index === activeIndex}
                      onClick={() => void navigate({ to })}
                    >
                      <Icon size={19} strokeWidth={1.7} className="rail-icon" />
                      <span className="rail-label" aria-hidden="true">
                        {label}
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            </div>

            <ul className="rail-list" style={{ marginTop: "auto" }}>
              <li>
                {railButton(
                  session.showEmails ? "Hide emails" : "Show emails",
                  session.showEmails ? EyeOff : Eye,
                  () => updateSession({ showEmails: !session.showEmails }),
                  session.showEmails,
                )}
              </li>
              <li>
                {railButton(
                  session.theme === "dark" ? "Light theme" : "Dark theme",
                  session.theme === "dark" ? Sun : Moon,
                  () => updateSession({ theme: session.theme === "dark" ? "light" : "dark" }),
                )}
              </li>
              <li>{railButton("Sign out", LogOut, () => updateSession({ key: "" }))}</li>
            </ul>
          </nav>

          <main className="main">
            <header className="main-bar enter" style={{ "--i": 0 } as CSSProperties}>
              <button
                type="button"
                className="icon-btn press has-tip tip-below"
                data-tip={navOpen ? "Collapse sidebar" : "Expand sidebar"}
                aria-label="Sidebar"
                aria-expanded={navOpen}
                aria-controls={navId}
                onClick={() => setNavOpen((open) => !open)}
              >
                <PanelIcon side="left" open={navOpen} size={15} />
              </button>
              <span className="main-bar-title">{title}</span>
              {actions && <div className="ml-auto flex items-center gap-2 pr-2">{actions}</div>}
            </header>
            <div className="main-scroll">
              <div key={path} className="page">
                {children}
              </div>
            </div>
          </main>
        </div>
      </div>
    </div>
  );
}
