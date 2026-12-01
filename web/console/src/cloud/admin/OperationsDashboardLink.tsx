import { supportWord } from "../../support/words.js"
import type { ReactNode } from "react"
import { SidebarIcon } from "../../SidebarIcon.js"
import { nextWord } from "../../next-strings.js"
import type { Attention } from "./health/attention.js"

/** Discovery only: every operations read still rechecks superuser authority in Cloud. The
 *  dashboard opens the overview directly and the reach page comes last; nobody else sees the
 *  section at all. */
export function AdministratorSection({ allowed, children }: { allowed: boolean; attention?: Attention | null; children?: ReactNode }) {
  if (!allowed) return null
  return <section className="sidebar-group" aria-label={nextWord("sidebarAdministrator")}>
    <h2>{nextWord("sidebarAdministrator")}</h2>
    <a className="sidebar-item" id="nav-admin-dashboard" href="/admin">
      <SidebarIcon name="usage" />{nextWord("adminDashboardNav")}
    </a>
    <a className="sidebar-item" href="/help/admin"><SidebarIcon name="verify" />{supportWord("inbox")}</a>
    {children}
  </section>
}
