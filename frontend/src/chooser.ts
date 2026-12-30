import { AGENT_NAMES, getHosts, sessionsOf } from "./state";
import { closePane, hiddenTabs, isOpen, moveHere, openTerminal } from "./tabs";
import { newSession } from "./newsession";
import { h, icon } from "./ui";

/** What an empty pane offers: tabs that are out of sight, then sessions, then something new. */
export function chooser(): { key: string; draw: () => HTMLElement } {
  const online = getHosts().filter((hv) => hv.state === "online");
  const items: { icon: string; label: string; note: string; run: () => void }[] = [
    ...hiddenTabs().map((t) => ({ icon: t.term ? "shell" : "file", label: t.title(), note: "move here", run: () => moveHere(t) })),
    ...online.flatMap((hv) => sessionsOf(hv).filter((s) => !isOpen(hv.target, s.id)).map((s) => ({
      icon: "shell", label: s.name, note: s.agent ? `${AGENT_NAMES[s.agent.kind]} on ${hv.name}` : hv.name,
      run: () => openTerminal(hv.target, s.id, s.name) }))),
    ...online.map((hv) => ({ icon: "plus", label: "New session…", note: hv.name, run: () => void newSession(hv.target) })),
  ];
  return {
    key: JSON.stringify(items),
    draw: () => h("div", { className: "chooser" }, h("div", {},
      h("h2", {}, "Choose what to show here"),
      items.length ? null : h("p", {}, "Connect to a host first, from the list on the left."),
      ...items.map((i) => h("button", { onclick: i.run }, icon(i.icon), h("span", {}, i.label), h("small", {}, i.note))),
      h("button", { className: "close-pane", onclick: () => closePane() }, icon("close"), h("span", {}, "Close this pane")))),
  };
}
