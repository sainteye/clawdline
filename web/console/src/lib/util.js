import { els } from "../legacy/js/core/dom.js";

export { uuid } from "./format-helpers.ts";

var toastTimer = null;
export function toast(text, bad, onPress) {
    els.toast.textContent = text;
    els.toast.className = "toast" + (bad ? " err" : "") + (onPress ? " failure-open" : "");
    els.toast.onclick = onPress || null;
    els.toast.hidden = false;
    clearTimeout(toastTimer);
    // A failure that can be pressed stays long enough to be pressed.
    toastTimer = setTimeout(function () { els.toast.hidden = true; }, onPress ? 6000 : 3200);
}
