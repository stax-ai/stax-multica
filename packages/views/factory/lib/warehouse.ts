import * as THREE from "three";
import { BELT, DEPTH, type Layout } from "./aisles";
import { edge, gold, ink, mint, ModelKit, orange, parcel, steel, texture, type Block } from "./model-kit";

// Seed the skyline so a roster change doesn't rearrange the city.
function skyline(dark: boolean) {
  return texture(3072, 768, (g, w, h) => {
    let seed = 131;
    const random = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
    const sky = g.createLinearGradient(0, 0, 0, h);
    sky.addColorStop(0, dark ? "#201d55" : "#2054ac");
    sky.addColorStop(0.32, dark ? "#7343be" : "#7a89ed");
    sky.addColorStop(0.62, "#ff648c");
    sky.addColorStop(0.79, "#ffac61");
    sky.addColorStop(1, "#ffd993");
    g.fillStyle = sky;
    g.fillRect(0, 0, w, h);
    for (let i = 0; i < 480; i++) {
      g.fillStyle = random() < 0.3 ? "#fff9" : "#ffdbed45";
      g.fillRect(random() * w, random() * h * 0.6, 2, 2);
    }
    for (let i = 0; i < 55; i++) {
      g.fillStyle = i % 2 ? "#ffcebe33" : "#70268733";
      g.fillRect(random() * w, 200 + random() * 300, 50 + random() * 300, 3 + random() * 9);
    }
    g.fillStyle = "#fff5bc";
    g.shadowColor = "#ff9953";
    g.shadowBlur = 52;
    g.beginPath();
    g.arc(w * 0.34, 447, 89, 0, Math.PI * 2);
    g.fill();
    g.shadowBlur = 0;
    for (const [i, color] of ["#ae537e", "#673b82", "#302754", "#151e3c"].entries()) {
      for (let x = 0; x < w;) {
        const width = 28 + Math.floor(random() * 88);
        const y = 560 + i * 50 - Math.floor(random() * (random() < 0.15 ? 310 : 160));
        g.fillStyle = color;
        g.fillRect(x, y, width, h);
        g.fillRect(x + 7, y - 12, width / 2, 15);
        if (random() < 0.35) {
          g.fillRect(x + 12, y - 66, 4, 60);
          g.fillStyle = "#ff566b";
          g.fillRect(x + 11, y - 68, 6, 6);
        }
        for (let a = 6; a < width - 8; a += 12) for (let b = y + 9; b < h; b += 15) {
          if (random() < 0.42) {
            g.fillStyle = random() < 0.65 ? "#ffca86" : "#66c3ed";
            g.fillRect(x + a, b, 6, 5);
          }
        }
        x += width + 3;
      }
    }
  });
}

function marquee() {
  return texture(1280, 256, (g, w, h) => {
    g.fillStyle = "#101929";
    g.fillRect(0, 0, w, h);
    g.strokeStyle = "#566478";
    g.lineWidth = 5;
    g.strokeRect(7, 7, w - 14, h - 14);
    g.transform(1, 0, -0.17, 1, 26, 0);
    g.fillStyle = "#ff962d";
    for (let i = 0; i < 3; i++) {
      const x = 48 + i * 65;
      g.beginPath();
      g.moveTo(x, 55);
      g.lineTo(x + 40, 55);
      g.lineTo(x + 82, 128);
      g.lineTo(x + 40, 201);
      g.lineTo(x, 201);
      g.lineTo(x + 42, 128);
      g.fill();
    }
    g.font = '900 173px "DejaVu Sans", Arial, sans-serif';
    g.fillStyle = "#fff5dc";
    g.fillText("STAX", 300, 194, 470);
    g.font = 'bold 76px "DejaVu Sans Mono", monospace';
    g.fillStyle = mint;
    g.fillText("DISPATCH", 813, 156, 385);
    for (let i = 0; i < 2; i++) g.fillRect(818, 54 + i * 136, 371, 8);
  });
}

function floorMap(width: number, depth: number, plan: Layout, dark: boolean) {
  return texture(2048, 2048, (g, w, h) => {
    g.scale(w / width, h / depth);
    g.translate(width / 2, 8);
    g.fillStyle = dark ? "#202942" : "#414f70";
    g.fillRect(-width / 2, -8, width, depth);
    for (let z = -8; z < depth - 8; z += 2.8) {
      for (let x = -width / 2; x < width / 2; x += 2.8) {
        g.fillStyle = "#111930";
        g.fillRect(x, z, 2.8, 0.04);
        g.fillRect(x, z, 0.04, 2.8);
        g.fillRect(x + 0.13, z + 0.13, 0.067, 0.067);
        g.fillStyle = "#d2eeff21";
        g.fillRect(x, z + 0.04, 2.8, 0.025);
      }
    }
    const { half, rows } = plan;
    for (let r = 0; r < rows; r++) {
      const z = r * DEPTH;
      for (const p of plan.positions) {
        if (p.z !== z) continue;
        const pool = g.createRadialGradient(p.x, z + 1, 0, p.x, z + 1, 4);
        pool.addColorStop(0, "#81caff78");
        pool.addColorStop(1, "#65dfff00");
        g.fillStyle = pool;
        g.fillRect(p.x - 4, z - 3, 8, 8);
      }
      // Paint the pools cast by the scanner gates and the strip under the belt.
      const strip = g.createLinearGradient(0, z + 3.25, 0, z + 5.6);
      strip.addColorStop(0, "#00b6ef64");
      strip.addColorStop(1, "#00a3ff00");
      g.fillStyle = strip;
      g.fillRect(-half, z + 3.25, 2 * half, 2.35);
      for (const s of [-1, 1]) {
        const gate = g.createRadialGradient(s * half, z + 3.5, 0, s * half, z + 3.5, 4);
        gate.addColorStop(0, s < 0 ? "#ff7100ac" : "#21f3d989");
        gate.addColorStop(1, "#23154400");
        g.fillStyle = gate;
        g.fillRect(s * half - 4, z - 0.5, 8, 8);
      }
      g.fillStyle = "#0e1529a0";
      g.fillRect(-half - 1.2, z + BELT - 0.85, 2 * half + 2.4, 2.05);
      g.fillStyle = "#ffbc49";
      g.fillRect(-half - 1.3, z + 3.92, half * 2 + 2.6, 0.09);
      g.fillRect(-half - 1.3, z - 1.75, half * 2 + 2.6, 0.09);
      for (let x = -half - 1.3; x < half + 1; x += 2.1) {
        g.fillStyle = "#fff1bd99";
        g.fillRect(x, z + 4.2, 0.95, 0.07);
        g.fillRect(x, z + 8.35, 0.95, 0.07);
      }
      for (const sign of [-1, 1]) {
        g.fillStyle = "#f7b443";
        g.fillRect(sign * (half + 1.3), z - 1.75, 0.085, 5.7);
        g.fillRect(sign * (half + 4.95), z - 1.75, 0.09, DEPTH);
        for (let i = 0; i < 6; i++) {
          g.save();
          g.translate(sign * (half + 0.7), z + 4.02 + i * 0.56);
          g.transform(1, -0.37 * sign, 0, 1, 0, 0);
          g.fillRect(-0.65, 0, 1.3, 0.25);
          g.restore();
        }
      }
      g.fillStyle = "#c7d6ec69";
      for (let x = -half + 1; x < half; x += 4.3) {
        for (const d of [-1, 1]) {
          g.save();
          g.translate(x, z + 6.3);
          g.rotate(d * 0.78);
          g.fillRect(-0.7, -0.105, 0.81, 0.21);
          g.restore();
        }
      }
    }
  });
}

function rack(add: Block, x: number, z: number, tiers: number) {
  for (const dx of [-1.75, 1.75]) {
    add(steel, x + dx, tiers * 0.8, z, 0.18, tiers * 1.6, 1.5);
    add(edge, x + dx, tiers * 0.8, z + 0.8, 0.1, tiers * 1.6, 0.075);
  }
  for (let j = 0; j < tiers; j++) {
    const y = j * 1.6 + 0.2;
    add("#986041", x, y, z, 3.54, 0.18, 1.6);
    add(ink, x, y + 0.72, z - 0.72, 3.54, 1.43, 0.09);
    for (let k = -1; k <= 1; k++) {
      const size = 0.85 + Math.sin(x * 13 + j * 5 + k) * 0.19;
      const boxColor = k === 0 || j === 0 ? "#936655" : "#b58566";
      parcel(add, x + k * 1.08, y + 0.1, z, j % 2 ? steel : gold, size, boxColor);
      if (size < 0.84) parcel(add, x + k * 1.08, y + 0.1 + size * 0.76, z, orange, size, boxColor);
    }
  }
}

function forklift(kit: ModelKit, parent: THREE.Group) {
  const cart = new THREE.Group();
  parent.add(cart);
  kit.shadow(cart, 0.25, 0, 5.3, 2.7);
  kit.blocks(cart, (add) => {
    add(ink, 0, 0.52, 0, 2.5, 0.55, 1.5);
    add(gold, -0.12, 0.94, 0, 2.35, 0.57, 1.52);
    add(orange, -0.93, 1.24, 0, 0.66, 0.5, 1.52);
    add(steel, -0.24, 1.53, 0, 0.34, 0.9, 0.92);
    add(ink, 0.02, 2.73, 0, 2.2, 0.13, 1.64);
    add(gold, -0.1, 2.85, 0, 2.12, 0.14, 1.68);
    add("#ff5b16", -0.75, 3.05, 0, 0.28, 0.34, 0.28);
    for (const s of [-1, 1]) {
      for (const x of [-0.8, 0.85]) {
        add(ink, x, 1.95, s * 0.69, 0.12, 1.58, 0.12);
        for (const a of [0, Math.PI / 4]) add("#0b1021", x, 0.43, s * 0.77, 0.74, 0.74, 0.32, a);
        add(edge, x, 0.43, s * 0.94, 0.38, 0.38, 0.06);
        add(ink, x, 0.43, s, 0.19, 0.19, 0.07);
      }
      add(steel, 1.28, 1.73, s * 0.47, 0.19, 3.27, 0.2);
      add(edge, 1.94, 0.39, s * 0.42, 1.6, 0.11, 0.13);
      add("#fff1c1", 1.09, 1.08, s * 0.53, 0.12, 0.22, 0.22);
    }
    add("#ae7148", 2.04, 0.53, 0, 1.39, 0.19, 1.64);
    parcel(add, 2.04, 0.63, 0, mint, 1.27);
    add("#28c7c9", 0.19, 1.89, 0, 0.72, 0.82, 0.83);
    add(ink, 0.56, 1.99, 0, 0.05, 0.26, 0.65);
    add(gold, 0.21, 2.32, 0, 0.96, 0.17, 0.94);
  });
  const beacon = kit.haloAt(cart, orange, -0.75, 3.24, 0, 1.65);
  return { cart, beacon };
}

export function warehouse(kit: ModelKit, scene: THREE.Scene, plan: Layout, dark: boolean) {
  const { half, rows } = plan;
  const width = Math.max(60, half * 2 + 36);
  const depth = rows * DEPTH + 22;
  const room = new THREE.Group();
  scene.add(room);
  const floor = kit.panel(room, floorMap(width, depth, plan, dark), 0, 0, depth / 2 - 8, width, depth);
  floor.rotation.x = -Math.PI / 2;
  kit.panel(room, skyline(dark), 0, 10, -7.9, width, 14);
  kit.panel(room, marquee(), 0, 6.35, -5.62, 11, 2.2);

  // Glazed loading hall, trusses, pipework, hanging sign and pallet racks.
  kit.blocks(room, (add) => {
    add(ink, 0, 1.52, -7.7, width, 3.1, 0.4);
    add(steel, 0, 3.12, -7.1, width, 0.28, 1.4);
    add(ink, 0, 3.42, -6.68, width, 0.43, 0.52);
    add(orange, 0, 3.68, -6.79, width, 0.13, 0.21);
    add(ink, 0, 8.7, -7.55, width, 0.17, 0.24);
    add(ink, 0, 13.6, -7.4, width, 0.65, 0.58);
    for (let i = -Math.ceil(width / 8); i <= width / 8; i++) {
      const x = i * 4;
      add(ink, x, 8, -7.5, 0.16, 15, 0.27);
      if (i % 2 === 0) {
        add(steel, x, 7, -6.65, 0.47, 14, 0.58);
        add(ink, x, 7, -6.25, 0.77, 14, 0.22);
        add(edge, x, 4.12, -6, 0.97, 0.81, 0.63);
        add(orange, x, 2, -6.3, 0.84, 3.82, 0.43);
        for (const s of [-1, 1]) add(ink, x + s * 1.6, 11.9, -6.6, 0.32, 4.45, 0.38, -s * 0.8);
      }
      if (i % 3 === 1 || i % 3 === -1) {
        // Sortation cabinets with louvered doors and status lights.
        for (const s of [-1, 1]) {
          const cx = x + s * 0.9;
          add(steel, cx, 1.6, -5.09, 1.69, 3.2, 1.48);
          add(ink, cx, 1.73, -4.31, 1.42, 2.74, 0.09);
          for (let j = 0; j < 7; j++) {
            add(steel, cx, 0.62 + j * 0.32, -4.22, 1.19, 0.18, 0.07);
            add((j + i) % 3 ? mint : orange, cx + 0.38, 0.62 + j * 0.32, -4.17, 0.17, 0.09, 0.04);
          }
          add(mint, cx, 2.88, -4.23, 1.14, 0.08, 0.12);
        }
      } else if (Math.abs(x) > 3) rack(add, x, -4.98, 2);
      else {
        add(steel, x, 1.87, -5.65, 6.6, 3.74, 0.55);
        for (let j = 0; j < 12; j++) add(ink, x, 0.26 + j * 0.29, -5.32, 6.3, 0.05, 0.11);
        for (const s of [-1, 1]) {
          add(orange, x + s * 3.22, 1.85, -5.1, 0.28, 3.7, 0.55);
          add(gold, x + s * 2.93, 0.66, -4.35, 0.22, 1.32, 0.22);
        }
      }
    }
    add(ink, 0, 6.35, -5.97, 11.34, 2.53, 0.66);
    for (const s of [-1, 1]) {
      add(steel, s * 4.8, 10, -6.1, 0.13, 6.4, 0.12);
      for (let r = 0; r < rows; r++) {
        for (let k = 0; k < 3; k++) rack(add, s * (half + 7.4), r * DEPTH + k * 3.65 - 1, 3);
      }
    }
  });
  kit.blocks(room, (add) => {
    for (let x = -24; x <= 24; x += 8) {
      add("#fff6dd", x, 4.12, -5.64, 2.73, 0.14, 0.23);
      kit.haloAt(room, "#ffac57", x, 4.1, -5.47, 6, 1.9);
      add(mint, x, 7, -6.11, 0.08, 3.4, 0.07);
    }
    add(orange, 0, 5.12, -5.61, 10.95, 0.079, 0.09);
    kit.haloAt(room, "#fd7028", 0, 5.06, -5.4, 14, 0.85);
    add(mint, 0, 3.45, -5.13, 5.84, 0.09, 0.19);
  }, true);

  const belt = texture(256, 128, (g) => {
    g.fillStyle = "#202a40";
    g.fillRect(0, 0, 256, 128);
    for (let i = 0; i < 256; i += 32) {
      g.fillStyle = "#0b1227";
      g.fillRect(i, 0, 5, 128);
      g.fillStyle = "#52617b";
      g.fillRect(i + 5, 0, 2, 128);
    }
    g.strokeStyle = "#96b2cc";
    g.lineWidth = 8;
    g.beginPath();
    g.moveTo(96, 34);
    g.lineTo(132, 64);
    g.lineTo(96, 94);
    g.stroke();
  });
  belt.wrapS = THREE.RepeatWrapping;
  const length = 2 * half + 2;
  belt.repeat.x = length / 3.2;
  const banks = Array.from({ length: rows }, (_, i) => {
    const bank = new THREE.Group();
    bank.position.z = i * DEPTH;
    scene.add(bank);
    const track = kit.panel(bank, belt, 0, 0.97, BELT, length, 1.53);
    track.rotation.x = -Math.PI / 2;
    kit.blocks(bank, (add) => {
      add(ink, 0, 0.72, BELT, length, 0.49, 1.72);
      for (const s of [-1, 1]) {
        add(steel, 0, 0.8, BELT + s * 0.86, length, 0.38, 0.14);
        add(edge, 0, 1, BELT + s * 0.86, length, 0.052, 0.18);
        const x = s * half;
        for (const f of [-1, 1]) {
          add(ink, x, 1.49, BELT + f * 0.98, 1.29, 2.98, 0.38);
          add(s < 0 ? orange : "#11bdba", x, 2, BELT + f * 1.09, 1.15, 1.91, 0.37);
          add(steel, x, 0.48, BELT + f * 1.09, 1.19, 0.96, 0.38);
          for (let k = -1; k <= 1; k++) add(ink, x + k * 0.31, 1.42, BELT + f * 1.29, 0.15, 0.43, 0.04, -0.4);
        }
        add(steel, x, 3, BELT, 1.36, 0.42, 2.63);
        add(ink, x, 3.25, BELT, 1.16, 0.13, 2.28);
        add(ink, x, 2.3, BELT + 1.29, 0.87, 0.71, 0.15);
      }
      for (let x = -half + 1.2; x < half; x += 2.2) {
        add(steel, x, 0.31, BELT, 0.18, 0.62, 1.55);
        add(ink, x, 0.12, BELT, 0.42, 0.22, 1.87);
        add(gold, x, 0.77, BELT + 0.95, 0.52, 0.2, 0.06);
        add(ink, x, 0.77, BELT + 0.99, 0.14, 0.21, 0.05, -0.44);
      }
    });
    kit.blocks(bank, (add) => {
      add("#40dae8", 0, 0.57, BELT + 0.87, length, 0.05, 0.05);
      for (const s of [-1, 1]) {
        const color = s < 0 ? gold : mint;
        add(color, s * half, 2.98, BELT + 1.33, 1.15, 0.15, 0.09);
        for (const f of [-1, 1]) add(color, s * half + f * 0.54, 2.73, BELT, 0.09, 0.1, 1.8);
        for (let j = 0; j < 3; j++) add(color, s * half, 2.12 + j * 0.18, BELT + 1.38, 0.54, 0.079, 0.04);
        kit.haloAt(bank, color, s * half, 2.88, BELT + 1.44, 3.4, 1.35);
      }
    }, true);
    // Ambient traffic is separate from selectable issue parcels at the desks.
    const freight = Array.from({ length: Math.ceil(length / 4) }, (_, j) =>
      kit.blocks(bank, (add) => parcel(add, 0, 0, 0, [orange, mint, gold][j % 3]!, 0.93 + (j % 3) * 0.15)));
    const scanners = [-1, 1].map((s) => {
      const scanner = kit.blocks(bank, (add) => add(s < 0 ? gold : mint, 0, 0, 0, 0.06, 0.036, 1.62), true);
      scanner.position.set(s * (half - 0.78), 1.8, BELT);
      kit.haloAt(scanner, s < 0 ? orange : mint, 0, 0, 0, 1.1, 0.53);
      return scanner;
    });
    return { bank, freight, scanners };
  });
  const { cart, beacon } = forklift(kit, room);
  return {
    banks,
    animate(t: number, walkZ?: number) {
      belt.offset.x = -(t * 1.5) / 3.2;
      const range = half + 4;
      cart.visible = walkZ === undefined;
      cart.position.set(Math.sin(0.14 * t - 0.68) * range, 0, rows * DEPTH - 0.73);
      cart.rotation.y = Math.acos(THREE.MathUtils.clamp(8 * Math.cos(0.14 * t - 0.68), -1, 1));
      beacon.visible = Math.sin(6 * t) > -0.15;
      for (const { bank, freight, scanners } of banks) {
        for (const scanner of scanners) scanner.position.y = 1.79 + 0.67 * Math.sin(4 * t);
        bank.visible = walkZ === undefined || bank.position.z < walkZ + 1.75;
        freight.forEach((box, j) => {
          const x = ((j + 0.55) / freight.length * length + t * 1.5) % length - length / 2;
          box.position.set(x, 0.98, BELT);
          box.scale.setScalar(THREE.MathUtils.clamp((length / 2 - Math.abs(x)) * 1.9, 0.001, 1));
        });
      }
    },
  };
}
