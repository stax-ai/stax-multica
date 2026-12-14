// Voxel mascots for the factory floor. Each agent is the same blocky worker
// in its own colour, with a prop picked from its name (a hard hat for a
// builder, glasses for a reviewer...). Grids are 24 wide; the body sits at
// (4, 4) and props paint over it.

export type Overlay = [x: number, y: number, rows: string[]];

/** Cell colours shared by the body and every prop. `o` is the agent's own colour. */
export const PALETTE: Record<string, string> = {
  e: "#141414", y: "#f5c542", w: "#e8e8e8", g: "#9aa0a6", k: "#6b6b6b",
  b: "#00c1ef", n: "#4ade80", r: "#ef4444", p: "#c084fc", t: "#8b5a3c",
};

export const BODY = [
  "..oooooooooooo..",
  "..oooooooooooo..",
  "..ooeooooooeoo..",
  "..ooeooooooeoo..",
  "oooooooooooooooo",
  "oooooooooooooooo",
  "..oooooooooooo..",
  "..oooooooooooo..",
  "...o.o....o.o...",
  "...o.o....o.o...",
];

const PROPS: [match: RegExp, overlays: Overlay[]][] = [
  [/triag|intake|dispatch|rout/i, [[19, 6, [".kk.", "wwww", "wkkw", "wwww", "wkkw", "wwww"]], [6, 2, ["..rrrrrrrr..", "rrrrrrrrrrrr"]]]],
  [/review/i, [[7, 5, ["www....www", "w.wwwwww.w", "w.w....w.w", "www....www"]], [20, 4, [".gg.", "g..g", "g..g", ".gg."]], [20, 8, ["t"]]]],
  [/secur|guard|audit/i, [[6, 2, ["kkkkkkkkkkkk", "kkkkkkkkkkkk"]], [10, 8, ["bbbb", "bwwb", "bbbb", ".bb."]]]],
  [/verif|test|qa\b|check/i, [[6, 6, ["bbwbbbbbbwbb"]], [10, 9, ["...n", "n.n.", ".n.."]]]],
  [/engineer|build|dev|code|fix/i, [[5, 1, [".....yyyy.....", "...yyyyyyyy...", "yyyyyyyyyyyyyy"]]]],
  [/manag|lead|coord/i, [[6, 1, ["...pppppp...", "..pppppppp..", "pppppppppppp"]], [11, 8, ["bb", "bb", ".b"]]]],
  [/support|help|analyst/i, [[5, 2, ["...kkkkkkkk...", "..k........k..", ".k..........k.", "kk..........kk", "kk..........kk"]], [7, 7, ["k"]], [8, 8, ["kk"]]]],
  [/env|ops|infra|keeper|devops/i, [[1, 3, ["g.g", "ggg", ".g.", ".g.", ".g."]], [6, 2, ["..nnnnnnnn..", "nnnnnnnnnnnn"]]]],
];

/** The prop overlays for an agent, chosen from its name; none when nothing matches. */
export function propsFor(name: string): Overlay[] {
  return PROPS.find(([match]) => match.test(name))?.[1] ?? [];
}

/** Body colours, assigned to agents in list order so neighbours differ. */
const BODY_COLORS = ["#D97757", "#5b8def", "#3fb68b", "#c77dd8", "#e0a43a", "#e05d7b", "#45b5c4", "#8a8f98"];

export function bodyColor(index: number): string {
  return BODY_COLORS[index % BODY_COLORS.length]!;
}

export interface MascotGrid {
  width: number;
  height: number;
  /** Row-major cells; "." is empty. */
  cells: string[][];
  /** True where the cell belongs to the body block. */
  body: boolean[][];
}

/** The mascot's pixel grid: body first, then its props on top. */
export function mascotGrid(name: string): MascotGrid {
  const width = 24, height = 14;
  const cells = Array.from({ length: height }, () => Array<string>(width).fill("."));
  const body = Array.from({ length: height }, () => Array<boolean>(width).fill(false));
  const paint = ([x, y, rows]: Overlay, isBody: boolean) =>
    rows.forEach((row, dy) => [...row].forEach((c, dx) => {
      const r = cells[y + dy];
      if (c === "." || !r || r[x + dx] === undefined) return;
      r[x + dx] = c;
      if (isBody) body[y + dy]![x + dx] = true;
    }));
  paint([4, 4, BODY], true);
  propsFor(name).forEach((o) => paint(o, false));
  return { width, height, cells, body };
}

/** Greedy rectangles over a mask, so flat faces render as one box, not a grid of cubes. */
export function rects(width: number, height: number, on: (x: number, y: number) => boolean): [x: number, y: number, w: number, h: number][] {
  const used = Array.from({ length: height }, () => Array<boolean>(width).fill(false));
  const out: [number, number, number, number][] = [];
  for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) {
    if (used[y]![x] || !on(x, y)) continue;
    let w = 1;
    while (x + w < width && !used[y]![x + w] && on(x + w, y)) w++;
    let h = 1;
    while (y + h < height && Array.from({ length: w }, (_, i) => i).every((i) => !used[y + h]![x + i] && on(x + i, y + h))) h++;
    for (let j = 0; j < h; j++) for (let i = 0; i < w; i++) used[y + j]![x + i] = true;
    out.push([x, y, w, h]);
  }
  return out;
}
