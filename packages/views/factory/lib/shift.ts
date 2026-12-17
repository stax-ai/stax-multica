import { move, nearby, route, type Layout, type Point } from "./aisles";
import type { Action } from "./crew";

export const hotkeys: Record<string, Action> = { KeyF: "yell", KeyB: "beer", KeyC: "smoke", KeyZ: "nap" };
const movement = new Set(["KeyW", "KeyS", "KeyA", "KeyD", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "ShiftLeft", "ShiftRight"]);

export class Shift {
  private keys = new Set<string>();
  private path: Point[] = [];
  private steps = 0;
  position: Point;
  facing = 0.35;
  stride = 0;
  smoking = false;
  napping = false;
  drink = 0;
  shout = 0;
  recipient = -1;
  target: number;
  private plan: Layout;

  constructor(plan: Layout) {
    this.plan = plan;
    const desk = plan.positions[Math.floor(plan.positions.length / 2)]!;
    this.position = { x: desk.x - 0.85, z: desk.z + 6.4 };
    this.target = nearby(plan, this.position);
  }

  key(code: string, down: boolean) {
    if (!movement.has(code)) return false;
    if (down) this.keys.add(code);
    else this.keys.delete(code);
    return true;
  }

  stop() {
    this.keys.clear();
    this.path = [];
    this.stride = 0;
  }

  goTo(point: Point) {
    this.napping = false;
    this.path = route(this.plan, this.position, point);
  }

  act(action: Action) {
    if (action === "smoke") this.smoking = !this.smoking;
    if (action === "nap") {
      this.stop();
      this.drink = this.shout = 0;
      this.napping = !this.napping;
    }
    if (action === "beer") {
      this.drink = 2.6;
      this.shout = 0;
      this.napping = false;
    }
    if (action === "yell" && this.target >= 0) {
      this.recipient = this.target;
      this.shout = 2.5;
      this.drink = 0;
      this.napping = false;
    }
  }

  advance(dt: number, yaw: number) {
    this.drink = Math.max(0, this.drink - dt);
    this.shout = Math.max(0, this.shout - dt);
    const held = (a: string, b: string) => Number(this.keys.has(a) || this.keys.has(b));
    const right = held("KeyD", "ArrowRight") - held("KeyA", "ArrowLeft");
    const back = held("KeyS", "ArrowDown") - held("KeyW", "ArrowUp");
    const speed = held("ShiftLeft", "ShiftRight") ? 10 : 5.5;
    let dx = right * Math.cos(yaw) + back * Math.sin(yaw);
    let dz = back * Math.cos(yaw) - right * Math.sin(yaw);
    let step = dt * speed;
    if (right || back) this.path = [];
    const goal = this.path[0];
    if (goal) {
      dx = goal.x - this.position.x;
      dz = goal.z - this.position.z;
      const remaining = Math.hypot(dx, dz);
      if (remaining <= step) {
        this.path.shift();
        step = remaining;
      }
    }
    const length = Math.hypot(dx, dz);
    if (length) {
      this.napping = false;
      const next = move(this.plan, this.position, dx * step / length, dz * step / length);
      this.steps += 2.4 * Math.hypot(next.x - this.position.x, next.z - this.position.z);
      this.stride = Math.sin(this.steps) * 0.72;
      this.position = next;
      this.target = nearby(this.plan, next);
      this.facing = Math.atan2(dx, dz);
    } else {
      this.stride = 0;
      const desk = this.plan.positions[this.recipient];
      if (this.shout > 1.2 && desk) this.facing = Math.atan2(desk.x - this.position.x, desk.z - this.position.z);
      else if (this.drink || this.smoking || this.napping) this.facing = yaw + 0.5;
    }
  }
}
