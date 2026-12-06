import type { ReactNode } from "react"
import { SectionIcon, type SectionIconName } from "./roster-icons"
import "./info-section.css"

/** One block of a Bot's details: a title row above its content. The block's own gap is the only
 *  space between the two, so no rule on the title or on the content can close or widen it. */
export function InfoSection({icon, title, count, action, className, label, children}: {
  icon: SectionIconName; title: string; count?: string; action?: ReactNode
  className?: string; label?: string; children: ReactNode
}) {
  return <section className={className ? `pa-section ${className}` : "pa-section"} aria-label={label}>
    <header className="pa-section-head">
      <h3 className="pa-section-title"><SectionIcon name={icon}/>{title}{count && <> <small>{count}</small></>}</h3>
      {action}
    </header>
    {children}
  </section>
}
