import { lazy, Suspense, useState } from "react"
import type { PageModule } from "./types.js"

const SlowRequestsView = lazy(() => import("./slow-requests/SlowRequestsView.js"))

function SlowRequestsPage({ shown }: { shown: boolean }) {
  const [opened, setOpened] = useState(false)
  if (shown && !opened) setOpened(true)
  if (!shown && !opened) return null
  return (
    <Suspense fallback={null}>
      <SlowRequestsView shown={shown} />
    </Suspense>
  )
}

export const page: PageModule = { id: "slow-requests", Component: SlowRequestsPage }
