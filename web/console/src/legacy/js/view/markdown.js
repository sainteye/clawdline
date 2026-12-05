// Compatibility re-export for legacy/js internal consumers; modern console
// modules import directly from src/lib/markdown.ts.
export {
  richText,
  codeBlockHTML,
  copyCodeBlock,
  inlineMd,
} from "../../../lib/markdown.ts";
