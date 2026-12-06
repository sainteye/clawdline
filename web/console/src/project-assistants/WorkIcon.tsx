import type { WorkTone } from "./work-event"

// The shape carries the meaning; only done, failed and waiting-for-you add color.
const paths: Record<WorkTone, string> = {
  done: "M3.5 8.5l3 3 6-7",
  failed: "M8 2a6 6 0 1 1 0 12A6 6 0 0 1 8 2zM6 6l4 4M10 6l-4 4",
  you: "M8 2.5a2.5 2.5 0 1 1 0 5 2.5 2.5 0 0 1 0-5zM3 14c.8-3 2.6-4.5 5-4.5s4.2 1.5 5 4.5",
  running: "M8 2a6 6 0 1 1-6 6",
  queued: "",
  review: "M4.5 2h7M4.5 14h7M5 2c0 3.5 6 4 6 6s-6 2.5-6 6M11 2c0 3.5-6 4-6 6s6 2.5 6 6",
  reminder: "M8 2a6 6 0 1 1 0 12A6 6 0 0 1 8 2zM8 4.5V8l2.5 1.5",
  blocked: "M4.5 7h7a1 1 0 0 1 1 1v5a1 1 0 0 1-1 1h-7a1 1 0 0 1-1-1V8a1 1 0 0 1 1-1zM5.5 7V5a2.5 2.5 0 0 1 5 0v2",
  unknown: "M8 2a6 6 0 1 1 0 12A6 6 0 0 1 8 2zM6.3 6.2a1.8 1.8 0 1 1 2.4 1.7c-.5.2-.7.6-.7 1.1M8 11.3h.01",
  neutral: "M4 1.5h5l3 3v10H4zM9 1.5v3h3",
}

export function WorkIcon({ tone, size = 15 }: { tone: WorkTone; size?: number }) {
  return <svg className="pa-work-icon" data-tone={tone} viewBox="0 0 16 16" width={size} height={size} fill="none"
    stroke="currentColor" strokeWidth={tone === "done" ? 2 : 1.7} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
    {tone === "queued" ? <circle cx="8" cy="8" r="5.5" strokeDasharray="2 2.4"/> : <path d={paths[tone]}/>}
  </svg>
}
