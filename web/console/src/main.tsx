import "./loading-skeleton.css"
import { StrictMode, type ReactNode } from "react"
import { createRoot } from "react-dom/client"
import { DoorGate } from "./door/Door.js"
import { keepSamePageLinksHere } from "./same-page-links.js"
import { capturePromoLink } from "./pages/plan/promo.js"
import { ModuleLoadBoundary, ModuleRecovery } from "./ModuleRecovery.js"
import { isModuleLoadError, observeModulePreloadErrors } from "./module-load-error.js"
import { bindModalEscape } from "./modal-escape.js"

// The original stylesheet, all of it, in the order index.html links it. These
// are byte-for-byte copies (see legacy/README.md). The first cut copied only the
// twelve the session list obviously needed, and the reviewer found the drawer
// unstyled as a result: its rules live in pages.css, which is not a file anyone
// would guess from the word "sidebar". So nothing is left out now. The last two
// are the ones the original loads from script after the rest, and they stay last.
import "./legacy/tokens.css"
import "./legacy/base.css"
import "./legacy/header.css"
import "./legacy/shell.css"
import "./legacy/list.css"
import "./legacy/schedules.css"
import "./pages/schedules/run-loading.css"
import "./legacy/detail.css"
import "./legacy/transcript.css"
import "./legacy/composer.css"
import "./legacy/live.css"
import "./legacy/agents.css"
import "./legacy/status-line.css"
import "./legacy/sheets.css"
import "./legacy/coordinator.css"
import "./legacy/door.css"
import "./legacy/responsive.css"
import "./legacy/pages.css"
import "./legacy/devices.css"
import "./legacy/projects.css"
import "./legacy/worktrees.css"
import "./legacy/plan.css"
import "./legacy/board.css"
import "./legacy/session-board.css"
import "./legacy/documents.css"
import "./legacy/user-messages.css"
import "./legacy/snippets.css"
import "./side-border-overrides.css"
import "./black-surfaces.css"

import "./shell.css"
import "./sidebar-scroll.css"
import "./ui/disclosure-motion.css"
import "./ui/control-icons.css"
import "./brand-handle.css"
import "./font-scale.css"
import "./input-viewport.css"

import { restoreFontScale } from "./font-scale.js"
import { captureCopilotKey } from "./realtime/realtime-copilot.js"

// The body remains hidden behind `html.booting` until its words arrive, so a
// remembered size is in place before the first visible layout.
restoreFontScale()
capturePromoLink(window)
captureCopilotKey(window)

const host = document.getElementById("root")
if (!host) throw new Error("no #root in the document")
observeModulePreloadErrors(window)
const root = createRoot(host)
const render = (children: ReactNode) => root.render(<ModuleLoadBoundary startup>{children}</ModuleLoadBoundary>)
const startupFailure = (error: unknown) => {
  if (!isModuleLoadError(error)) throw error
  root.render(<ModuleRecovery startup />)
}

// Both consoles can be a Home Screen app, and in one a link to the console
// itself must not leave for a browser that holds none of its keys
// (same-page-links.ts). Installed before anything draws a link.
keepSamePageLinksHere(window)
bindModalEscape(window)

// Which console this build is. Served by the daemon it is that daemon's, and
// the door stands in front of it: until the daemon says the browser is let in,
// the console is not drawn at all (door/Door.tsx). Built for Clawdline Cloud it
// reads a machine across the relay instead, and the Cloud gate stands there
// (cloud/CloudGate.tsx). The discriminator is the build's declaration, never a
// guess from the hostname — the daemon's own page is also served from hosts
// that are not localhost, through a tunnel — which is the Swift console's rule
// (`legacy/js/net/cloud-boot.js`). The declaration is the object that console's
// build wrote into `window.__clawdlineCloud`, given here at build time:
//
//   VITE_HOSTED_CONSOLE='{"v":1,"app_origin":"https://…","api_origin":"https://…","relay_url":"wss://…"}' npm run build
//
// The gate is loaded only when declared, so the daemon's console does not
// carry the relay client.
const declared = import.meta.env.VITE_HOSTED_CONSOLE as string | undefined
// `/admin` and every address under it on the hosted build are Cloud's
// operations pages, which stand apart from the machine gate so an operator
// with no machine or relay still reaches them (cloud/admin/AdminGate.tsx). The
// page itself decides which of its pages an address names, so a deep link and
// Back and Forward all land on it (`adminRoute` in cloud/admin/words.ts).
const operations = location.pathname === "/admin" || location.pathname.startsWith("/admin/")
if (declared && (location.pathname === "/help" || location.pathname.startsWith("/help/") || location.pathname === "/community" || location.pathname.startsWith("/community/"))) {
  void import("./support/HelpCenter.js").then(({ HelpCenter }) =>
    render(<HelpCenter declared={declared} />),
  ).catch(startupFailure)
} else if (declared && (location.pathname === "/join" || location.pathname === "/join/")) {
  // A browser with no account joining one machine by invitation (docs/browser-invite.md).
  void import("./cloud/JoinPage.js").then(({ JoinPage }) =>
    render(<JoinPage declared={declared} />),
  ).catch(startupFailure)
} else if (declared && operations) {
  void import("./cloud/admin/AdminGate.js").then(({ AdminGate }) =>
    // Session establishment registers a revocable viewer device. React's
    // development-only StrictMode effect replay must not register it twice.
    render(<AdminGate declared={declared} />),
  ).catch(startupFailure)
} else if (declared) {
  void import("./cloud/CloudGate.js").then(({ CloudGate }) =>
    render(
      <StrictMode>
        <CloudGate declared={declared} />
      </StrictMode>,
    ),
  ).catch(startupFailure)
} else {
  render(
    <StrictMode>
      <DoorGate />
    </StrictMode>,
  )
}
