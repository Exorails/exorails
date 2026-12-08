// The living scenes of the pixel rail, ported from design/pixel-rail/scene-engine.js:
// isometric worlds shaded in greys on an offscreen canvas, then reduced to ink / paper /
// accent with a 4×4 ordered dither (the technique of the brand's own mark).

export type SceneName = "hero" | "vault" | "gateway" | "cloud";

type Pt = [number, number];
type Rgb = [number, number, number];
type Fill = string | CanvasGradient;
type BoxOpts = { top?: Fill; right?: Fill; left?: Fill; stroke?: string | null };

const BAYER = [0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5];
// Marker colours of the grey picture: forced ink, the accent, the accent dithered by half.
const INKM = "rgb(0,0,255)";
const ACC = "rgb(255,0,0)";
const ACCL = "rgb(255,0,255)";

function kit(g: CanvasRenderingContext2D, u: number, ox: number, oy: number) {
  const P = (x: number, y: number, z: number): Pt => [ox + (x - y) * u, oy + ((x + y) * u) / 2 - z * u];
  const gray = (l: number) => {
    const v = Math.round(Math.max(0, Math.min(1, l)) * 255);
    return `rgb(${v},${v},${v})`;
  };
  const poly = (pts: Pt[], fill: Fill | null, stroke: string | null) => {
    g.beginPath();
    pts.forEach((p, i) => (i ? g.lineTo(p[0], p[1]) : g.moveTo(p[0], p[1])));
    g.closePath();
    if (fill) {
      g.fillStyle = fill;
      g.fill();
    }
    if (stroke) {
      g.strokeStyle = stroke;
      g.lineWidth = 1;
      g.stroke();
    }
  };
  const grad = (a: Pt, b: Pt, l0: number, l1: number) => {
    const gr = g.createLinearGradient(a[0], a[1], b[0], b[1]);
    gr.addColorStop(0, gray(l0));
    gr.addColorStop(1, gray(l1));
    return gr;
  };
  const box = (x: number, y: number, z: number, w: number, d: number, h: number, o: BoxOpts = {}) => {
    const T: Pt[] = [P(x, y, z + h), P(x + w, y, z + h), P(x + w, y + d, z + h), P(x, y + d, z + h)];
    const R: Pt[] = [P(x + w, y, z), P(x + w, y + d, z), P(x + w, y + d, z + h), P(x + w, y, z + h)];
    const L: Pt[] = [P(x, y + d, z), P(x + w, y + d, z), P(x + w, y + d, z + h), P(x, y + d, z + h)];
    const s = o.stroke === undefined ? INKM : o.stroke;
    poly(T, o.top ?? grad(T[0], T[2], 0.97, 0.8), s);
    poly(R, o.right ?? grad(R[3], R[1], 0.68, 0.52), s);
    poly(L, o.left ?? grad(L[3], L[1], 0.36, 0.22), s);
  };
  // Draw on the face x = X (front right). Face coordinates: a along +y, b along +z, in grid units.
  const onRight = (X: number, y0: number, z0: number, fn: () => void) => {
    const c = P(X, y0, z0);
    g.save();
    g.setTransform(-u, u / 2, 0, -u, c[0], c[1]);
    fn();
    g.restore();
  };
  const shadow = (x: number, y: number, w: number, d: number, l = 0.86) => poly([P(x, y, 0), P(x + w, y, 0), P(x + w, y + d, 0), P(x, y + d, 0)], gray(l), null);
  const dash = (a: Pt, b: Pt, off = 0) => {
    const n = Math.hypot(b[0] - a[0], b[1] - a[1]);
    g.fillStyle = INKM;
    for (let i = off; i < n; i += 2) {
      const f = i / n;
      g.fillRect(Math.round(a[0] + (b[0] - a[0]) * f), Math.round(a[1] + (b[1] - a[1]) * f), 1, 1);
    }
  };
  const solid = (top: string, right: string, left: string): BoxOpts => ({ top, right, left, stroke: null });
  const rail = (x: number, y: number, w: number, d: number) => box(x, y, 1.9, w, d, 0.3, solid(ACCL, ACC, ACC));
  const pylon = (x: number, y: number) => box(x - 0.15, y - 0.15, 0, 0.3, 0.3, 1.9, solid(gray(0.5), gray(0.45), gray(0.2)));
  const packet = (x: number, y: number, blue: boolean) => box(x - 0.32, y - 0.32, 2.2, 0.64, 0.64, 0.5, blue ? solid(ACC, ACC, ACC) : solid(gray(0.2), gray(0.12), gray(0.04)));
  // A terminal: a small box whose screen is on the right face.
  const terminal = (x: number, y: number, lit: boolean, t: number, seed: number) => {
    shadow(x, y + 2.2, 2.2, 0.9);
    box(x, y, 0, 2.2, 2.2, 2.4);
    onRight(x + 2.2, y, 0, () => {
      g.fillStyle = gray(0.1);
      g.fillRect(0.35, 0.55, 1.5, 1.4);
      if (lit) {
        g.fillStyle = ACCL;
        g.fillRect(0.45, 0.65, 1.3, 1.2);
      } else {
        g.fillStyle = gray(0.55);
        g.fillRect(0.55, 1.3, 1.1, 0.1);
        g.fillRect(0.55, 1.05, 0.7, 0.1);
        if (Math.floor(t * 2 + seed * 0.7) % 2 === 0) {
          g.fillStyle = ACCL;
          g.fillRect(0.55, 1.6, 0.8, 0.16);
        }
      }
    });
  };
  // The vault: a block with a door and a dial on its right face, tools on top, one being added.
  const vault = (t: number, spin: number, slotLit: boolean) => {
    shadow(0, 6, 6, 1.6);
    box(0, 0, 0, 6, 6, 7);
    onRight(6, 0, 0, () => {
      g.strokeStyle = INKM;
      g.lineWidth = 1 / u;
      g.strokeRect(0.6, 0.6, 4.8, 5.8);
      g.fillStyle = gray(0.15);
      g.beginPath();
      g.arc(4.3, 5.0, 0.75, 0, 7);
      g.fill();
      g.fillStyle = gray(0.7);
      g.beginPath();
      g.arc(4.3, 5.0, 0.42, 0, 7);
      g.fill();
      g.save();
      g.translate(4.3, 5.0);
      g.rotate(spin);
      g.fillStyle = gray(0.1);
      g.fillRect(-0.08, -0.55, 0.16, 0.55);
      g.restore();
      g.fillStyle = slotLit ? ACC : gray(0.12);
      g.fillRect(2.5, 1.5, 1.0, 1.1);
    });
    (
      [
        [3.9, 0.8],
        [0.8, 3.9],
        [3.9, 3.9],
      ] as Pt[]
    ).forEach((c) => box(c[0], c[1], 7, 1.3, 1.3, 1.3));
    const fz = 10.4 + 0.45 * Math.sin(t * 1.3);
    dash(P(1.45, 1.45, fz), P(1.45, 1.45, 7), Math.floor(t * 5) % 2);
    box(0.8, 0.8, fz, 1.3, 1.3, 1.3);
  };
  return { gray, box, onRight, shadow, rail, pylon, packet, terminal, vault };
}

const ease = (x: number) => (x < 0.5 ? 2 * x * x : 1 - Math.pow(-2 * x + 2, 2) / 2);

/** The point at fraction f of a path of straight segments. */
function along(pts: Pt[], f: number): Pt {
  const lens: number[] = [];
  let total = 0;
  for (let i = 1; i < pts.length; i++) {
    const l = Math.abs(pts[i][0] - pts[i - 1][0]) + Math.abs(pts[i][1] - pts[i - 1][1]);
    lens.push(l);
    total += l;
  }
  let d = Math.max(0, Math.min(1, f)) * total;
  for (let i = 0; i < lens.length; i++) {
    if (d <= lens[i] || i === lens.length - 1) {
      const q = lens[i] ? Math.min(1, d / lens[i]) : 1;
      return [pts[i][0] + (pts[i + 1][0] - pts[i][0]) * q, pts[i][1] + (pts[i + 1][1] - pts[i][1]) * q];
    }
    d -= lens[i];
  }
  return pts[pts.length - 1];
}

// A call's journey: agent -> vault (ink, no key), vault -> system (blue, key added), back in ink.
function trip(t: number, D: number) {
  const n = Math.floor(t / D);
  const ph = (t % D) / D;
  const s: { agent: number; system: number; leg: "in" | "out" | null; f: number; blue: boolean; inVault: boolean; sysLit: boolean; agentLit: boolean } = { agent: n % 3, system: (n * 2 + 1) % 3, leg: null, f: 0, blue: false, inVault: false, sysLit: false, agentLit: false };
  if (ph < 0.22) {
    s.leg = "in";
    s.f = ease(ph / 0.22);
  } else if (ph < 0.3) s.inVault = true;
  else if (ph < 0.5) {
    s.leg = "out";
    s.f = ease((ph - 0.3) / 0.2);
    s.blue = true;
  } else if (ph < 0.56) s.sysLit = true;
  else if (ph < 0.76) {
    s.leg = "out";
    s.f = 1 - ease((ph - 0.56) / 0.2);
  } else if (ph < 0.8) s.inVault = true;
  else if (ph < 0.97) {
    s.leg = "in";
    s.f = 1 - ease((ph - 0.8) / 0.17);
  } else s.agentLit = true;
  return s;
}

type SceneDef = { w: number; h: number; draw: (g: CanvasRenderingContext2D, w: number, h: number, t: number) => void };

const SCENES: Record<SceneName, SceneDef> = {
  // Agents on the left, the vault in the middle, your systems on the right.
  hero: {
    w: 392,
    h: 224,
    draw(g, _w, _h, t) {
      const k = kit(g, 8, 194, 98);
      const Y = [-2.5, 3, 8.5];
      const tr = trip(t, 6.4);
      // left: agents and their rails
      k.pylon(-9.3, -2.5);
      k.pylon(-9.3, 8.5);
      k.rail(-9.65, -2.85, 0.7, 11.7);
      for (let i = 0; i < 3; i++) {
        k.terminal(-13.2, Y[i] - 1.1, tr.agentLit && tr.agent === i, t, i);
        k.rail(-11, Y[i] - 0.35, 1.5, 0.7);
      }
      k.pylon(-6.6, 3);
      k.pylon(-3.4, 3);
      k.rail(-9.3, 2.65, 9.5, 0.7);
      if (tr.leg === "in") {
        const a = along(
          [
            [-10.6, Y[tr.agent]],
            [-9.3, Y[tr.agent]],
            [-9.3, 3],
            [-0.4, 3],
          ],
          tr.f,
        );
        k.packet(a[0], a[1], false);
      }
      // the vault
      k.vault(t, t * 0.5 + (tr.inVault ? t * 6 : 0), tr.inVault);
      // right: the rail out and your systems
      k.pylon(8.6, 3);
      k.pylon(11.2, 3);
      k.rail(6, 2.65, 7.1, 0.7);
      k.pylon(13.35, -2.5);
      k.pylon(13.35, 8.5);
      k.rail(13, -2.85, 0.7, 11.7);
      for (let i = 0; i < 3; i++) {
        k.pylon(15.6, Y[i]);
        k.rail(13.7, Y[i] - 0.35, 3.6, 0.7);
      }
      if (tr.leg === "out") {
        const b = along(
          [
            [6.4, 3],
            [13.35, 3],
            [13.35, Y[tr.system]],
            [16.9, Y[tr.system]],
          ],
          tr.f,
        );
        k.packet(b[0], b[1], tr.blue);
      }
      const lit = (j: number) => tr.sysLit && tr.system === j;
      // a database: three discs
      k.shadow(17.2, Y[0] + 1.1, 2.2, 0.9);
      for (let i = 0; i < 3; i++) k.box(17.2, Y[0] - 1.1, i * 0.85, 2.2, 2.2, 0.65, lit(0) && i === 2 ? { top: ACCL } : {});
      // a SaaS: a block with windows
      k.shadow(17.2, Y[1] + 1.1, 2.2, 0.9);
      k.box(17.2, Y[1] - 1.1, 0, 2.2, 2.2, 3);
      k.onRight(19.4, Y[1] - 1.1, 0, () => {
        for (let r = 0; r < 3; r++)
          for (let c = 0; c < 3; c++) {
            g.fillStyle = lit(1) ? ACC : k.gray((r + c) % 2 ? 0.15 : 0.5);
            g.fillRect(0.3 + c * 0.6, 0.45 + r * 0.8, 0.4, 0.5);
          }
      });
      // a server: slots and a light
      k.shadow(17.2, Y[2] + 1.1, 2.2, 0.9);
      k.box(17.2, Y[2] - 1.1, 0, 2.2, 2.2, 2.4);
      k.onRight(19.4, Y[2] - 1.1, 0, () => {
        g.fillStyle = k.gray(0.12);
        for (let r = 0; r < 3; r++) g.fillRect(0.3, 0.45 + r * 0.6, 1.6, 0.32);
        g.fillStyle = lit(2) || Math.floor(t * 3) % 2 ? ACC : k.gray(0.6);
        g.fillRect(0.4, 0.5, 0.3, 0.2);
      });
    },
  },
  // The vault, close: a call goes in without a key and comes out with one.
  vault: {
    w: 248,
    h: 262,
    draw(g, _w, _h, t) {
      const k = kit(g, 13, 112, 152);
      const D = 4.2;
      const ph = (t % D) / D;
      const inside = ph >= 0.36 && ph < 0.56;
      k.pylon(-3.4, 3);
      k.rail(-5.6, 2.65, 5.8, 0.7);
      if (ph < 0.36) k.packet(-5.2 + ease(ph / 0.36) * 4.8, 3, false);
      k.vault(t, t * 0.5 + (inside ? t * 7 : 0), inside);
      k.pylon(8.4, 3);
      k.rail(6, 2.65, 4.6, 0.7);
      if (ph >= 0.56) k.packet(6.4 + ease((ph - 0.56) / 0.44) * 3.9, 3, true);
    },
  },
  // The gateway: one rail in, every tool out.
  gateway: {
    w: 288,
    h: 180,
    draw(g, _w, _h, t) {
      const k = kit(g, 9, 112, 58);
      const Y = [-6.2, -1.6, 3, 7.6, 12.2];
      const D = 3.2;
      const n = Math.floor(t / D);
      const ph = (t % D) / D;
      const j = (n * 2) % 5;
      k.terminal(-7, 1.9, ph > 0.96, t, 0);
      k.pylon(-2.4, 3);
      k.rail(-4.8, 2.65, 5, 0.7);
      // the switch: a block with a mast and a lamp
      k.shadow(0, 4.5, 3, 1);
      k.box(0, 1.5, 0, 3, 3, 3);
      k.box(1.3, 2.8, 3, 0.4, 0.4, 2.2, { top: k.gray(0.5), right: k.gray(0.45), left: k.gray(0.2), stroke: null });
      k.box(1.1, 2.6, 5.2, 0.8, 0.8, 0.7, Math.floor(t * 2) % 2 ? { top: ACC, right: ACC, left: ACC, stroke: null } : { top: k.gray(0.85), right: k.gray(0.6), left: k.gray(0.3) });
      k.pylon(5, 3);
      k.rail(3, 2.65, 4.35, 0.7);
      k.pylon(7, -6.2);
      k.pylon(7, 12.2);
      k.rail(6.65, -6.55, 0.7, 19.1);
      const seg: Pt[] = [
        [-4.4, 3],
        [0.2, 3],
      ];
      const out: Pt[] = [
        [3.2, 3],
        [7, 3],
        [7, Y[j]],
        [9, Y[j]],
      ];
      let pk: Pt | null = null;
      let blue = false;
      if (ph < 0.14) pk = along(seg, ease(ph / 0.14));
      else if (ph < 0.2) pk = null;
      else if (ph < 0.48) {
        pk = along(out, ease((ph - 0.2) / 0.28));
        blue = true;
      } else if (ph < 0.56) pk = null;
      else if (ph < 0.82) pk = along(out, 1 - ease((ph - 0.56) / 0.26));
      else if (ph < 0.96) pk = along(seg, 1 - ease((ph - 0.82) / 0.14));
      for (let i = 0; i < 5; i++) {
        k.rail(7.35, Y[i] - 0.35, 1.9, 0.7);
        const on: BoxOpts = ph >= 0.48 && ph < 0.56 && i === j ? { top: ACCL } : {};
        const x = 9.2;
        const y = Y[i] - 1.1;
        k.shadow(x, y + 2.2, 2.2, 0.9);
        if (i % 3 === 0) {
          for (let d = 0; d < 3; d++) k.box(x, y, d * 0.85, 2.2, 2.2, 0.65, d === 2 ? on : {});
        } else if (i % 3 === 1) {
          k.box(x, y, 0, 2.2, 2.2, 1.6, on);
          k.box(x + 0.5, y + 0.5, 1.6, 1.2, 1.2, 1.1, on);
        } else k.box(x, y, 0, 2.2, 2.2, 2.6, on);
      }
      if (pk) k.packet(pk[0], pk[1], blue);
    },
  },
  // A cloud machine at night: it keeps working while you sleep.
  cloud: {
    w: 264,
    h: 208,
    draw(g, W, H, t) {
      const k = kit(g, 10, 104, 120);
      // sky: dense at the top, fading out toward the ground
      const sky = g.createLinearGradient(0, 0, 0, H * 0.7);
      sky.addColorStop(0, k.gray(0.1));
      sky.addColorStop(0.6, k.gray(0.62));
      sky.addColorStop(1, k.gray(1));
      g.fillStyle = sky;
      g.fillRect(0, 0, W, H);
      g.fillStyle = "#fff";
      (
        [
          [22, 14],
          [61, 30],
          [96, 9],
          [133, 26],
          [171, 12],
          [228, 34],
          [247, 10],
          [40, 52],
          [150, 48],
        ] as Pt[]
      ).forEach((s, n) => {
        if (Math.floor(t * 1.5 + n * 1.7) % 5) g.fillRect(s[0], s[1], n % 3 ? 1 : 2, n % 3 ? 1 : 2);
      });
      // the moon, drifting a little
      const mx = 206 + Math.sin(t * 0.2) * 6;
      const my = 36 + Math.cos(t * 0.2) * 3;
      g.beginPath();
      g.arc(mx, my, 13, 0, 7);
      g.fill();
      g.fillStyle = k.gray(0.55);
      g.beginPath();
      g.arc(mx - 4, my - 3, 3, 0, 7);
      g.fill();
      g.beginPath();
      g.arc(mx + 4, my + 5, 2, 0, 7);
      g.fill();
      // the platform and the machine
      k.box(-1, -1, 0, 9, 8, 0.6);
      k.box(0.6, 0.8, 0.6, 3.2, 3.2, 7.4);
      k.onRight(3.8, 0.8, 0.6, () => {
        for (let i = 0; i < 6; i++) {
          g.fillStyle = k.gray(0.12);
          g.fillRect(0.4, 0.6 + i * 1.1, 2.4, 0.6);
          g.fillStyle = Math.floor(t * (2 + (i % 3)) + i) % 3 ? ACC : k.gray(0.7);
          g.fillRect(0.55, 0.75 + i * 1.1, 0.35, 0.3);
        }
      });
      // its terminal: lines scroll
      k.box(4.8, 3.6, 0.6, 2.4, 2.4, 2.6);
      k.onRight(7.2, 3.6, 0.6, () => {
        g.fillStyle = k.gray(0.1);
        g.fillRect(0.3, 0.5, 1.8, 1.7);
        const off = Math.floor(t * 2) % 4;
        for (let i = 0; i < 4; i++) {
          g.fillStyle = i === 3 - off ? ACCL : k.gray(0.6);
          g.fillRect(0.45, 0.7 + i * 0.36, 0.5 + ((i * 7 + off * 3) % 9) / 9, 0.14);
        }
      });
      // the rail to your tools
      k.pylon(10, 2.4);
      k.pylon(12.6, 2.4);
      k.rail(8, 2.05, 6.4, 0.7);
      const ph = (t % 2.8) / 2.8;
      k.packet(8.4 + ease(ph) * 5.6, 2.4, ph < 0.5);
    },
  },
};

/** The natural size of each scene, in its own pixels. */
export const SCENE_SIZE: Record<SceneName, { w: number; h: number }> = {
  hero: { w: SCENES.hero.w, h: SCENES.hero.h },
  vault: { w: SCENES.vault.w, h: SCENES.vault.h },
  gateway: { w: SCENES.gateway.w, h: SCENES.gateway.h },
  cloud: { w: SCENES.cloud.w, h: SCENES.cloud.h },
};

// The page's ink and accent, light and dark, as the tokens of globals.css have them.
type Palette = { ink: Rgb; accent: Rgb; paper: Rgb | null };
const LIGHT: Palette = { ink: [21, 22, 26], accent: [10, 47, 255], paper: null };
const DARK: Palette = { ink: [242, 242, 244], accent: [110, 134, 255], paper: null };
// The cloud scene has its own night sky and never inverts: on a dark surface it brings its paper.
const LIT: Palette = { ink: [21, 22, 26], accent: [10, 47, 255], paper: [244, 244, 241] };

// Ordered dither of the offscreen picture to ink / paper / accent, written to the visible canvas.
function dither(g: CanvasRenderingContext2D, w: number, h: number, ctx: CanvasRenderingContext2D, pal: Palette) {
  const src = g.getImageData(0, 0, w, h).data;
  const out = ctx.createImageData(w, h);
  const d = out.data;
  for (let j = 0; j < h; j++)
    for (let i = 0; i < w; i++) {
      const q = (j * w + i) * 4;
      const r = src[q];
      const gg = src[q + 1];
      const b = src[q + 2];
      const th = (BAYER[(j & 3) * 4 + (i & 3)] + 0.5) / 16;
      let col: Rgb | null;
      if (r - gg > 60 && b - gg > 60) col = th < 0.5 ? pal.accent : pal.paper;
      else if (r - gg > 60 && r - b > 60) col = pal.accent;
      else if (b - r > 100 && b - gg > 100) col = pal.ink;
      else col = r / 255 < th ? pal.ink : pal.paper;
      if (col) {
        d[q] = col[0];
        d[q + 1] = col[1];
        d[q + 2] = col[2];
        d[q + 3] = 255;
      }
    }
  ctx.putImageData(out, 0, 0);
}

/** Paints one frame of a scene, at time t in seconds, on the visible canvas. */
export function renderScene(name: SceneName, off: HTMLCanvasElement, cv: HTMLCanvasElement, t: number, dark: boolean) {
  const sc = SCENES[name];
  if (off.width !== sc.w || off.height !== sc.h) {
    off.width = sc.w;
    off.height = sc.h;
  }
  if (cv.width !== sc.w || cv.height !== sc.h) {
    cv.width = sc.w;
    cv.height = sc.h;
  }
  const g = off.getContext("2d", { willReadFrequently: true });
  const ctx = cv.getContext("2d");
  if (!g || !ctx) return;
  g.setTransform(1, 0, 0, 1, 0, 0);
  g.fillStyle = "#fff";
  g.fillRect(0, 0, sc.w, sc.h);
  sc.draw(g, sc.w, sc.h, t);
  dither(g, sc.w, sc.h, ctx, name === "cloud" ? (dark ? LIT : LIGHT) : dark ? DARK : LIGHT);
}
