// Read from the browser: Wails' System.IsMac() is still false while the page's scripts first run.
export const isMac = navigator.userAgent.includes("Macintosh");

type Child = Node | string | null | undefined | false;
type Props = Record<string, unknown>;

/** Builds an element. Text always becomes a text node, never HTML. */
export function h<K extends keyof HTMLElementTagNameMap>(tag: K, props: Props = {}, ...children: Child[]): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v as EventListener);
    else if (k in el && k !== "list") (el as any)[k] = v;
    else el.setAttribute(k, String(v));
  }
  for (const c of children) if (c || c === "") el.append(c as Node | string);
  return el;
}

const ICONS: Record<string, string> = {
  plus: "M8 3v10M3 8h10",
  close: "M4 4l8 8M12 4l-8 8",
  files: "M2 4h4l1.5 2H14v7H2z",
  image: "M2 3h12v10H2zM2 11l3.5-3.5L8 10l2-2 4 4M10.5 5.5h.01",
  shell: "M3 4l4 4-4 4M8.5 12H13",
  up: "M8 13V3M4 7l4-4 4 4",
  file: "M4 2h5l3 3v9H4zM9 2v3h3",
  folder: "M2 4h4l1.5 2H14v7H2z",
  code: "M5.5 4.5L2 8l3.5 3.5M10.5 4.5L14 8l-3.5 3.5",
  braces: "M6 2.5C4 2.5 5 7 3 8c2 1 1 5.5 3 5.5M10 2.5c2 0 1 4.5 3 5.5-2 1-1 5.5-3 5.5",
  react: "M1.5 8a6.5 2.6 0 1 0 13 0 6.5 2.6 0 1 0-13 0M4.7 2.4a2.6 6.5-30 1 0 6.6 11.2 2.6 6.5-30 1 0-6.6-11.2M8 8h.01",
  sliders: "M2 4h12M2 8h12M2 12h12M5 2.5v3M10.5 6.5v3M6.5 10.5v3",
  markdown: "M2 11.5v-7l3 3.5 3-3.5v7M12 4.5v6.5M10 9l2 2.5L14 9",
  lines: "M3 3.5h10M3 6.5h10M3 9.5h10M3 12.5h6",
  data: "M3 4c0-2 10-2 10 0v8c0 2-10 2-10 0zM3 4c0 2 10 2 10 0M3 8c0 2 10 2 10 0",
  archive: "M2 5l6-3 6 3v6l-6 3-6-3zM2 5l6 3 6-3M8 8v6",
  lock: "M3.5 7h9v6.5h-9zM5.5 7V5a2.5 2.5 0 0 1 5 0v2",
  branch: "M4.5 5.5v5M4.5 5.5a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3zM4.5 13.5a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3zM11.5 6.5a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3zM11.5 6.5c0 2.5-7 1.5-7 4",
  down: "M8 3v10M4 9l4 4 4-4",
  layers: "M8 2l6 3-6 3-6-3zM2 8l6 3 6-3M2 11l6 3 6-3",
  window: "M2 5h9v8H2zM5 5V3h9v8h-3",
  split: "M2 3h12v10H2zM8 3v10",
  settings: "M2 5h6M12 5h2M2 11h2M8 11h6M10 3.2v3.6M6 9.2v3.6",
  more: "M3.5 8h.01M8 8h.01M12.5 8h.01",
  forward: "M2 5h11M10 2l3 3-3 3M14 11H3M6 8l-3 3 3 3",
  refresh: "M13 8a5 5 0 1 1-1.5-3.5M13 2v3h-3",
};

export function icon(name: string): SVGSVGElement {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 16 16");
  svg.setAttribute("aria-hidden", "true");
  svg.classList.add("icon");
  const p = document.createElementNS("http://www.w3.org/2000/svg", "path");
  p.setAttribute("d", ICONS[name]);
  svg.append(p);
  return svg;
}

export function iconButton(name: string, label: string, onclick: (e: MouseEvent) => void, cls = ""): HTMLButtonElement {
  return h("button", { className: `icon-button ${cls}`, title: label, "aria-label": label, onclick }, icon(name));
}

export function errorText(e: unknown): string {
  let msg = e instanceof Error ? e.message : String(e);
  try {
    msg = JSON.parse(msg).message ?? msg; // Wails wraps Go errors in JSON
  } catch { /* plain text */ }
  return msg ? msg[0].toUpperCase() + msg.slice(1) : "Something went wrong";
}

export function toast(message: string, kind: "info" | "error" = "info") {
  const el = h("div", { className: `toast ${kind}` }, h("span", {}, message));
  const close = iconButton("close", "Dismiss", () => el.remove());
  el.append(close);
  document.getElementById("toasts")!.append(el);
  setTimeout(() => el.remove(), kind === "error" ? 9000 : 4000);
}

/** Runs an action and shows its error, if any. Returns undefined on failure. */
export async function attempt<T>(p: Promise<T>): Promise<T | undefined> {
  try {
    return await p;
  } catch (e) {
    toast(errorText(e), "error");
    return undefined;
  }
}

/** A small menu under an anchor. */
export function menu(anchor: HTMLElement, items: { label: string; danger?: boolean; run: () => void }[]) {
  document.querySelector(".menu")?.remove();
  const el = h("div", { className: "menu", role: "menu" });
  const close = () => {
    el.remove();
    removeEventListener("pointerdown", outside, true);
    removeEventListener("keydown", key, true);
  };
  const outside = (e: Event) => { if (!el.contains(e.target as Node)) close(); };
  const key = (e: KeyboardEvent) => {
    if (e.key === "Escape") { e.stopPropagation(); close(); anchor.focus(); }
    const buttons = [...el.querySelectorAll("button")];
    const step = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0;
    if (step) {
      e.preventDefault();
      const i = buttons.indexOf(document.activeElement as HTMLButtonElement);
      buttons[(i + step + buttons.length) % buttons.length].focus();
    }
  };
  for (const it of items) {
    el.append(h("button", { role: "menuitem", className: it.danger ? "danger" : "", onclick: () => { close(); it.run(); } }, it.label));
  }
  document.body.append(el);
  // The menu is zoomed like its anchor. Browsers differ on whether rectangles
  // include zoom, so measure that, then work in the menu's own pixels.
  const zoom = Number(getComputedStyle(document.documentElement).getPropertyValue("--zoom")) || 1;
  const included = el.getBoundingClientRect().width / el.offsetWidth || 1;
  const r = anchor.getBoundingClientRect();
  const [left, top, bottom] = [r.left / included, r.top / included, r.bottom / included];
  el.style.left = `${Math.max(4, Math.min(left, innerWidth / zoom - el.offsetWidth - 8))}px`;
  el.style.top = `${bottom + el.offsetHeight + 4 > innerHeight / zoom ? top - el.offsetHeight - 4 : bottom + 4}px`;
  addEventListener("pointerdown", outside, true);
  addEventListener("keydown", key, true);
  el.querySelector("button")?.focus();
}

export interface Field { name: string; label: string; value?: string; type?: string; placeholder?: string; hint?: string; options?: { value: string; label: string }[]; suggest?: (typed: string) => Promise<string[] | null>; browse?: () => Promise<string | undefined>; choices?: () => Promise<{ value: string; label: string }[]> }

/** Folder suggestions under a field. Picking one looks inside it. */
function suggestions(input: HTMLInputElement, find: (typed: string) => Promise<string[] | null>): HTMLElement {
  const list = h("div", { className: "suggest", role: "listbox", id: "suggest", hidden: true });
  input.setAttribute("role", "combobox");
  input.setAttribute("aria-controls", "suggest");
  let timer = 0, request = 0, at = -1;
  const items = () => [...list.children] as HTMLElement[];
  const hide = () => { request++; clearTimeout(timer); list.hidden = true; at = -1; };
  const mark = (i: number) => {
    at = i;
    items().forEach((el, n) => el.setAttribute("aria-selected", String(n === i)));
    items()[i]?.scrollIntoView({ block: "nearest" });
  };
  const pick = (value: string) => {
    input.value = value.replace(/\/*$/, "/");
    input.focus();
    look(0);
  };
  const look = (wait: number) => {
    clearTimeout(timer);
    const mine = ++request;
    timer = window.setTimeout(async () => {
      const found = (await find(input.value).catch(() => null)) ?? [];
      if (mine !== request) return;
      at = -1;
      // Not buttons: this sits in a label, and Tab should go on to the next field.
      list.replaceChildren(...found.map((f) => h("div", { role: "option", onpointerdown: (e: Event) => { e.preventDefault(); pick(f); } }, f)));
      list.hidden = !found.length;
    }, wait);
  };
  input.addEventListener("input", () => look(150));
  input.addEventListener("focus", () => look(0));
  // Hiding the list moves the buttons below it, so let a click on one finish first.
  let pressed = false;
  const press = () => {
    if (!input.isConnected) return removeEventListener("pointerdown", press, true);
    pressed = true;
    addEventListener("pointerup", () => { pressed = false; }, { once: true });
  };
  addEventListener("pointerdown", press, true);
  input.addEventListener("blur", () => {
    if (pressed) addEventListener("pointerup", () => setTimeout(hide), { once: true });
    else hide();
  });
  list.addEventListener("click", (e) => e.preventDefault());
  input.addEventListener("keydown", (e) => {
    const n = items().length;
    if (list.hidden || !n) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") mark(e.key === "ArrowDown" ? (at + 1) % n : (at + (at < 0 ? n : n - 1)) % n);
    else if (e.key === "Enter" && at >= 0) pick(items()[at].textContent!);
    else if (e.key === "Escape") hide();
    else return;
    e.preventDefault();
    e.stopPropagation();
  });
  return list;
}

/** Buttons under a field that fill it in. They appear once they are known. */
function choiceButtons(input: HTMLInputElement, find: NonNullable<Field["choices"]>): HTMLElement {
  const row = h("div", { className: "choices", hidden: true });
  void find().then((all) => {
    row.append(...all.map((c) => h("button", { type: "button", onclick: (e: Event) => { e.preventDefault(); input.value = c.value; input.focus(); } }, c.label)));
    row.hidden = !all.length;
  }, () => { /* only a shortcut: the field can be typed in */ });
  return row;
}

/**
 * A modal form. Resolves with the values, or null if cancelled. If submit
 * throws, the message is shown and the form stays open.
 */
export function form(opts: {
  title: string; text?: string; mono?: string; fields?: Field[]; action: string; danger?: boolean; cancel?: string;
  submit?: (v: Record<string, string>) => Promise<unknown>; signal?: AbortSignal;
}): Promise<Record<string, string> | null> {
  return new Promise((resolve) => {
    const error = h("p", { className: "form-error", role: "alert", hidden: true });
    const go = h("button", { className: opts.danger ? "primary danger" : "primary", type: "submit" }, opts.action);
    const controls = (opts.fields ?? []).map((f) => {
      const input = f.options
        ? h("select", { name: f.name }, ...f.options.map((o) => h("option", { value: o.value, selected: o.value === f.value }, o.label)))
        : h("input", { name: f.name, type: f.type ?? "text", value: f.value ?? "", placeholder: f.placeholder ?? "", autocomplete: "off", spellcheck: false, autocapitalize: "off" });
      const pick = f.browse && h("button", { type: "button", onclick: async (e: Event) => { e.preventDefault(); const v = await f.browse!(); if (v) input.value = v; } }, "Choose…");
      return h("label", {}, h("span", {}, f.label), pick ? h("div", { className: "with-button" }, input, pick) : input, f.hint ? h("small", {}, f.hint) : null,
        f.suggest ? suggestions(input as HTMLInputElement, f.suggest) : null,
        f.choices ? choiceButtons(input as HTMLInputElement, f.choices) : null);
    });
    const body = h("form", {
      onsubmit: async (e: Event) => {
        e.preventDefault();
        const values = Object.fromEntries([...new FormData(body)].map(([k, v]) => [k, String(v)]));
        if (opts.submit) {
          go.disabled = true;
          try {
            await opts.submit(values);
          } catch (err) {
            error.textContent = errorText(err);
            error.hidden = false;
            go.disabled = false;
            return;
          }
        }
        done(values);
      },
    },
      h("h2", {}, opts.title),
      opts.text ? h("p", { className: "form-text" }, opts.text) : null,
      opts.mono ? h("pre", { className: "form-mono" }, opts.mono) : null,
      ...controls, error,
      h("div", { className: "form-actions" }, h("button", { type: "button", onclick: () => done(null) }, opts.cancel ?? "Cancel"), go));
    const dialog = h("dialog", { oncancel: (e: Event) => { e.preventDefault(); done(null); } }, body);
    let finished = false;
    const done = (v: Record<string, string> | null) => {
      if (finished) return;
      finished = true;
      dialog.close();
      dialog.remove();
      resolve(v);
    };
    opts.signal?.addEventListener("abort", () => done(null));
    document.body.append(dialog);
    dialog.showModal();
    (dialog.querySelector("input,select") as HTMLElement | null ?? go).focus();
  });
}
