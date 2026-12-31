import * as Go from "../bindings/lomus/internal/app/app";
import type { FileEntry, GitStatus, Listing } from "../bindings/lomus/internal/app/models";
import { attempt, errorText, h, icon, iconButton, menu, toast } from "./ui";
import { getHosts, host, onHosts } from "./state";
import { activeTab, terminalFor } from "./tabs";
import { openFile } from "./viewer";
import { newSession } from "./newsession";
import { fileIcon } from "./fileicons";

const panel = document.getElementById("files")!;
let target = "";
let dir = "";
let query = "";
let request = 0;
const lastDir = new Map<string, string>(); // where each session's files were left
let followed = ""; // the session the panel shows, and the folder it was in
let followedPath = "";
let awaited = false; // the session is so new that its folder is not known yet

const title = h("strong", {});
const pathInput = h("input", { "aria-label": "Folder", spellcheck: false, autocomplete: "off",
  onkeydown: (e: KeyboardEvent) => { if (e.key === "Enter") void go(pathInput.value); } });
const search = h("input", { type: "search", placeholder: "Find a file below this folder", "aria-label": "Find a file", spellcheck: false, autocomplete: "off",
  oninput: () => { query = search.value.trim(); clearTimeout(timer); timer = window.setTimeout(load, 300); } });
let timer = 0;
const list = h("div", { className: "file-list" });
const gitBar = h("div", { className: "git-bar", hidden: true });

const LETTER: Record<string, string> = { modified: "M", added: "A", untracked: "U", deleted: "D", renamed: "R", conflict: "!" };
const RANK = ["renamed", "untracked", "added", "deleted", "modified", "conflict"]; // what a folder shows for its contents
let git: GitStatus | null = null;
let changed = new Map<string, string>(); // files, and the folders they are in
let ignored = new Set<string>(); // paths in this folder that git ignores
let onlyChanges = false;
let gitDir = ""; // the folder git was last asked about
let gitTimer = 0;
const seen = new Map<string, Listing>(); // shown at once while the folder is read again
const remember = (t: string, asked: string, l: Listing) => {
  if (seen.size > 300) seen.clear();
  for (const d of [asked, l.path]) seen.set(`${t} ${d}`, l);
};

panel.append(
  h("header", {}, title,
    iconButton("shell", "New session here", () => { if (target) void newSession(target, dir); }),
    iconButton("up", "Parent folder", () => void go(parentOf(dir))),
    iconButton("refresh", "Refresh", () => void load()),
    iconButton("plus", "Upload files here", async () => {
      const paths = await attempt(Go.PickFiles(`Upload to ${dir}`));
      if (paths?.length) await uploadHere(paths);
    }),
    iconButton("close", "Close files", () => { panel.hidden = true; onToggle(); })),
  pathInput, search, gitBar, list);

let onToggle = () => {};

/** The folder above. On Windows, "/" holds the drives. */
const parentOf = (d: string) => (/^[A-Za-z]:\/?$/.test(d) ? "/" : d.replace(/\/[^/]*\/?$/, "") || "/");

export function setup(changed: () => void) {
  onToggle = changed;
  onHosts(() => {
    if (panel.hidden || !followed || (!awaited && dir !== followedPath)) return; // browsing elsewhere
    const tab = activeTab();
    const s = tab && keyOf(tab.target, tab.term?.session) === followed ? sessionOf(tab.target, tab.term?.session) : undefined;
    if (s?.path && s.path !== followedPath) { followedPath = s.path; void open(tab!.target, s.path); } // it changed folder
  });
  onHosts(() => { if (!panel.hidden && target && host(target)?.state === "online" && list.dataset.stale) void load(); });
}

export function toggle() {
  panel.hidden = !panel.hidden;
  if (!panel.hidden) follow(true);
}

const keyOf = (t: string, session = "") => `${t} ${session}`;
const sessionOf = (t: string, session = "") => host(t)?.snap.sessions?.find((x) => x.id === session);

/** Points the panel at the session in use: its own folder, or where its files were left. */
export function follow(force = false) {
  const tab = activeTab();
  if (panel.hidden || (!tab && !force)) return;
  if (tab && !tab.term && tab.target === target && !force) return; // a document says nothing about folders
  const next = tab?.target || target || getHosts().find((hv) => hv.state === "online")?.target || "";
  if (!next) return void load();
  const key = keyOf(next, tab?.term?.session);
  if (key === followed && next === target && !force) return;
  followed = key;
  followedPath = sessionOf(next, tab?.term?.session)?.path ?? "";
  if (tab?.term?.session && !followedPath && !lastDir.has(key)) {
    awaited = true; // the list of hosts will bring it
    return;
  }
  void open(next, lastDir.get(key) || followedPath || "~");
}

export function browse(t: string, d: string) {
  panel.hidden = false;
  const tab = activeTab();
  followed = keyOf(t, tab?.target === t ? tab.term?.session : "");
  followedPath = "";
  onToggle();
  void open(t, d);
}

async function open(t: string, d: string) {
  awaited = false;
  if (t !== target) setGit(null);
  target = t;
  title.textContent = host(t)?.name ?? "Files";
  await go(d);
}

async function go(d: string) {
  dir = d;
  query = search.value = "";
  onlyChanges = false;
  await load();
}

/** Reads git's status, and again every few seconds, since agents keep changing files. */
async function loadGit(mine: number, asked = Go.GitStatus(target, dir)) {
  clearTimeout(gitTimer);
  const began = performance.now();
  const next = await asked.catch(() => null); // the listing already reports a lost connection
  if (mine !== request) return;
  const news = dir !== gitDir || JSON.stringify(next) !== JSON.stringify(git);
  gitDir = dir;
  if (news) setGit(next);
  // A large repository is asked less often.
  gitTimer = window.setTimeout(function again() {
    if (panel.hidden || mine !== request) return;
    if (document.hidden) gitTimer = window.setTimeout(again, 3000);
    else void loadGit(mine);
  }, Math.max(4000, (performance.now() - began) * 10));
  if (news && mine === request) await refreshRows(mine);
}

function setGit(next: GitStatus | null) {
  git = next?.root ? next : null;
  changed = new Map();
  ignored = new Set((git?.ignored ?? []).map((name) => `${dir.replace(/\/$/, "")}/${name}`));
  for (const c of git?.changes ?? []) {
    const path = c.path.replace(/\/$/, "");
    changed.set(path, c.status);
    for (let up = path; (up = up.slice(0, up.lastIndexOf("/"))).length > git!.root.length; ) {
      if (RANK.indexOf(c.status) > RANK.indexOf(changed.get(up) ?? "")) changed.set(up, c.status);
    }
  }
  const n = git?.changes?.length ?? 0;
  if (!n) onlyChanges = false;
  gitBar.hidden = !git;
  if (!git) return;
  const sync = [git.ahead ? `↑${git.ahead}` : "", git.behind ? `↓${git.behind}` : ""].join(" ").trim();
  gitBar.replaceChildren(icon("branch"), h("span", { title: git.root }, git.branch), sync ? h("small", { title: "Commits to push and pull" }, sync) : "",
    n ? h("button", { "aria-pressed": String(onlyChanges), onclick: () => { onlyChanges = !onlyChanges; setGit(git); void refreshRows(request); } }, n === 1 ? "1 change" : `${n} changes`)
      : h("small", {}, "No changes"));
}

/** A file's status: its own, or that of the new folder it is in. */
function statusOf(path: string): string {
  const own = changed.get(path);
  if (own) return own;
  return git?.changes?.some((c) => c.path.endsWith("/") && path.startsWith(c.path)) ? "untracked" : "";
}

/** Draws the list again with new statuses, keeping the scroll position. */
async function refreshRows(mine: number) {
  if (onlyChanges && git) {
    list.replaceChildren(...(git.changes ?? []).map((c) => {
      const path = c.path.replace(/\/$/, "");
      return row({ name: path.slice(git!.root.length + 1), path, dir: c.path.endsWith("/"), size: 0, modified: 0 }, true);
    }));
    return;
  }
  if (query) return;
  const draw = (l: Listing | null | undefined) => {
    if (!l || mine !== request || query || onlyChanges) return;
    const top = list.scrollTop;
    fill(l);
    list.scrollTop = top;
  };
  const old = seen.get(`${target} ${dir}`);
  draw(old);
  const [t, d] = [target, dir];
  const l = await Go.ListFiles(t, d).catch(() => null);
  if (l) remember(t, d, l);
  if (JSON.stringify(l) !== JSON.stringify(old)) draw(l);
}

function fill(l: Listing) {
  list.replaceChildren(...(l.entries ?? []).map((f) => row(f)));
  if (!l.entries?.length) list.append(h("p", { className: "empty-note" }, "This folder is empty."));
}

async function load() {
  const mine = ++request;
  clearTimeout(gitTimer);
  delete list.dataset.stale;
  if (!target) {
    list.replaceChildren(h("p", { className: "empty-note" }, "Open a session to see files on its host."));
    return;
  }
  list.classList.add("loading");
  let asked: ReturnType<typeof Go.GitStatus> | undefined;
  const show = (l: Listing) => {
    dir = pathInput.value = l.path;
    if (dir === followedPath) lastDir.delete(followed); // so that it goes on following
    else lastDir.set(followed, dir);
    if (git && dir !== git.root && !dir.startsWith(git.root + "/")) setGit(null);
    fill(l);
  };
  try {
    if (query) {
      const hits = (await Go.FindFiles(target, dir, query)) ?? [];
      if (mine !== request) return;
      list.replaceChildren(...hits.map((f) => row(f)));
      if (!hits.length) list.append(h("p", { className: "empty-note" }, `Nothing below this folder matches “${query}”.`));
      if (hits.length >= 300) list.append(h("p", { className: "empty-note" }, "Showing the first 300 matches."));
    } else {
      onlyChanges = false;
      const [t, wanted] = [target, dir];
      const old = seen.get(`${t} ${wanted}`);
      if (old) show(old);
      else pathInput.value = wanted;
      asked = Go.GitStatus(t, wanted); // at the same time, not after
      asked.catch(() => {}); // the listing reports a lost connection
      const l = (await Go.ListFiles(t, wanted))!;
      remember(t, wanted, l);
      if (mine !== request) return;
      if (!old || JSON.stringify(l) !== JSON.stringify(old)) {
        const top = old ? list.scrollTop : 0;
        show(l);
        list.scrollTop = top;
      }
    }
  } catch (e) {
    if (mine !== request) return;
    list.dataset.stale = "1";
    list.replaceChildren(h("p", { className: "empty-note" }, errorText(e)));
  } finally {
    if (mine === request) list.classList.remove("loading");
    if (mine === request && !list.dataset.stale) void loadGit(mine, asked);
  }
}

function row(f: FileEntry, inChanges = false): HTMLElement {
  const t = target;
  const status = statusOf(f.path);
  const gone = status === "deleted";
  const change = !f.dir && status ? { status, old: git?.changes?.find((c) => c.path === f.path)?.old ?? "" } : null;
  const more = iconButton("more", `Actions for ${f.name}`, () => menu(more, [
    ...(f.dir ? [{ label: "New session here…", run: () => void newSession(t, f.path) }] : []),
    { label: "Send path to agent", run: () => sendPath(t, f.path) },
    ...(f.dir || gone ? [] : [{ label: host(t)?.local ? "Save a copy…" : "Download…", run: () => void download(t, f.path) }]),
  ]));
  return h("div", { className: `file-row ${status ? `git-${status}` : ignored.has(f.path) ? "git-ignored" : ""}` },
    h("button", { className: "file-name", title: status ? `${f.path}\n${f.dir ? "Has changes" : status[0].toUpperCase() + status.slice(1)}` : ignored.has(f.path) ? `${f.path}\nIgnored by git` : f.path,
      onclick: () => (f.dir ? void go(f.path) : openFile(t, f.path, change)) },
      fileIcon(f.name, f.dir), h("span", {}, f.name), f.dir || query || inChanges ? null : h("small", {}, size(f.size)),
      status ? h("small", { className: "git-mark", "aria-label": status }, f.dir && !inChanges ? "●" : LETTER[status]) : null),
    more);
}

export function sendPath(t: string, path: string) {
  const tab = terminalFor(t);
  if (!tab?.term) return toast("Open a session on this host first.");
  if (host(t)?.snap.os === "Windows") void attempt(Go.UploadLocal(t, "", [path])).then((p) => { if (p?.length) tab.term!.insert(p[0]); }); // only quotes it
  else tab.term.insert(/^[\w@%+=:,./-]+$/.test(path) ? path : `'${path.replaceAll("'", `'\\''`)}'`);
  toast("Path added to the session");
}

export async function download(t: string, path: string) {
  if (await attempt(Go.Download(t, path))) toast("Saved");
}

export async function uploadHere(paths: string[]) {
  if (!target) return;
  const done = await attempt(Go.UploadLocal(target, dir, paths));
  if (done) toast(done.length === 1 ? "File uploaded" : `${done.length} files uploaded`);
  void load();
}

function size(n: number): string {
  if (n < 1024) return `${n} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let i = -1;
  do { n /= 1024; i++; } while (n >= 1024 && i < units.length - 1);
  return `${n < 10 ? n.toFixed(1) : Math.round(n)} ${units[i]}`;
}
