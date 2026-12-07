/* --------------------------------------------------------------------------
   The install boundary for the hosted console

   A Home Screen app on iOS has storage isolated from Safari. Clawdline's device
   signing key and account content key are deliberately non-extractable CryptoKeys,
   so pairing in Safari and installing afterwards creates an app that cannot inherit
   either key. The only honest order is install -> open the PWA -> sign in -> scan.
   -------------------------------------------------------------------------- */

import { pairingError } from "./pairing.ts";

export type OnboardingScope = {
    navigator?: Partial<Pick<Navigator, "platform" | "userAgent" | "maxTouchPoints">> & { standalone?: boolean };
    matchMedia?: (query: string) => Pick<MediaQueryList, "matches">;
};
type DeviceMetadata = { kind: "browser" | "ios" | "android"; name: string };

const CLOUD_APP_ORIGIN = "https://app.clawdline.com";

export function isAppleTouchDevice(scope?: OnboardingScope | null) {
    scope = scope || {};
    let navigator = scope.navigator || {};
    let platform = navigator.platform || "";
    return /iP(hone|ad|od)/.test(platform)
        || (/Mac/.test(platform) && Number(navigator.maxTouchPoints || 0) > 1);
}

/**
 * The Clawdline iOS app's web view announces itself before any page script
 * runs (`window.clawdlineNative`, set by the shell's document-start script).
 * Its storage is its own, exactly as a Home Screen app's is, so it signs in
 * and pairs inside itself and must never be sent to install the PWA.
 */
export function isNativeAppShell(scope?: object | null) {
    const native = scope && "clawdlineNative" in scope ? scope.clawdlineNative : undefined;
    return !!native && typeof native === "object" && "platform" in native && native.platform === "ios";
}

export function isStandaloneWebApp(scope?: OnboardingScope | null) {
    scope = scope || {};
    let navigator = scope.navigator || {};
    if (isNativeAppShell(scope)) return true;
    if (navigator.standalone === true) return true;
    return typeof scope.matchMedia === "function"
        && scope.matchMedia("(display-mode: standalone)").matches === true;
}

/** install | pwa | browser — decided before any Cloud session/device is created. */
export function cloudOnboardingMode(scope?: OnboardingScope | null) {
    if (!isAppleTouchDevice(scope)) return "browser";
    return isStandaloneWebApp(scope) ? "pwa" : "install";
}

/** The name a device registered from the macOS app's Cloud tab starts with. */
export const CLAWDLINE_APP_DEVICE_NAME = "Clawdline App";

/** Safe, coarse labels for recovery; never sends a user-agent string to the control plane. */
export function cloudViewerDeviceMetadata(scope?: OnboardingScope | null): DeviceMetadata {
    scope = scope || {};
    let navigator = scope.navigator || {};
    let platform = String(navigator.platform || "");
    let userAgent = String(navigator.userAgent || "");
    if (/iPhone|iPod/i.test(platform)) return { kind: "ios", name: "iPhone" };
    if (/iPad/i.test(platform) || (/Mac/i.test(platform) && Number(navigator.maxTouchPoints || 0) > 1)) {
        return { kind: "ios", name: "iPad" };
    }
    if (/Android/i.test(platform + " " + userAgent)) return { kind: "android", name: "Android device" };
    let system = systemName(platform + " " + userAgent);
    // The macOS app's Cloud tab adds this word to its user agent
    // (`cloudAppUserAgentToken`, shell/darwin/Browser.swift), so the console's
    // setup progress can tell the app from a browser on the same machine.
    if (/(^|\s)ClawdlineApp\//.test(userAgent)) {
        return { kind: "browser", name: CLAWDLINE_APP_DEVICE_NAME + (system ? " · " + system : "") };
    }
    let browser = browserName(userAgent);
    return { kind: "browser", name: browser && system ? browser + " · " + system : "Web browser" };
}

/** The browser's family only; the version and the rest of the user agent stay here. */
function browserName(userAgent: string) {
    if (/Edg\//.test(userAgent)) return "Edge";
    if (/Firefox\/|FxiOS\//.test(userAgent)) return "Firefox";
    if (/Chrome\/|CriOS\//.test(userAgent)) return "Chrome";
    if (/Safari\//.test(userAgent)) return "Safari";
    return "";
}

function systemName(text: string) {
    if (/CrOS/.test(text)) return "ChromeOS";
    if (/Mac/.test(text)) return "macOS";
    if (/Win/.test(text)) return "Windows";
    if (/Linux/.test(text)) return "Linux";
    return "";
}

/** Extract the invitation locally. The camera frame and full URL never leave this device. */
export function pairingFragmentFromScan(value: unknown) {
    let raw = String(value || "").trim();
    if (raw.indexOf("#pair=") === 0) {
        if (raw.length === 6) throw pairingError("not_pairing_qr", "the QR has no pairing secret");
        return raw.slice(6);
    }
    let url;
    try { url = new URL(raw); } catch (error) {
        throw pairingError("not_pairing_qr", "this is not a Clawdline pairing QR");
    }
    if (url.origin !== CLOUD_APP_ORIGIN) {
        throw pairingError("wrong_pairing_origin", "the QR belongs to another site");
    }
    if (url.hash.indexOf("#pair=") !== 0 || url.hash.length === 6) {
        throw pairingError("not_pairing_qr", "this is not a Clawdline pairing QR");
    }
    return url.hash.slice(6);
}
