/** How the window is split: a tree whose leaves are panes. No drawing here. */
/** tab is the one showing, out of tabs. el is what an empty pane shows. */
export interface Pane<T> { tabs: T[]; tab: T | null; el?: HTMLElement }
export interface Split<T> { dir: "row" | "column"; at: number; a: Node<T>; b: Node<T> }
export type Node<T> = Pane<T> | Split<T>;
export interface Rect { x: number; y: number; w: number; h: number } // fractions of the stage

const isSplit = <T>(n: Node<T>): n is Split<T> => "dir" in n;

export function panes<T>(n: Node<T>): Pane<T>[] {
  return isSplit(n) ? [...panes(n.a), ...panes(n.b)] : [n];
}

const swap = <T>(n: Node<T>, old: Node<T>, next: Node<T>): Node<T> => {
  if (n === old) return next;
  if (isSplit(n)) { n.a = swap(n.a, old, next); n.b = swap(n.b, old, next); }
  return n;
};

/** Splits a pane in two and returns the new tree and the new, empty pane, which comes first if before is set. */
export function split<T>(root: Node<T>, pane: Pane<T>, dir: "row" | "column", before = false): [Node<T>, Pane<T>] {
  const fresh: Pane<T> = { tabs: [], tab: null };
  return [swap(root, pane, { dir, at: 0.5, ...(before ? { a: fresh, b: pane } : { a: pane, b: fresh }) }), fresh];
}

/** Removes a pane; its neighbour takes the space. Returns the tree and the pane to use next. */
export function remove<T>(root: Node<T>, pane: Pane<T>): [Node<T>, Pane<T>] {
  const parent = splits(root).find((s) => s.a === pane || s.b === pane);
  if (!parent) return [root, panes(root)[0]];
  const other = parent.a === pane ? parent.b : parent.a;
  return [swap(root, parent, other), panes(other)[0]];
}

export function splits<T>(n: Node<T>): Split<T>[] {
  return isSplit(n) ? [n, ...splits(n.a), ...splits(n.b)] : [];
}

/** Where every pane and split goes. */
export function place<T>(n: Node<T>, r: Rect = { x: 0, y: 0, w: 1, h: 1 }, out = new Map<Node<T>, Rect>()): Map<Node<T>, Rect> {
  out.set(n, r);
  if (isSplit(n)) {
    const [a, b] = n.dir === "row"
      ? [{ ...r, w: r.w * n.at }, { ...r, x: r.x + r.w * n.at, w: r.w * (1 - n.at) }]
      : [{ ...r, h: r.h * n.at }, { ...r, y: r.y + r.h * n.at, h: r.h * (1 - n.at) }];
    place(n.a, a, out);
    place(n.b, b, out);
  }
  return out;
}
