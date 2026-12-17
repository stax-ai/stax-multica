import * as THREE from "three";

type Paint = (g: CanvasRenderingContext2D, w: number, h: number) => void;

export function texture(w: number, h: number, draw: Paint) {
  const canvas = document.createElement("canvas");
  canvas.width = w;
  canvas.height = h;
  const ctx = canvas.getContext("2d");
  if (ctx) draw(ctx, w, h);
  const map = new THREE.CanvasTexture(canvas);
  map.colorSpace = THREE.SRGBColorSpace;
  map.anisotropy = 4;
  return map;
}

export const steel = "#364460";
export const ink = "#121c33";
export const edge = "#8594ae";
export const orange = "#ff8326";
export const gold = "#ffc34b";
export const mint = "#64ffed";

export type Block = (color: string, x: number, y: number, z: number,
  w: number, h: number, d: number, roll?: number, yaw?: number) => void;

// One draw call for a rigid assembly, regardless of the number of voxels.
// Shared geometries, materials and maps are owned by the lifetime of the floor.
export class ModelKit {
  private cube = new THREE.BoxGeometry();
  private plane = new THREE.PlaneGeometry();
  private paint = new THREE.MeshLambertMaterial();
  private light = new THREE.MeshBasicMaterial();
  private halo = texture(128, 128, (g) => {
    const gradient = g.createRadialGradient(64, 64, 0, 64, 64, 64);
    gradient.addColorStop(0, "#fff");
    gradient.addColorStop(0.23, "#ffffff85");
    gradient.addColorStop(0.55, "#ffffff28");
    gradient.addColorStop(1, "#ffffff00");
    g.fillStyle = gradient;
    g.fillRect(0, 0, 128, 128);
  });
  private decals = new Map<THREE.Texture, THREE.MeshBasicMaterial>();
  private glow = new Map<string, THREE.SpriteMaterial>();
  private batches: THREE.InstancedMesh[] = [];
  private shade = new THREE.MeshBasicMaterial({
    map: this.halo, transparent: true, depthWrite: false, color: "#03051b", opacity: 0.95,
  });

  blocks(parent: THREE.Object3D, build: (add: Block) => void, lit = false) {
    const pieces: [THREE.Matrix4, string][] = [];
    const pose = new THREE.Object3D();
    build((color, x, y, z, w, h, d, roll = 0, yaw = 0) => {
      pose.position.set(x, y, z);
      pose.scale.set(w, h, d);
      pose.rotation.set(0, yaw, roll);
      pose.updateMatrix();
      pieces.push([pose.matrix.clone(), color]);
    });
    const mesh = new THREE.InstancedMesh(this.cube, lit ? this.light : this.paint, pieces.length);
    const tint = new THREE.Color();
    pieces.forEach(([matrix, color], i) => {
      mesh.setMatrixAt(i, matrix);
      mesh.setColorAt(i, tint.set(color));
    });
    parent.add(mesh);
    this.batches.push(mesh);
    return mesh;
  }

  panel(parent: THREE.Object3D, map: THREE.Texture, x: number, y: number, z: number, w: number, h: number) {
    let material = this.decals.get(map);
    if (!material) {
      material = new THREE.MeshBasicMaterial({ map });
      this.decals.set(map, material);
    }
    const panel = new THREE.Mesh(this.plane, material);
    panel.scale.set(w, h, 1);
    panel.position.set(x, y, z);
    parent.add(panel);
    return panel;
  }

  haloAt(parent: THREE.Object3D, color: string, x: number, y: number, z: number, w: number, h = w) {
    let material = this.glow.get(color);
    if (!material) {
      material = new THREE.SpriteMaterial({
        color, map: this.halo, blending: THREE.AdditiveBlending, transparent: true, depthWrite: false,
      });
      this.glow.set(color, material);
    }
    const sprite = new THREE.Sprite(material);
    sprite.position.set(x, y, z);
    sprite.scale.set(w, h, 1);
    parent.add(sprite);
    return sprite;
  }

  shadow(parent: THREE.Object3D, x: number, z: number, w: number, d: number, y = 0.018) {
    const shadow = new THREE.Mesh(this.plane, this.shade);
    shadow.position.set(x, y, z);
    shadow.rotation.x = -Math.PI / 2;
    shadow.scale.set(w, d, 1);
    parent.add(shadow);
    return shadow;
  }

  dispose() {
    this.batches.forEach((mesh) => mesh.dispose());
    this.decals.forEach((material, map) => { map.dispose(); material.dispose(); });
    this.glow.forEach((material) => material.dispose());
    for (const resource of [this.cube, this.plane, this.paint, this.light, this.halo, this.shade]) resource.dispose();
  }
}

/** Tiny parcels with kraft sides, tape over the seam and a barcode. */
export function parcel(add: Block, x: number, y: number, z: number, tape: string, size = 1, kraft = "#d49154") {
  const part: Block = (c, a, b, f, w, h, d) => add(c, x + a * size, y + b * size, z + f * size, w * size, h * size, d * size);
  part(kraft, 0, 0.38, 0, 1, 0.76, 0.86);
  part(tape, 0, 0.67, 0, 0.17, 0.21, 0.88);
  part("#fff1ce", 0.19, 0.32, 0.435, 0.44, 0.25, 0.014);
  for (let i = 0; i < 5; i++) part(ink, 0.05 + i * 0.065, 0.32, 0.447, i % 2 ? 0.045 : 0.022, 0.15, 0.01);
  part("#fff1ce", -0.28, 0.765, -0.08, 0.24, 0.014, 0.36);
}
