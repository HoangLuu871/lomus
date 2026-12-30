import * as Go from "../bindings/lomus/internal/app/app";
import type { GitDiff } from "../bindings/lomus/internal/app/models";
import { attempt, errorText, h, iconButton } from "./ui";
import { add, findTab, setFileOpener, show, type Tab } from "./tabs";
import { drawDiff } from "./diff";
import { highlight } from "./highlight";
import { host } from "./state";
import { settings } from "./settings";
import { download, sendPath } from "./files";

const IMAGES: Record<string, string> = { png: "image/png", jpg: "image/jpeg", jpeg: "image/jpeg", gif: "image/gif", webp: "image/webp", svg: "image/svg+xml", bmp: "image/bmp", ico: "image/x-icon", avif: "image/avif" };
const TEXT_LIMIT = 3_000_000;

export interface Change { status: string; old: string }

interface FileTab extends Tab { open: (change: Change | null) => void }

/** Opens a remote file in a tab: images, PDF, Markdown, or text. A changed file is compared with the last commit first. */
export function openFile(target: string, path: string, change: Change | null = null) {
  const old = findTab(`file:${target}:${path}`) as FileTab | undefined;
  if (old) {
    if (change) old.open(change);
    return show(old);
  }
  add(fileTab(target, path, change));
}

setFileOpener((s) => (s.file ? fileTab(s.target, s.file, s.status ? { status: s.status, old: s.old ?? "" } : null) : null));

let sideBySide: boolean | null = null; // null: by the room there is

function fileTab(target: string, path: string, change: Change | null): FileTab {
  const name = path.split("/").pop() ?? path;
  const body = h("div", { className: "doc-body" }, h("p", { className: "empty-note" }, "Opening…"));
  const tools = h("div", { className: "doc-tools" });
  let urls: string[] = [], cleanup: (() => void)[] = [];
  const tidy = () => { cleanup.forEach((f) => f()); urls.forEach((u) => URL.revokeObjectURL(u)); urls = []; cleanup = []; };
  let request = 0, comparing = !!change, offline = false;
  let diff: GitDiff | null = null;

  const load = async () => {
    const mine = ++request;
    offline = false;
    try {
      if (comparing && change) {
        diff = await Go.GitDiff(target, path, change.old);
        if (mine === request) await compare(mine);
      } else {
        const bytes = decode((await Go.ReadFile(target, path)) ?? "");
        if (mine !== request) return;
        tidy();
        draw();
        await render(name, bytes, body, urls, cleanup);
      }
    } catch (e) {
      if (mine !== request) return;
      offline = host(target)?.state !== "online";
      draw();
      body.className = "doc-body";
      body.replaceChildren(h("p", { className: "empty-note" }, errorText(e)));
    }
  };

  const compare = async (mine: number) => {
    const d = diff!;
    const wide = sideBySide ?? body.clientWidth / (settings.zoom / 100) >= 640;
    const view = d.binary || !d.lines?.length ? null : await drawDiff(name, d, wide);
    if (mine !== request) return;
    tidy();
    body.className = "doc-body";
    if (!view) {
      draw();
      return body.replaceChildren(h("p", { className: "empty-note" }, d.binary ? "This is a binary file, so its versions cannot be compared here." : "No changes to its text since the last commit."));
    }
    body.replaceChildren(d.cut ? h("p", { className: "empty-note" }, "Showing the first part of a very long comparison.") : "", view.el);
    const place = h("small", {});
    const step = (n: number) => { place.textContent = `${view.go(n)} of ${view.count}`; };
    draw(iconButton("up", "Previous change", () => step(-1)), place, iconButton("down", "Next change", () => step(1)),
      h("button", { onclick: () => { sideBySide = !wide; void compare(++request); } }, wide ? "One column" : "Side by side"));
    step(1);
  };

  const draw = (...extra: HTMLElement[]) => {
    const pick = (label: string, on: boolean) => h("button", { "aria-pressed": String(comparing === on), onclick: () => { if (comparing !== on) { comparing = on; void load(); } } }, label);
    tools.replaceChildren(...extra,
      ...(change && change.status !== "deleted" ? [h("div", { className: "switch" }, pick("Changes", true), pick("File", false))] : []),
      h("button", { onclick: () => void load() }, "Reload"),
      ...(comparing ? [] : [
        h("button", { onclick: () => sendPath(target, path) }, "Send path to agent"),
        h("button", { onclick: () => void download(target, path) }, host(target)?.local ? "Save a copy…" : "Download…")]));
  };
  draw();
  const el = h("div", { className: "doc" }, h("header", {}, h("span", { className: "doc-path", title: path }, path), tools), body);
  void load();
  return {
    id: `file:${target}:${path}`, target, el, title: () => name,
    open: (c) => { change = c; comparing = true; void load(); },
    closed: () => { request++; tidy(); },
    hostChanged: () => { if (offline && host(target)?.state === "online") void load(); },
    save: () => ({ target, file: path, ...(change ?? {}) }),
  };
}

const decode = (b64: string) => Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));

async function render(name: string, bytes: Uint8Array<ArrayBuffer>, body: HTMLElement, urls: string[], cleanup: (() => void)[]) {
  const ext = name.includes(".") ? name.split(".").pop()!.toLowerCase() : "";
  body.className = "doc-body";
  if (IMAGES[ext]) {
    // As an <img>, even an SVG cannot run scripts.
    const url = URL.createObjectURL(new Blob([bytes], { type: IMAGES[ext] }));
    urls.push(url);
    body.classList.add("image");
    body.replaceChildren(h("img", { src: url, alt: name, onerror: () => body.replaceChildren(h("p", { className: "empty-note" }, "This image could not be displayed.")) }));
    return;
  }
  if (ext === "pdf") return renderPDF(bytes, body, cleanup);
  if (bytes.subarray(0, 8000).includes(0)) {
    body.replaceChildren(h("p", { className: "empty-note" }, "This is a binary file, so there is no preview. You can download it."));
    return;
  }
  const text = new TextDecoder().decode(bytes);
  if (["md", "markdown", "mdx"].includes(ext)) return renderMarkdown(text, body);
  const code = h("code", {}, text.slice(0, TEXT_LIMIT));
  body.replaceChildren(h("pre", { className: "code" }, code));
  if (text.length > TEXT_LIMIT) body.prepend(h("p", { className: "empty-note" }, "Showing the first part of a very long file."));
  const html = await highlight(name, text);
  if (html !== null) code.innerHTML = html;
}

async function renderMarkdown(text: string, body: HTMLElement) {
  const [{ marked }, { default: DOMPurify }] = await Promise.all([import("marked"), import("dompurify")]);
  const html = await marked.parse(text.replace(/^---\n[\s\S]*?\n---\n/, ""));
  const article = h("article", { className: "markdown" });
  article.append(DOMPurify.sanitize(html, { RETURN_DOM_FRAGMENT: true, FORBID_TAGS: ["style", "form", "input", "button"], FORBID_ATTR: ["style", "id", "class"] }) ?? "");
  for (const img of article.querySelectorAll("img")) img.replaceWith(h("em", {}, `[image: ${img.alt || img.getAttribute("src") || "untitled"}]`));
  article.addEventListener("click", (e) => {
    const a = (e.target as Element).closest("a");
    if (!a) return;
    e.preventDefault(); // never navigate this window
    const href = a.getAttribute("href") ?? "";
    if (/^https?:/i.test(href)) void attempt(Go.OpenLink(href));
  });
  body.replaceChildren(article);
}

async function renderPDF(bytes: Uint8Array<ArrayBuffer>, body: HTMLElement, cleanup: (() => void)[]) {
  const [pdfjs, worker] = await Promise.all([import("pdfjs-dist/legacy/build/pdf.mjs"), import("pdfjs-dist/legacy/build/pdf.worker.min.mjs?url")]);
  pdfjs.GlobalWorkerOptions.workerSrc = worker.default;
  const task = pdfjs.getDocument({ data: bytes });
  cleanup.push(() => void task.destroy());
  const pdf = await task.promise;
  body.classList.add("pdf");
  body.replaceChildren();
  // Pages are drawn as they scroll into view, so long documents open quickly.
  const seen = new IntersectionObserver((entries) => {
    for (const e of entries) {
      if (!e.isIntersecting) continue;
      seen.unobserve(e.target);
      void draw(e.target as HTMLCanvasElement);
    }
  }, { root: body, rootMargin: "600px" });
  cleanup.push(() => seen.disconnect());
  const draw = async (canvas: HTMLCanvasElement) => {
    const page = await pdf.getPage(Number(canvas.dataset.page));
    const base = page.getViewport({ scale: 1 });
    const viewport = page.getViewport({ scale: (canvas.clientWidth / base.width) * Math.min(devicePixelRatio * settings.zoom / 100, 3) });
    canvas.width = viewport.width;
    canvas.height = viewport.height;
    canvas.style.aspectRatio = `${viewport.width} / ${viewport.height}`;
    await page.render({ canvas, viewport }).promise;
  };
  for (let n = 1; n <= pdf.numPages; n++) {
    const canvas = h("canvas", { "aria-label": `Page ${n} of ${pdf.numPages}`, role: "img" });
    canvas.dataset.page = String(n);
    body.append(canvas);
    seen.observe(canvas);
  }
}
