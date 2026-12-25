import { mp4Stream, videoFormatError } from "../../../lib/mp4-stream.js";
import { VIDEO_CHUNK_BYTES, VIDEO_MAX_BYTES, normalizeDocumentLocator, isVideoPath } from "../../../pages/documents/document-links.ts";
import { videoChunkAnswer } from "./video.js";

function active(signal) {
    if (signal?.aborted) throw new DOMException("Aborted", "AbortError");
}

/** The same authorized chunks, remuxed locally; no media server or public URL. */
export async function openVideoStream(wanted, readChunk, options = {}) {
    const locator = normalizeDocumentLocator(wanted);
    if (!isVideoPath(locator.path)) throw videoFormatError();
    active(options.signal);
    const first = videoChunkAnswer(locator, 0, "", await readChunk(0, ""));
    active(options.signal);
    return { ...locator, ...mp4Stream(first, VIDEO_CHUNK_BYTES, VIDEO_MAX_BYTES, async offset =>
        videoChunkAnswer(locator, offset, first.revision, await readChunk(offset, first.revision)), options) };
}
