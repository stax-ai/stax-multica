"use client";

import { useEffect, useRef, useState } from "react";
import { Button } from "@multica/ui/components/ui/button";
import { prefersReducedMotion } from "@multica/core/appearance";
import * as THREE from "three";
import { OrbitControls } from "three/examples/jsm/controls/OrbitControls.js";
import { CSS2DObject, CSS2DRenderer } from "three/examples/jsm/renderers/CSS2DRenderer.js";
import { mergeGeometries } from "three/examples/jsm/utils/BufferGeometryUtils.js";
import { bodyColor, mascotGrid, PALETTE, rects } from "../lib/mascot";
import { handoffs, holders, type FloorCard, type Station } from "../lib/floor";

// The factory floor in 3D: one workstation per agent along a conveyor, issues
// as boxes on the belt in front of whoever holds them, an inbox chute at one
// end and the shipped dock at the other. Read-only: clicking a box or an agent
// reports it to the page, which shows the card.

export interface ScenePick {
  agentId: string;
  card: FloorCard | null;
}

export interface SceneLabels {
  idle: string;
  inbox: string;
  shipped: (count: number) => string;
  tag: (card: FloorCard, more: number) => [top: string, sub: string];
}

interface SceneApi {
  update: (stations: Station[], shipped: number) => void;
  reset: () => void;
  tour: (on: boolean) => void;
  theme: (dark: boolean) => void;
}

const SPACING = 6;
const BELT_Z = 2.4;
const STATION_Z = -0.9;
const CELL = 0.15;
const DEPTH = 7;
const FLAG = "#f5c542";

function canvasTexture(w: number, h: number, draw: (g: CanvasRenderingContext2D) => void) {
  const c = document.createElement("canvas");
  c.width = w;
  c.height = h;
  const g = c.getContext("2d");
  if (g) draw(g);
  const t = new THREE.CanvasTexture(c);
  t.colorSpace = THREE.SRGBColorSpace;
  t.anisotropy = 4;
  return t;
}

function floorTexture(dark: boolean) {
  const t = canvasTexture(256, 256, (g) => {
    g.fillStyle = dark ? "#2a2b2f" : "#d4d7dc";
    g.fillRect(0, 0, 256, 256);
    for (let i = 0; i < 900; i++) {
      g.fillStyle = dark ? `rgba(255,255,255,${Math.random() * 0.03})` : `rgba(0,0,0,${Math.random() * 0.03})`;
      g.fillRect(Math.random() * 256, Math.random() * 256, 2, 2);
    }
    g.strokeStyle = dark ? "#1c1d20" : "#bfc3c9";
    g.lineWidth = 4;
    g.strokeRect(0, 0, 256, 256);
  });
  t.wrapS = t.wrapT = THREE.RepeatWrapping;
  return t;
}

function beltTexture() {
  const t = canvasTexture(128, 64, (g) => {
    g.fillStyle = "#1b1b1d";
    g.fillRect(0, 0, 128, 64);
    g.fillStyle = "#2c2c30";
    for (let x = 0; x < 128; x += 16) g.fillRect(x, 0, 6, 64);
  });
  t.wrapS = t.wrapT = THREE.RepeatWrapping;
  return t;
}

const mat = (color: string, extra: THREE.MeshStandardMaterialParameters = {}) =>
  new THREE.MeshStandardMaterial({ color, roughness: 0.8, ...extra });

function box(w: number, h: number, d: number, m: THREE.Material, x = 0, y = 0, z = 0) {
  const mesh = new THREE.Mesh(new THREE.BoxGeometry(w, h, d), m);
  mesh.position.set(x, y, z);
  mesh.castShadow = mesh.receiveShadow = true;
  return mesh;
}

/** The voxel mascot: the body block given depth, coloured cells as plates on its front, props as small blocks. */
function voxelMascot(name: string, color: string) {
  const grid = mascotGrid(name);
  const { width: W, height: H, cells, body } = grid;
  const byColor = new Map<string, THREE.BufferGeometry[]>();
  const cube = (c: string, x: number, y: number, w: number, h: number, depth: number, front: number) => {
    const g = new THREE.BoxGeometry(w * CELL, h * CELL, depth);
    g.translate((x + w / 2 - W / 2) * CELL, (H - y - h / 2) * CELL, front - depth / 2);
    const list = byColor.get(c) ?? [];
    list.push(g);
    byColor.set(c, list);
  };
  for (const [x, y, w, h] of rects(W, H, (x, y) => body[y]![x]! && y < 12)) cube("o", x, y, w, h, CELL * DEPTH, 0);
  for (const [x, y, w, h] of rects(W, H, (x, y) => body[y]![x]! && y >= 12)) cube("o", x, y, w, h, CELL * 2, -CELL * 2.5);
  for (const c of new Set(cells.flat().filter((c) => c !== "." && c !== "o"))) {
    for (const [x, y, w, h] of rects(W, H, (x, y) => cells[y]![x] === c && body[y]![x]!)) cube(c, x, y, w, h, CELL * 0.3, CELL * 0.3);
    for (const [x, y, w, h] of rects(W, H, (x, y) => cells[y]![x] === c && !body[y]![x]!)) cube(c, x, y, w, h, CELL * 2.5, CELL * 0.4);
  }
  const group = new THREE.Group();
  for (const [c, geoms] of byColor) {
    const mesh = new THREE.Mesh(mergeGeometries(geoms), mat(c === "o" ? color : PALETTE[c] ?? "#888888", { roughness: 0.6 }));
    mesh.castShadow = true;
    group.add(mesh);
    geoms.forEach((g) => g.dispose());
  }
  group.position.z = (CELL * DEPTH) / 2;
  const pivot = new THREE.Group();
  pivot.add(group);
  return pivot;
}

function ticketBox(tape: string, glow: boolean) {
  const g = new THREE.Group();
  const cardboard = box(0.7, 0.55, 0.7, mat("#b07a52", glow ? { emissive: new THREE.Color(tape), emissiveIntensity: 0.25 } : {}));
  cardboard.position.y = 0.275;
  g.add(cardboard);
  g.add(box(0.72, 0.02, 0.16, mat(tape, { emissive: new THREE.Color(tape), emissiveIntensity: glow ? 0.8 : 0.2 }), 0, 0.56, 0));
  return g;
}

function flag() {
  const g = new THREE.Group();
  g.add(box(0.03, 0.6, 0.03, mat("#e8e8e8"), 0.28, 0.85, 0.28));
  g.add(box(0.26, 0.16, 0.02, mat(FLAG, { emissive: new THREE.Color(FLAG), emissiveIntensity: 0.6 }), 0.41, 1.06, 0.28));
  return g;
}

function el(className: string, text = "") {
  const div = document.createElement("div");
  div.className = className;
  div.textContent = text;
  return div;
}

const PLATE = "pointer-events-none block max-w-28 truncate whitespace-nowrap rounded-sm border border-border bg-popover/90 px-2 py-0.5 font-mono text-micro uppercase text-popover-foreground";
const TAG = "pointer-events-none flex flex-col items-center gap-px whitespace-nowrap rounded-sm border bg-popover/90 px-2 py-0.5 font-mono text-micro text-popover-foreground";
const TAG_STATE: Record<Station["mood"], string> = {
  working: " border-success",
  blocked: " border-warning",
  waiting: " border-border",
  idle: " border-border italic text-muted-foreground",
};

/** Every disposable GPU resource under `root`. */
function dispose(root: THREE.Object3D) {
  root.traverse((o) => {
    if (o instanceof THREE.Mesh) {
      o.geometry.dispose();
      for (const m of Array.isArray(o.material) ? o.material : [o.material]) {
        (m as THREE.MeshStandardMaterial).map?.dispose();
        m.dispose();
      }
    }
  });
}

function webglAvailable() {
  try {
    const c = document.createElement("canvas");
    return !!(c.getContext("webgl2") ?? c.getContext("webgl"));
  } catch {
    return false;
  }
}

export function FactoryScene({ stations, shipped, dark, labels, onPick, resetLabel, tourLabel, stopTourLabel, noWebgl, label }: {
  stations: Station[];
  shipped: number;
  dark: boolean;
  labels: SceneLabels;
  onPick: (pick: ScenePick | null) => void;
  resetLabel: string;
  tourLabel: string;
  stopTourLabel: string;
  noWebgl: string;
  label: string;
}) {
  const host = useRef<HTMLDivElement>(null);
  const api = useRef<SceneApi | null>(null);
  const labelsRef = useRef(labels);
  labelsRef.current = labels;
  const pickRef = useRef(onPick);
  pickRef.current = onPick;
  const [touring, setTouring] = useState(false);
  const [supported] = useState(webglAvailable);
  // The line's length is fixed by the agent count; the scene is rebuilt only when it changes.
  const agentKey = stations.map((s) => s.agent.id + ":" + s.agent.name).join("|");

  useEffect(() => {
    const root = host.current;
    if (!root || !supported) return;
    const names = agentKey ? agentKey.split("|").map((k) => k.slice(k.indexOf(":") + 1)) : [];
    const ids = agentKey ? agentKey.split("|").map((k) => k.slice(0, k.indexOf(":"))) : [];
    const n = Math.max(ids.length, 1);
    const xOf = (i: number) => (i - (n - 1) / 2) * SPACING;
    const half = (n * SPACING) / 2 + 2;

    const renderer = new THREE.WebGLRenderer({ antialias: true });
    renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2));
    renderer.setSize(root.clientWidth, root.clientHeight);
    renderer.shadowMap.enabled = true;
    renderer.shadowMap.type = THREE.PCFSoftShadowMap;
    renderer.outputColorSpace = THREE.SRGBColorSpace;
    root.appendChild(renderer.domElement);
    const css = new CSS2DRenderer();
    css.setSize(root.clientWidth, root.clientHeight);
    css.domElement.className = "pointer-events-none absolute inset-0";
    root.appendChild(css.domElement);

    const scene = new THREE.Scene();
    scene.background = new THREE.Color();
    scene.fog = new THREE.Fog(new THREE.Color(), 60, 120);
    const camera = new THREE.PerspectiveCamera(40, root.clientWidth / Math.max(root.clientHeight, 1), 0.1, 300);
    const target = new THREE.Vector3(0, 3, -2);
    // Back far enough that the whole line, chute to dock, fits the width.
    const home = () => {
      const hfov = 2 * Math.atan(Math.tan(THREE.MathUtils.degToRad(camera.fov / 2)) * camera.aspect);
      // The line sits in front of the target, and the end labels stick out, so leave room.
      const d = Math.max(16, ((half + 9) / Math.tan(hfov / 2)) * 1.08);
      return new THREE.Vector3(0, 0.42, 1).normalize().multiplyScalar(d).add(target);
    };
    camera.position.copy(home());
    const controls = new OrbitControls(camera, renderer.domElement);
    controls.target.copy(target);
    controls.enableDamping = true;
    controls.maxPolarAngle = 1.4;
    controls.minDistance = 6;
    controls.maxDistance = 120;
    controls.minAzimuthAngle = -1.15;
    controls.maxAzimuthAngle = 1.15;
    controls.autoRotateSpeed = 0.6;
    controls.update();

    const hemi = new THREE.HemisphereLight("#cfd8ff", "#3a2a20", 1.1);
    scene.add(hemi);
    const sun = new THREE.DirectionalLight("#fff4e0", 2.2);
    sun.position.set(-8, 18, 10);
    sun.castShadow = true;
    sun.shadow.mapSize.set(2048, 2048);
    Object.assign(sun.shadow.camera, { left: -half - 6, right: half + 6, top: 16, bottom: -16 });
    scene.add(sun);

    // Room: floor, back and side walls, windows. Colours follow the theme.
    const roomW = half * 2 + 12;
    const floors = [floorTexture(true), floorTexture(false)];
    floors.forEach((t) => t.repeat.set(roomW / 2.2, 20));
    const groundMat = mat("#ffffff", { map: floors[0], roughness: 0.95 });
    const ground = new THREE.Mesh(new THREE.PlaneGeometry(roomW, 44), groundMat);
    ground.rotation.x = -Math.PI / 2;
    ground.position.z = 8;
    ground.receiveShadow = true;
    scene.add(ground);
    const wallMat = mat("#1d1e22"), sideMat = mat("#1a1b1f");
    scene.add(box(roomW, 16, 0.4, wallMat, 0, 8, -13), box(0.4, 16, 44, sideMat, -roomW / 2, 8, 8), box(0.4, 16, 44, sideMat, roomW / 2, 8, 8));
    for (let x = -roomW / 2 + 6; x <= roomW / 2 - 6; x += 7.5) {
      scene.add(box(3.2, 1.6, 0.1, mat("#20324a", { emissive: new THREE.Color("#1a3354"), emissiveIntensity: 0.6 }), x, 7.4, -12.75));
    }
    const stripe = mat(FLAG, { roughness: 0.9 });
    scene.add(box(half * 2, 0.02, 0.12, stripe, 0, 0.01, BELT_Z + 1.1), box(half * 2, 0.02, 0.12, stripe, 0, 0.01, STATION_Z - 1.6));
    const applyTheme = (isDark: boolean) => {
      const bg = isDark ? "#111114" : "#e9ecf0";
      (scene.background as THREE.Color).set(bg);
      scene.fog?.color.set(bg);
      groundMat.map = floors[isDark ? 0 : 1] ?? null;
      groundMat.needsUpdate = true;
      wallMat.color.set(isDark ? "#1d1e22" : "#cfd3d9");
      sideMat.color.set(isDark ? "#1a1b1f" : "#c6cad1");
      hemi.intensity = isDark ? 1.1 : 1.7;
    };

    // The conveyor, the inbox chute on the left and the shipped dock on the right.
    const belt = beltTexture();
    belt.repeat.set(half / 0.8, 1);
    const frame = mat("#3a3b40", { metalness: 0.5, roughness: 0.5 });
    scene.add(box(half * 2, 0.5, 1.6, frame, 0, 0.75, BELT_Z));
    scene.add(box(half * 2, 0.04, 1.3, mat("#ffffff", { map: belt, roughness: 0.9 }), 0, 1.02, BELT_Z));
    for (let x = -half + 1; x <= half - 1; x += 2) scene.add(box(0.16, 0.5, 1.4, frame, x, 0.25, BELT_Z));
    const chute = box(2.2, 0.15, 1.5, mat("#5e6ad2", { emissive: new THREE.Color("#5e6ad2"), emissiveIntensity: 0.25 }), -half - 1.1, 1.8, BELT_Z);
    chute.rotation.z = -0.5;
    scene.add(chute, box(1.6, 2.6, 1.8, mat("#2d2f45"), -half - 2.5, 1.3, BELT_Z));
    const inbox = new CSS2DObject(el(TAG + " border-brand", labelsRef.current.inbox));
    inbox.position.set(-half - 2.3, 3.2, BELT_Z);
    scene.add(inbox);
    scene.add(box(4, 0.3, 3.4, mat("#2b3a2f"), half + 2.2, 0.15, BELT_Z));
    const pile = new THREE.Group();
    scene.add(pile);
    const shippedTag = el(TAG + " border-success");
    const shippedObj = new CSS2DObject(shippedTag);
    shippedObj.position.set(half + 2.2, 3.4, BELT_Z);
    scene.add(shippedObj);

    // A station per agent: desk, lamp, mascot, name plate, tag and mood mark.
    interface Desk { mascot: THREE.Group; tag: HTMLDivElement; mood: HTMLDivElement; x: number; state: Station["mood"] }
    const desks = new Map<string, Desk>();
    const pickables: THREE.Object3D[] = [];
    ids.forEach((id, i) => {
      const g = new THREE.Group();
      const x = xOf(i);
      g.position.set(x, 0, STATION_Z);
      const color = bodyColor(i);
      g.add(box(2.4, 0.1, 1.0, mat("#b07a52"), 0, 0.78, 1.0));
      g.add(box(2.2, 0.7, 0.85, mat("#6e4630"), 0, 0.37, 1.0));
      g.add(box(2.24, 0.1, 0.05, mat(color, { emissive: new THREE.Color(color), emissiveIntensity: 0.5 }), 0, 0.66, 1.44));
      g.add(box(0.7, 0.45, 0.06, mat("#111111", { emissive: new THREE.Color(color), emissiveIntensity: 0.15 }), -0.75, 1.1, 1.1));
      g.add(box(0.08, 0.2, 0.08, mat("#333333"), -0.75, 0.9, 1.1));
      g.add(box(0.1, 3, 0.1, mat("#555555"), 1.4, 1.5, -0.4));
      g.add(box(0.35, 0.2, 0.35, mat(color, { emissive: new THREE.Color(color), emissiveIntensity: 1.2 }), 1.4, 3.1, -0.4));
      const mascot = voxelMascot(names[i] ?? "", color);
      mascot.position.z = -0.1;
      const pick = { agentId: id, card: null as FloorCard | null };
      mascot.traverse((o) => { o.userData.pick = pick; });
      mascot.userData.pick = pick;
      pickables.push(mascot);
      g.add(mascot);
      // Every other plate sits a row lower so long names on neighbouring stations don't overlap.
      const plate = new CSS2DObject(el(PLATE, names[i] ?? ""));
      plate.position.set(0, 0.3, i % 2 ? 2.6 : 1.6);
      g.add(plate);
      const tag = el(TAG);
      const tagObj = new CSS2DObject(tag);
      tagObj.position.set(0, 2.75, -0.2);
      g.add(tagObj);
      const mood = el("pointer-events-none font-mono text-title-sm font-bold text-warning");
      const moodObj = new CSS2DObject(mood);
      moodObj.position.set(1.0, 2.2, -0.2);
      g.add(moodObj);
      scene.add(g);
      desks.set(id, { mascot, tag, mood, x, state: "idle" });
    });

    const cargo = new THREE.Group();
    scene.add(cargo);
    const beltPos = (x: number, i: number) => new THREE.Vector3(x + (i - 1.5) * 0.8, 1.04, BELT_Z + (i % 2 ? 0.25 : -0.25));
    const flights: { obj: THREE.Object3D; from: THREE.Vector3; to: THREE.Vector3; t0: number }[] = [];
    let lastHolders: Map<string, string> | null = null;

    const update = (list: Station[], shippedCount: number) => {
      const L = labelsRef.current;
      cargo.children.slice().forEach((c) => { cargo.remove(c); dispose(c); });
      pickables.length = desks.size;
      for (const s of list) {
        const desk = desks.get(s.agent.id);
        if (!desk) continue;
        desk.state = s.mood;
        const first = s.cards[0] ?? null;
        (desk.mascot.userData.pick as ScenePick).card = first;
        desk.tag.className = TAG + TAG_STATE[s.mood];
        desk.tag.replaceChildren();
        if (!first) desk.tag.append(L.idle);
        else {
          const [top, sub] = L.tag(first, s.cards.length - 1);
          const a = document.createElement("b");
          a.textContent = top;
          const b = document.createElement("span");
          b.className = "opacity-80";
          b.textContent = sub;
          desk.tag.append(a, b);
        }
        desk.mood.textContent = s.mood === "idle" ? "z z" : s.mood === "blocked" ? "!" : "";
        desk.mood.className = "pointer-events-none font-mono font-bold " + (s.mood === "idle" ? "text-caption text-muted-foreground animate-pulse" : "text-title-sm text-warning animate-pulse");
        const color = bodyColor(s.index);
        s.cards.slice(0, 4).forEach((card, i) => {
          const b = ticketBox(color, card.state === "working");
          b.position.copy(beltPos(desk.x, i));
          if (card.state === "blocked") b.add(flag());
          const pick: ScenePick = { agentId: s.agent.id, card };
          b.traverse((o) => { o.userData.pick = pick; });
          b.userData = { pick, bob: card.state === "working", y: b.position.y };
          cargo.add(b);
          pickables.push(b);
        });
        if (s.cards.length > 4) {
          const more = new CSS2DObject(el(TAG + " border-border", "+" + (s.cards.length - 4)));
          more.position.copy(beltPos(desk.x, 4)).setY(1.4);
          cargo.add(more);
        }
      }
      pile.children.slice().forEach((c) => { pile.remove(c); dispose(c); });
      for (let i = 0; i < Math.min(shippedCount, 14); i++) {
        const layer = Math.floor(i / 5), k = i % 5;
        const b = ticketBox("#4ade80", false);
        b.position.set(half + 1.1 + (k % 3) * 0.8 + layer * 0.3, 0.3 + layer * 0.56, BELT_Z - 0.6 + Math.floor(k / 3) * 1.0);
        b.rotation.y = ((i * 0.7) % 0.5) - 0.25;
        pile.add(b);
      }
      shippedTag.textContent = L.shipped(shippedCount);
      // An issue that changed hands since the last reading flies to its new desk.
      const now = holders(list);
      if (lastHolders) {
        for (const h of handoffs(lastHolders, now)) {
          const from = desks.get(h.from), to = desks.get(h.to);
          if (!from || !to) continue;
          const obj = ticketBox(bodyColor(ids.indexOf(h.to)), true);
          scene.add(obj);
          flights.push({ obj, from: beltPos(from.x, 0), to: beltPos(to.x, 0), t0: performance.now() });
        }
      }
      lastHolders = now;
    };

    // A click (not a drag) on a box or a mascot.
    const ray = new THREE.Raycaster(), ndc = new THREE.Vector2();
    const hit = (ev: PointerEvent) => {
      const r = renderer.domElement.getBoundingClientRect();
      ndc.set(((ev.clientX - r.left) / r.width) * 2 - 1, -((ev.clientY - r.top) / r.height) * 2 + 1);
      ray.setFromCamera(ndc, camera);
      return ray.intersectObjects(pickables, true)[0];
    };
    let down: [number, number] | null = null;
    const onDown = (ev: PointerEvent) => { down = [ev.clientX, ev.clientY]; };
    const onUp = (ev: PointerEvent) => {
      if (!down || Math.hypot(ev.clientX - down[0], ev.clientY - down[1]) > 5) return;
      const h = hit(ev);
      pickRef.current(h ? { ...(h.object.userData.pick as ScenePick) } : null);
    };
    const onMove = (ev: PointerEvent) => { renderer.domElement.style.cursor = hit(ev) ? "pointer" : "grab"; };
    renderer.domElement.addEventListener("pointerdown", onDown);
    renderer.domElement.addEventListener("pointerup", onUp);
    renderer.domElement.addEventListener("pointermove", onMove);

    const resize = new ResizeObserver(() => {
      camera.aspect = root.clientWidth / Math.max(root.clientHeight, 1);
      camera.updateProjectionMatrix();
      renderer.setSize(root.clientWidth, root.clientHeight);
      css.setSize(root.clientWidth, root.clientHeight);
    });
    resize.observe(root);

    const reduceMotion = prefersReducedMotion();
    let raf = 0;
    const clock = new THREE.Clock();
    const loop = () => {
      raf = requestAnimationFrame(loop);
      const t = reduceMotion ? 0 : clock.getElapsedTime(), now = performance.now();
      if (!reduceMotion) belt.offset.x -= 0.004;
      for (const desk of desks.values()) {
        const m = desk.mascot, phase = desk.x;
        if (desk.state === "working") { m.rotation.set(0, Math.sin(t * 2.4 + phase) * 0.45, 0); m.position.y = Math.abs(Math.sin(t * 6 + phase)) * 0.06; }
        else if (desk.state === "waiting") { const s = Math.sin(t * 0.7 + phase); m.rotation.set(0, s > 0.6 ? 0.6 : s < -0.6 ? -0.6 : 0, 0); m.position.y = 0; }
        else if (desk.state === "blocked") { m.rotation.set(0, 0, Math.sin(t * 9) * 0.04); m.position.y = Math.abs(Math.sin(t * 9)) * 0.12; }
        else { m.rotation.set(0, 0, Math.sin(t * 0.8 + phase) * 0.03 + 0.08); m.position.y = 0; }
      }
      for (const b of cargo.children) if (b.userData.bob) b.position.y = (b.userData.y as number) + Math.abs(Math.sin(t * 3)) * 0.08;
      for (let i = flights.length - 1; i >= 0; i--) {
        const f = flights[i]!, k = reduceMotion ? 1 : Math.min(1, (now - f.t0) / 2600);
        f.obj.position.lerpVectors(f.from, f.to, k).setY(THREE.MathUtils.lerp(f.from.y, f.to.y, k) + Math.sin(k * Math.PI) * 2.2);
        f.obj.rotation.y = k * Math.PI * 2;
        if (k >= 1) { scene.remove(f.obj); dispose(f.obj); flights.splice(i, 1); }
      }
      if (controls.autoRotate) {
        // The tour sweeps side to side within the turn limits.
        const a = controls.getAzimuthalAngle();
        if (a > 1.05) controls.autoRotateSpeed = 0.6;
        else if (a < -1.05) controls.autoRotateSpeed = -0.6;
      }
      controls.update();
      renderer.render(scene, camera);
      css.render(scene, camera);
    };
    loop();

    api.current = {
      update,
      reset: () => { camera.position.copy(home()); controls.target.copy(target); controls.update(); },
      tour: (on) => { controls.autoRotate = on; },
      theme: applyTheme,
    };
    return () => {
      cancelAnimationFrame(raf);
      resize.disconnect();
      controls.dispose();
      renderer.domElement.removeEventListener("pointerdown", onDown);
      renderer.domElement.removeEventListener("pointerup", onUp);
      renderer.domElement.removeEventListener("pointermove", onMove);
      dispose(scene);
      floors.forEach((t) => t.dispose());
      belt.dispose();
      renderer.dispose();
      root.replaceChildren();
      api.current = null;
    };
  }, [agentKey, supported]);

  useEffect(() => { api.current?.theme(dark); }, [dark, agentKey]);
  useEffect(() => { api.current?.update(stations, shipped); }, [stations, shipped, agentKey]);
  // A theme or label change re-renders the tags through the same update.
  useEffect(() => { api.current?.update(stations, shipped); }, [labels]); // eslint-disable-line react-hooks/exhaustive-deps

  if (!supported) {
    return <div className="flex h-full items-center justify-center text-body text-muted-foreground">{noWebgl}</div>;
  }
  return (
    <div className="relative h-full w-full">
      <div ref={host} className="absolute inset-0 overflow-hidden" aria-label={label} role="img" />
      <div className="absolute top-2 right-2 flex gap-1">
        <Button variant="outline" size="xs" onClick={() => { api.current?.tour(!touring); setTouring(!touring); }}>
          {touring ? stopTourLabel : tourLabel}
        </Button>
        <Button variant="outline" size="xs" onClick={() => api.current?.reset()}>
          {resetLabel}
        </Button>
      </div>
    </div>
  );
}
