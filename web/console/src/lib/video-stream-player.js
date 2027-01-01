export class VideoDecoderError extends Error {
    code = "video_format_unsupported";
}

/** Trusted native controls. MP4 bytes are decoder input, never HTML or script. */
export function mountStreamingVideo(element, answer, errorText, events = {}) {
    const doc = element.ownerDocument, win = doc.defaultView;
    const video = doc.createElement("video");
    video.className = "document-video";
    video.setAttribute("aria-label", answer.path);
    video.controls = true; video.playsInline = true; video.preload = "auto";
    video.disableRemotePlayback = true;
    if (events.poster) video.poster = events.poster;
    const error = doc.createElement("p");
    error.className = "document-video-error"; error.setAttribute("role", "alert"); error.hidden = true;
    const lifetime = new AbortController();
    let source, url, closed = false, failed = false, positioned = false, seekAt = 0;
    const buffers = new Map();
    const refusal = () => new VideoDecoderError(errorText);
    const fail = caught => {
        if (closed || failed) return;
        failed = true;
        lifetime.abort(); video.pause();
        error.textContent = errorText; error.hidden = false;
        events.error?.(caught);
    };
    const until = eventWaiter(lifetime, refusal);
    video.addEventListener("error", () => fail(refusal()), { signal: lifetime.signal });
    video.addEventListener("loadedmetadata", () => {
        if (video.videoWidth && video.videoHeight) video.style.aspectRatio = video.videoWidth + " / " + video.videoHeight;
    }, { signal: lifetime.signal });
    const playable = () => {
        if (events.seekToPosterTime && (!positioned || video.seeking)) return;
        events.playable?.(video);
    };
    video.addEventListener("loadeddata", playable, { signal: lifetime.signal });
    video.addEventListener("canplay", playable, { signal: lifetime.signal });
    // WebKit may emit canplay while a paused seek is still pending.
    if (!events.seekToPosterTime) video.addEventListener("seeked", playable, { signal: lifetime.signal });
    video.addEventListener("playing", () => events.playing?.(), { signal: lifetime.signal });
    video.addEventListener("waiting", () => events.waiting?.(), { signal: lifetime.signal });
    video.addEventListener("pause", () => events.paused?.(), { signal: lifetime.signal });
    element.replaceChildren(video, error);
    const sink = {
        async initialize(tracks, duration, startAt = 0) {
            seekAt = startAt;
            if (source) {
                // A new seek pass uses the same immutable tracks and native controls.
                for (const buffer of buffers.values()) if (source.readyState === "open") buffer.abort();
                return;
            }
            const Media = win.ManagedMediaSource || win.MediaSource;
            if (!Media || tracks.some(track => !Media.isTypeSupported(track.mime))) throw refusal();
            source = new Media();
            await until(source, "sourceopen", () => {
                url = win.URL.createObjectURL(source); video.src = url; video.load();
            });
            source.duration = duration;
            // Declare both tracks before either initialization segment reaches the decoder.
            try {
                for (const track of tracks) buffers.set(track.id, source.addSourceBuffer(track.mime));
            } catch { throw refusal(); }
            for (const track of tracks) await until(buffers.get(track.id), "updateend", () => buffers.get(track.id).appendBuffer(track.buffer));
        },
        async append(parts) {
            for (const part of parts) {
                const buffer = buffers.get(part.id);
                await until(buffer, "updateend", () => buffer.appendBuffer(part.buffer));
            }
            // A poster starts at a later random-access frame. Decode that
            // buffered time before requesting more source bytes.
            if (events.seekToPosterTime && !positioned && video.buffered.length &&
                video.buffered.start(0) <= seekAt && video.buffered.end(0) > seekAt) {
                // Keyframes can coincide with scene transitions. Decode through
                // the requested time instead of capturing the preceding keyframe.
                await until(video, "seeked", () => { positioned = true; video.currentTime = seekAt; });
                playable();
            }
            if (lifetime.signal.aborted) throw new DOMException("Aborted", "AbortError");
        },
        async finish() { source.endOfStream(); },
    };
    streamPlayback(video, answer, sink, lifetime, events, fail);
    return () => {
        if (closed) return;
        closed = true; lifetime.abort();
        video.pause(); video.removeAttribute("src"); video.load();
        if (url) win.URL.revokeObjectURL(url);
        buffers.clear(); source = null;
        element.replaceChildren();
    };
}

function eventWaiter(lifetime, refusal) {
    return (target, name, action) => new Promise((resolve, reject) => {
        if (lifetime.signal.aborted) { reject(new DOMException("Aborted", "AbortError")); return; }
        const clean = () => {
            target.removeEventListener(name, success); target.removeEventListener("error", bad);
            lifetime.signal.removeEventListener("abort", cancel);
        };
        const success = () => { clean(); resolve(); };
        const bad = () => { clean(); reject(refusal()); };
        const cancel = () => { clean(); reject(new DOMException("Aborted", "AbortError")); };
        target.addEventListener(name, success, { once: true });
        target.addEventListener("error", bad, { once: true });
        lifetime.signal.addEventListener("abort", cancel, { once: true });
        try { action(); } catch { clean(); reject(refusal()); }
    });
}

function streamPlayback(video, answer, sink, lifetime, events, fail) {
    let pass, running = Promise.resolve(), passStart = 0;
    lifetime.signal.addEventListener("abort", () => pass?.abort(), { once: true });
    const playFrom = time => {
        passStart = time;
        pass?.abort();
        const current = pass = new AbortController();
        // Serialize seeks behind any in-flight SourceBuffer append. Superseded
        // reads are cancelled immediately and cannot finish the new pass.
        running = running.then(async () => {
            if (current.signal.aborted) return;
            try {
                await answer.stream(sink, time, current.signal);
                if (!current.signal.aborted) events.ready?.();
            } catch (caught) {
                if (!current.signal.aborted) fail(caught);
            }
        });
    };
    if (answer.seekable) video.addEventListener("seeking", () => {
        const time = video.currentTime;
        if (!Number.isFinite(video.duration) || !Number.isFinite(time) || time >= video.duration) return;
        // An earlier buffered island may end at a gap left by a forward
        // seek. Resume fetching there even when the first frame is present.
        for (let i = 0; i < video.buffered.length; i++) {
            if (video.buffered.start(i) <= time && time < video.buffered.end(i)) {
                if (time < passStart && video.buffered.end(i) < passStart) playFrom(time);
                return;
            }
        }
        events.waiting?.();
        playFrom(time);
    }, { signal: lifetime.signal });
    playFrom(0);
}
