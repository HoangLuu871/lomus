import { h } from "./ui";

export type Side = "left" | "right" | "top" | "bottom" | "middle";
export interface Box { x: number; y: number; w: number; h: number }
export interface Target { hint: Box; drop: () => void }

/** Lets a tab be dragged. find says what dropping at a point of the window would do. */
export function draggable(el: HTMLElement, name: string, o: { find: (x: number, y: number) => Target | null; beside: (over: string, after: boolean) => void }) {
  el.addEventListener("pointerdown", (down) => {
    if (down.button !== 0 || (down.target as Element).closest(".icon-button")) return;
    const stage = document.getElementById("stage")!; // outlives redraws of the tabs
    let ghost: HTMLElement | undefined, hint: HTMLElement | undefined;
    let run: (() => void) | undefined;
    const clear = () => stage.querySelectorAll(".drop-before, .drop-after").forEach((t) => t.classList.remove("drop-before", "drop-after"));
    const move = (e: PointerEvent) => {
      if (e.pointerId !== down.pointerId) return;
      if (!ghost) {
        if (Math.hypot(e.clientX - down.clientX, e.clientY - down.clientY) < 6) return;
        ghost = h("div", { className: "drag-ghost" }, name);
        hint = h("div", { className: "drop-hint", hidden: true });
        document.body.append(ghost);
        stage.append(hint);
        document.body.classList.add("dragging");
        stage.setPointerCapture(e.pointerId);
      }
      ghost.style.transform = `translate(${e.clientX + 12}px, ${e.clientY + 10}px)`;
      clear();
      run = undefined;
      hint!.hidden = true;
      const over = document.elementFromPoint(e.clientX, e.clientY);
      const tab = over?.closest<HTMLElement>(".tab");
      if (tab) {
        const r = tab.getBoundingClientRect();
        // Rectangles may leave zoom out in some browsers; the offset inside the tab never does.
        const zoom = Number(getComputedStyle(document.documentElement).getPropertyValue("--zoom")) || 1;
        const scale = Math.abs(r.width - tab.offsetWidth) < 1 ? zoom : 1;
        const after = e.clientX > (r.left + r.width / 2) * scale;
        tab.classList.add(after ? "drop-after" : "drop-before");
        run = () => o.beside(tab.dataset.id!, after);
      } else if (over && stage.contains(over)) {
        const t = o.find(e.clientX, e.clientY);
        if (!t) return;
        run = t.drop;
        hint!.hidden = false;
        Object.assign(hint!.style, { left: `${t.hint.x * 100}%`, top: `${t.hint.y * 100}%`, width: `${t.hint.w * 100}%`, height: `${t.hint.h * 100}%` });
      }
    };
    const end = (drop: boolean) => {
      removeEventListener("pointermove", move);
      removeEventListener("pointerup", up);
      removeEventListener("pointercancel", cancel);
      removeEventListener("blur", cancel);
      removeEventListener("keydown", key, true);
      if (!ghost) return;
      clear();
      ghost.remove();
      hint?.remove();
      document.body.classList.remove("dragging");
      // The click that follows belongs to the drag.
      const eat = (e: Event) => { e.preventDefault(); e.stopPropagation(); };
      addEventListener("click", eat, true);
      setTimeout(() => removeEventListener("click", eat, true), 0);
      if (drop) run?.();
    };
    const up = () => end(true);
    const cancel = () => end(false);
    const key = (e: KeyboardEvent) => { if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); end(false); } };
    addEventListener("pointermove", move);
    addEventListener("pointerup", up);
    addEventListener("pointercancel", cancel);
    addEventListener("blur", cancel);
    addEventListener("keydown", key, true);
  });
}

/** Which part of a pane a point is in, given as fractions of the pane. */
export function sideAt(x: number, y: number): Side {
  const near = Math.min(x, 1 - x, y, 1 - y);
  if (near > 0.28) return "middle";
  return near === x ? "left" : near === 1 - x ? "right" : near === y ? "top" : "bottom";
}

export function part(r: Box, side: Side): Box {
  switch (side) {
    case "left": return { ...r, w: r.w / 2 };
    case "right": return { ...r, x: r.x + r.w / 2, w: r.w / 2 };
    case "top": return { ...r, h: r.h / 2 };
    case "bottom": return { ...r, y: r.y + r.h / 2, h: r.h / 2 };
  }
  return r;
}
