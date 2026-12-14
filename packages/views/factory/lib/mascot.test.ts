// @vitest-environment node
import { describe, expect, it } from "vitest";
import { mascotGrid, propsFor, rects } from "./mascot";

describe("mascot", () => {
  it("picks a prop from the agent's name and none for an unknown one", () => {
    expect(propsFor("Reviewer").length).toBeGreaterThan(0);
    expect(propsFor("Engineer")).not.toEqual(propsFor("Reviewer"));
    expect(propsFor("Zork")).toEqual([]);
  });

  it("covers every painted cell with exactly one rectangle", () => {
    const g = mascotGrid("Engineer");
    const on = (x: number, y: number) => g.cells[y]![x] !== ".";
    const covered = new Set<string>();
    for (const [x, y, w, h] of rects(g.width, g.height, on)) {
      for (let j = 0; j < h; j++) for (let i = 0; i < w; i++) {
        const key = `${x + i},${y + j}`;
        expect(covered.has(key)).toBe(false);
        covered.add(key);
      }
    }
    const painted = g.cells.flatMap((row, y) => row.map((c, x) => (c === "." ? null : `${x},${y}`))).filter(Boolean);
    expect(covered.size).toBe(painted.length);
  });
});
