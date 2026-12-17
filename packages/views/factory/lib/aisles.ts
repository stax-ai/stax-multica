// Coordinates are on the XZ plane. Each bank has a belt, a walking aisle
// in front and a clear passage at either end connecting it to the next bank.
export const PITCH = 5.6;
export const DEPTH = 11;
export const BELT = 2.65;
const NEAR = BELT + 1.5;
const FAR = DEPTH - 2.0;

export interface Point { x: number; z: number }
export interface Layout {
  half: number;
  rows: number;
  positions: Point[];
}

export function layout(count: number, compact = false): Layout {
  const bankSize = compact ? Math.max(2, Math.sqrt(count * 1.1)) : Math.max(6, Math.sqrt(count * 2.8));
  const rows = Math.max(1, Math.ceil(count / bankSize));
  const columns = Math.ceil(count / rows);
  const half = Math.max(2, columns) * PITCH / 2;
  const positions = Array.from({ length: count }, (_, i) => {
    const row = Math.floor(i / columns);
    const size = Math.min(columns, count - row * columns);
    return { x: (i % columns - (size - 1) / 2) * PITCH, z: row * DEPTH };
  });
  return { rows, half, positions };
}

const clamp = (x: number, lo: number, hi: number) => Math.max(lo, Math.min(x, hi));
const aisle = (z: number) => Math.round((z - (NEAR + FAR) / 2) / DEPTH);
const inAisle = (z: number) => z >= aisle(z) * DEPTH + NEAR && z <= aisle(z) * DEPTH + FAR;
const side = (plan: Layout) => plan.half + 1.85;

export function move(plan: Layout, p: Point, dx: number, dz: number): Point {
  const limit = side(plan) + 2.4;
  let x = clamp(p.x + dx, -limit, limit);
  if (!inAisle(p.z) && Math.abs(x) < side(plan)) x = Math.sign(p.x) * side(plan);
  const row = aisle(p.z) * DEPTH;
  const z = Math.abs(x) >= side(plan)
    ? clamp(p.z + dz, NEAR, (plan.rows - 1) * DEPTH + FAR)
    : clamp(p.z + dz, row + NEAR, row + FAR);
  return { x, z };
}

/** Click destinations on machinery snap to its service aisle. */
export function route(plan: Layout, start: Point, target: Point): Point[] {
  const limit = side(plan) + 2.4;
  const x = clamp(target.x, -limit, limit);
  const row = clamp(aisle(target.z), 0, plan.rows - 1) * DEPTH;
  const z = clamp(target.z, row + NEAR, row + FAR);
  if (inAisle(start.z) && aisle(start.z) === aisle(z)) return [{ x, z }];
  const right = Math.abs(start.x) >= side(plan) ? start.x > 0 : start.x + x >= 0;
  const via = (right ? 1 : -1) * (side(plan) + 0.5);
  return [{ x: via, z: start.z }, { x: via, z }, { x, z }];
}

export function nearby(plan: Layout, p: Point): number {
  let best = -1;
  let distance = PITCH / 2 + 0.5;
  plan.positions.forEach((desk, index) => {
    const dx = Math.abs(p.x - desk.x);
    if (p.z >= desk.z + NEAR && p.z <= desk.z + FAR && dx < distance) {
      best = index;
      distance = dx;
    }
  });
  return best;
}
