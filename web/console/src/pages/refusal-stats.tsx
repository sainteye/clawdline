import { lazy, Suspense, useEffect, useState } from "react"
import type { PageModule } from "./types.js"

const RefusalStatsView = lazy(() => import("./refusal-stats/RefusalStatsView.js"))

function RefusalStatsPage({ shown }: { shown: boolean }) {
  const [opened, setOpened] = useState(false)
  useEffect(() => {
    if (shown) setOpened(true)
  }, [shown])
  if (!shown && !opened) return null
  return (
    <Suspense fallback={null}>
      <RefusalStatsView shown={shown} />
    </Suspense>
  )
}

export const page: PageModule = { id: "refusal-stats", Component: RefusalStatsPage }
