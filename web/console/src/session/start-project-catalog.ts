import type { StartPlacesAnswer } from "../legacy/start-bridge.js"

export function startProjectCatalog(answer: StartPlacesAnswer) {
  const recent = answer?.places ?? []
  const catalog = answer?.project_catalog
  if (!catalog) return { recent, projects: recent, unavailable: false }
  if (catalog.unavailable) return { recent, projects: [], unavailable: true }
  // The catalog owns membership and labels. Recent observations supply
  // artwork, setup state and a fresher canonical identity when available.
  const recentByID = new Map(recent.map(place => [place.id, place]))
  const projects = catalog.places.map(place => {
    const observation = recentByID.get(place.id)
    return { ...observation, ...place, projectId: observation?.projectId ?? place.projectId }
  })
  return { recent, projects, unavailable: false }
}
