export type SidebarIconName = "voice" | "usage" | "sessions" | "devices" | "projects" | "playbook" | "ops" | "plan" | "settings" | "notifications" | "work" | "verify" | "archive" | "squad" | "transfer" | "access" | "questions" | "clock"

/**
 * One visual language for Console navigation and suggestions. The adjacent
 * label remains the accessible name, so these marks are decorative.
 */
export function SidebarIcon({ name }: { name: SidebarIconName }) {
  return (
    <svg
      className="sidebar-icon"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      focusable="false"
    >
      {name === "questions" && (
        <>
          <path d="M5 4h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H8l-5 3V6a2 2 0 0 1 2-2Z" />
          <path d="M9.75 8a2.25 2.25 0 1 1 3.5 1.88c-.8.5-1.25.87-1.25 1.87M12 14h.01" />
        </>
      )}
      {name === "voice" && <><rect x="9" y="3" width="6" height="12" rx="3" /><path d="M6 10v2a6 6 0 0 0 12 0v-2M12 18v3M9 21h6" /></>}
      {name === "usage" && <path d="M4 3v17h17M8 15v-4m5 4V6m5 9V9" />}
      {name === "sessions" && (
        <>
          <rect x="2.75" y="4" width="18.5" height="16" rx="2.25" />
          <path d="m7 9 2.25 2L7 13" />
          <path d="M12.5 14h4.5" />
        </>
      )}
      {name === "devices" && (
        <>
          <rect x="2.75" y="4" width="14" height="11" rx="2" />
          <path d="M7.5 19h4.5M9.75 15v4" />
          <rect x="17.25" y="8" width="4" height="11" rx="1.25" />
        </>
      )}
      {name === "access" && (
        <>
          <path d="M12 3 4.5 6v5.5c0 4.25 3 7.5 7.5 9.5 4.5-2 7.5-5.25 7.5-9.5V6Z" />
          <path d="m8.5 11.5 2.5 2.5 4.5-4.5" />
        </>
      )}
      {name === "projects" && (
        <path d="M3 7.25A2.25 2.25 0 0 1 5.25 5h4l2 2h7.5A2.25 2.25 0 0 1 21 9.25v7.5A2.25 2.25 0 0 1 18.75 19H5.25A2.25 2.25 0 0 1 3 16.75Z" />
      )}
      {name === "playbook" && <>
        <circle cx="5" cy="5" r="2" /><circle cx="19" cy="12" r="2" /><circle cx="5" cy="19" r="2" />
        <path d="M7 5h4a4 4 0 0 1 4 4v1M7 19h4a4 4 0 0 0 4-4v-1" />
      </>}
      {name === "ops" && <>
        <path d="M6 3.5h8l4 4v13H6z" /><path d="M14 3.5v4h4M9 12h6M9 15.5h6" />
      </>}
      {name === "plan" && (
        <>
          <rect x="3" y="5" width="18" height="14" rx="2.25" />
          <path d="M3 9.25h18M7 14h3" />
        </>
      )}
      {name === "settings" && (
        <>
          <path d="M10.09 4.54h3.82l.54 1.66 1.35.77 1.71-.35 1.9 3.3-1.16 1.3v1.56l1.16 1.3-1.9 3.3-1.71-.35-1.35.77-.54 1.66h-3.82l-.54-1.66-1.35-.77-1.71.35-1.9-3.3 1.16-1.3v-1.56l-1.16-1.3 1.9-3.3 1.71.35 1.35-.77Z" />
          <circle cx="12" cy="12" r="2.5" />
        </>
      )}
      {name === "notifications" && (
        <>
          <path d="M18 8a6 6 0 0 0-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9Z" />
          <path d="M10 21h4" />
        </>
      )}
      {name === "work" && (
        <>
          <rect x="3" y="4" width="5" height="16" rx="1.25" />
          <rect x="9.5" y="4" width="5" height="10.5" rx="1.25" />
          <rect x="16" y="4" width="5" height="13.5" rx="1.25" />
        </>
      )}
      {name === "archive" && (
        <>
          <rect x="3" y="4.5" width="18" height="4.5" rx="1.25" />
          <path d="M4.75 9v8.75A2.25 2.25 0 0 0 7 20h10a2.25 2.25 0 0 0 2.25-2.25V9M10 13h4" />
        </>
      )}
      {name === "verify" && (
        <>
          <rect x="4" y="3.5" width="16" height="17" rx="2.25" />
          <path d="m8 9 1.5 1.5L12.5 7.5M8 15l1.5 1.5 3-3M15 9.5h1.5M15 15.5h1.5" />
        </>
      )}
      {name === "squad" && (
        <>
          <rect x="3" y="4" width="18" height="16" rx="2.5" />
          <path d="M7 9h3v3H7zM14 9h3v3h-3zM8 16h8" />
        </>
      )}
      {name === "transfer" && (
        <path d="M4 8h15m-3-3 3 3-3 3M20 16H5m3-3-3 3 3 3" />
      )}
      {name === "clock" && (
        <>
          <circle cx="12" cy="12" r="8.5" />
          <path d="M12 7.5V12l3 2" />
        </>
      )}
    </svg>
  )
}
