// Compatibility re-export for legacy/js internal consumers; modern console
// modules import directly from src/lib/failure-text.ts.
export {
  describeFailure,
  failureSentence,
  unansweredSentence,
  failureOpener,
  bindFailureLine,
} from "../../../lib/failure-text.ts";
