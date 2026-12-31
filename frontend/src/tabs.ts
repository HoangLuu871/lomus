import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { Clipboard, Events } from "@wailsio/runtime";
import * as Go from "../bindings/lomus/internal/app/app";
import { attempt, errorText, h, iconButton, isMac, menu, toast } from "./ui";
import { host, onHosts, sessionsOf, windowName } from "./state";
import { draggable, part, sideAt, type Side, type Target } from "./drag";
import { fileIcon } from "./fileicons";
import { onSettings, settings, zoom } from "./settings";
import { panes, place, remove, split, splits, type Node, type Pane, type Split } from "./layout";

export interface Tab {
  id: string;
  target: string;
  title: () => string;
  el: HTMLElement;
  shown?: () => void;
  closed?: () => void;
  term?: TermTab;
  hostChanged?: () => void;
  save?: () => Saved; // how to open it again; not for plain shells
}

export interface Saved { target: string; session?: string; name?: string; file?: string; status?: string; old?: string }

const MAX_PANES = 6;

/** What a workspace holds. Several can be open in a window, one of them showing. */
interface Space {
  id: string;
  readonly tabs: Tab[]; // of every pane
  current: Pane<Tab>; // the pane in use
  root: Node<Tab>;
  lastTerm: Tab | null;
  saved: string;
}
const newSpace = (id: string): Space => {
  const pane: Pane<Tab> = { tabs: [], tab: null };
  return { id, get tabs() { return panes(this.root).flatMap((p) => p.tabs); }, current: pane, root: pane, lastTerm: null, saved: "" };
};
const spaces = new Map<string, Space>();
let space = newSpace(""); // until the first workspace is known
let onChange = () => {};

const stage = () => document.getElementById("stage")!;
export const activeTab = () => space.current.tab;
const paneOf = (tab: Tab) => panes(space.root).find((p) => p.tabs.includes(tab));
export const hiddenTabs = () => space.tabs.filter((t) => paneOf(t)?.tab !== t);
export const isOpen = (target: string, session: string) => space.tabs.some((t) => t.target === target && t.term?.session === session);
export const setTabListener = (f: () => void) => { onChange = f; };

const newId = () => `${windowName}:${crypto.randomUUID()}`;

const THEME = {
  background: "#14171a", foreground: "#d8dcd6", cursor: "#f2a65a", cursorAccent: "#14171a", selectionBackground: "#3b4650",
  black: "#23282d", red: "#e5746a", green: "#8fbf7f", yellow: "#e0b65c", blue: "#6fb7e9", magenta: "#c594d6", cyan: "#6cc4bd", white: "#c9cec8",
  brightBlack: "#6c7772", brightRed: "#f2938a", brightGreen: "#a9d49a", brightYellow: "#f0cd80", brightBlue: "#93cbf2", brightMagenta: "#d8b0e6", brightCyan: "#8fdad3", brightWhite: "#f2f4f0",
};

const fontSize = () => settings.termSize * settings.zoom / 100;

/** One terminal. It outlives its connection: after a drop it attaches again. */
export class TermTab {
  readonly el = h("div", { className: "term-tab" });
  readonly xterm: Terminal;
  private readonly fitter = new FitAddon();
  private readonly bar = h("div", { className: "term-bar", hidden: true });
  private readonly screen = h("div", { className: "term-screen" });
  private id = "";
  private nextSeq = 0;
  private early = new Map<number, () => void>();
  private input = "";
  private sending = false;
  private lost = false;
  private link = ""; // under the pointer
  private pressed = "";
  private waiting = false; // reopened with its workspace, not attached yet

  constructor(readonly target: string, readonly session: string, private readonly onExit: () => void) {
    this.xterm = new Terminal({
      fontSize: fontSize(), fontFamily: '"SF Mono", Menlo, "Cascadia Mono", Consolas, "DejaVu Sans Mono", monospace',
      theme: THEME, scrollback: 10000, cursorBlink: true, macOptionIsMeta: true, allowProposedApi: false,
      macOptionClickForcesSelection: true, // Shift does it elsewhere
      linkHandler: { activate: (_e, url) => this.follow(url), hover: (_e, url) => this.hover(url), leave: () => this.hover("") },
    });
    this.xterm.loadAddon(this.fitter);
    this.xterm.loadAddon(new WebLinksAddon((_e, url) => this.follow(url), { hover: (_e, url) => this.hover(url), leave: () => this.hover("") }));
    this.xterm.onData((d) => this.send(d));
    this.xterm.onResize(({ cols, rows }) => { if (this.id) void Go.ResizeTerminal(this.id, cols, rows); });
    this.xterm.attachCustomKeyEventHandler((e) => this.key(e));
    this.xterm.parser.registerOscHandler(52, (d) => this.copied(d));
    this.el.append(this.screen, this.bar);
    for (const n of ["mousedown", "mouseup", "click", "contextmenu"]) this.screen.addEventListener(n, (e) => this.linkClick(e as MouseEvent), true);
    this.screen.addEventListener("paste", (e) => this.paste(e), true);
    new ResizeObserver(() => this.fit()).observe(this.screen);
  }

  /** A program copied text. It may set the clipboard but never read it, and only while it is in view. */
  private copied(data: string): boolean {
    const text = data.slice(data.indexOf(";") + 1);
    if (!text || text === "?" || !this.screen.clientWidth) return true;
    try {
      void Clipboard.SetText(new TextDecoder().decode(Uint8Array.from(atob(text), (c) => c.charCodeAt(0)))).catch(() => {});
    } catch { /* not base64 */ }
    return true;
  }

  private hover(url: string) {
    this.link = url;
    this.screen.title = url && `${url}\n${isMac ? "⌘-click" : "Ctrl+click"} to open`;
  }

  /** A plain click. A program that uses the mouse gets it instead. */
  private follow(url: string) {
    if (this.xterm.modes.mouseTrackingMode === "none") void attempt(Go.OpenLink(url));
  }

  /** ⌘ or Ctrl with a click opens the link here, and keeps the click from the program. */
  private linkClick(e: MouseEvent) {
    if (e.type === "mousedown") this.pressed = e.ctrlKey || e.metaKey ? this.link : "";
    if (!this.pressed) return;
    e.preventDefault();
    e.stopPropagation();
    if (e.type === "mouseup" && this.link === this.pressed) void attempt(Go.OpenLink(this.pressed));
  }

  /** Attaches once the host is online and the tab is showing. */
  restore() {
    this.waiting = true;
    this.bar.replaceChildren(h("span", {}, `${host(this.target)?.name ?? this.target} is not connected.`),
      h("button", { onclick: () => void Go.Connect(this.target).catch(() => {}) }, "Connect")); // the sidebar shows errors
    this.bar.hidden = false;
    this.ready();
  }

  ready() {
    const hv = host(this.target);
    if (!this.waiting || hv?.state !== "online" || !hv.snap.home) return;
    if (!sessionsOf(hv).some((s) => s.id === this.session)) this.onExit(); // it ended meanwhile
    else if (this.screen.clientWidth) void this.open();
  }

  async open() {
    this.waiting = false;
    if (!this.xterm.element) this.xterm.open(this.screen);
    this.fit();
    const id = newId();
    this.id = id;
    this.nextSeq = 0;
    this.early.clear();
    this.input = "";
    this.lost = false;
    this.bar.hidden = true;
    terminals.set(id, this);
    try {
      await Go.OpenTerminal(id, this.target, this.session, this.xterm.cols, this.xterm.rows);
    } catch (e) {
      terminals.delete(id);
      this.id = "";
      this.notice(errorText(e), "Try again");
      return;
    }
    // The window may have been resized while the terminal was opening.
    void Go.ResizeTerminal(id, this.xterm.cols, this.xterm.rows);
  }

  /** Handles output and exit events strictly in the order Go sent them. */
  receive(seq: number, run: () => void) {
    this.early.set(seq, run);
    for (let f; (f = this.early.get(this.nextSeq)); ) {
      this.early.delete(this.nextSeq++);
      f();
    }
  }

  data(b64: string) {
    const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
    const id = this.id;
    this.xterm.write(bytes, () => void Go.AckTerminal(id, bytes.length));
  }

  exit(lost: boolean, failed: boolean) {
    terminals.delete(this.id);
    this.id = "";
    this.lost = lost;
    if (lost) {
      // Leave full-screen and mouse modes, or the new attach draws on a stale screen.
      this.xterm.reset();
      if (this.session) this.notice("Connection lost. This session is still running on the host and will come back when the link does.");
      else this.notice("Connection lost. This shell ended with it.", "Open a new shell");
    } else if (this.session && failed) {
      this.notice("This session could not be shown.", "Try again");
    } else {
      this.onExit();
    }
  }

  hostChanged() {
    this.ready();
    if (this.lost && this.session && host(this.target)?.state === "online") void this.open();
  }

  private notice(text: string, action?: string) {
    this.bar.replaceChildren(h("span", {}, text), action ? h("button", { onclick: () => { this.xterm.reset(); void this.open(); } }, action) : "");
    this.bar.hidden = false;
  }

  private send(data: string) {
    if (!this.id) return;
    this.input += data;
    void this.flush();
  }

  /** One call at a time: parallel calls to Go could arrive out of order. */
  private async flush() {
    if (this.sending) return;
    this.sending = true;
    try {
      while (this.input && this.id) {
        const chunk = this.input;
        this.input = "";
        await Go.WriteTerminal(this.id, chunk);
      }
    } catch { /* the exit event explains a closed terminal */ } finally {
      this.sending = false;
    }
  }

  private key(e: KeyboardEvent): boolean {
    if (e.type !== "keydown") return true;
    const k = e.key.toLowerCase();
    if (isMac || !e.ctrlKey || e.altKey) return true;
    if (k === "v") return false; // let the browser paste, images included
    if (k === "c" && (e.shiftKey || this.xterm.hasSelection())) {
      e.preventDefault();
      void Clipboard.SetText(this.xterm.getSelection());
      this.xterm.clearSelection();
      return false;
    }
    return true;
  }

  private paste(e: ClipboardEvent) {
    const image = [...(e.clipboardData?.files ?? [])].find((f) => f.type.startsWith("image/"));
    if (!image) return;
    e.preventDefault();
    e.stopPropagation();
    void this.attachImage(image);
  }

  private async attachImage(image: File) {
    const data = await new Promise<string>((resolve, reject) => {
      const r = new FileReader();
      r.onload = () => resolve(String(r.result).split(",")[1] ?? "");
      r.onerror = () => reject(r.error);
      r.readAsDataURL(image);
    });
    const ext = image.type.split("/")[1]?.replace("jpeg", "jpg").replace(/\W.*/, "") || "png";
    const name = image.name && image.name.includes(".") ? image.name : `pasted.${ext}`;
    toast("Uploading image…");
    const path = await attempt(Go.AttachData(this.target, name, data));
    if (path) this.insert(path);
  }

  async attachFiles(paths: string[]) {
    toast(paths.length === 1 ? "Uploading file…" : `Uploading ${paths.length} files…`);
    const remote = await attempt(Go.UploadLocal(this.target, "", paths));
    if (remote?.length) this.insert(remote.join(" "));
  }

  /** Types a path as a paste, which is how agents recognise attached images. */
  insert(text: string) {
    this.xterm.paste(text + " ");
    this.xterm.focus();
  }

  fit() {
    if (this.screen.clientWidth > 40 && this.screen.clientHeight > 40) this.fitter.fit();
  }

  dispose() {
    if (this.id) void Go.CloseTerminal(this.id);
    terminals.delete(this.id);
    this.id = "";
    this.xterm.dispose();
  }
}

const terminals = new Map<string, TermTab>();

export function listen() {
  Events.On("term:data", (e) => {
    const d = e.data as { id: string; seq: number; data: string };
    const t = terminals.get(d.id);
    t?.receive(d.seq, () => t.data(d.data));
  });
  Events.On("term:exit", (e) => {
    const d = e.data as { id: string; seq: number; lost: boolean; failed: boolean };
    const t = terminals.get(d.id);
    t?.receive(d.seq, () => t.exit(d.lost, d.failed));
  });
  onHosts(() => {
    for (const s of [...spaces.values()]) for (const t of [...s.tabs]) { t.term?.hostChanged(); t.hostChanged?.(); }
    draw();
    drawChoosers();
  });
  onSettings(() => {
    for (const s of spaces.values()) for (const t of s.tabs) if (t.term) t.term.xterm.options.fontSize = fontSize();
    for (const p of panes(space.root)) p.tab?.term?.fit();
  });
  // Before the terminal sees them, so they work wherever the focus is.
  addEventListener("keydown", (e) => {
    const k = e.key.toLowerCase();
    let run: (() => void) | undefined;
    if ((isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey) && !e.altKey) {
      if (["=", "+"].includes(k)) run = () => zoom(1);
      else if (["-", "_"].includes(k) && !(e.shiftKey && !isMac)) run = () => zoom(-1);
      else if (k === "0") run = () => zoom(0);
      else if (document.querySelector("dialog")) run = undefined;
      else if (k === "d" && (isMac || e.shiftKey)) run = () => splitPane(isMac && e.shiftKey ? "column" : "row");
      else if (k === "e" && !isMac && e.shiftKey) run = () => splitPane("column");
    }
    if (!run) return;
    e.preventDefault();
    e.stopPropagation();
    run();
  }, true);
}

/** Opens a session, or a plain shell if session is empty. Sessions reuse their tab. */
export function openTerminal(target: string, session = "", name = "") {
  const existing = session ? space.tabs.find((t) => t.target === target && t.term?.session === session) : undefined;
  if (existing) {
    show(existing);
    return;
  }
  const tab = terminalTab(target, session, name);
  add(tab);
  void tab.term!.open();
  tab.term!.xterm.focus(); // only possible once open has put it on the page
}

function terminalTab(target: string, session: string, name: string): Tab {
  let known = name;
  const term = new TermTab(target, session, () => close(tab));
  const tab: Tab = {
    id: newId(), target, el: term.el, term,
    title: () => {
      if (!session) return "Shell";
      const s = host(target)?.snap.sessions?.find((x) => x.id === session);
      return (known = s?.name ?? known) || "Session";
    },
    shown: () => { term.ready(); term.fit(); term.xterm.focus(); },
    closed: () => term.dispose(),
    save: session ? () => ({ target, session, name: tab.title() }) : undefined,
  };
  return tab;
}

/** Puts a new tab in the pane in use, after the one showing there. */
export function add(tab: Tab) {
  attach(tab);
  const p = space.current;
  p.tabs.splice(p.tab ? p.tabs.indexOf(p.tab) + 1 : p.tabs.length, 0, tab);
  show(tab);
}

function attach(tab: Tab) {
  tab.el.id = `pane:${tab.id}`; // lets a dropped file find its pane
  if (tab.term) tab.el.dataset.fileDropTarget = "";
  tab.el.addEventListener("pointerdown", () => use(paneOf(tab)), true);
  tab.el.addEventListener("focusin", () => use(paneOf(tab)));
  stage().append(tab.el);
}

export const findTab = (id: string) => space.tabs.find((t) => t.id === id);

/** Makes a pane the one in use, leaving the focus alone. */
function use(p: Pane<Tab> | undefined) {
  if (!p || p === space.current) return;
  space.current = p;
  if (p.tab?.term) space.lastTerm = p.tab;
  arrange();
  onChange();
}

/** Brings a tab up in its pane. */
export function show(tab: Tab) {
  const p = paneOf(tab);
  if (!p) return;
  p.tab = tab;
  space.current = p;
  settle();
}

/** Redraws after a change, and gives the tab in use the focus. */
function settle() {
  const tab = space.current.tab;
  if (tab?.term) space.lastTerm = tab;
  arrange();
  for (const p of panes(space.root)) p.tab?.term?.ready();
  tab?.shown?.();
  onChange();
}

/** Takes a tab out of its pane, which then shows the next one. */
function pull(p: Pane<Tab>, tab: Tab) {
  const i = p.tabs.indexOf(tab);
  p.tabs.splice(i, 1);
  if (p.tab === tab) p.tab = p.tabs[Math.min(i, p.tabs.length - 1)] ?? null;
}

/** Removes a pane that has nothing left to show, unless it is the only one. */
function prune(s: Space, p: Pane<Tab>) {
  if (p.tabs.length || panes(s.root).length < 2) return;
  const [next, neighbour] = remove(s.root, p);
  s.root = next;
  if (s.current === p) s.current = neighbour;
  p.el?.remove();
}

export function close(tab: Tab) {
  const own = [space, ...spaces.values()].find((s) => s.tabs.includes(tab));
  const p = own && panes(own.root).find((x) => x.tabs.includes(tab));
  if (!own || !p) return;
  const showing = p.tab === tab;
  pull(p, tab);
  tab.closed?.();
  tab.el.remove();
  if (own.lastTerm === tab) own.lastTerm = null;
  const inUse = own.current === p;
  prune(own, p);
  if (own !== space) return saveSoon();
  if (showing && inUse) return settle();
  arrange();
  p.tab?.term?.ready();
}

/** Closes the tabs of a session that was ended, even if its link was down. */
export function closeSession(target: string, session: string) {
  for (const s of [...spaces.values()]) for (const t of s.tabs.filter((x) => x.target === target && x.term?.session === session)) close(t);
}

export const spaceId = () => space.id;
export const plainShells = (id: string) => spaces.get(id)?.tabs.filter((t) => t.term && !t.save).length ?? 0;
export const allPlainShells = () => [...spaces.keys()].reduce((n, id) => n + plainShells(id), 0);

let openSaved: (s: Saved) => Tab | null = () => null;
export const setFileOpener = (f: typeof openSaved) => { openSaved = f; };

type SavedNode = { tab: number; tabs?: number[] } | // tabs is missing from older versions
  { dir: "row" | "column"; at: number; a: SavedNode; b: SavedNode };

function describe(s: Space): string {
  const kept = s.tabs.filter((t) => t.save);
  const node = (n: Node<Tab>): SavedNode => "dir" in n ? { dir: n.dir, at: n.at, a: node(n.a), b: node(n.b) } : { tab: n.tab ? kept.indexOf(n.tab) : -1, tabs: n.tabs.filter((t) => t.save).map((t) => kept.indexOf(t)) };
  return JSON.stringify({ tabs: kept.map((t) => t.save!()), root: node(s.root), current: panes(s.root).indexOf(s.current) });
}

/** Shows a workspace. The first time, its tabs are made again from what was saved, and the hosts they need are returned. */
export function openSpace(id: string, layout: string): string[] {
  if (space.id === id) return [];
  for (const t of space.tabs) t.el.hidden = true;
  for (const p of panes(space.root)) { p.el?.remove(); p.el = undefined; }
  const known = spaces.get(id);
  space = known ?? newSpace(id);
  spaces.set(id, space);
  if (!known && layout) {
    try {
      const saved = JSON.parse(layout) as { tabs: Saved[]; root: SavedNode; current: number };
      const made = saved.tabs.map((s) => {
        const tab = s.session ? terminalTab(s.target, s.session, s.name ?? "") : openSaved(s);
        if (tab) attach(tab);
        return tab;
      });
      const node = (n: SavedNode): Node<Tab> => "dir" in n
        ? { dir: n.dir === "row" ? "row" : "column", at: Math.min(0.85, Math.max(0.15, Number(n.at) || 0.5)), a: node(n.a), b: node(n.b) } : pane(n);
      const placed = new Set<Tab>();
      const pane = (n: { tab: number; tabs?: number[] }): Pane<Tab> => {
        const mine = (n.tabs ?? [n.tab]).flatMap((i) => made[i] ?? []).filter((t) => !placed.has(t));
        mine.forEach((t) => placed.add(t));
        const shown = made[n.tab];
        return { tabs: mine, tab: shown && mine.includes(shown) ? shown : mine[0] ?? null };
      };
      space.root = node(saved.root);
      space.current = panes(space.root)[saved.current] ?? panes(space.root)[0];
      for (const t of made) if (t && !placed.has(t)) space.current.tabs.push(t);
      space.current.tab ??= space.current.tabs[0] ?? null;
      for (const p of panes(space.root)) prune(space, p); // it held only plain shells
      if (space.current.tab?.term) space.lastTerm = space.current.tab;
    } catch { /* an unreadable layout starts empty */ }
    arrange();
    for (const t of [...space.tabs]) t.term?.restore();
  }
  settle();
  return known ? [] : [...new Set(space.tabs.map((t) => t.target))];
}

/** Takes a workspace out of this window. Its sessions keep running. */
export function dropSpace(id: string) {
  const s = spaces.get(id);
  if (!s || s === space) return;
  spaces.delete(id);
  for (const t of s.tabs) { t.closed?.(); t.el.remove(); }
}

let saver: (id: string, layout: string) => Promise<unknown> = async () => {};
export const setSaver = (f: typeof saver) => { saver = f; };
let saveTimer = 0;
const saveSoon = () => { clearTimeout(saveTimer); saveTimer = window.setTimeout(() => void save().catch(() => {}), 300); };

/** Leaves every session, so that this window can load again. */
export const detachAll = () => Promise.all([...terminals.keys()].map((id) => Go.CloseTerminal(id)));

export async function save() {
  clearTimeout(saveTimer);
  for (const s of spaces.values()) {
    const now = describe(s);
    if (now === s.saved) continue;
    s.saved = now;
    await saver(s.id, now);
  }
}

const full = () => toast(`The window can be split into ${MAX_PANES} panes at most.`);

/** Moves a tab to a pane, before the tab at index i there or at the end. */
function moveTab(tab: Tab, to: Pane<Tab>, i = to.tabs.length) {
  const from = paneOf(tab)!;
  if (from === to && to.tabs.indexOf(tab) < i) i--;
  pull(from, tab);
  to.tabs.splice(i, 0, tab);
  to.tab = tab;
  space.current = to;
  if (from !== to) prune(space, from);
  settle();
}

/** Brings a tab from another pane to the one in use. */
export const moveHere = (tab: Tab) => moveTab(tab, space.current);

/** Puts a dragged tab in a new pane beside another. */
function splitWith(tab: Tab, pane: Pane<Tab>, side: Side) {
  const from = paneOf(tab)!;
  if (panes(space.root).length >= MAX_PANES && (from === pane || from.tabs.length > 1)) return full();
  const [root, fresh] = split(space.root, pane, side === "left" || side === "right" ? "row" : "column", side === "left" || side === "top");
  space.root = root;
  pull(from, tab);
  fresh.tabs = [tab];
  fresh.tab = tab;
  space.current = fresh;
  if (from !== pane) prune(space, from); // its own pane stays, to choose something else beside it
  settle();
}

/** What dropping a tab at a point of the window would do. */
function dropAt(tab: Tab, x: number, y: number): Target | null {
  const box = stage().getBoundingClientRect();
  const where = place(space.root);
  const [px, py] = [(x - box.left) / box.width, (y - box.top) / box.height];
  const pane = panes(space.root).find((p) => { const r = where.get(p)!; return px >= r.x && px <= r.x + r.w && py >= r.y && py <= r.y + r.h; });
  if (!pane) return null;
  // Below the tabs.
  const top = (bars.get(pane)?.offsetHeight ?? 0) / box.height;
  const all = where.get(pane)!;
  const r = { ...all, y: all.y + top, h: all.h - top };
  if (py < r.y) return pane.tabs.at(-1) === tab ? null : { hint: { ...all, h: top }, drop: () => moveTab(tab, pane) };
  const side = sideAt((px - r.x) / r.w, (py - r.y) / r.h);
  if (side !== "middle") return { hint: part(r, side), drop: () => splitWith(tab, pane, side) };
  return pane === paneOf(tab) ? null : { hint: r, drop: () => moveTab(tab, pane) };
}

function dropBeside(tab: Tab, over: string, after: boolean) {
  const other = findTab(over);
  const pane = other && paneOf(other);
  if (pane && other !== tab) moveTab(tab, pane, pane.tabs.indexOf(other) + (after ? 1 : 0));
}

export function splitPane(dir: "row" | "column") {
  if (panes(space.root).length >= MAX_PANES) return full();
  [space.root, space.current] = split(space.root, space.current, dir);
  arrange();
  onChange();
  space.current.el?.querySelector("button")?.focus();
}

/** Removes a pane. Its tabs go to the pane beside it. */
export function closePane(pane = space.current) {
  if (panes(space.root).length < 2) return;
  const [next, neighbour] = remove(space.root, pane);
  space.root = next;
  neighbour.tabs.push(...pane.tabs);
  neighbour.tab ??= pane.tab;
  if (pane === space.current) space.current = neighbour;
  pane.el?.remove();
  settle();
}

let choose: () => { key: string; draw: () => HTMLElement } = () => ({ key: "", draw: () => h("div") });
export const setChooser = (f: typeof choose) => { choose = f; };

function drawChoosers() {
  const all = panes(space.root);
  for (const p of all) {
    if (p.tab || all.length < 2) {
      p.el?.remove();
      p.el = undefined;
      continue;
    }
    if (!p.el) {
      const el = h("div", { className: "pane-empty" });
      el.addEventListener("pointerdown", () => use(p), true);
      el.addEventListener("focusin", () => use(p));
      stage().append(el);
      p.el = el;
    }
    const c = choose();
    if (p.el.dataset.key === c.key) continue; // redrawing would lose the focus
    p.el.dataset.key = c.key;
    p.el.replaceChildren(c.draw());
  }
}

const bars = new Map<Pane<Tab>, HTMLElement>();
const dividers = new Map<Split<Tab>, HTMLElement>();

/** Puts every pane and divider in its place. */
function arrange() {
  drawChoosers();
  const all = panes(space.root);
  const where = place(space.root);
  const put = (el: HTMLElement, r: { x: number; y: number; w: number; h: number }) =>
    Object.assign(el.style, { left: `${r.x * 100}%`, top: `${r.y * 100}%`, width: `${r.w * 100}%`, height: `${r.h * 100}%` });
  for (const [p, el] of bars) if (!all.includes(p)) { el.remove(); bars.delete(p); }
  for (const p of all) {
    for (const t of p.tabs) t.el.hidden = t !== p.tab;
    const r = where.get(p)!;
    let bar = bars.get(p);
    if (!bar) {
      bars.set(p, bar = h("div", { className: "pane-bar", onclick: () => use(p) }));
      stage().append(bar);
    }
    put(bar, r);
    bar.style.height = "";
    bar.classList.toggle("top", r.y === 0); // the window can be dragged by it
    bar.classList.toggle("in-use", all.length < 2 || p === space.current);
    const el = p.tab?.el ?? p.el;
    if (!el) continue;
    put(el, r);
    el.style.top = `calc(${r.y * 100}% + var(--bar))`;
    el.style.height = `calc(${r.h * 100}% - var(--bar))`;
  }
  const live = splits(space.root);
  for (const [s, el] of dividers) if (!live.includes(s)) { el.remove(); dividers.delete(s); }
  for (const s of live) {
    let el = dividers.get(s);
    if (!el) dividers.set(s, el = divider(s));
    const r = where.get(s)!;
    put(el, s.dir === "row" ? { x: r.x + r.w * s.at, y: r.y, w: 0, h: r.h } : { x: r.x, y: r.y + r.h * s.at, w: r.w, h: 0 });
    el.style[s.dir === "row" ? "width" : "height"] = "";
    el.setAttribute("aria-valuenow", String(Math.round(s.at * 100)));
  }
  draw();
}

function divider(s: Split<Tab>): HTMLElement {
  const move = (at: number) => { s.at = Math.min(0.85, Math.max(0.15, at)); arrange(); };
  const el = h("div", { className: `divider ${s.dir}`, role: "separator", tabIndex: 0, "aria-label": "Resize panes",
    "aria-orientation": s.dir === "row" ? "vertical" : "horizontal",
    onpointerdown: (e: PointerEvent) => { e.preventDefault(); el.setPointerCapture(e.pointerId); },
    onpointermove: (e: PointerEvent) => {
      if (!el.hasPointerCapture(e.pointerId)) return;
      const box = stage().getBoundingClientRect(), r = place(space.root).get(s)!;
      move(s.dir === "row" ? ((e.clientX - box.left) / box.width - r.x) / r.w : ((e.clientY - box.top) / box.height - r.y) / r.h);
    },
    ondblclick: () => move(0.5),
    onkeydown: (e: KeyboardEvent) => {
      const step = { ArrowLeft: -0.05, ArrowUp: -0.05, ArrowRight: 0.05, ArrowDown: 0.05 }[e.key];
      if (step) { e.preventDefault(); move(s.at + step); }
    } });
  stage().append(el);
  return el;
}

/** Where a file path should go: the open terminal, or the last one used on that host. */
export function terminalFor(target: string): Tab | null {
  if (space.current.tab?.term && space.current.tab.target === target) return space.current.tab;
  if (space.lastTerm?.target === target) return space.lastTerm;
  return space.tabs.find((t) => t.term && t.target === target) ?? null;
}

/** Draws the tabs of every pane. */
function draw() {
  const where = place(space.root);
  const all = panes(space.root);
  // One set of buttons, in the top right corner of the window.
  const corner = all.filter((p) => where.get(p)!.y === 0).at(-1);
  const several = new Set(space.tabs.map((t) => t.target)).size > 1;
  for (const p of all) {
    const bar = bars.get(p);
    if (!bar) continue;
    const row = h("div", { className: "tabs", role: "tablist" }, ...p.tabs.map((t) => tabButton(p, t, several)));
    const scroll = bar.querySelector(".tabs")?.scrollLeft;
    bar.replaceChildren(h("div", { className: "tabbar" }, row, p === corner ? cornerTools(all.length > 1) : null));
    if (scroll !== undefined) row.scrollLeft = scroll;
    if (bar.dataset.shown !== (p.tab?.id ?? "")) {
      bar.dataset.shown = p.tab?.id ?? "";
      row.querySelector(".active")?.scrollIntoView({ block: "nearest", inline: "nearest" });
    }
  }
  saveSoon();
  stage().classList.toggle("empty", space.tabs.length === 0 && all.length < 2);
}

function tabButton(p: Pane<Tab>, t: Tab, several: boolean): HTMLElement {
  const hv = host(t.target);
  const s = hv && sessionsOf(hv).find((x) => x.id === t.term?.session);
  const el = h("div", { className: `tab${t === p.tab ? " active" : ""}` },
    h("button", { role: "tab", "aria-selected": String(t === p.tab), className: "tab-name", onclick: (e: Event) => { e.stopPropagation(); show(t); } },
      t.term ? null : fileIcon(t.title()),
      s?.agent?.status === "waiting" ? h("span", { className: "dot waiting" }) : null,
      h("span", {}, t.title()),
      several ? h("small", {}, hv?.name ?? t.target) : null),
    iconButton("close", t.term ? "Close tab (the session keeps running)" : "Close tab", (e) => { e.stopPropagation(); close(t); }));
  el.dataset.id = t.id;
  draggable(el, t.title(), { find: (x, y) => dropAt(t, x, y), beside: (over, after) => dropBeside(t, over, after) });
  return el;
}

/** Buttons for the pane in use, wherever it is, and for the window. */
function cornerTools(more: boolean): HTMLElement {
  const p = space.current;
  // Clicking them must not make the corner's own pane the one in use.
  const tools = h("div", { className: "tools", onclick: (e: Event) => e.stopPropagation() });
  const term = p.tab?.term;
  if (term) {
    tools.append(iconButton("image", "Add an image or file", async () => {
      const paths = await attempt(Go.PickFiles("Add to this session"));
      if (paths?.length) await term.attachFiles(paths);
    }));
  }
  if (p.tabs.length || more) {
    const keys = isMac ? ["⌘D", "⇧⌘D"] : ["Ctrl+Shift+D", "Ctrl+Shift+E"];
    const button = iconButton("split", "Split the window", () => menu(button, [
      { label: `Split right (${keys[0]})`, run: () => splitPane("row") },
      { label: `Split down (${keys[1]})`, run: () => splitPane("column") },
      ...(more ? [{ label: p.tabs.length === 1 ? "Close this pane, keep its tab" : "Close this pane, keep its tabs", run: () => closePane() }] : []),
    ]));
    tools.append(button);
  }
  const filesOpen = !document.getElementById("files")!.hidden;
  tools.append(h("button", { className: "tool", "aria-pressed": String(filesOpen), onclick: () => { toggleFiles(); draw(); } }, "Files"));
  return tools;
}

let toggleFiles = () => {};
export const setFilesToggle = (f: () => void) => { toggleFiles = f; arrange(); };
