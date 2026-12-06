// Re-export the typed viewer health hook so legacy JS and modern TS share one observer singleton.
export {
  installViewerHealthObserver,
  viewerHealthBegin,
  viewerHealthFailed,
  classifyViewerError,
} from "../../../cloud/viewer-health-hook.ts"
