import { useLayoutEffect, useRef } from "react"

/** Follow the console's measured viewport when WebKit retains a fixed window's old inherited size. */
export function useBotsWindowViewport(opened: boolean) {
  const panel = useRef<HTMLElement>(null)
  useLayoutEffect(() => {
    const window = panel.current
    if (!window) return
    const root = document.documentElement
    const position = () => {
      window.style.top = root.style.getPropertyValue("--vvt") || "0px"
      window.style.maxHeight = root.style.getPropertyValue("--vvh")
    }
    let frame = 0
    const observer = new MutationObserver(() => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(position)
    })
    observer.observe(root, { attributeFilter: ["style"] })
    position()
    return () => { observer.disconnect(); cancelAnimationFrame(frame) }
  }, [opened])
  return panel
}
