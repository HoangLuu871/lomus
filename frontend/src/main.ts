import "@xterm/xterm/css/xterm.css";
import "./style.css";
import { Events } from "@wailsio/runtime";
import * as Go from "../bindings/lomus/internal/app/app";
import { form, h, isMac, toast } from "./ui";
import { host, setHosts, windowName, type HostView } from "./state";
import * as files from "./files";
import * as sidebar from "./sidebar";
import * as tabs from "./tabs";
import { chooser } from "./chooser";
import { loadSettings } from "./settings";
import * as updates from "./updates";
import * as workspaces from "./workspaces";

document.body.classList.toggle("mac", isMac);

interface Prompt { host: string; kind: string; message: string; secret: boolean }

// One question at a time: two hosts may both need a password.
let queue = Promise.resolve();
const open = new Map<string, AbortController>();

function ask(id: string, p: Prompt) {
  const gone = new AbortController();
  open.set(id, gone);
  queue = queue.then(async () => {
    if (gone.signal.aborted) return;
    const name = host(p.host)?.name ?? p.host;
    const [first, ...rest] = p.message.split("\n");
    const v = p.kind === "hostkey"
      ? await form({ title: `Trust ${name}?`, text: `${first} Check that this fingerprint matches the server before you continue.`, mono: rest.join("\n"), action: "Trust and connect", signal: gone.signal })
      : await form({ title: `Sign in to ${name}`, action: "Continue", signal: gone.signal, fields: [{ name: "v", label: p.message, type: p.secret ? "password" : "text" }] });
    open.delete(id);
    if (!gone.signal.aborted) void Go.Answer(id, p.kind === "hostkey" ? "yes" : v?.v ?? "", v !== null);
  });
}

Events.On("prompt", (e) => { const d = e.data as { id: string; prompt: Prompt }; ask(d.id, d.prompt); });
Events.On("prompt:gone", (e) => open.get(e.data as string)?.abort());
Events.On("hosts", (e) => setHosts(e.data as HostView[]));
Events.On("files:dropped", (e) => {
  const d = e.data as { window: string; zone: string; paths: string[] | null };
  if (d.window !== windowName || !d.paths?.length) return;
  if (d.zone === "files") return void files.uploadHere(d.paths);
  const term = (tabs.findTab(d.zone.replace(/^pane:/, "")) ?? tabs.activeTab())?.term;
  if (term) void term.attachFiles(d.paths);
  else toast("Open a session first, then drop files on it.");
});

document.getElementById("stage")!.append(h("div", { className: "welcome" },
  h("h1", {}, "Pick a session to open it here"),
  h("p", {}, "Click a host to connect. Its sessions appear below it, with what each agent is doing."),
  h("p", {}, "Closing a tab or quitting Lomus never stops a session.")));

tabs.setChooser(chooser);
tabs.listen();
void loadSettings();
sidebar.setup();
const refresh = () => { files.follow(); sidebar.draw(); };
tabs.setTabListener(refresh);
tabs.setFilesToggle(files.toggle);
files.setup(() => tabs.setFilesToggle(files.toggle));

const load = async () => setHosts(await Go.Hosts());
void updates.setup(document.getElementById("sidebar")!);
void load().then(() => workspaces.setup(document.getElementById("sidebar")!));
addEventListener("focus", () => void load()); // picks up edits to ~/.ssh/config
