import { Events, Window } from "@wailsio/runtime";
import * as Go from "../bindings/lomus/internal/app/app";
import type { WorkspaceView } from "../bindings/lomus/internal/app/models";
import { attempt, form, h, icon, iconButton, menu } from "./ui";
import { onSettings, settings } from "./settings";
import * as tabs from "./tabs";
import { host, windowName } from "./state";

const el = h("section", { className: "workspaces", "aria-label": "Workspaces", hidden: true });
let list: WorkspaceView[] = [];

export async function setup(sidebar: HTMLElement) {
  sidebar.append(el);
  Events.On("workspaces", (e) => { list = (e.data as WorkspaceView[] | null) ?? []; draw(); });
  Events.On("workspace:show", (e) => {
    const d = e.data as { window: string; id: string };
    if (d.window === windowName) void enter(d.id);
  });
  onSettings(draw);
  tabs.setSaver((id, layout) => Go.SaveWorkspace(id, layout));
  await enter(new URLSearchParams(location.search).get("workspace") ?? ""); // makes the first one on a new computer
  list = (await attempt(Go.Workspaces())) ?? [];
  draw();
}

/** Shows a workspace here, or brings up the window it is already in. */
async function enter(id: string) {
  const w = await attempt(Go.EnterWorkspace(windowName, id));
  if (!w) return;
  for (const t of tabs.openSpace(w.id, w.layout)) if (host(t)?.state === "offline") void Go.ConnectQuietly(t);
  draw();
}

function draw() {
  const here = tabs.spaceId();
  const name = list.find((w) => w.id === here)?.name;
  // Shown by the system in window lists, since the title bar is hidden.
  void Window.SetTitle(name && list.length > 1 ? `${name} – Lomus` : "Lomus").catch(() => {});
  el.hidden = settings.hideWorkspaces;
  const focused = (document.activeElement as HTMLElement | null)?.dataset?.key;
  el.replaceChildren(
    h("header", {}, h("h2", {}, "Workspaces"), iconButton("plus", "New workspace", () => void add())),
    h("div", { className: "workspace-list" }, ...list.map((w) => {
      const away = !!w.window && w.window !== windowName;
      const more = iconButton("more", `Actions for ${w.name}`, () => menu(more, [
        away ? { label: "Go to its window", run: () => void enter(w.id) } : { label: "Open in new window", run: () => void move(w) },
        { label: "Rename…", run: () => void rename(w) },
        ...(away || list.length < 2 ? [] : [{ label: "Delete…", danger: true, run: () => void remove(w) }]),
      ]));
      more.dataset.key = `wm:${w.id}`;
      const button = h("button", { className: "session-name", "aria-current": w.id === here ? "true" : undefined, title: away ? "Open in another window" : w.name, onclick: () => void enter(w.id) },
        icon(away ? "window" : "layers"), h("span", {}, w.name), away ? h("small", {}, "Other window") : null);
      button.dataset.key = `w:${w.id}`;
      return h("div", { className: `session-row${w.id === here ? " current" : ""}` }, button, more);
    })));
  if (focused) el.querySelector<HTMLElement>(`[data-key="${CSS.escape(focused)}"]`)?.focus();
}

async function add() {
  let n = list.length + 1;
  while (list.some((w) => w.name === `Workspace ${n}`)) n++;
  let id = "";
  const ok = await form({ title: "New workspace", text: "A workspace has its own tabs and split view.", action: "Create workspace",
    fields: [{ name: "name", label: "Name", value: `Workspace ${n}` }], submit: async (v) => { id = await Go.NewWorkspace(v.name); } });
  if (ok) await enter(id);
}

async function rename(w: WorkspaceView) {
  await form({ title: "Rename workspace", action: "Rename", fields: [{ name: "name", label: "Name", value: w.name }], submit: (v) => Go.RenameWorkspace(w.id, v.name) });
}

const shellsEnd = (id: string) => {
  const n = tabs.plainShells(id);
  return n ? ` ${n === 1 ? "Its plain shell is" : `Its ${n} plain shells are`} not a saved session and will end.` : "";
};

async function move(w: WorkspaceView) {
  const shells = shellsEnd(w.id);
  if (shells && !(await form({ title: `Move ${w.name} to a new window?`, text: `Sessions and documents move along.${shells}`, action: "Move" }))) return;
  await leave(w.id);
  await attempt(Go.MoveWorkspace(windowName, w.id));
}

async function remove(w: WorkspaceView) {
  await form({ title: `Delete ${w.name}?`, text: `Its tabs close. Sessions keep running on their hosts.${shellsEnd(w.id)}`, action: "Delete workspace", danger: true,
    submit: async () => { await leave(w.id); await Go.DeleteWorkspace(windowName, w.id); } });
}

/** Saves a workspace and takes it out of this window, showing another if need be. */
async function leave(id: string) {
  await tabs.save();
  if (tabs.spaceId() === id) {
    const next = list.find((w) => w.id !== id && w.window === windowName) ?? list.find((w) => w.id !== id && !w.window);
    await enter(next?.id ?? (await Go.NewWorkspace("")));
  }
  tabs.dropSpace(id);
}
