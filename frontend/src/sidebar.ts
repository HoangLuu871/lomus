import * as Go from "../bindings/lomus/internal/app/app";
import { attempt, form, h, icon, iconButton, menu, toast } from "./ui";
import { AGENT_NAMES, STATUS_NAMES, getHosts, host, onHosts, sessionsOf, setHosts, type HostView, type Session } from "./state";
import { activeTab, closeSession, openTerminal } from "./tabs";
import { browse } from "./files";
import { newSession } from "./newsession";
import { forwardPort, portRow } from "./ports";
import { openSettings } from "./settings";

const root = document.getElementById("sidebar")!;
const waiting = h("div", { className: "needs-you" });
const list = h("nav", { className: "hosts", "aria-label": "Hosts" });
const folded = new Set<string>();

root.append(
  h("header", { className: "brand" }, h("span", {}, "Lomus"), iconButton("settings", "Settings", openSettings), iconButton("plus", "Add a host", () => void addHost())),
  waiting, list);

export function setup() {
  onHosts(draw);
}

const dot = (status: string) => h("span", { className: `dot ${status}`, title: STATUS_NAMES[status] ?? status });

export function draw() {
  // Redrawing replaces the buttons, so put keyboard focus back afterwards.
  const focused = (document.activeElement as HTMLElement | null)?.dataset?.key;
  const need: HTMLElement[] = [];
  for (const hv of getHosts()) for (const s of sessionsOf(hv)) {
    if (s.agent?.status === "waiting") {
      need.push(h("button", { className: "need", onclick: () => openTerminal(hv.target, s.id, s.name) },
        dot("waiting"), h("span", {}, `${AGENT_NAMES[s.agent.kind]} in ${s.name}`), h("small", {}, hv.name)));
    }
  }
  waiting.replaceChildren(...(need.length ? [h("h2", {}, "Needs you"), ...need] : []));
  document.title = need.length ? `(${need.length}) Lomus` : "Lomus";

  const hosts = getHosts();
  list.replaceChildren(...hosts.map(hostBlock));
  if (!hosts.length) {
    list.append(h("p", { className: "empty-note" }, "No hosts yet. Lomus lists the hosts in ~/.ssh/config, and any you add here."),
      h("button", { className: "wide", onclick: () => void addHost() }, "Add a host"));
  }
  if (focused) root.querySelector<HTMLElement>(`[data-key="${CSS.escape(focused)}"]`)?.focus();
}

const keyed = <T extends HTMLElement>(el: T, key: string): T => { el.dataset.key = key; return el; };

function hostBlock(hv: HostView): HTMLElement {
  const online = hv.state === "online";
  const open = online && !folded.has(hv.target);
  const label = { offline: "", connecting: "Connecting…", online: "", reconnecting: "Reconnecting…" }[hv.state] ?? "";
  const more = keyed(iconButton("more", `Actions for ${hv.name}`, () => menu(more, [
    ...(online ? [
      { label: "New session…", run: () => void newSession(hv.target) },
      { label: "Open a plain shell", run: () => openTerminal(hv.target) },
      { label: "Browse files", run: () => browse(hv.target, "~") },
      ...(hv.local ? [] : [{ label: "Forward a port…", run: () => void forwardPort(hv) }]),
    ] : []),
    hv.state === "offline" ? { label: "Connect", run: () => void connect(hv) } : { label: online ? "Disconnect" : "Stop connecting", run: () => void Go.Disconnect(hv.target) },
    ...(hv.added ? [{ label: "Remove from Lomus…", danger: true, run: () => void removeHost(hv) }] : []),
  ])), `more:${hv.target}`);
  const row = h("div", { className: "host-row" },
    keyed(h("button", { className: "host-name", title: hv.target, "aria-expanded": online ? String(open) : undefined,
      onclick: () => {
        if (hv.state === "offline") return void connect(hv);
        if (!online) return;
        if (!folded.delete(hv.target)) folded.add(hv.target);
        draw();
      } },
      h("span", { className: `link ${hv.state}` }), h("span", {}, hv.name), h("small", {}, label)), `host:${hv.target}`),
    online ? keyed(iconButton("plus", `New session on ${hv.name}`, () => void newSession(hv.target)), `new:${hv.target}`) : null,
    more);
  const block = h("section", { className: `host ${hv.state}` }, row);
  if (hv.error) block.append(h("p", { className: "host-error" }, hv.error));
  if (!online && hv.recent?.length) block.append(recentFolders(hv, hv.recent));
  if (!open) return block;

  for (const s of sessionsOf(hv)) block.append(sessionRow(hv, s));
  if (!sessionsOf(hv).length && hv.snap.home && !hv.error) {
    block.append(h("button", { className: "wide", onclick: () => void newSession(hv.target) }, "Start a session"));
  }
  for (const p of hv.ports ?? []) block.append(...portRow(hv, p));
  if (hv.recent?.length) block.append(recentFolders(hv, hv.recent));
  return block;
}

/** Connects first if need be, then asks what to start in the folder. */
async function startIn(hv: HostView, dir: string) {
  if (hv.state === "offline") await connect(hv);
  else if (hv.state !== "online") return toast(`${hv.name} is still connecting.`);
  setHosts(await Go.Hosts());
  if (host(hv.target)?.state === "online") await newSession(hv.target, dir);
}

/** Folders sessions were started in before, shown even while disconnected. */
function recentFolders(hv: HostView, dirs: string[]): HTMLElement {
  const id = `recent:${hv.target}`;
  const open = !folded.has(id);
  return h("div", { className: "recent" },
    keyed(h("button", { className: "recent-title", "aria-expanded": String(open), onclick: () => { if (!folded.delete(id)) folded.add(id); draw(); } }, "Recent folders"), id),
    ...(open ? dirs : []).map((d) => h("div", { className: "session-row" },
      keyed(h("button", { className: "session-name", title: `New session in ${d}`, onclick: () => void startIn(hv, d) },
        icon("folder"), h("span", {}, d.split("/").pop() || d), h("small", {}, d.replace(/\/?[^/]*$/, "") || "/")), `${id}:${d}`),
      iconButton("close", `Remove ${d} from this list`, () => void attempt(Go.ForgetFolder(hv.target, d))))));
}

function sessionRow(hv: HostView, s: Session): HTMLElement {
  const tab = activeTab();
  const current = tab?.target === hv.target && tab.term?.session === s.id;
  const more = keyed(iconButton("more", `Actions for ${s.name}`, () => menu(more, [
    { label: "Browse files", run: () => browse(hv.target, s.path || "~") },
    { label: "Rename…", run: () => void rename(hv, s) },
    { label: "End session…", danger: true, run: () => void end(hv, s) },
  ])), `more:${hv.target}:${s.id}`);
  const a = s.agent;
  return h("div", { className: `session session-row${current ? " current" : ""}` },
    keyed(h("button", { className: "session-name", title: s.path, onclick: () => openTerminal(hv.target, s.id, s.name) },
      a ? dot(a.status) : icon("shell"),
      h("span", {}, s.name),
      a ? h("small", { className: a.status }, `${AGENT_NAMES[a.kind]}, ${STATUS_NAMES[a.status].toLowerCase()}`) : null), `s:${hv.target}:${s.id}`),
    more);
}

async function connect(hv: HostView) {
  // The error is shown under the host, so a toast would repeat it.
  try { await Go.Connect(hv.target); } catch { /* shown in place */ }
}

async function addHost() {
  await form({
    title: "Add a host", action: "Add host",
    fields: [
      { name: "target", label: "Address", placeholder: "me@server.example or me@10.0.0.5:2222" },
      { name: "name", label: "Name (optional)", placeholder: "Build server" },
    ],
    submit: (v) => Go.AddHost(v.name, v.target),
  });
  setHosts(await Go.Hosts());
}

async function removeHost(hv: HostView) {
  await form({ title: `Remove ${hv.name}?`, text: "Lomus forgets this host. Nothing on the host changes, and its sessions keep running.", action: "Remove host", danger: true, submit: () => Go.RemoveHost(hv.target) });
}

async function rename(hv: HostView, s: Session) {
  await form({ title: "Rename session", action: "Rename", fields: [{ name: "name", label: "Session name", value: s.name }], submit: (v) => Go.RenameSession(hv.target, s.id, v.name) });
}

async function end(hv: HostView, s: Session) {
  const running = s.agent ? AGENT_NAMES[s.agent.kind] : "";
  await form({
    title: `End ${s.name}?`, action: "End session", danger: true, cancel: "Keep it running",
    text: running ? `This stops everything running in it on ${hv.name}, including ${running}.` : `This stops everything running in it on ${hv.name}.`,
    submit: async () => { await Go.KillSession(hv.target, s.id); closeSession(hv.target, s.id); },
  });
}

