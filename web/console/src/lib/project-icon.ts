type IconCanvas = HTMLCanvasElement & { _iconGeneration?: object; _iconKey?: string | null; _iconDrawn?: boolean }
type ProjectIcon = { svg?: string; cells?: unknown[] } | null | undefined

/** Project marks fit the existing eight-cell slot, regardless of input size. */
function dpr() { return Math.max(1, Math.min(3, window.devicePixelRatio || 1)); }

export function drawIcon(canvas: IconCanvas, icon: ProjectIcon, cellPx: number) {
  // Any replacement invalidates a pending image decode, including an empty mark.
  const generation = {};
  canvas._iconGeneration = generation;
  const ratio = dpr();
  const side = 8 * cellPx;
  if (icon && icon.svg) {
    const doc = new DOMParser().parseFromString(icon.svg, "image/svg+xml");
    const root = doc.documentElement;
    if (root.localName !== "svg" || doc.querySelector("parsererror")) return clear(canvas);
    root.setAttribute("xmlns", "http://www.w3.org/2000/svg");
    root.setAttribute("width", String(side));
    root.setAttribute("height", String(side));
    root.setAttribute("preserveAspectRatio", "xMidYMid meet");
    size(canvas, side, side, ratio);
    canvas.style.imageRendering = "auto";
    const image = new Image();
    image.onload = function () {
      if (canvas._iconGeneration !== generation) return;
      const g = canvas.getContext("2d")!;
      g.clearRect(0, 0, canvas.width, canvas.height);
      g.drawImage(image, 0, 0, canvas.width, canvas.height);
    };
    image.onerror = function () {
      if (canvas._iconGeneration === generation) {
        clear(canvas);
        canvas._iconKey = null;
      }
    };
    // Image context disables scripting and external subresources. Never insert
    // the supplied SVG into the document, even when it came from an older peer.
    image.src = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(new XMLSerializer().serializeToString(root));
    return true;
  }
  const cells = icon && icon.cells;
  if (!Array.isArray(cells) || !cells.length || cells.length > 64) return clear(canvas);
  const rows = cells.length;
  let cols = 0;
  for (const row of cells) {
    if (!Array.isArray(row)) return clear(canvas);
    cols = Math.max(cols, row.length);
  }
  if (!cols || cols > 64) return clear(canvas);
  const unit = Math.min(cellPx, side / cols, side / rows);
  size(canvas, cols * unit, rows * unit, ratio);
  canvas.style.imageRendering = "pixelated";
  const g = canvas.getContext("2d")!;
  g.imageSmoothingEnabled = false;
  g.clearRect(0, 0, canvas.width, canvas.height);
  for (const [y, row] of (cells as unknown[][]).entries()) {
    for (const [x, color] of row.entries()) {
      if (!/^#[0-9a-f]{6}$/i.test(String(color || ""))) continue;
      g.fillStyle = color as string;
      const left = Math.round(x * canvas.width / cols), top = Math.round(y * canvas.height / rows);
      g.fillRect(left, top, Math.round((x + 1) * canvas.width / cols) - left,
        Math.round((y + 1) * canvas.height / rows) - top);
    }
  }
  return true;
}

function size(canvas: HTMLCanvasElement, width: number, height: number, ratio: number) {
  canvas.width = Math.max(1, Math.round(width * ratio));
  canvas.height = Math.max(1, Math.round(height * ratio));
  canvas.style.width = width + "px";
  canvas.style.height = height + "px";
}

function clear(canvas: HTMLCanvasElement) {
  canvas.width = canvas.height = 0;
  canvas.style.width = canvas.style.height = "";
  return false;
}

export function drawIconOnce(canvas: IconCanvas, icon: ProjectIcon, cellPx: number) {
  const key = JSON.stringify([icon || null, cellPx, dpr()]);
  if (canvas._iconKey === key) return canvas._iconDrawn!;
  const drew = drawIcon(canvas, icon, cellPx);
  canvas._iconKey = key;
  canvas._iconDrawn = drew;
  return drew;
}
