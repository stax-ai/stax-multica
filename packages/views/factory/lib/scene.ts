import * as THREE from "three";
import { OrbitControls } from "three/examples/jsm/controls/OrbitControls.js";
import { DEPTH, layout, PITCH, type Point } from "./aisles";
import { signals, supervisor, workstation, type Action } from "./crew";
import { handoffs, holders, type Station } from "./floor";
import { gold, ModelKit, parcel } from "./model-kit";
import { Shift } from "./shift";
import { warehouse } from "./warehouse";

export type Mode = "overview" | "tour" | "walk";
export interface ScenePick { agentId: string; issueId?: string }
export interface Feedback { target: number; smoking: boolean; napping: boolean }
export interface Labels {
  tag: (station: Station) => string;
  yell: string;
  reply: Record<Station["mood"], string>;
  sleeping: string;
  cheers: string;
}
interface Events {
  pick: (pick: ScenePick | null) => void;
  feedback: (status: Feedback) => void;
  stopTour: () => void;
  lost: () => void;
}

const plateClass = "absolute top-0 left-0 max-w-44 truncate rounded-md border bg-popover/95 px-2 py-1 text-center text-caption font-semibold whitespace-nowrap text-popover-foreground shadow-menu";

function bubble(host: HTMLElement) {
  const element = document.createElement("span");
  element.className = plateClass + " pointer-events-none";
  element.setAttribute("role", "status");
  element.hidden = true;
  host.append(element);
  return element;
}

function createRenderer() {
  try {
    return new THREE.WebGLRenderer({ antialias: true });
  } catch {
    return null;
  }
}

/** Own one renderer for the roster. Polls patch tags, lamps and parcels in place. */
export function mountFloor(host: HTMLElement, names: string[], dark: boolean, reduced: boolean, events: Events) {
  const renderer = createRenderer();
  if (!renderer) return null;
  const canvas = renderer.domElement;
  host.append(canvas);
  renderer.setPixelRatio(Math.min(window.devicePixelRatio, 1.75));
  const plan = layout(names.length, host.clientWidth < 590);
  const scene = new THREE.Scene();
  scene.background = new THREE.Color(dark ? "#25204c" : "#54549a");
  const distance = (plan.rows - 1) * DEPTH;
  const camera = new THREE.PerspectiveCamera(36, 1, 0.1, 500);
  const controls = new OrbitControls(camera, canvas);
  controls.minAzimuthAngle = -1.1;
  controls.maxAzimuthAngle = 1.1;
  controls.minPolarAngle = 0.29;
  controls.maxPolarAngle = 1.39;
  controls.enableDamping = !reduced;
  controls.dampingFactor = 0.14;

  const sun = new THREE.DirectionalLight("#ffdeba", 2.16);
  sun.position.set(-8, 14, 9);
  const rim = new THREE.DirectionalLight("#53bfff", 2.7);
  rim.position.set(6, 8, -7);
  scene.add(new THREE.HemisphereLight("#d6dfff", "#9462bb", dark ? 1.49 : 1.92), sun, rim);

  const kit = new ModelKit();
  const hall = warehouse(kit, scene, plan, dark);
  const player = supervisor(kit, scene);
  const shift = new Shift(plan);
  const speech = bubble(host);
  const reply = bubble(host);
  let mode: Mode = "overview";
  let stations: Station[] = [];
  let labels: Labels;
  let last: Feedback | undefined;
  let time = 0;
  let tourStart = 0;
  let focused = -1;
  let dirty = true;
  let width = 1, height = 1;

  function visit(index: number) {
    const p = plan.positions[index];
    if (p) shift.goTo({ x: p.x - 0.85, z: p.z + 6.4 });
  }

  function select(index: number, cardIndex = 0) {
    const station = stations[index];
    if (!station) return;
    if (mode === "walk") visit(index);
    if (mode === "tour") events.stopTour();
    events.pick({ agentId: station.agent.id, issueId: station.cards[cardIndex]?.issue.id });
  }

  const desks = plan.positions.map(({ x, z }, i) => {
    const bank = hall.banks[z / DEPTH]!.bank;
    const model = workstation(kit, bank, i, names[i]!, x);
    const plate = document.createElement("button");
    plate.type = "button";
    plate.className = plateClass + " cursor-pointer hover:bg-popover focus-visible:ring-2 focus-visible:ring-ring";
    plate.style.borderLeftWidth = "3px";
    const title = document.createElement("span");
    title.className = "block truncate";
    title.textContent = names[i]!;
    const status = document.createElement("span");
    status.className = "block truncate font-mono text-micro font-normal text-muted-foreground";
    plate.append(title, status);
    plate.onclick = () => select(i);
    host.append(plate);
    // Simple picking volumes keep pointer movement independent of the voxel count.
    const bounds = new THREE.Box3(new THREE.Vector3(x - 2.15, 0, z - 1), new THREE.Vector3(x + 2.15, 3.16, z + 1.7));
    return { model, plate, status, bank, bounds, x, z };
  });

  const flights: { box: THREE.InstancedMesh; from: Point; to: Point; start: number }[] = [];
  let previous = new Map<string, string>();
  function update(list: Station[], strings: Labels) {
    dirty = true;
    labels = strings;
    if (list !== stations) {
      const current = holders(list);
      if (!reduced) for (const h of handoffs(previous, current)) {
        const from = desks[stations.findIndex((s) => s.agent.id === h.from)];
        const to = desks[list.findIndex((s) => s.agent.id === h.to)];
        if (!from || !to) continue;
        const unused = flights.find((f) => !f.box.visible);
        const flight = unused ?? { box: kit.blocks(scene, (add) => parcel(add, 0, 0, 0, gold)), from, to, start: time };
        if (!unused) flights.push(flight);
        Object.assign(flight, { from, to, start: time });
        flight.box.visible = true;
      }
      previous = current;
      stations = list;
      list.forEach((station, i) => desks[i]!.model.refresh(station));
    }
    list.forEach((station, i) => {
      const { plate, status } = desks[i]!;
      status.textContent = labels.tag(station);
      plate.style.borderLeftColor = signals[station.mood];
      plate.title = station.agent.name + " · " + status.textContent;
    });
  }

  const look = new THREE.Vector3();
  const offset = new THREE.Vector3();
  function reset() {
    dirty = true;
    // Clear residual drag velocity before placing a new camera.
    controls.enableDamping = false;
    controls.update();
    controls.enableDamping = !reduced;
    controls.enablePan = mode === "overview";
    const walk = mode === "walk";
    const halfView = Math.tan(THREE.MathUtils.degToRad(camera.fov / 2));
    const span = (plan.half + 4.7) / (camera.aspect * halfView);
    const d = Math.max(22, span + 2 + distance * 0.43, 20 + distance * 1.46);
    controls.minDistance = walk ? 10 : 6;
    controls.maxDistance = walk ? 19 : d * 1.7;
    camera.far = Math.max(300, d * 2.5);
    camera.updateProjectionMatrix();
    if (walk) {
      controls.target.set(shift.position.x, 1.48, shift.position.z - 1.75);
      offset.set(1.08, 4.9, 12.1);
    } else {
      controls.target.set(0, 2.35, distance / 2 + (plan.rows > 1 ? 1.65 : 0.12));
      offset.set(plan.rows > 1 ? 0.065 : 0.12, plan.rows > 1 ? 0.73 : 0.42, plan.rows > 1 ? 0.68 : 0.9).normalize().multiplyScalar(d);
    }
    camera.position.copy(controls.target).add(offset);
    controls.update();
  }

  function setMode(next: Mode) {
    mode = next;
    shift.stop();
    shift.shout = shift.drink = 0;
    player.actor.visible = mode === "walk";
    tourStart = time;
    reset();
  }

  function follow(dt: number) {
    if (mode === "walk") {
      shift.advance(dt, controls.getAzimuthalAngle());
      const { position, target, smoking, napping, drink, shout } = shift;
      look.set(position.x, 1.48, position.z - 1.75);
      camera.position.sub(controls.target).add(look);
      controls.target.copy(look);
      if (!last || target !== last.target || smoking !== last.smoking || napping !== last.napping) {
        last = { target, smoking, napping };
        events.feedback(last);
      }
      const sip = reduced ? Number(drink > 0) : Math.min(1, drink * 3, (2.6 - drink) * 3);
      player.animate(position, shift.facing, reduced ? 0 : shift.stride, time, sip, shout > 1.2, smoking, napping);
    } else if (mode === "tour") {
      const elapsed = time - tourStart;
      const stop = desks[Math.floor(elapsed / 4.6) % desks.length]!;
      const k = 1 - Math.exp(-dt * 1.6);
      controls.target.lerp(look.set(stop.x, 1.85, stop.z + 0.6), k);
      offset.set(3.2 * Math.sin(elapsed * 0.53), 4.3, 10.3);
      camera.position.lerp(look.add(offset), k);
    }
    controls.update();
    camera.updateMatrixWorld();
  }

  const projected = new THREE.Vector3();
  function place(el: HTMLElement, p: Point, y: number, text?: string) {
    projected.set(p.x, y, p.z).project(camera);
    el.hidden = Math.abs(projected.x) > 1 || Math.abs(projected.y) > 1 || projected.z > 1;
    if (el.hidden) return;
    if (text !== undefined && el.textContent !== text) el.textContent = text;
    const x = Math.round((1 + projected.x) * width / 2);
    const top = Math.round((1 - projected.y) * height / 2);
    el.style.transform = `translate(${x}px, ${top}px) translate(-50%, -100%)`;
  }

  function animate() {
    const walk = mode === "walk";
    hall.animate(time, walk ? shift.position.z : undefined);
    const { shout, recipient, drink, napping, position } = shift;
    const talking = walk && shout > 0;
    const answer = talking && shout < 1.93;
    if (!answer) reply.hidden = true;
    if (!walk || !(shout > 0.94 || drink > 0 || napping)) speech.hidden = true;
    if (walk && (shout > 0.94 || drink > 0 || napping)) {
      place(speech, position, napping ? 2.23 : 2.87, napping ? labels.sleeping : drink > 0 ? labels.cheers : labels.yell);
    }
    if (answer) place(reply, desks[recipient]!, 3.52, labels.reply[stations[recipient]!.mood]);
    const yaw = controls.getAzimuthalAngle();
    for (const [i, desk] of desks.entries()) {
      const { model, plate, bank, status } = desk;
      const reacting = answer && i === recipient;
      const highlighted = focused === i || (walk && shift.target === i);
      const depth = look.set(desk.x, 3.32, desk.z).applyMatrix4(camera.matrixWorldInverse).z;
      const space = Math.abs(PITCH * Math.cos(yaw) * height * camera.projectionMatrix.elements[5]! / (2 * depth));
      plate.hidden = !bank.visible || reacting || (walk && position.z - desk.z > DEPTH) || (space < 52 && !highlighted);
      if (!plate.hidden) {
        plate.style.maxWidth = Math.min(174, highlighted ? 174 : space - 9) + "px";
        plate.style.zIndex = highlighted ? "1" : "";
        status.hidden = space < 96 && !highlighted;
        place(plate, desk, 3.42);
      }
      const jump = reacting && !reduced ? Math.abs(Math.sin(shout * 8)) : 0;
      model.animate(time, jump, highlighted);
    }
    for (const f of flights) {
      if (!f.box.visible) continue;
      const k = Math.min(1, (time - f.start) / 2);
      f.box.position.set(THREE.MathUtils.lerp(f.from.x, f.to.x, k), 1.91 + 2.9 * Math.sin(k * Math.PI),
        THREE.MathUtils.lerp(f.from.z, f.to.z, k) + 1.4);
      f.box.rotation.y = k * Math.PI * 2;
      if (k === 1) f.box.visible = false;
    }
  }

  const ray = new THREE.Raycaster();
  const pointer = new THREE.Vector2();
  const hit = new THREE.Vector3();
  const ground = new THREE.Plane(new THREE.Vector3(0, 1, 0), 0);
  function aim(e: PointerEvent) {
    const rect = canvas.getBoundingClientRect();
    pointer.set((e.clientX - rect.left) / rect.width * 2 - 1, 1 - (e.clientY - rect.top) / rect.height * 2);
    ray.setFromCamera(pointer, camera);
    let index = -1, closest = Infinity;
    for (const [i, d] of desks.entries()) {
      if (!d.bank.visible || !ray.ray.intersectBox(d.bounds, hit)) continue;
      const dist = hit.distanceToSquared(camera.position);
      if (dist < closest) { closest = dist; index = i; }
    }
    return index;
  }

  let down: PointerEvent | null = null;
  const interrupt = () => { if (mode === "tour") events.stopTour(); };
  canvas.onpointerdown = (e) => {
    interrupt();
    down = e.isPrimary && e.button === 0 ? e : null;
    host.focus({ preventScroll: true });
  };
  canvas.onpointercancel = () => { down = null; };
  canvas.onpointermove = (e) => {
    const over = aim(e);
    if (focused !== over) dirty = true;
    focused = over;
    canvas.style.cursor = focused >= 0 ? "pointer" : mode === "walk" ? "crosshair" : "grab";
  };
  canvas.onpointerleave = () => { focused = -1; dirty = true; };
  canvas.onpointerup = (e) => {
    const start = down;
    down = null;
    if (!start || start.pointerId !== e.pointerId || Math.hypot(start.clientX - e.clientX, start.clientY - e.clientY) > 5) return;
    const i = aim(e);
    const desk = desks[i];
    if (desk) {
      const index = desk.model.packages.findIndex((box) => box.visible && ray.intersectObject(box, false).length > 0);
      select(i, Math.max(index, 0));
    } else {
      events.pick(null);
      if (mode === "walk" && ray.ray.intersectPlane(ground, hit)) shift.goTo(hit);
    }
  };
  canvas.addEventListener("wheel", interrupt);
  canvas.addEventListener("webglcontextlost", events.lost);
  const stop = () => shift.stop();
  window.addEventListener("blur", stop);
  const resize = new ResizeObserver(() => {
    width = Math.max(host.clientWidth, 1);
    height = Math.max(host.clientHeight, 1);
    camera.aspect = width / height;
    renderer.setSize(width, height);
    reset();
  });
  resize.observe(host);
  let visible = true;
  const observer = new IntersectionObserver(([entry]) => {
    visible = !!entry?.isIntersecting;
    if (!visible) stop();
  });
  observer.observe(host);

  controls.addEventListener("change", () => { dirty = true; });
  let frame = 0, before = performance.now();
  const tick = (now: number) => {
    frame = requestAnimationFrame(tick);
    const dt = THREE.MathUtils.clamp((now - before) / 1000, 0, 0.1);
    before = now;
    if (!visible || !stations.length || document.hidden) return;
    if (reduced && mode !== "walk" && !dirty) return;
    dirty = false;
    if (!reduced) time += dt;
    follow(dt);
    animate();
    renderer.render(scene, camera);
  };
  frame = requestAnimationFrame(tick);
  return {
    update, reset, setMode, stop, visit,
    key: (code: string, pressed: boolean) => shift.key(code, pressed),
    act: (action: Action) => shift.act(action),
    dispose() {
      cancelAnimationFrame(frame);
      resize.disconnect();
      observer.disconnect();
      window.removeEventListener("blur", stop);
      canvas.removeEventListener("wheel", interrupt);
      canvas.removeEventListener("webglcontextlost", events.lost);
      controls.dispose();
      kit.dispose();
      renderer.dispose();
      host.replaceChildren();
    },
  };
}
