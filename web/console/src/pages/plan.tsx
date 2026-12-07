import { useLayoutEffect, useRef, type MouseEvent } from "react"
import type { PageModule } from "./types.js"
import { bindPlan, type PlanPage } from "./plan/plan-model.js"
import { useCloudAccount } from "../cloud/account-context.js"
import sectionMarkup from "./plan/section.html?raw"
import "./plan/offers.css"
import { bindPromoForm } from "./plan/promo.js"
import "./plan/promo.css"

/**
 * React owns the section and its route. The Plan controller owns the
 * markup inside it, including the entitlement wait after checkout returns.
 */
function PlanPageView({ shown }: { shown: boolean }) {
  const account = useCloudAccount()
  const page = useRef<PlanPage | null>(null)
  const boundOrigin = useRef<string | null>(null)
  const entered = useRef(false)
  const checkoutReturn = useRef(location.pathname === "/billing/done")
  const unbindPromo = useRef<(() => void) | null>(null)

  // effect-exception(other): Enters the Plan controller after catalog boot. The controller owns the section's DOM.
  useLayoutEffect(() => {
    const origin = account?.apiOrigin ?? null
    if (!page.current || boundOrigin.current !== origin) {
      unbindPromo.current?.()
      page.current?.leave()
      page.current = bindPlan(document, origin)
      boundOrigin.current = origin
      entered.current = false
    }
    if (!shown) {
      page.current?.leave()
      entered.current = false
      return
    }
    const returning = !!account && checkoutReturn.current
    if (returning) history.replaceState(history.state, "", "/#page=plan")
    if (entered.current) return
    // On a cold start the controller paints after the catalog is ready.
    const arrive = () => {
      if (!shown || entered.current) return
      unbindPromo.current?.()
      unbindPromo.current = bindPromoForm(document, origin, async () => {
        await page.current?.enter()
      })
      entered.current = true
      checkoutReturn.current = false
      void page.current?.enter({ returning })
      document.getElementById("plan-title")?.focus({ preventScroll: true })
    }
    const root = document.documentElement
    if (!root.classList.contains("booting")) {
      arrive()
      return
    }
    const watch = new MutationObserver(() => {
      if (root.classList.contains("booting")) return
      watch.disconnect()
      arrive()
    })
    watch.observe(root, { attributes: true, attributeFilter: ["class"] })
    return () => watch.disconnect()
  }, [shown, account?.apiOrigin])

  return (
    <section
      className="page page-plan"
      id="plan"
      data-page-view="plan"
      aria-labelledby="plan-title"
      hidden={!shown}
      onClick={followPageLink}
      dangerouslySetInnerHTML={{ __html: sectionMarkup }}
    />
  )
}

/** `core/pages.js`'s delegate for the close button, which names its page in `data-page-to`. */
function followPageLink(ev: MouseEvent<HTMLElement>): void {
  const node = (ev.target as Element).closest?.("[data-page-to]")
  if (!node || !ev.currentTarget.contains(node)) return
  const name = node.getAttribute("data-page-to")
  const row = document.querySelector<HTMLButtonElement>(`#sidebar [data-page-to="${name}"]`)
  if (!row || row.disabled) return
  ev.preventDefault()
  row.click()
}

export const page: PageModule = { id: "plan", Component: PlanPageView }
