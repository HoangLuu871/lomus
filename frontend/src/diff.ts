import type { DiffLine, GitDiff } from "../bindings/lomus/internal/app/models";
import { highlight, htmlLines } from "./highlight";
import { h } from "./ui";

type Row = { a?: DiffLine; b?: DiffLine; gap?: string };

/** Puts removed lines next to the lines that replaced them. */
export function pair(lines: DiffLine[]): Row[] {
  const rows: Row[] = [];
  for (let i = 0; i < lines.length; ) {
    const l = lines[i];
    if (l.kind === "@") { rows.push({ gap: l.text }); i++; continue; }
    if (l.kind === " ") { rows.push({ a: l, b: l }); i++; continue; }
    const out: DiffLine[] = [], into: DiffLine[] = [];
    while (lines[i]?.kind === "-") out.push(lines[i++]);
    while (lines[i]?.kind === "+") into.push(lines[i++]);
    for (let n = 0; n < Math.max(out.length, into.length); n++) rows.push({ a: out[n], b: into[n] });
  }
  return rows;
}

/** The part that differs between two versions of a line, or null if little is shared. */
export function changedPart(a: string, b: string): { from: number; a: number; b: number } | null {
  const max = Math.min(a.length, b.length);
  let from = 0, end = 0;
  while (from < max && a[from] === b[from]) from++;
  while (end < max - from && a[a.length - 1 - end] === b[b.length - 1 - end]) end++;
  const shared = a.slice(0, from).trim().length + a.slice(a.length - end).trim().length;
  return shared * 3 < Math.max(a.trim().length, b.trim().length) ? null : { from, a: a.length - end, b: b.length - end };
}

/** Marks characters from..to, whatever elements they are in. */
function mark(el: HTMLElement, from: number, to: number) {
  const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  const texts: Text[] = [];
  while (walk.nextNode()) texts.push(walk.currentNode as Text);
  let at = 0;
  for (const t of texts) {
    const start = Math.max(from - at, 0), end = Math.min(to - at, t.length);
    at += t.length;
    if (start >= end) continue;
    const part = t.splitText(start);
    part.splitText(end - start);
    const m = h("mark");
    part.replaceWith(m);
    m.append(part);
  }
}

export interface DiffView { el: HTMLElement; count: number; go: (step: number) => number }

/** Draws a comparison with the last commit, side by side or in one column. */
export async function drawDiff(name: string, d: GitDiff, wide: boolean): Promise<DiffView> {
  const lines = d.lines ?? [];
  const colours = async (side: "old" | "new") => {
    const mine = lines.filter((l) => l[side]);
    const html = await highlight(name, mine.map((l) => l.text).join("\n")).catch(() => null);
    return new Map(html === null ? [] : htmlLines(html).map((s, i) => [mine[i], s] as const));
  };
  const [before, after] = await Promise.all([colours("old"), colours("new")]);
  const text = (l: DiffLine | undefined, side: "old" | "new", part?: [number, number]) => {
    const el = h("code");
    const html = l && (side === "old" ? before : after).get(l);
    if (html !== undefined) el.innerHTML = html;
    else el.textContent = l?.text ?? "";
    if (part) mark(el, ...part);
    return el;
  };
  const num = (n: number | undefined) => h("span", { className: "num" }, n ? String(n) : "");

  const body = h("div", { className: `diff ${wide ? "wide-diff" : "inline-diff"}` });
  const blocks: HTMLElement[] = [];
  let inBlock = false;
  const put = (row: HTMLElement, changed: boolean) => {
    if (changed && !inBlock) blocks.push(row);
    inBlock = changed;
    body.append(row);
  };
  if (wide) body.append(h("div", { className: "diff-head" }, h("span", {}, "Last commit"), h("span", {}, "Now")));
  let removed: HTMLElement[] = [], added: HTMLElement[] = [];
  const flush = () => { [...removed, ...added].forEach((r) => put(r, true)); removed = []; added = []; };
  for (const { a, b, gap } of pair(lines)) {
    if (gap !== undefined) {
      flush();
      put(h("div", { className: "diff-gap" }, gap ? `⋯ ${gap}` : "⋯"), false);
      continue;
    }
    const same = a === b;
    const part = !same && a && b ? changedPart(a.text, b.text) : null;
    const old = part ? [part.from, part.a] as [number, number] : undefined;
    const now = part ? [part.from, part.b] as [number, number] : undefined;
    if (wide) {
      put(h("div", { className: "diff-row" },
        h("div", { className: `side old${same ? "" : a ? " del" : " none"}` }, num(a?.old), text(a, "old", old)),
        h("div", { className: `side now${same ? "" : b ? " ins" : " none"}` }, num(b?.new), text(b, "new", now))), !same);
    } else if (same) {
      flush();
      put(h("div", { className: "diff-row" }, num(a!.old), num(b!.new), text(b, "new")), false);
    } else {
      if (a) removed.push(h("div", { className: "diff-row del" }, num(a.old), num(0), text(a, "old", old)));
      if (b) added.push(h("div", { className: "diff-row ins" }, num(0), num(b.new), text(b, "new", now)));
    }
  }
  flush();
  // Selecting text in one side leaves the other out.
  body.addEventListener("pointerdown", (e) => { body.dataset.select = (e.target as Element).closest(".old") ? "old" : "now"; });

  let at = -1;
  return { el: body, count: blocks.length, go: (step) => {
    if (!blocks.length) return 0;
    at = (at + step + blocks.length) % blocks.length;
    blocks[at].scrollIntoView({ block: "center" });
    blocks.forEach((b, i) => b.classList.toggle("here", i === at));
    return at + 1;
  } };
}
