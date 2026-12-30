import { icon } from "./ui";

const BLUE = "#6fb7e9", YELLOW = "#e0b65c", GREEN = "#8fbf7f", RED = "#e5746a", PINK = "#c594d6", TEAL = "#6cc4bd", ORANGE = "#e39a5f", GREY = "#929c97";

// Languages show their usual letters; other kinds show a drawing.
const LETTERS: Record<string, [string, string]> = {
  ts: ["TS", BLUE], mts: ["TS", BLUE], cts: ["TS", BLUE], js: ["JS", YELLOW], mjs: ["JS", YELLOW], cjs: ["JS", YELLOW],
  go: ["GO", TEAL], py: ["PY", BLUE], ipynb: ["PY", ORANGE], rs: ["RS", ORANGE], rb: ["RB", RED], php: ["PH", PINK], java: ["JV", RED], kt: ["KT", PINK], swift: ["SW", ORANGE],
  c: ["C", BLUE], h: ["H", PINK], cpp: ["C+", BLUE], cc: ["C+", BLUE], hpp: ["H+", PINK], cs: ["C#", GREEN], dart: ["DA", TEAL], lua: ["LU", BLUE], ex: ["EX", PINK], exs: ["EX", PINK], scala: ["SC", RED], zig: ["ZG", ORANGE],
  css: ["#", BLUE], scss: ["#", PINK], sass: ["#", PINK], less: ["#", BLUE], vue: ["V", GREEN], svelte: ["S", ORANGE], graphql: ["GQ", PINK], proto: ["PB", TEAL], tf: ["TF", PINK],
};
const DRAWN: Record<string, [string, string]> = {
  tsx: ["react", BLUE], jsx: ["react", TEAL], html: ["code", ORANGE], htm: ["code", ORANGE], xml: ["code", ORANGE],
  json: ["braces", YELLOW], jsonc: ["braces", YELLOW], jsonl: ["braces", YELLOW], yaml: ["sliders", PINK], yml: ["sliders", PINK], toml: ["sliders", GREY], ini: ["sliders", GREY], conf: ["sliders", GREY], cfg: ["sliders", GREY], env: ["sliders", YELLOW],
  md: ["markdown", BLUE], mdx: ["markdown", YELLOW], markdown: ["markdown", BLUE], txt: ["lines", GREY], log: ["lines", GREY], rst: ["lines", GREY], pdf: ["lines", RED], doc: ["lines", BLUE], docx: ["lines", BLUE],
  png: ["image", PINK], jpg: ["image", PINK], jpeg: ["image", PINK], gif: ["image", PINK], webp: ["image", PINK], svg: ["image", YELLOW], ico: ["image", PINK], bmp: ["image", PINK], avif: ["image", PINK],
  sh: ["shell", GREEN], bash: ["shell", GREEN], zsh: ["shell", GREEN], fish: ["shell", GREEN], ps1: ["shell", BLUE],
  sql: ["data", PINK], db: ["data", GREY], sqlite: ["data", GREY], csv: ["data", GREEN], xlsx: ["data", GREEN], parquet: ["data", TEAL],
  zip: ["archive", ORANGE], gz: ["archive", ORANGE], tgz: ["archive", ORANGE], tar: ["archive", ORANGE], xz: ["archive", ORANGE], zst: ["archive", ORANGE], "7z": ["archive", ORANGE],
  lock: ["lock", GREY], pem: ["lock", YELLOW], key: ["lock", YELLOW], pub: ["lock", GREY],
};
const NAMES: Record<string, [string, string]> = {
  dockerfile: ["archive", BLUE], "docker-compose.yml": ["archive", BLUE], "compose.yaml": ["archive", BLUE], makefile: ["shell", ORANGE], license: ["lines", YELLOW],
  "package-lock.json": ["lock", GREY], "pnpm-lock.yaml": ["lock", GREY], "go.sum": ["lock", GREY], "go.mod": ["sliders", TEAL],
  ".gitignore": ["branch", ORANGE], ".gitattributes": ["branch", ORANGE], ".gitmodules": ["branch", ORANGE], ".env": ["sliders", YELLOW],
};

/** A picture for a file, by its name. */
export function fileIcon(name: string, dir = false): SVGSVGElement {
  if (dir) return tint(icon("folder"), "#8aa4b8");
  const low = name.toLowerCase();
  const ext = low.includes(".") ? low.split(".").pop()! : "";
  const own = NAMES[low] ?? (low.startsWith(".env.") ? NAMES[".env"] : undefined);
  const letters = own ? undefined : LETTERS[ext];
  if (letters) {
    const svg = tint(icon("file"), letters[1]);
    const text = document.createElementNS("http://www.w3.org/2000/svg", "text");
    text.textContent = letters[0];
    text.setAttribute("x", "8");
    text.setAttribute("y", "12");
    svg.classList.add("letters");
    svg.replaceChildren(text);
    return svg;
  }
  const [shape, colour] = own ?? DRAWN[ext] ?? ["file", GREY];
  return tint(icon(shape), colour);
}

function tint(svg: SVGSVGElement, colour: string) {
  svg.classList.add("file-icon");
  svg.style.color = colour;
  return svg;
}
