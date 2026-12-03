// Drawn icons for buttons whose whole content is a symbol. A text character such
// as "×" or "↑" sits on its font's baseline, so its height and centre change with
// the font: on iOS several looked visibly off centre. These sit on a 16-unit
// square, size with the button's font (1em) and centre themselves.
// tools/check-glyph-buttons.mjs refuses a button whose content is only a symbol.

export type ControlIconName =
  | "close" | "plus" | "minus" | "arrowUp" | "arrowDown" | "refresh" | "more" | "info"
  | "external" | "backspace" | "reply" | "image" | "alert" | "at" | "play"

interface Shape { d: string; fill?: boolean; width?: number }

export const controlIconShapes: Record<ControlIconName, Shape> = {
  close: { d: "M4 4l8 8M12 4l-8 8" },
  plus: { d: "M8 3.5v9M3.5 8h9" },
  minus: { d: "M3.5 8h9" },
  arrowUp: { d: "M8 13V3M3.5 7.5 8 3l4.5 4.5" },
  arrowDown: { d: "M8 3v10M3.5 8.5 8 13l4.5-4.5" },
  refresh: { d: "M12.8 9.2A5 5 0 1 1 11.5 4.4M12.5 2.5v2.5H10" },
  more: { d: "M3.5 8h.01M8 8h.01M12.5 8h.01", width: 2.6 },
  info: { d: "M8 14.25A6.25 6.25 0 1 0 8 1.75a6.25 6.25 0 0 0 0 12.5ZM8 7.25v4M8 4.75h.01", width: 1.5 },
  external: { d: "M6 3.5h6.5V10M12.5 3.5l-8.5 8.5" },
  backspace: { d: "M6 3.5h7.5v9H6L2 8ZM8 6.25l3.25 3.5M11.25 6.25 8 9.75", width: 1.5 },
  reply: { d: "M4 3v5.5h8.5M10 6l2.5 2.5L10 11" },
  image: { d: "M3 3.5h10v9H3ZM3 10.5l3-3 2.5 2.5 1.5-1.5 3 3M10.25 6.25h.01", width: 1.4 },
  alert: { d: "M8 3.5v6M8 12.5h.01", width: 2 },
  at: { d: "M10.5 8a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0Zm0 0v1a1.75 1.75 0 0 0 3.5 0V8A6 6 0 1 0 11 13.2", width: 1.4 },
  play: { d: "M5 3.25v9.5L12.75 8Z", fill: true },
}

/** The same icon as markup, for code that builds HTML strings. */
export function controlIconHTML(name: ControlIconName, className = ""): string {
  const shape = controlIconShapes[name]
  const paint = shape.fill ? 'fill="currentColor" stroke="none"' : `fill="none" stroke="currentColor" stroke-width="${shape.width ?? 1.8}" stroke-linecap="round" stroke-linejoin="round"`
  return `<svg class="control-icon${className ? " " + className : ""}" width="1em" height="1em" viewBox="0 0 16 16" ${paint} aria-hidden="true" focusable="false"><path d="${shape.d}"></path></svg>`
}
