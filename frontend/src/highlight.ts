const LIMIT = 300_000;

/** Colours code by its file name. Returns safe HTML, or null if it cannot. */
export async function highlight(name: string, text: string): Promise<string | null> {
  if (text.length > LIMIT) return null;
  const ext = name.includes(".") ? name.split(".").pop()!.toLowerCase() : "";
  const hljs = (await import("highlight.js/lib/common")).default;
  const lang = hljs.getLanguage(ext) ? ext : name.toLowerCase() === "dockerfile" ? "bash" : "";
  return lang ? hljs.highlight(text, { language: lang }).value : null; // hljs escapes its input
}

/** Splits highlighted HTML into lines, closing and reopening the spans that cross them. */
export function htmlLines(html: string): string[] {
  let open: string[] = [];
  return html.split("\n").map((line) => {
    const start = open.join("");
    for (const tag of line.match(/<span[^>]*>|<\/span>/g) ?? []) tag[1] === "/" ? open.pop() : open.push(tag);
    return start + line + "</span>".repeat(open.length);
  });
}
