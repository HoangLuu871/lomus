import { Events } from "@wailsio/runtime";
import * as Go from "../bindings/lomus/internal/app/app";
import type { UpdateStatus } from "../bindings/lomus/internal/app/models";
import { attempt, errorText, form, h, iconButton } from "./ui";
import * as tabs from "./tabs";

let status: UpdateStatus = { current: "", state: "", latest: "", page: "", manual: false, percent: 0, error: "" };
let hidden = ""; // the version whose notice was dismissed
const listeners = new Set<() => void>();

const notice = h("section", { className: "update", "aria-label": "Update", hidden: true });

export async function setup(sidebar: HTMLElement) {
  sidebar.append(notice);
  listeners.add(draw);
  Events.On("update", (e) => show(e.data as UpdateStatus));
  const now = await attempt(Go.UpdateStatus());
  if (now) show(now);
}

function show(next: UpdateStatus) {
  status = next;
  listeners.forEach((f) => f());
}

/** The button for the next step, if there is one. */
function step(): HTMLButtonElement | null {
  const button = (label: string, run: () => unknown) => h("button", { type: "button", onclick: run }, label);
  switch (status.state) {
    case "available":
      if (status.manual) return button("Download", () => attempt(Go.OpenLink(status.page)));
      return button(status.error ? "Try again" : "Update", () => attempt(Go.InstallUpdate()));
    case "ready": return button("Restart", restart);
    default: return null;
  }
}

async function restart() {
  const shells = tabs.allPlainShells();
  const go = async () => { await tabs.save(); await Go.RestartToUpdate(); };
  if (!shells) return void attempt(go());
  await form({ title: "Restart Lomus?", action: "Restart", submit: go,
    text: `Sessions keep running. ${shells === 1 ? "The plain shell in this window is" : `The ${shells} plain shells in this window are`} not a saved session and will end.` });
}

const whatsNew = () => h("button", { type: "button", className: "text-link", onclick: () => attempt(Go.OpenLink(status.page)) }, "What’s new");

function draw() {
  const { state, latest } = status;
  notice.hidden = !["available", "downloading", "ready"].includes(state) || (state === "available" && hidden === latest);
  if (notice.hidden) return;
  const title = { available: `Lomus ${latest} is available`, downloading: `Downloading Lomus ${latest}`, ready: `Lomus ${latest} is ready` }[state];
  const focused = notice.contains(document.activeElement);
  notice.replaceChildren(
    h("header", {}, h("span", { role: "status" }, title),
      state === "available" ? iconButton("close", "Not now", () => { hidden = latest; draw(); }) : null),
    ...(status.error ? [h("p", { className: "host-error" }, errorText(status.error))] : []),
    ...(state === "downloading" ? [h("progress", { max: 100, value: status.percent, "aria-label": title })]
      : state === "ready" ? [h("small", {}, "Restart to use it. Your sessions keep running.")] : []),
    ...(state === "downloading" ? [] : [h("div", { className: "update-actions" }, step(), whatsNew())]));
  if (focused) notice.querySelector("button")?.focus();
}

/** The row in Settings. stop() when the dialog closes. */
export function settingsRow(): { row: HTMLElement; stop: () => void } {
  const row = h("div", { className: "setting" });
  const update = () => {
    const { state, latest } = status;
    const text = status.error ? errorText(status.error)
      : { "": "Looks for new versions by itself.", checking: "Checking…", none: "This is the newest version.", available: `Lomus ${latest} is available.`,
        downloading: `Downloading Lomus ${latest}: ${status.percent}%`, ready: `Lomus ${latest} is ready. Restart to use it.` }[state] ?? "";
    const focused = row.contains(document.activeElement);
    const button = step() ?? h("button", { type: "button", disabled: state === "checking" || state === "downloading", onclick: () => { hidden = ""; void attempt(Go.CheckForUpdate()); } }, "Check for updates");
    row.replaceChildren(h("div", {}, h("span", {}, `Lomus ${status.current}`), h("small", { className: status.error ? "bad" : "", role: "status" }, text)), button);
    if (focused) button.focus();
  };
  listeners.add(update);
  update();
  return { row, stop: () => listeners.delete(update) };
}
