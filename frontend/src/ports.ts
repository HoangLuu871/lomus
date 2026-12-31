import { Clipboard } from "@wailsio/runtime";
import * as Go from "../bindings/lomus/internal/app/app";
import type { PortView } from "../bindings/lomus/internal/app/models";
import { attempt, errorText, form, h, icon, iconButton, menu, toast } from "./ui";
import type { HostView } from "./state";

const address = (p: PortView) => `localhost:${p.local}`;
const openInBrowser = (p: PortView) => attempt(Go.OpenLink(`${/(^|:)8?443$/.test(p.remote) ? "https" : "http"}://${address(p)}/`));

/** Asks which port of a host to make reachable here. */
export async function forwardPort(hv: HostView) {
  await form({
    title: `Forward a port of ${hv.name}`, action: "Forward port",
    text: "Something that listens on the server, such as a dev server, opens on this computer. Only this computer can reach it.",
    fields: [
      { name: "remote", label: "Port on the server", placeholder: "3000",
        choices: async () => ((await Go.ListPorts(hv.target)) ?? []).filter((f) => !hv.ports?.some((p) => p.remote === f.remote)).slice(0, 12).map((f) => ({ value: f.remote, label: f.name ? `${f.remote} ${f.name}` : f.remote })) },
      { name: "local", label: "Port on this computer (optional)", placeholder: "The same, or the next free one" },
    ],
    submit: async (v) => {
      const local = await Go.ForwardPort(hv.target, v.remote, v.local);
      toast(`Port ${v.remote.trim()} is now at localhost:${local}.`);
    },
  });
}

/** A forwarded port under its host. A click opens it in the browser. */
export function portRow(hv: HostView, p: PortView): HTMLElement[] {
  const key = `port:${hv.target}:${p.local}`;
  const more = iconButton("more", `Actions for ${address(p)}`, () => menu(more, [
    { label: "Open in browser", run: () => void openInBrowser(p) },
    { label: "Copy address", run: () => void Clipboard.SetText(address(p)).then(() => toast(`Copied ${address(p)}.`), (e) => toast(errorText(e), "error")) },
    ...(p.error ? [{ label: "Try again", run: () => void Go.OpenPorts(hv.target) }] : []),
    { label: "Stop forwarding", danger: true, run: () => void attempt(Go.StopPort(hv.target, p.local)) },
  ]));
  more.dataset.key = `more:${key}`;
  const button = h("button", { className: "session-name", title: `Port ${p.remote} on ${hv.name}. Click to open in your browser.`, onclick: () => void openInBrowser(p) },
    icon("forward"), h("span", {}, address(p)), p.remote === String(p.local) ? null : h("small", {}, `from ${p.remote}`));
  button.dataset.key = key;
  return [h("div", { className: "session session-row" }, button, more),
    ...(p.error ? [h("p", { className: "host-error" }, errorText(p.error))] : [])];
}
