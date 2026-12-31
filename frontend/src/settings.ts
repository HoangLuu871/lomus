import { Events } from "@wailsio/runtime";
import * as Go from "../bindings/lomus/internal/app/app";
import { attempt, form, h, isMac } from "./ui";
import * as tabs from "./tabs";
import { settingsRow } from "./updates";

const ZOOMS = [70, 80, 90, 100, 110, 125, 150, 175, 200];

export const settings = { zoom: 100, termSize: 13, hideWorkspaces: false };
const listeners: (() => void)[] = [];
export const onSettings = (f: () => void) => { listeners.push(f); };

function apply() {
  document.documentElement.style.setProperty("--zoom", String(settings.zoom / 100));
  listeners.forEach((f) => f());
}

export async function loadSettings() {
  Object.assign(settings, await attempt(Go.GetSettings()));
  apply();
  Events.On("settings", (e) => { // changed in another window
    if (timer || JSON.stringify(e.data) === JSON.stringify(settings)) return;
    Object.assign(settings, e.data);
    apply();
  });
}

let timer = 0;
function change(next: Partial<typeof settings>) {
  Object.assign(settings, next);
  apply();
  clearTimeout(timer);
  timer = window.setTimeout(() => { timer = 0; void attempt(Go.SaveSettings({ ...settings })); }, 300);
}

/** Zooms the whole window: up, down, or back to 100% with 0. */
export function zoom(step: number) {
  const next = step > 0 ? ZOOMS.find((z) => z > settings.zoom) : ZOOMS.findLast((z) => z < settings.zoom);
  change({ zoom: step === 0 ? 100 : next ?? settings.zoom });
}

/** Loads the window again. Hosts stay connected, and tabs come back. */
async function reload() {
  const go = async () => {
    await tabs.save();
    if (timer) await Go.SaveSettings({ ...settings });
    await tabs.detachAll();
    const q = new URLSearchParams(location.search);
    q.set("workspace", tabs.spaceId());
    location.search = q.toString();
    if (location.search === `?${q}`) location.reload();
  };
  const shells = tabs.allPlainShells();
  if (!shells) return void attempt(go());
  await form({ title: "Reload Lomus?", action: "Reload", submit: go,
    text: `Sessions keep running. ${shells === 1 ? "The plain shell in this window is" : `The ${shells} plain shells in this window are`} not a saved session and will end.` });
}

export function openSettings() {
  const row = (label: string, hint: string, show: () => string, step: (n: number) => void) => {
    const value = h("output", {}, show());
    const button = (text: string, name: string, n: number) => h("button", { type: "button", "aria-label": `${label}: ${name}`, onclick: () => step(n) }, text);
    onChange.push(() => { value.textContent = show(); });
    return h("div", { className: "setting" }, h("div", {}, h("span", {}, label), h("small", {}, hint)),
      button("−", "smaller", -1), value, button("+", "larger", 1), button("Reset", "reset", 0));
  };
  const onChange: (() => void)[] = [];
  const workspaces = h("input", { type: "checkbox", checked: !settings.hideWorkspaces, onchange: () => change({ hideWorkspaces: !workspaces.checked }) });
  const updates = settingsRow();
  const key = isMac ? "⌘" : "Ctrl ";
  const dialog = h("dialog", { onclose: () => { listeners.splice(listeners.indexOf(update), 1); updates.stop(); dialog.remove(); } },
    h("h2", {}, "Settings"),
    row("Zoom", `The whole window. Also ${key}+, ${key}− and ${key}0.`, () => `${settings.zoom}%`, zoom),
    row("Terminal text", "Size before zoom.", () => `${settings.termSize} px`,
      (n) => change({ termSize: n === 0 ? 13 : Math.min(28, Math.max(8, settings.termSize + n)) })),
    h("label", { className: "setting" }, h("div", {}, h("span", {}, "Show workspaces"), h("small", {}, "At the bottom left of the window.")), workspaces),
    h("div", { className: "setting" }, h("div", {}, h("span", {}, "Reload Lomus"), h("small", {}, "If something looks stuck. Sessions keep running.")),
      h("button", { type: "button", onclick: () => void reload() }, "Reload")),
    updates.row,
    h("div", { className: "form-actions" }, h("button", { className: "primary", onclick: () => dialog.close() }, "Done")));
  const update = () => onChange.forEach((f) => f());
  onSettings(update);
  document.body.append(dialog);
  dialog.showModal();
}
