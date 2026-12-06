// Clawdline's service worker. Its whole job is to be awake when the page is not.
//
// The worker is served `no-cache`, skips waiting, and claims open pages so an installed
// PWA can move off an old document. Navigations are fetched with `reload`; versioned
// modules and styles stay outside this handler.
self.addEventListener("install", function () { self.skipWaiting(); });

self.addEventListener("activate", function (event) {
    event.waitUntil(
        // Older builds used Cache Storage for notification traces and a second routing
        // record. Declarative Web Push made that record unnecessary, and replaying it
        // could reopen an old Session after the reader returned to the list. Delete every
        // cache left by those builds before claiming their pages.
        caches.keys()
            .then(function (names) {
                return Promise.all(names.map(function (name) {
                    return caches.delete(name);
                }));
            })
            .catch(function () {})
            .then(function () { return self.clients.claim(); })
    );
});

self.addEventListener("fetch", function (event) {
    if (event.request.mode !== "navigate") return;
    event.respondWith(
        fetch(event.request.url, { cache: "reload", credentials: "include" })
            .catch(function () { return fetch(event.request); })
    );
});

self.addEventListener("push", function (event) {
    var payload = {};
    try { payload = event.data ? event.data.json() : {}; } catch (e) {}

    // Declarative Web Push is also a valid legacy payload. Supporting the nested
    // notification here keeps Chrome and older Safari builds working while current
    // WebKit draws and navigates the notification without running this listener.
    var described = (payload.notification && typeof payload.notification === "object")
        ? payload.notification : payload;
    var destination = described.navigate || described.url || payload.url || "/";
    event.waitUntil(self.registration.showNotification(described.title || "Clawdline", {
        body: described.body || "",
        tag: described.tag || "clawdline",
        // A quiet replacement says a question no longer needs the person.
        renotify: !described.silent,
        silent: !!described.silent,
        icon: described.icon || "/icon-192.png",
        data: { url: destination }
    }));
});

// Current Apple platforms follow `notification.navigate` declaratively and do not depend
// on this handler. It remains the small compatibility road for browsers that deliver the
// same payload through the legacy Push API.
self.addEventListener("notificationclick", function (event) {
    var notification = event.notification || {};
    var url = (notification.data && notification.data.url) || "/";
    try {
        if (typeof notification.close === "function") notification.close();
    } catch (e) {}

    var targetPath = "/";
    try { targetPath = new URL(url, self.location.origin).pathname; } catch (e) {}

    event.waitUntil(clients.matchAll({ type: "window", includeUncontrolled: true })
        .then(function (list) {
            var chosen = null;
            for (var i = 0; i < list.length; i++) {
                var client = list[i];
                if (!("focus" in client)) continue;
                try {
                    var clientUrl = new URL(client.url, self.location.origin);
                    if (clientUrl.origin !== self.location.origin || clientUrl.pathname !== targetPath) continue;
                } catch (e) { continue; }
                if (!chosen) chosen = client;
                if (client.focused) {
                    chosen = client;
                    break;
                }
            }
            if (!chosen) return clients.openWindow(url);
            if (chosen.postMessage) {
                chosen.postMessage({ type: "navigate", url: url });
            }
            return Promise.resolve(chosen.focus())
                .catch(function () {})
                .then(function () {
                    if (!chosen.postMessage && chosen.navigate) {
                        return chosen.navigate(url).catch(function () {});
                    }
                });
        })
        .catch(function () { return clients.openWindow(url); }));
});
