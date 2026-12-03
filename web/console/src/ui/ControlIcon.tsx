import { controlIconShapes, type ControlIconName } from "./control-icon.js"

/** A drawn button symbol that stays centred whatever the font; see control-icon.ts. */
export function ControlIcon({ name, className = "" }: { name: ControlIconName; className?: string }) {
  const shape = controlIconShapes[name]
  return <svg className={className ? `control-icon ${className}` : "control-icon"} width="1em" height="1em" viewBox="0 0 16 16"
    {...(shape.fill ? { fill: "currentColor", stroke: "none" } : { fill: "none", stroke: "currentColor", strokeWidth: shape.width ?? 1.8, strokeLinecap: "round" as const, strokeLinejoin: "round" as const })}
    aria-hidden="true" focusable="false"><path d={shape.d} /></svg>
}
