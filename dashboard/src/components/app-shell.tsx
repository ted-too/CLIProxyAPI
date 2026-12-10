import { Link, useRouterState } from "@tanstack/react-router";
import { DatabaseZap, Eye, EyeOff, Gauge, LogOut, Moon, Sun, UsersRound } from "lucide-react";
import { useEffect, type ComponentProps, type ReactNode } from "react";

import {
  DashboardButton,
  DashboardShell,
  type DashboardShellProps,
} from "@/components/block/dashboard-shell";
import { updateSession, useSession } from "@/lib/session";

const NAVIGATION: DashboardShellProps["navigation"] = [
  {
    id: "main",
    items: [
      { id: "/", label: "Quota", icon: Gauge, href: "/" },
      { id: "/cache", label: "Cache", icon: DatabaseZap, href: "/cache" },
      { id: "/accounts", label: "Accounts", icon: UsersRound, href: "/accounts" },
    ],
  },
];

type ShellLinkProps = Pick<
  ComponentProps<"a">,
  "href" | "className" | "children" | "onClick" | "onPointerEnter" | "aria-current"
> & {
  "data-active"?: boolean;
};

/** The shell hands navigation items an `href`; the router wants `to`. */
function ShellLink({
  href,
  className,
  children,
  onClick,
  onPointerEnter,
  ...state
}: ShellLinkProps) {
  return (
    <Link
      to={href ?? "/"}
      {...(className === undefined ? {} : { className })}
      {...(onClick ? { onClick } : {})}
      {...(onPointerEnter ? { onPointerEnter } : {})}
      {...(state["aria-current"] ? { "aria-current": state["aria-current"] } : {})}
      data-active={state["data-active"]}
    >
      {children}
    </Link>
  );
}

/** A header button's words, which give way to its icon when the page is narrow. */
export function ActionLabel({ children }: { children: ReactNode }) {
  return <span className="sr-only @3xl/dashboard-shell:not-sr-only">{children}</span>;
}

function Logo() {
  return (
    <span className="flex size-6 items-center justify-center rounded-md bg-ink text-surface">
      <svg viewBox="0 0 16 16" aria-hidden className="size-3.5">
        <path
          d="M2 8h8M7 4l4 4-4 4M13 3v10"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
    </span>
  );
}

type AppShellProps = Pick<
  DashboardShellProps,
  "title" | "status" | "statusTone" | "tabs" | "tab" | "onTabChange" | "filters" | "toolbarActions"
> & {
  /** Page actions, shown before the ones every page has. */
  actions?: ReactNode;
  children: ReactNode;
};

/** The frame every signed-in page sits in: navigation, title, and the display switches. */
export function AppShell({ actions, children, ...shell }: AppShellProps) {
  const session = useSession();
  const path = useRouterState({ select: (state) => state.location.pathname });

  useEffect(() => {
    document.documentElement.classList.toggle("dark", session.theme === "dark");
  }, [session.theme]);

  return (
    <div className="h-dvh">
      <DashboardShell
        {...shell}
        brand={{ name: "Hub", logo: <Logo /> }}
        navigation={NAVIGATION}
        activeItemId={path}
        linkComponent={ShellLink}
        sidebarWidth={session.sidebarWidth}
        onSidebarWidthChange={(sidebarWidth) => updateSession({ sidebarWidth })}
        headerActions={
          <>
            <DashboardButton
              variant="secondary"
              size="md"
              onClick={() => updateSession({ showEmails: !session.showEmails })}
            >
              {session.showEmails ? <EyeOff aria-hidden /> : <Eye aria-hidden />}
              <ActionLabel>{session.showEmails ? "Hide emails" : "Show emails"}</ActionLabel>
            </DashboardButton>
            {actions}
            <DashboardButton
              variant="ghost"
              size="icon"
              aria-label={
                session.theme === "dark" ? "Switch to light theme" : "Switch to dark theme"
              }
              onClick={() => updateSession({ theme: session.theme === "dark" ? "light" : "dark" })}
            >
              {session.theme === "dark" ? <Sun aria-hidden /> : <Moon aria-hidden />}
            </DashboardButton>
            <DashboardButton
              variant="ghost"
              size="icon"
              aria-label="Sign out"
              onClick={() => updateSession({ key: "" })}
            >
              <LogOut aria-hidden />
            </DashboardButton>
          </>
        }
      >
        {children}
      </DashboardShell>
    </div>
  );
}
