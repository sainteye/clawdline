import { createFile } from "mp4box";
import { VIDEO_MAX_BYTES } from "../pages/documents/document-links.ts";

export function videoFormatError() {
    return Object.assign(new Error("The video could not be prepared for streaming."), { code: "video_format_unsupported" });
}
function active(signal) {
    if (signal?.aborted) throw new DOMException("Aborted", "AbortError");
}

function playbackTracks(file, movie, options) {
    const tracks = movie.tracks.filter(track => track.type === "video" || (!options.videoOnly && track.type === "audio"));
    if (!options.audio) return tracks;
    const audio = tracks.filter(track => track.type === "audio");
    if (audio.length < 2) return tracks;
    // Some media sources can only accept one audio buffer. Respect the
    // movie's enabled track unless the viewer chose another.
    const choices = audio.map(track => {
        const {start, tkhd} = file.getTrackById(track.id);
        return {name: track.name || "", start, flags: tkhd.flags, flagByte: tkhd.start + tkhd.hdr_size - 1};
    });
    const enabled = choices.findIndex(track => track.flags & 1);
    const index = options.audio.audioIndex ?? Math.max(0, enabled);
    if (!audio[index]) throw videoFormatError();
    options.audio.onAudio?.(choices, index);
    return tracks.filter(track => track.type !== "audio" || track === audio[index]);
}

// Reject impossible sample extents before the remuxer allocates data.
function checkSampleExtents(file, tracks, total) {
    let mediaBytes = 0;
    for (const track of tracks) for (const sample of file.getTrackById(track.id).samples) {
        if (!Number.isSafeInteger(sample.size) || sample.size < 0 || !Number.isSafeInteger(sample.offset) ||
            sample.offset < 0 || sample.offset + sample.size > total) throw videoFormatError();
        mediaBytes += sample.size;
        if (mediaBytes > total) throw videoFormatError();
    }
}

/** The caller validates each response against its own source and pinned revision. */
export function mp4Stream(first, chunkSize, maxBytes, read, options = {}) {
    options.progress?.(Math.floor(first.bytes.length * 100 / first.total));
    let started = false;
    return { media_type: "video/mp4", byte_count: first.total,
        async stream(sink) {
            if (started) throw videoFormatError();
            started = true;
            const file = createFile(false);
            // Metadata discovery may jump over mdat to a tail moov. Reuse those
            // authenticated chunks when feeding media, rather than downloading twice.
            const held = new Map([[0, first.bytes]]);
            let requested = first.bytes.length, received = requested;
            let info, parseError, batch = [], batchBytes = 0, replay;
            const get = async (offset) => {
                active(options.signal);
                if (held.has(offset)) return held.get(offset);
                const count = Math.min(chunkSize, first.total - offset);
                if (requested + count > (options.byteBudget ?? maxBytes))
                    throw Object.assign(new Error("Video preview read budget exhausted"), { code: "video_preview_unavailable" });
                requested += count;
                const answer = await read(offset);
                active(options.signal);
                if (answer.total !== first.total || answer.bytes.length !== count) throw videoFormatError();
                replay?.set(answer.bytes, offset);
                received += answer.bytes.length;
                options.progress?.(Math.floor(received * 100 / first.total));
                return answer.bytes;
            };
            const append = (bytes, offset) => {
                const buffer = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
                buffer.fileStart = offset;
                const next = file.appendBuffer(buffer);
                if (parseError) throw videoFormatError();
                return next;
            };
            file.onError = () => { parseError = true; };
            file.onReady = (movie) => { info = movie; };
            try {
                let offset = 0;
                while (!info) {
                    const bytes = await get(offset);
                    held.set(offset, bytes);
                    const next = append(bytes, offset);
                    if (info) break;
                    const at = Math.max(offset + chunkSize, Math.floor(next / chunkSize) * chunkSize);
                    if (!Number.isSafeInteger(at) || at <= offset || at >= first.total) throw videoFormatError();
                    offset = at;
                }
                const tracks = playbackTracks(file, info, options);
                const duration = info.duration / info.timescale;
                if (!tracks.some(track => track.type === "video") || !Number.isFinite(duration) || duration <= 0) throw videoFormatError();
                checkSampleExtents(file, tracks, first.total);
                file.onReady = undefined;
                file.discardMdatData = false;
                file.onSegment = (id, _user, buffer, sample) => {
                    batchBytes += buffer.byteLength;
                    if (batchBytes > VIDEO_MAX_BYTES) throw videoFormatError();
                    batch.push({ id, buffer });
                    file.releaseUsedSamples(id, sample);
                };
                // Emit complete samples immediately; the decoder retains keyframe order.
                for (const track of tracks) file.setSegmentOptions(track.id, null, { nbSamples: 1, rapAlignement: false });
                const initial = file.initializeSegmentation("per-track");
                const startAt = options.startTime ?? duration * (options.startFraction ?? 0);
                // A complete comparison can switch tracks locally. Do not keep
                // an extra copy of single-track movies, large files or seeks.
                if (options.audio?.complete && !startAt && info.audioTracks.length > 1 && first.total <= VIDEO_MAX_BYTES) {
                    replay = new Uint8Array(first.total);
                    for (const [offset, bytes] of held) replay.set(bytes, offset);
                }
                await sink.initialize(initial.map(part => ({ id: part.id, buffer: part.buffer,
                    mime: `${tracks.find(track => track.id === part.id).type}/mp4; codecs="${tracks.find(track => track.id === part.id).codec}"` })), duration, startAt);
                active(options.signal);
                const start = file.seek(startAt, true);
                if (!Number.isSafeInteger(start.offset) || start.offset < 0 || start.offset >= first.total) throw videoFormatError();
                file.start();
                const drain = async () => {
                    if (!batch.length) return;
                    const parts = joinFragments(batch);
                    batch = []; batchBytes = 0;
                    await sink.append(parts);
                    active(options.signal);
                };
                await feedMedia(start.offset, chunkSize, first.total, options, get, held, append, drain);
                file.flush();
                if (parseError) throw videoFormatError();
                await drain();
                if (replay && received === first.total) await options.audio.complete(replay);
                await sink.finish();
            } finally {
                file.stop();
                file.onSegment = undefined;
                held.clear(); batch = [];
                // No parser, queued segment or decrypted chunk survives this transfer.
            }
        },
    };
}

function joinFragments(batch) {
    const groups = new Map();
    for (const part of batch) {
        if (!groups.has(part.id)) groups.set(part.id, []);
        groups.get(part.id).push(new Uint8Array(part.buffer));
    }
    const parts = [...groups].map(([id, chunks]) => {
        const joined = new Uint8Array(chunks.reduce((size, chunk) => size + chunk.byteLength, 0));
        let at = 0;
        for (const chunk of chunks) { joined.set(chunk, at); at += chunk.byteLength; }
        return { id, buffer: joined.buffer };
    });
    return parts;
}

async function feedMedia(start, chunkSize, total, options, get, held, append, drain) {
    // Only the media pass reads ahead. Keep at most one download window
    // outstanding, even when the decoder is slower than the network.
    const pending = [];
    let failedRead;
    let next = Math.floor(start / chunkSize) * chunkSize;
    for (let offset = next; offset < total; offset += chunkSize) {
        active(options.signal);
        if (failedRead) throw failedRead;
        while (pending.length < (options.concurrency ?? 1) && next < total) {
            const request = get(next);
            // A later chunk can fail before its turn to be consumed.
            request.catch(error => { failedRead ??= error; });
            pending.push(request);
            next += chunkSize;
        }
        const bytes = await pending.shift();
        active(options.signal);
        if (failedRead) throw failedRead;
        held.delete(offset);
        append(bytes, offset);
        await drain();
    }
}
