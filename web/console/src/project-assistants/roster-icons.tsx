const paths = {
  pin:"M6 2h8l-2 3v4l3 3H5l3-3V5L6 2Zm4 10v6",
  section:"M2 8l3-4h10l3 4v7a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V8Zm0 1h5l1 3h4l1-3h5",
  read:"m3 10 4 4 9-9",
  edit:"M10 4H4v12h12v-6M8 12l1-4 7-6 2 2-7 7-3 1Z",
  copy:"M7 7h10v10H7V7ZM3 13V3h10",
  renew:"M5 8a6 6 0 1 1-1 5M5 2v6h6",
  lead:"m10 2.5 2.3 4.8 5.2.7-3.8 3.7.9 5.2-4.6-2.5-4.6 2.5.9-5.2L2.5 8l5.2-.7L10 2.5Z",
  hide:"M2 10s3-5 8-5 8 5 8 5-3 5-8 5-8-5-8-5ZM3 3l14 14",
  delete:"M3 5h14M7 5V3h6v2M5 5l1 12h8l1-12M8.5 8v6m3-6v6",
} as const

export function rosterIcon(name:keyof typeof paths) {
  return <svg viewBox="0 0 20 20" width="18" height="18" fill="none" stroke="currentColor" strokeWidth="1.55" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d={paths[name]}/></svg>
}

/** The marks before the details tab's section titles: one line weight and size, so no block
 *  reads as more important than its neighbours. Later's alarm clock rings, unlike the plain
 *  clock each follow-up card shows for its own time. */
const sectionPaths = {
  servers:"M3 4h14v12H3V4Zm3 4 2 2-2 2m4 0h4",
  threads:"M2 10h3l2.5-5 4 10 2.5-5H18",
  queue:"M6 3h8M6 17h8M7 3c0 3.5 6 3.5 6 7s-6 3.5-6 7m6-14c0 3.5-6 3.5-6 7s6 3.5 6 7",
  later:"M10 5a6 6 0 1 0 0 12 6 6 0 0 0 0-12Zm0 3v3l2 1.5M2.5 5.5 5 3m12.5 2.5L15 3",
  routines:"M4.5 8.5A6 6 0 0 1 15 6m0-3v3h-3m3.5 5.5A6 6 0 0 1 5 14m0 3v-3h3",
  recent:"M3 4h14v4H3V4Zm1.5 4v8h11V8M8 11h4",
} as const
export type SectionIconName = keyof typeof sectionPaths

export function SectionIcon({name}:{name:SectionIconName}) {
  return <svg className="pa-section-icon" viewBox="0 0 20 20" width="16" height="16" fill="none" stroke="currentColor" strokeWidth="1.55" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false"><path d={sectionPaths[name]}/></svg>
}

/** The back arrow drawn inside a round header button, centred by its own box
 *  rather than by where a text glyph happens to sit on its baseline. */
export function BackChevron() {
  return <svg viewBox="0 0 16 16" width="20" height="20" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M10 3.5L5.5 8l4.5 4.5"/></svg>
}
