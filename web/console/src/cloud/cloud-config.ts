export interface CloudConfig {
    appOrigin: string;
    apiOrigin: string;
    relayURL: string;
    build: string;
    strings: Record<string, string>;
}

export type BootError = Error & { code: string; terminal: boolean; details?: object; status?: number };

export function bootError(code: string, message?: string, options?: {
    terminal?: boolean; details?: unknown; status?: number;
}): BootError {
    const error: BootError = Object.assign(new Error(message || code), {
        code, terminal: options?.terminal === true
    });
    if (options?.details && typeof options.details === "object") error.details = options.details;
    if (Number.isSafeInteger(options?.status)) error.status = options?.status;
    return error;
}

export function errorCode(error: unknown): string | undefined {
    return error && typeof error === "object" && "code" in error && typeof error.code === "string"
        ? error.code : undefined;
}

/**
 * The build declaration, or null.
 *
 * Every field is required and checked here rather than where it is used: a console pointed at
 * the wrong API by a typo should refuse at boot, in one place, and not three requests later.
 */
export function readCloudConfig(scope?: { __clawdlineCloud?: unknown } | null): CloudConfig | null {
    const declaration = scope?.__clawdlineCloud;
    if (!declaration || typeof declaration !== "object") return null;
    const raw = declaration as Record<string, unknown>;
    if (raw.v !== 1) throw bootError("bad_cloud_config", "unsupported cloud config version");
    function required(key: string): string {
        const value = raw[key];
        if (typeof value !== "string" || !value) {
            throw bootError("bad_cloud_config", "the cloud config is missing " + key);
        }
        return value;
    }
    const appOrigin = required("app_origin");
    const apiOrigin = required("api_origin");
    const relayURL = required("relay_url");
    const app = new URL(appOrigin);
    const api = new URL(apiOrigin);
    const relay = new URL(relayURL);
    if (app.protocol !== "https:" || api.protocol !== "https:") {
        throw bootError("bad_cloud_config", "the app and API origins must be https");
    }
    if (relay.protocol !== "wss:") {
        throw bootError("bad_cloud_config", "the relay URL must be wss");
    }
    const strings: Record<string, string> = {};
    if (raw.strings !== undefined) {
        if (!raw.strings || typeof raw.strings !== "object" || Array.isArray(raw.strings)) {
            throw bootError("bad_cloud_config", "the cloud string catalog is malformed");
        }
        for (const [alias, tag] of Object.entries(raw.strings)) {
            if (!/^[A-Za-z0-9-]+$/.test(alias) || typeof tag !== "string" ||
                !/^[A-Za-z0-9-]+$/.test(tag)) {
                throw bootError("bad_cloud_config", "the cloud string catalog is malformed");
            }
            strings[alias] = tag;
        }
    }
    return {
        appOrigin: app.origin,
        apiOrigin: api.origin,
        relayURL: relay.toString(),
        build: typeof raw.build === "string" ? raw.build : "",
        strings: strings
    };
}

/**
 * `mock` | `local` | `cloud` | `blocked`.
 *
 * `blocked` is deliberately not `local`: a hosted bundle that has been copied somewhere else
 * would otherwise start asking that origin for `/v1/sessions`, and a wall of 404s reads as a
 * broken app rather than as a build served from the wrong place.
 */
export function chooseTransport(input?: { mock?: boolean; config?: CloudConfig | null; origin: string } | null) {
    if (input?.mock) return "mock";
    const config = input?.config;
    if (!config) return "local";
    return input.origin === config.appOrigin ? "cloud" : "blocked";
}
