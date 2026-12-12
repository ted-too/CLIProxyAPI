import { useNavigate, useRouterState } from "@tanstack/react-router";
import {
  Activity,
  ChartColumnStacked,
  DatabaseZap,
  Gauge,
  LogOut,
  Moon,
  Sun,
  Settings2,
  UsersRound,
  type LucideIcon,
} from "lucide-react";
import { useEffect, useId, useState, type CSSProperties, type ReactNode } from "react";

import { PanelIcon } from "@/components/analytics-dashboard/icons";
import { HubMark } from "@/components/hub-mark";
import { useHubInfo } from "@/lib/hub-info";
import { getSession, updateSession, useSession } from "@/lib/session";
import { shortcutLabel, useShortcut } from "@/lib/use-shortcut";

// The frame follows the Obsidian UI analytics-dashboard block: an icon rail,
// a rounded window and a title bar. The block's own pages and its details
// panel are not used; this app's pages are drawn inside with its styles.

const NAV: {
  to: "/" | "/usage" | "/activity" | "/cache" | "/accounts" | "/settings";
  label: string;
  Icon: LucideIcon;
}[] = [
  { to: "/", label: "Quota", Icon: Gauge },
  { to: "/usage", label: "Usage", Icon: ChartColumnStacked },
  { to: "/activity", label: "Activity", Icon: Activity },
  { to: "/cache", label: "Cache", Icon: DatabaseZap },
  { to: "/accounts", label: "Accounts", Icon: UsersRound },
  { to: "/settings", label: "Settings", Icon: Settings2 },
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
  children: ReactNode;
};

/** The frame every signed-in page sits in. */
export function Shell({ title, children }: ShellProps) {
  useTheme();
  const session = useSession();
  // The hub is called by the name of the machine it runs on, once it has said.
  const hubName = useHubInfo().host || "Hub";
  const navigate = useNavigate();
  const path = useRouterState({ select: (state) => state.location.pathname });
  const navOpen = session.sidebarOpen;
  const toggleNav = () => updateSession({ sidebarOpen: !getSession().sidebarOpen });
  useShortcut("b", toggleNav);
  const [booted, setBooted] = useState(false);
  const navId = useId();
  const activeIndex = NAV.findIndex((item) => item.to === path);

  useEffect(() => {
    document.title = `${title} · ${hubName}`;
  }, [title, hubName]);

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
              aria-label={`${hubName}, quota`}
              onClick={() => void navigate({ to: "/" })}
            >
              <span className="rail-logo-custom relative overflow-hidden rounded-[5px] shadow-[0_2px_6px_rgb(58_31_154/0.45)]">
                <HubMark />
                <span className="rail-logo-shine" />
              </span>
              <span className="rail-label rail-brand-name" aria-hidden="true">
                {hubName}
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
                data-tip={`${navOpen ? "Collapse" : "Expand"} sidebar · ${shortcutLabel("b")}`}
                aria-label="Sidebar"
                aria-keyshortcuts="Control+B Meta+B"
                aria-expanded={navOpen}
                aria-controls={navId}
                onClick={toggleNav}
              >
                <PanelIcon side="left" open={navOpen} size={15} />
              </button>
              {/* The open rail already says the name beside the mark. */}
              {!navOpen && <span className="main-bar-title">{hubName}</span>}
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
