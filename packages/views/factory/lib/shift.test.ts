// @vitest-environment node
import { describe, expect, it } from "vitest";
import { DEPTH, layout, move, nearby, PITCH } from "./aisles";
import { Shift } from "./shift";

describe("factory aisles", () => {
  it("centers each bank, including an incomplete last bank", () => {
    const plan = layout(7);
    expect(plan.rows).toBe(2);
    expect(plan.positions[0]).toEqual({ x: -1.5 * PITCH, z: 0 });
    expect(plan.positions[5]).toEqual({ x: 0, z: DEPTH });
  });

  it("stops at a belt and can slide along it", () => {
    const plan = layout(3);
    const wall = move(plan, { x: 0, z: 5 }, 0, -10);
    expect(wall.z > 4).toBe(true);
    expect(move(plan, wall, 1, -1)).toEqual({ ...wall, x: 1 });
    expect(nearby(plan, wall)).toBe(1);
    expect(nearby(plan, { x: plan.half + 2, z: wall.z })).toBe(-1);
  });

  it("walks to every station around the ends, even from a side passage", () => {
    const plan = layout(13);
    const shift = new Shift(plan);
    for (const i of [0, 12, 9, 2, 7, 10, 6, 4, 1, 11, 3, 8, 5]) {
      const p = plan.positions[i]!;
      shift.goTo({ x: p.x, z: p.z + 6.4 });
      let crossed = false;
      for (let j = 0; j < 1200; j++) {
        shift.advance(1 / 60, 0);
        const { x, z } = shift.position;
        if (z % DEPTH < 4 || z % DEPTH > 9) {
          if (Math.abs(x) < plan.half) crossed = true;
        }
      }
      expect(crossed).toBe(false);
      expect(shift.target).toBe(i);
    }
  });
});

describe("supervisor", () => {
  it("moves relative to the camera, normalizes diagonals and releases held keys", () => {
    const shift = new Shift(layout(1));
    const before = shift.position;
    shift.key("KeyW", true);
    shift.key("ArrowRight", true);
    shift.advance(0.1, Math.PI / 4);
    const after = shift.position;
    expect(Math.abs(after.x - before.x) < 0.0001).toBe(true);
    expect(Math.abs(after.z - before.z + 0.55) < 0.0001).toBe(true);
    shift.stop();
    shift.advance(0.1, 0);
    expect(shift.position).toEqual(after);
  });

  it("keeps smoke independent, directs a shout to the nearest agent and wakes on movement", () => {
    const shift = new Shift(layout(5));
    shift.act("smoke");
    shift.act("beer");
    expect(shift.drink > 0).toBe(true);
    shift.act("yell");
    expect(shift.recipient).toBe(2);
    expect(shift.drink).toBe(0);
    shift.advance(3, 0);
    expect(shift.shout).toBe(0);
    shift.act("nap");
    expect(shift.napping).toBe(true);
    shift.key("ArrowLeft", true);
    shift.advance(0.1, 0);
    expect(shift.napping).toBe(false);
    expect(shift.smoking).toBe(true);
  });
});
