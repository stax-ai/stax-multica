import * as THREE from "three";
import { bodyColor, mascotGrid, PALETTE, rects } from "./mascot";
import { edge, gold, ink, mint, ModelKit, orange, parcel, steel } from "./model-kit";
import type { Station } from "./floor";
import type { Point } from "./aisles";

export const signals = { working: mint, waiting: "#aeb9ff", blocked: "#ffaf42", idle: "#9aaac6" };

function mascot(kit: ModelKit, parent: THREE.Group, name: string, color: string) {
  const { width, height, cells, body } = mascotGrid(name);
  const cell = 0.186;
  return kit.blocks(parent, (add) => {
    for (const part of ["feet", "body", ...new Set(cells.flat())]) {
      if (part === "." || part === "o") continue;
      const base = part === "body" || part === "feet";
      const regions = rects(width, height, (x, y) =>
        base ? body[y]![x]! && (y >= 12) === (part === "feet") : cells[y]![x] === part);
      for (const [x, y, w, h] of regions) {
        const depth = base ? (part === "feet" ? 0.49 : 1.32) : 0.19;
        add(base ? color : PALETTE[part] ?? edge, (x + w / 2 - width / 2) * cell,
          (height - y - h / 2) * cell, base ? 0 : 0.61, w * cell, h * cell, depth);
      }
    }
    for (const s of [-1, 1]) {
      add(ink, s * 0.67, 0.09, 0.08, 0.63, 0.18, 0.59);
      add("#fff1db", s * 0.65, 1.41, 0.713, 0.08, 0.08, 0.02);
    }
  });
}

export function workstation(kit: ModelKit, bank: THREE.Group, index: number, name: string, x: number) {
  const desk = new THREE.Group();
  desk.position.x = x;
  bank.add(desk);
  const color = bodyColor(index);
  kit.shadow(desk, 0, 0.34, 6.3, 4.7);
  kit.blocks(desk, (add) => {
    add(ink, 0, 0.2, 0, 4.38, 0.4, 2.62);
    add(steel, 0, 0.51, 0, 4.18, 0.29, 2.46);
    add(edge, 0, 0.66, 0, 4.24, 0.08, 2.49);
    add(ink, 0, 0.76, 1.22, 4.34, 0.75, 0.84);
    add(color, 0, 0.82, 1.66, 4.09, 0.39, 0.06);
    add(steel, 0, 1.14, 1.22, 4.49, 0.17, 0.97);
    add(edge, 0, 1.22, 1.22, 4.36, 0.04, 0.94);
    for (const s of [-1, 1]) {
      add(ink, s * 1.9, 0.74, 1.7, 0.29, 0.74, 0.09);
      add(steel, s * 1.84, 1.42, -0.84, 0.27, 1.54, 0.26);
      add(ink, s * 1.84, 2.06, -0.84, 0.53, 0.17, 0.54);
    }
    add(ink, -1.64, 1.64, 0.88, 0.92, 0.78, 0.2, 0, -0.36);
    add(steel, -1.64, 1.65, 0.99, 0.74, 0.59, 0.04, 0, -0.36);
    for (let i = 0; i < 3; i++) add(ink, -1.64, 1.53 + i * 0.12, 1.04, 0.47, 0.045, 0.04, 0, -0.36);
  });
  const worker = mascot(kit, desk, name, color);
  const status = kit.blocks(desk, (add) => {
    for (const s of [-1, 1]) add(mint, s * 1.84, 2.32, -0.84, 0.36, 0.35, 0.36);
    add(mint, 0, 0.9, 1.71, 2.92, 0.07, 0.06);
    add(mint, -1.64, 1.77, 1.06, 0.27, 0.064, 0.04, 0, -0.36);
  }, true);
  const flag = kit.blocks(desk, (add) => {
    add(edge, 1.92, 2.11, 0.87, 0.046, 1.77, 0.046);
    add(gold, 2.23, 2.78, 0.87, 0.63, 0.49, 0.08);
    add(ink, 2.23, 2.86, 0.92, 0.09, 0.19, 0.02);
    add(ink, 2.23, 2.67, 0.92, 0.09, 0.07, 0.02);
  });
  const glow = kit.haloAt(desk, mint, 1.84, 2.43, -0.47, 1.43);
  const packages: THREE.InstancedMesh[] = [];
  let mood: Station["mood"] = "idle";
  return {
    desk, packages,
    refresh(station: Station) {
      mood = station.mood;
      for (let i = 0; i < status.count; i++) status.setColorAt(i, new THREE.Color(signals[mood]));
      if (status.instanceColor) status.instanceColor.needsUpdate = true;
      flag.visible = station.cards.some((card) => card.state === "blocked");
      glow.visible = mood === "working";
      const n = Math.min(station.cards.length, 4);
      while (packages.length < n) packages.push(kit.blocks(desk, (add) => parcel(add, 0, 0, 0, color, 0.78)));
      packages.forEach((box, i) => {
        box.visible = i < n;
        box.position.set(1.32 - i * 0.83, 1.25, 1.26);
      });
    },
    animate(t: number, reaction: number, focus: boolean) {
      const phase = t + index * 1.75;
      const working = mood === "working";
      flag.rotation.y = Math.sin(t * 3) * 0.05;
      const wobble = mood === "blocked" ? Math.sin(t * 8) * 0.04 : mood === "idle" ? 0.09 : 0;
      worker.position.y = 0.7 + (working ? Math.abs(Math.sin(phase * 5)) * 0.1 : 0) + reaction * 0.45;
      worker.rotation.set(working ? Math.sin(phase * 4) * 0.095 : 0, focus ? 0 : Math.sin(phase * (working ? 2 : 0.8)) * 0.24,
        wobble + Math.sin(phase * 1.8) * 0.033 - reaction * 0.18);
      glow.scale.setScalar(1.24 + 0.45 * Math.sin(phase * 4));
    },
  };
}

export type Action = "yell" | "beer" | "smoke" | "nap";

/** Articulated shift supervisor. The cigarette stays lit while walking or raising the can. */
export function supervisor(kit: ModelKit, scene: THREE.Scene) {
  const actor = new THREE.Group();
  const body = new THREE.Group();
  actor.add(body);
  scene.add(actor);
  kit.shadow(actor, 0, 0, 2.55, 1.63);
  const skin = "#e9a46e", hair = "#532919", denim = "#35446a", cream = "#fff3cf";
  kit.blocks(body, (add) => {
    add(denim, 0, -0.3, 0, 0.73, 0.3, 0.51);
    add(ink, 0, -0.15, 0, 0.84, 0.11, 0.59);
    add(orange, 0, 0.18, 0, 0.84, 0.66, 0.55);
    add(ink, 0, 0.17, 0.28, 0.24, 0.63, 0.03);
    for (const s of [-1, 1]) add(cream, s * 0.27, 0.18, 0, 0.088, 0.65, 0.57);
    add(gold, 0, 0.03, 0, 0.86, 0.096, 0.58);
    add(skin, 0, 0.87, 0, 0.84, 0.81, 0.78);
    add(hair, 0, 0.97, -0.25, 0.87, 0.62, 0.38);
    add(hair, 0, 0.59, 0.32, 0.85, 0.23, 0.21);
    add(skin, 0, 0.66, 0.44, 0.32, 0.09, 0.05);
    add(ink, 0, 0.96, 0.4, 0.95, 0.1, 0.09);
    for (const s of [-1, 1]) {
      add(ink, s * 0.23, 0.91, 0.43, 0.34, 0.21, 0.08);
      add(edge, s * 0.23, 0.95, 0.48, 0.15, 0.045, 0.02);
      add(skin, s * 0.46, 0.84, -0.02, 0.1, 0.19, 0.19);
    }
    add("#e84923", 0, 1.29, -0.04, 0.94, 0.34, 0.91);
    add(orange, 0, 1.49, -0.04, 0.73, 0.1, 0.72);
    add("#be321b", 0, 1.15, 0.55, 1, 0.09, 0.42);
    add(cream, 0, 1.32, 0.43, 0.32, 0.21, 0.04);
  });
  const limbs = [-1, 1].map((s) => {
    const leg = kit.blocks(body, (add) => {
      add(denim, 0, -0.24, 0, 0.32, 0.52, 0.41);
      add(ink, 0, -0.53, 0.07, 0.36, 0.21, 0.58);
      add("#9c5530", 0, -0.48, 0.07, 0.37, 0.14, 0.59);
    });
    leg.position.set(s * 0.19, -0.37, 0);
    const arm = kit.blocks(body, (add) => {
      add(ink, 0, -0.12, 0, 0.27, 0.35, 0.43);
      add(skin, 0, -0.47, 0, 0.24, 0.39, 0.32);
    });
    arm.position.set(s * 0.56, 0.42, 0);
    return { arm, leg, s };
  });
  const can = kit.blocks(limbs[1]!.arm, (add) => {
    add(cream, 0, 0, 0, 0.28, 0.48, 0.28);
    add(gold, 0, 0, 0, 0.29, 0.34, 0.29);
    add("#df431c", 0, 0, 0, 0.3, 0.13, 0.3);
    add(edge, 0, 0.25, 0, 0.27, 0.04, 0.27);
  });
  can.position.set(0, -0.63, -0.19);
  const cig = kit.blocks(body, (add) => {
    add(cream, -0.35, 0.66, 0.65, 0.63, 0.077, 0.077, 0, 0.57);
    add("#ff3900", -0.63, 0.66, 0.83, 0.1, 0.09, 0.09);
  });
  kit.haloAt(cig, orange, -0.63, 0.66, 0.85, 0.44);
  const puffs = Array.from({ length: 8 }, () => kit.blocks(cig, (add) => add("#cbd9ed", 0, 0, 0, 1, 1, 1)));
  const ring = kit.blocks(actor, (add) => {
    for (let i = 0; i < 32; i++) {
      const a = i * Math.PI / 16;
      add(gold, Math.sin(a) * 0.83, 0.036, Math.cos(a) * 0.83, 0.16, 0.025, 0.055, 0, a);
    }
  }, true);
  actor.visible = false;
  return {
    actor,
    animate(p: Point, angle: number, stride: number, t: number, drinking: number, yelling: boolean, smoking: boolean, nap: boolean) {
      actor.position.set(p.x, 0, p.z);
      actor.rotation.y = angle;
      body.position.y = nap ? 0.51 : 1.01 + Math.abs(stride) * 0.1;
      body.rotation.x = nap ? -0.23 : -drinking * 0.16;
      ring.scale.setScalar(1 + 0.033 * Math.sin(t * 3));
      for (const { arm, leg, s } of limbs) {
        leg.rotation.x = nap ? -Math.PI / 2 : stride * s;
        arm.rotation.x = yelling ? -2.48 : s > 0 && drinking ? -2.05 * drinking : nap ? -1.18 : -stride * s;
        arm.rotation.z = yelling ? s * 0.49 : s > 0 ? -0.47 * drinking : 0;
      }
      can.visible = drinking > 0;
      can.rotation.x = drinking * 0.85;
      cig.visible = smoking;
      if (smoking) puffs.forEach((puff, i) => {
        const u = (t * 0.52 + i / puffs.length) % 1;
        puff.position.set(-0.62 - 0.55 * u + Math.sin(u * 10 + t * 3) * u * 0.23, 0.74 + 1.73 * u, 0.86);
        puff.scale.setScalar(0.035 + 0.15 * Math.sin(u * Math.PI));
        puff.rotation.z = t + 4 * u;
      });
    },
  };
}
