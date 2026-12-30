import type { HostView } from "../bindings/lomus/internal/app/models";
import type { Session } from "../bindings/lomus/internal/agents/models";

export type { HostView, Session };

export const AGENT_NAMES: Record<string, string> = { claude: "Claude", codex: "Codex", pi: "Pi" };
export const STATUS_NAMES: Record<string, string> = { working: "Working", waiting: "Needs you", idle: "Idle" };

/** Which window this is. Terminal ids start with it, so that closing the window detaches them. */
export const windowName = new URLSearchParams(location.search).get("window") || "main";

let hosts: HostView[] = [];
const listeners: (() => void)[] = [];

export const getHosts = () => hosts;
export const host = (target: string) => hosts.find((h) => h.target === target);
export const sessionsOf = (h: HostView): Session[] => h.snap.sessions ?? [];

export function onHosts(f: () => void) { listeners.push(f); }
export function setHosts(next: HostView[] | null) {
  hosts = next ?? [];
  listeners.forEach((f) => f());
}
