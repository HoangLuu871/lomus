import * as Go from "../bindings/lomus/internal/app/app";
import { AGENT_NAMES, host, sessionsOf } from "./state";
import { activeTab, openTerminal } from "./tabs";
import { attempt, form } from "./ui";

/** Asks what to start and where, then opens it. */
export async function newSession(target: string, dir = "") {
  // Just after connecting, the names already in use are not known yet.
  for (let i = 0; i < 50 && host(target)?.state === "online" && !host(target)?.snap.home; i++) await new Promise((r) => setTimeout(r, 100));
  const hv = host(target);
  if (!hv) return;
  const taken = new Set(sessionsOf(hv).map((s) => s.name));
  let n = 1;
  while (taken.has(`work-${n}`)) n++;
  const tab = activeTab();
  const here = tab?.target === target ? sessionsOf(hv).find((s) => s.id === tab.term?.session)?.path : "";
  const shells = await Go.Shells(target).catch(() => null) ?? [];
  let id = "", name = "";
  const done = await form({
    title: `New session on ${hv.name}`, action: "Start session",
    fields: [
      { name: "agent", label: "Start with", value: "claude", options: [...Object.entries(AGENT_NAMES).map(([value, label]) => ({ value, label })), ...(shells.length ? shells : [{ value: "", label: "Just a shell" }])] },
      { name: "name", label: "Session name", value: `work-${n}` },
      { name: "dir", label: hv.local ? "Folder" : "Folder on the host", value: dir || here || "~", suggest: (typed) => Go.SuggestFolders(target, typed),
        browse: hv.local ? () => attempt(Go.PickFolder("Start the session in")) : undefined },
    ],
    submit: async (v) => { name = v.name; id = await Go.NewSession(target, v.name, v.dir, v.agent); },
  });
  if (done) openTerminal(target, id, name);
}
