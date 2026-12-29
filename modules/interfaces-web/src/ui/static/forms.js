// Forms that cannot be built, drawn on a 2D canvas: the shape says what kind of work it is, the shading says its
// state. Every form is real geometry seen by a real camera, and only one thing is broken on purpose, so the paradox
// holds at every angle instead of at one lucky view:
//   talk   a Penrose triangle. Three bars run +x, +y, +z and end nearer to the eye than they began. A bar is as long
//          as the view direction is along its axis, and then the end always covers the beginning on the screen.
//   flow   a staircase that only climbs and still comes round. Its sides are stretched by the same rule.
//   job    a cube of beams where a beam that lies behind passes in front. Each crossing is found and turned over.
//   assistant  a fork with three prongs at one end and two at the other.
//   human  a pawn, the only thing here that could stand on a table.
// The page gives every form its place; the stage carries it from the old place to the new one.

const TAU = Math.PI * 2;
const { sin, cos, abs, min, max, floor: down, round, hypot, exp } = Math;
const clamp = (v) => min(1, max(0, v));
const lerp = (a, b, t) => a + (b - a) * t;
const smooth = (t) => t * t * (3 - 2 * t);
const glide = (t) => (t < 0.5 ? 8 * t ** 4 : 1 - (2 - 2 * t) ** 4 / 2);
const drop = (t) => 1 + 2.2 * (t - 1) ** 3 + 1.2 * (t - 1) ** 2;
const turn = (v) => v - down(v); // the fraction of a round
const near = (a, b) => abs(turn(a - b + 0.5) - 0.5); // the way between two points of a round
const dot = (a, b) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2];

// --- Camera: orthographic, turned by yaw, tilted by pitch, then rolled on the screen.

function camera(yaw, pitch, roll = 0) {
  const [s, c, sp, cp, sr, cr] = [sin(yaw), cos(yaw), sin(pitch), cos(pitch), sin(roll), cos(roll)];
  const spin = (x, y) => [x * cr - y * sr, x * sr + y * cr];
  return {
    eye: [s * cp, sp, c * cp],
    at: ([x, y, z]) => spin(x * c - z * s, (x * s + z * c) * sp - y * cp),
    // How a face looks to the light, which stands still above the left shoulder of the viewer.
    tone([x, y, z]) {
      const [a, b] = spin(x * c - z * s, (x * s + z * c) * sp - y * cp);
      const lit = -0.46 * a - 0.74 * b + 0.49 * (x * s * cp + y * sp + z * c * cp);
      return clamp(0.2 + 0.86 * lit);
    },
  };
}

const AXIS = [[1, 0, 0], [0, 1, 0], [0, 0, 1]];
const minus = (v) => v.map((x) => -x);
// The corners of the side of a box that looks along axis i, on the given side.
function side(mid, half, i, sign) {
  const [j, k] = [(i + 1) % 3, (i + 2) % 3];
  return [[-1, -1], [1, -1], [1, 1], [-1, 1]].map(([a, b]) => {
    const p = [...mid];
    p[i] += sign * half[i]; p[j] += a * half[j]; p[k] += b * half[k];
    return p;
  });
}
// box adds the visible sides of a box; skip(axis, sign) leaves out those that touch a neighbour.
function box(out, cam, mid, half, extra, skip) {
  for (let i = 0; i < 3; i++) for (const sign of [1, -1]) {
    if (cam.eye[i] * sign <= 1e-6 || skip?.(i, sign)) continue;
    out.push({ p: side(mid, half, i, sign).map(cam.at), tone: cam.tone(sign > 0 ? AXIS[i] : minus(AXIS[i])), ...extra });
  }
}

// hull is the outline of a set of points on the screen.
function hull(points) {
  const p = [...points].sort((a, b) => a[0] - b[0] || a[1] - b[1]);
  const half = (list) => {
    const h = [];
    for (const c of list) {
      while (h.length > 1) {
        const [a, b] = [h[h.length - 2], h[h.length - 1]];
        if ((b[0] - a[0]) * (c[1] - a[1]) - (b[1] - a[1]) * (c[0] - a[0]) > 0) break;
        h.pop();
      }
      h.push(c);
    }
    h.pop();
    return h;
  };
  return [...half(p), ...half(p.reverse())];
}
// apart tells whether two convex outlines are separate.
function apart(a, b) {
  for (const poly of [a, b]) for (let i = 0; i < poly.length; i++) {
    const [p, q] = [poly[i], poly[(i + 1) % poly.length]];
    const [nx, ny] = [q[1] - p[1], p[0] - q[0]];
    const span = (list) => list.reduce(([lo, hi], [x, y]) => { const d = x * nx + y * ny; return [min(lo, d), max(hi, d)]; }, [Infinity, -Infinity]);
    const [[a0, a1], [b0, b1]] = [span(a), span(b)];
    if (a1 <= b0 + 1e-9 || b1 <= a0 + 1e-9) return true;
  }
  return false;
}

// --- Shapes. Each gives, in drawing order, faces {p, tone, u, cell} inside a circle of radius 1:
// u is the way along the form (0..1, a round for the endless ones), cell is the piece that flies off when it breaks.
// over: faces drawn again inside an outline, on top of what should have hidden them.

// tri: bars along +x, +y, +z. Every step comes nearer, so the drawing order is simply the order of the walk.
function tri(pose, cut) {
  const cam = camera(Math.PI / 4 + pose.tiltX, 0.6155 + pose.tiltY, pose.roll - Math.PI / 6);
  const w = cut.fat ? 0.31 : 0.25;
  const sum = cam.eye[0] + cam.eye[1] + cam.eye[2];
  const long = cam.eye.map((v) => 3 * v / sum); // this is the whole trick
  const cells = [];
  let at = [0, 0, 0];
  const corners = [];
  for (let i = 0; i < 3; i++) {
    corners.push(at);
    const half = [w / 2, w / 2, w / 2];
    cells.push({ mid: at, half, skip: i, u: i / 3 });
    const n = cut.parts, step = (long[i] - w) / n;
    for (let k = 0; k < n; k++) {
      const mid = [...at];
      mid[i] += w / 2 + step * (k + 0.5);
      const h = [...half];
      h[i] = step / 2;
      cells.push({ mid, half: h, skip: i, u: (i + (w / 2 + step * (k + 0.5)) / long[i]) / 3 });
    }
    at = [...at];
    at[i] += long[i];
  }
  // Begin in the middle of a bar: there the seam has nothing to hide.
  const from = 1 + down(cut.parts / 2), chain = [...cells.slice(from), ...cells.slice(0, from)];
  const c = corners.map(cam.at).reduce((s, p) => [s[0] + p[0] / 3, s[1] + p[1] / 3], [0, 0]);
  const faces = [];
  const bead = pose.bead > 0.01 ? turn(pose.go) : -1;
  let put = -1;
  if (bead >= 0) put = chain.reduce((best, x, i) => (near(x.u, bead) < near(chain[best].u, bead) ? i : best), 0);
  chain.forEach((x, i) => {
    box(faces, cam, x.mid, x.half, { u: x.u, cell: i }, (axis) => !cut.apart && axis === x.skip);
    if (put >= 0 && i === min(put + 1, chain.length - 1)) {
      const leg = min(2, down(bead * 3)), mid = [...corners[leg]], r = w * 0.54 * pose.bead;
      mid[leg] += (bead * 3 - leg) * long[leg];
      box(faces, cam, mid, [r, r, r], { u: bead, cell: i, hot: 1 });
    }
  });
  return { faces, mid: c, scale: 1.52, seam: [cam.at([0, 0, 0]), cam.at(at)] }; // the seam: two far points, one place on the screen
}

// cube: twelve beams and eight corners. Drawn right first, then every beam that lies behind another one is drawn
// again across it. What is turned over depends only on which of two beams is farther, and that never changes while
// their outlines cross, so nothing jumps when the cube turns.
// The long edges of a beam on the screen, a little outside of it.
function rim(beam, cam, w) {
  const a = cam.at(beam.ends[0]), b = cam.at(beam.ends[1]), l = hypot(b[0] - a[0], b[1] - a[1]) || 1, n = [(a[1] - b[1]) / l, (b[0] - a[0]) / l];
  const wide = max(...beam.line.map((p) => (p[0] - a[0]) * n[0] + (p[1] - a[1]) * n[1])) + w * 0.07;
  return [1, -1].map((s) => [a, b].map((p) => [p[0] + s * n[0] * wide, p[1] + s * n[1] * wide]));
}
const WALK = [[0, 0, 0], [1, 0, 0], [1, 0, 1], [1, 1, 1], [1, 1, 0], [0, 1, 0], [0, 1, 1], [0, 0, 1]]; // through all corners and home
const place = (v) => WALK.findIndex((w) => w.every((x, i) => x === v[i])) / 8;
function cube(pose, cut) {
  // It lingers where the crossings lie wide apart in front and hurries past the views where they line up.
  const cam = camera(pose.yaw - 0.2 * sin(4 * pose.yaw) + 0.45 + pose.tiltX, 0.33 + pose.tiltY);
  const w = cut.fat ? 0.22 : 0.17, R = 0.5, in2 = R - w / 2;
  const order = [0, 1, 2].map((i) => (cam.eye[i] > 0 ? [0, 1, 2] : [2, 1, 0]));
  const faces = [], beams = [], bead = pose.bead > 0.01 ? turn(pose.go) : -1;
  let cell = 0;
  const pos = (i) => [-R, 0, R][i];
  const beadAt = () => { const k = down(bead * 8) % 8, f = bead * 8 - k, [a, b] = [WALK[k], WALK[(k + 1) % 8]]; return a.map((v, i) => lerp(v, b[i], f) * 2 * R - R); };
  const ball = [];
  if (bead >= 0) { const r = w * 0.6 * pose.bead; box(ball, cam, beadAt(), [r, r, r], { u: bead, cell: -1, hot: 1 }); }
  const spot = bead >= 0 ? beadAt() : null;
  let ballAt = -1;
  for (const ix of order[0]) for (const iy of order[1]) for (const iz of order[2]) {
    const g = [ix, iy, iz], run = g.indexOf(1), runs = g.filter((v) => v === 1).length;
    if (runs > 1) continue;
    const mid = g.map(pos), first = faces.length;
    if (runs === 0) {
      const u = place(g.map((v) => v / 2));
      box(faces, cam, mid, [w / 2, w / 2, w / 2], { u, cell: cell++ }, (i, s) => !cut.apart && s === (g[i] === 0 ? 1 : -1));
    } else {
      const ends = [0, 2].map((v) => place(g.map((x, i) => (i === run ? v : x) / 2)));
      let way = turn(ends[1] - ends[0] + 0.5) - 0.5; // the short way round
      const n = cut.parts, step = 2 * in2 / n, own = [];
      if (way === -0.5) way = 0.5;
      const back = cam.eye[run] < 0;
      for (let q = 0; q < n; q++) {
        const k = back ? n - 1 - q : q, m = [...mid], h = [w / 2, w / 2, w / 2];
        m[run] = -in2 + step * (k + 0.5); h[run] = step / 2;
        box(own, cam, m, h, { u: turn(ends[0] + way * (k + 0.5) / n), cell: cell++ }, (i) => !cut.apart && i === run);
      }
      const half = [w / 2, w / 2, w / 2];
      half[run] = in2;
      const pts = [-1, 1].flatMap((s) => side(mid, half, run, s)).map(cam.at);
      beams.push({ g, run, faces: own, line: hull(pts), ends: [-in2, in2].map((v) => mid.map((x, i) => (i === run ? v : x))), deep: dot(mid, cam.eye), ball: spot && g.every((v, i) => (i === run ? abs(spot[i]) < in2 : abs(spot[i] - pos(v)) < 0.01)) });
      faces.push(...own);
    }
    if (spot && faces.length > first && [0, 1, 2].every((i) => abs(spot[i] - mid[i]) < (i === run ? R : w * 0.9) + 1e-6)) ballAt = faces.length;
  }
  if (ballAt >= 0) faces.splice(ballAt, 0, ...ball);
  const over = [];
  for (let i = 0; i < beams.length; i++) for (let j = i + 1; j < beams.length; j++) {
    const [a, b] = [beams[i], beams[j]];
    // Beams that share a corner are joined there; turning them over would only tear the corner.
    if ([0, 1, 2].every((k) => a.g[k] === b.g[k] || a.g[k] === 1 || b.g[k] === 1)) continue;
    if (a.run === b.run || apart(a.line, b.line)) continue; // side by side there is no crossing to turn over
    const [front, behind] = a.deep > b.deep ? [a, b] : [b, a];
    over.push({ clip: front.ball ? [front.line, hull(ball.flatMap((f) => f.p))] : [front.line], edges: rim(behind, cam, w), deep: behind.deep, front: front.deep, faces: (behind.ball ? [...behind.faces, ...ball] : behind.faces).map((f) => ({ ...f, tone: min(1, f.tone + 0.14) })) });
  }
  over.sort((a, b) => b.deep - a.deep); // the farthest ends on top
  return { faces, over, mid: [0, 0], scale: 1.16 };
}

// stairs: n steps on top of one building, each higher than the last. The whole rise is taken back by making the walk
// end nearer to the eye: opposite sides differ by exactly as much as the view direction leans.
const RISE = 2.5, WIDE = 0.86, DEEP = 1.0, SIDE = 2.7, SCALE_FLOW = 2.35, FACE = 0.7, TILT = 0.74;
const DIR = [[1, 0], [0, 1], [-1, 0], [0, -1]];
const stepsOf = (steps) => {
  const total = max(1, round(steps?.total ?? 4)), shown = min(total, 24), each = max(1, Math.ceil(12 / shown));
  const done = steps?.done ?? 0;
  return { total: shown, each, n: shown * each, done: total === shown ? min(total, done) : down(done / total * shown) };
};
const sides = ([ex, ey, ez]) => [1, 1, -1, -1].map((sign, s) => SIDE + sign * RISE * (s % 2 ? ez : ex) / ey / 2);
// share gives every side its steps so that they come out equally deep; it is settled for the best view and stays.
function share(n) {
  const len = sides(camera(FACE, TILT).eye), count = [1, 1, 1, 1];
  for (let left = n - 8; left > 0; left--) {
    const deep = len.map((l, s) => (l - WIDE) / (count[s] + 0.5));
    count[deep.indexOf(max(...deep))]++;
  }
  return count;
}
function stairs(pose, cut, steps, open = 0, rows = null) {
  const { n, each, total, done } = stepsOf(steps), pitch = TILT + pose.tiltY, h = WIDE / 2;
  // A shut staircase may stand at any angle; an open one is turned to the reader.
  const yaw = lerp(pose.yaw, round(pose.yaw / TAU) * TAU, smooth(clamp(open * 1.4))) + FACE + pose.tiltX;
  const cam = camera(yaw, pitch), lift = RISE / n, [ex, , ez] = cam.eye, len = sides(cam.eye), count = share(n);
  const corner = [[0, 0]], first = [0], ideal = [[-0.5, -0.5], [0.5, -0.5], [0.5, 0.5], [-0.5, 0.5]];
  for (let s = 0; s < 4; s++) {
    corner.push([corner[s][0] + DIR[s][0] * len[s], corner[s][1] + DIR[s][1] * len[s]]);
    first.push(first[s] + count[s] + 1);
  }
  // The foot of a wall is one straight line from corner to corner: only the top has steps.
  const foot = (s, d, inner) => lerp(first[s], first[s + 1], inner ? (d - h) / (len[s] - 2 * h) : (d + h) / (len[s] + 2 * h)) * lift - DEEP;
  const middle = [0, 1, 2, 3].map((s) => cam.at([corner[s][0], first[s] * lift - DEEP / 2, corner[s][1]])).reduce((a, p) => [a[0] + p[0] / 4, a[1] + p[1] / 4], [0, 0]);
  const gap = (rows && rows.length > 1 ? abs(rows[1] - rows[0]) : 1.8 / total) * SCALE_FLOW, slab = min(1, gap / 1.35), wide = 3 * slab / each;

  const pieces = [];
  let i = 0;
  // from and to: the reach along side s. The corners come in the order out-back, out-front, in-front, in-back.
  const lay = (s, from, to, part, bend) => {
    const step = down(i / each), sub = i % each, o = glide(clamp(open * 1.35 - 0.35 * (1 - step / total)));
    const row = (rows?.[step] ?? 0.9 - 1.8 * (step + 0.5) / total) * SCALE_FLOW, deep = gap * 0.3;
    // An open step stands level with its row: the camera is undone for the middle of the slab.
    const level = deep / 2 - (row + middle[1]) / cos(pitch), y = lerp(i * lift, level, o);
    const [dx, dz] = DIR[s], [ix, iz] = DIR[(s + 1) % 4], p = (s + 3) % 4;
    const at = (d, side, low) => [corner[s][0] + dx * d + ix * h * side, corner[s][1] + dz * d + iz * h * side, low];
    const back = bend ? foot(p, len[p] - h, false) - (s ? 0 : RISE) : foot(s, from, true);
    const shut = [at(from, -1, foot(s, from, false)), at(to, -1, foot(s, to, false)), at(to, 1, foot(s, max(to, h), true)), at(from, 1, back)];
    // Every corner goes to the corner of the slab on its own side, so a step never turns inside out on the way.
    const flat = [[-1, -1], [1, -1], [1, 1], [-1, 1]].map(([a, b]) => [(sub + (dx * a + ix * b > 0 ? 1 : 0)) * wide - 1.5 * slab, (dz * a + iz * b) * 0.7 * slab]);
    const quad = shut.map((v, q) => [flat[q][0] + middle[0] * cos(yaw), flat[q][1] - middle[0] * sin(yaw), level - deep].map((w, k) => lerp(v[k], w, o)));
    const key = lerp((ideal[s][0] + dx * part) * ex + (ideal[s][1] + dz * part) * ez, 3 * (step + 0.5 * sub / each * Math.sign(ex)) / total, o);
    pieces.push({ i, step, y, quad, key, o, small: lerp(lift, 0, o), prev: bend ? 2 : 3, top: [corner[s][0] + dx * (from + to) / 2, corner[s][1] + dz * (from + to) / 2] });
    i++;
  };
  for (let s = 0; s < 4; s++) {
    const deep = (len[s] - WIDE) / count[s];
    lay(s, -h, h, 0, true);
    for (let q = 0; q < count[s]; q++) lay(s, h + deep * q, h + deep * (q + 1), 0.12 + 0.76 * (q + 0.5) / count[s], false);
  }
  const stand = pieces.map((c) => cam.at([c.top[0], c.i * lift, c.top[1]]));
  pieces.sort((a, b) => a.key - b.key);

  // Someone climbs, always up, and comes back to where they started.
  const walk = pose.bead * (1 - clamp(open * 3)), spot = walk > 0.01 ? turn(pose.go) * n : -1, on = down(spot) % n, then = (on + 1) % n;
  let after = -1;
  if (spot >= 0) pieces.forEach((c, q) => { if (c.i === on || c.i === then) after = q; });
  // The flag and the tick stand on the step they speak of.
  const now = pieces.filter((c) => c.step === min(done, total - 1)), sum = now.flatMap((c) => c.quad.map(([x, z]) => cam.at([x, c.y, z])));
  const tag = [0, 1].map((k) => sum.reduce((v, p) => v + p[k] / sum.length, 0)), right = max(...sum.map((p) => p[0]));
  const faces = [];
  pieces.forEach((c, q) => {
    const extra = { u: (c.i + 0.5) / n, cell: c.i, step: c.step < done ? 'done' : c.step === done ? 'now' : 'next' };
    const mx = c.quad.reduce((v, p) => v + p[0] / 4, 0), mz = c.quad.reduce((v, p) => v + p[1] / 4, 0);
    for (let e = 0; e < 4; e++) {
      const [p, w] = [c.quad[e], c.quad[(e + 1) % 4]], l = hypot(w[0] - p[0], w[1] - p[1]);
      if (l < 1e-6) continue;
      let nx = (w[1] - p[1]) / l, nz = (p[0] - w[0]) / l;
      if ((p[0] - mx) * nx + (p[1] - mz) * nz < 0) [nx, nz] = [-nx, -nz];
      if (nx * ex + nz * ez <= 1e-6) continue;
      // Where a step touches the one below, only the riser is seen; the one above hides its side whole.
      let [lp, lw] = [p[2], w[2]];
      if (!cut.apart && (e === c.prev || e === 1)) {
        const seen = c.y - (e === 1 ? 0 : c.small);
        if (e === 1 && c.o < 1e-3) continue;
        lp = lerp(seen, lp, c.o); lw = lerp(seen, lw, c.o);
      }
      // Walls stay darker than any tread, whatever way they face: that is what makes the steps legible.
      faces.push({ p: [[p[0], c.y, p[1]], [w[0], c.y, w[1]], [w[0], lw, w[1]], [p[0], lp, p[1]]].map(cam.at), tone: 0.04 + cam.tone([nx, 0, nz]) * 0.62, ...extra });
    }
    faces.push({ p: c.quad.map(([x, z]) => cam.at([x, c.y, z])), tone: 1, ...extra });
    if (q === after) {
      const f = spot - down(spot), go = smooth(clamp(f * 1.5 - 0.25)), [a, b] = [stand[on], stand[then]], x = lerp(a[0], b[0], go);
      faces.push({ ball: [x, lerp(a[1], b[1], go) - 0.2 - 1.3 * go * (1 - go)], r: 0.21 * walk, foot: [x, go < 0.5 ? a[1] : b[1]], u: extra.u, cell: c.i });
    }
  });
  return { faces, mid: middle, scale: 1 / SCALE_FLOW, tag, right, tall: lerp(1.05, min(1.05, gap * 0.8), smooth(open)), seam: [cam.at([0, 0, 0]), cam.at([corner[4][0], RISE, corner[4][1]])] };
}

// fork: six lines. At the tips they close three round prongs, at the root two square arms, and in the middle what was
// solid turns into air. There the colour goes over into the ground, which is why shade is mixed with it.
function fork(pose, cut) {
  const r = cut.fat ? 0.17 : 0.145, g = 0.44, long = 1.72, sway = 0.5 + 0.32 * sin(pose.tiltX * 3.2 + 0.4), round2 = 0.36 + pose.tiltY * 0.6;
  const cs = cos(pose.roll - 0.62), sn = sin(pose.roll - 0.62);
  const at = (a, b) => { const [x, y] = [b, a * long - long / 2 - 0.08]; return [x * cs - y * sn, x * sn + y * cs]; };
  const b = [-g - r, -g + r, -r, r, g - r, g + r], lean = 0.2 * sway, root = 0.86;
  const outer = (v) => root + lean * (v - b[0]) * 0.55, inner = (v) => outer(v) - 0.2;
  const faces = [], n = cut.apart ? 5 : cut.fat ? 12 : 30;
  const light = (dx, dy, dz) => clamp(0.2 + 0.86 * (-0.46 * (dx * cs - dy * sn) - 0.74 * (dx * sn + dy * cs) + 0.49 * dz));
  const top = light(-0.2, -0.45, 0.85), face = light(0.8, 0.35, 0.45);
  let group = 0;
  const strip = (v0, v1, end, tone, solid) => {
    for (let k = 0; k < n; k++) {
      const [a0, a1] = [k / n, (k + 1) / n];
      const cap = (a, v) => min(a, end(v));
      if (a0 >= max(end(v0), end(v1))) break;
      const mid = (a0 + a1) / 2;
      if (cut.apart && solid(mid) < 0.5) continue;
      faces.push({ p: [at(cap(a0, v0), v0), at(cap(a0, v1), v1), at(cap(a1, v1), v1), at(cap(a1, v0), v0)], tone, u: mid, cell: k * 8 + group, solid: cut.apart ? 1 : solid(mid), bare: !cut.apart });
    }
  };
  const here = (a) => smooth(clamp((a - 0.3) / 0.32)), gone = (a) => 1 - smooth(clamp((a - 0.34) / 0.34)), whole = () => 1;
  const pipe = (v0, v1, solid, end, to) => { // a round prong that turns into something flat, or into air
    const m = cut.apart ? 3 : 7;
    for (let q = 0; q < m; q++) {
      const ang = Math.PI * ((q + 0.5) / m), tone = light(-cos(ang), 0, sin(ang));
      const [p, s] = [q / m, (q + 1) / m].map((v) => lerp(v0, v1, (1 - cos(Math.PI * v)) / 2));
      const first = faces.length;
      strip(p, s, end, tone, solid);
      if (to !== null) for (let i = first; i < faces.length; i++) faces[i].tone = lerp(tone, to, here(faces[i].u));
    }
  };
  strip(b[1], b[2], inner, face, here);
  group++; strip(b[3], b[4], outer, top, here);
  group++; pipe(b[2], b[3], gone, whole, null);
  group++; pipe(b[0], b[1], whole, outer, top);
  group++; pipe(b[4], b[5], whole, (v) => outer(b[4]) + (v - b[4]) * 0.12, face);
  faces.push({ p: [at(inner(b[1]), b[1]), at(inner(b[3]), b[3]), at(outer(b[3]), b[3]), at(outer(b[1]), b[1])], tone: top, u: 0.9, cell: n * 8 + 7, solid: 1, bare: !cut.apart });
  const lines = [
    [at(0, b[0]), at(outer(b[0]), b[0]), at(outer(b[4]), b[4]), at(outer(b[4]) + 0.12 * 2 * r, b[5]), at(0, b[5])],
    [at(0, b[1]), at(inner(b[1]), b[1]), at(inner(b[3]), b[3]), at(0, b[3])],
    [at(0, b[2]), at(inner(b[2]), b[2])],
    [at(0, b[4]), at(outer(b[4]), b[4])],
  ];
  const caps = [-g, 0, g].map((v, i) => Array.from({ length: 24 }, (_, k) => at(sin(TAU * k / 24) * r * round2 / long * 1.6, v + cos(TAU * k / 24) * r)));
  const tip = light(-0.1, -0.75, 0.6);
  caps.forEach((p, i) => faces.push({ p, tone: tip, u: 0, cell: [3, 2, 4][i], solid: 1 }));
  return { faces, lines, mid: [0, 0], scale: 0.98 };
}

// pawn: a turned solid, nothing wrong with it.
const PROFILE = [[0, 0], [0.62, 0], [0.62, 0.15], [0.32, 0.4], [0.2, 0.98], [0.37, 1.07], [0.2, 1.14], [0.36, 1.36], [0.3, 1.62], [0, 1.76]];
function pawn(pose, cut) {
  const cam = camera(pose.yaw + 0.3 + pose.tiltX, 0.42 + pose.tiltY), n = cut.fat ? 8 : 12, faces = [];
  for (let k = 0; k + 1 < PROFILE.length; k++) for (let i = 0; i < n; i++) {
    const [[r0, y0], [r1, y1]] = [PROFILE[k], PROFILE[k + 1]], [a, b] = [TAU * i / n, TAU * (i + 1) / n], m = (a + b) / 2;
    const l = hypot(y1 - y0, r1 - r0), normal = [cos(m) * (y1 - y0) / l, (r0 - r1) / l, sin(m) * (y1 - y0) / l];
    if (dot(normal, cam.eye) <= 0) continue;
    const p = [[r0, y0, a], [r0, y0, b], [r1, y1, b], [r1, y1, a]].filter(([r], q) => r > 0 || q === 0 || q === 2).map(([r, y, t]) => [r * cos(t), y, r * sin(t)]);
    faces.push({ p: p.map(cam.at), tone: cam.tone(normal), u: (y0 + y1) / 3.6, cell: k * 3 + down(i * 3 / n), deep: dot([cos(m) * (r0 + r1) / 2, (y0 + y1) / 2, sin(m) * (r0 + r1) / 2], cam.eye) });
  }
  faces.sort((a, b) => a.deep - b.deep);
  return { faces, mid: [0, -0.82], scale: 1.02 };
}

// form builds the geometry of a shape; kept apart from the drawing so that it can be tested without a canvas.
export function form(shape, pose = {}, { parts = 4, fat = false, apart = false, steps = null, open = 0, rows = null } = {}) {
  const p = { yaw: 0, roll: 0, tiltX: 0, tiltY: 0, go: 0, bead: 0, ...pose }, cut = { parts, fat, apart };
  if (shape === 'talk') return tri(p, cut);
  if (shape === 'flow') return stairs(p, cut, steps, open, rows);
  if (shape === 'assistant') return fork(p, cut);
  if (shape === 'human') return pawn(p, cut);
  return cube(p, cut);
}

// --- Looks: a state is a way of shading. fill 0 leaves only the lines, but the form still hides what is behind it:
// without that a wire Penrose triangle would be just three crossed bars.

// name: [variable of the theme, colour without one]
const TOKENS = {
  ground: ['--scene', '#26282a'], clay: ['--clay-hi', '#f3e8d7'], clayLo: ['--form-clay-lo', '#63594d'], red: ['--need', '#ff4b53'], redLo: ['--form-need-lo', '#7d1520'],
  green: ['--done', '#a3cf6b'], greenLo: ['--form-done-lo', '#35501f'], ice: ['--wire', '#86b9e8'], iceLo: ['--form-wire-lo', '#2c4a66'],
  grey: ['--ctl', '#83888e'], greyLo: ['--form-stopped-lo', '#3f4145'], ash: ['--form-failed', '#56585d'], ashLo: ['--form-failed-lo', '#17181a'], light: ['--head', '#f4f2ef'],
};
const rgb = (text) => {
  const t = text.trim();
  if (/^#[0-9a-f]{6}$/i.test(t)) return [1, 3, 5].map((i) => parseInt(t.slice(i, i + 2), 16));
  if (/^#[0-9a-f]{3}$/i.test(t)) return [1, 2, 3].map((i) => parseInt(t[i] + t[i], 16));
  const m = t.match(/^rgba?\(([^)]+)\)$/);
  return m ? m[1].split(/[\s,/]+/).slice(0, 3).map(Number) : null;
};
const mix = (a, b, t) => [lerp(a[0], b[0], t), lerp(a[1], b[1], t), lerp(a[2], b[2], t)];
const ink = (c) => `rgb(${round(c[0])},${round(c[1])},${round(c[2])})`;
function looks(el) {
  const css = typeof getComputedStyle === 'function' ? getComputedStyle(el) : null, c = {};
  for (const [name, [token, plain]] of Object.entries(TOKENS)) c[name] = rgb(css?.getPropertyValue(token) || plain) ?? rgb(plain);
  const solid = (hi, lo, more) => ({ hi, lo, fill: 1, edge: mix(lo, [0, 0, 0], 0.45), line: 0.75, burst: 0, ...more });
  const wire = { hi: c.ice, lo: c.ice, fill: 0, edge: c.ice, line: 1, burst: 0 };
  const L = {
    queued: wire, working: solid(c.clay, c.clayLo), needs: solid(c.red, c.redLo), done: solid(c.green, c.greenLo),
    limit: solid(c.clay, c.clayLo), stopped: solid(c.grey, c.greyLo),
    failed: solid(c.ash, c.ashLo, { edge: mix(c.light, c.ash, 0.25), line: 1, burst: 1 }),
    next: { ...wire, lo: c.iceLo, fill: 0.3, line: 0.8 }, // a step still to come: a pale body, so that the building stays whole
    none: { ...wire, line: 0, veil: 0 },
  };
  return { ...L, c };
}

// --- One picture of one form.

const MARKS = {
  done: (g, r) => { g.moveTo(-r, 0.05 * r); g.lineTo(-0.3 * r, 0.7 * r); g.lineTo(r, -0.8 * r); },
  failed: (g, r) => { g.moveTo(-0.7 * r, -0.7 * r); g.lineTo(0.7 * r, 0.7 * r); g.moveTo(0.7 * r, -0.7 * r); g.lineTo(-0.7 * r, 0.7 * r); },
  stopped: (g, r) => { g.moveTo(-0.4 * r, -0.8 * r); g.lineTo(-0.4 * r, 0.8 * r); g.moveTo(0.4 * r, -0.8 * r); g.lineTo(0.4 * r, 0.8 * r); },
  limit: (g, r) => { g.moveTo(-0.65 * r, -0.85 * r); g.lineTo(0.65 * r, -0.85 * r); g.lineTo(-0.65 * r, 0.85 * r); g.lineTo(0.65 * r, 0.85 * r); g.closePath(); },
};
const noise = (n) => turn(sin(n * 127.1 + 11.7) * 43758.5);

// paint draws a form. v: x, y, k (radius in pixels), alpha, was/now/wave (states and how far the change has come),
// glow (0..1), go (where the light is), sign (0..1), time.
function paint(g, geo, v, L) {
  const k = v.k * geo.scale, [mx, my] = geo.mid, spot = ([x, y]) => [v.x + (x - mx) * k, v.y + (y - my) * k];
  const thin = max(0.6, min(1.5, v.k / 90)) * (v.bold ?? 1), path = (p) => { g.beginPath(); p.forEach((q, i) => (i ? g.lineTo(q[0], q[1]) : g.moveTo(q[0], q[1]))); g.closePath(); };
  const lookOf = (f, state) => {
    if (f.step === undefined || state === 'none') return L[state];
    if (f.step === 'done' && state !== 'queued') return L.done;
    if (f.step === 'next' && state !== 'done') return state === 'queued' ? L.queued : L.next;
    return L[state];
  };
  // A piece flies off whole, so its sides share one centre.
  const pieces = new Map();
  if (L[v.was].burst || L[v.now].burst) for (const f of geo.faces) if (f.p) {
    const c = pieces.get(f.cell) ?? [0, 0, 0];
    for (const q of f.p) { const [x, y] = spot(q); c[0] += x; c[1] += y; c[2]++; }
    pieces.set(f.cell, c);
  }
  const face = (f) => {
    const w = v.wave >= 1 ? 1 : smooth(clamp(v.wave * 1.6 - f.u * 0.6)), A = lookOf(f, v.was), B = lookOf(f, v.now);
    if (f.ball) return ball(f);
    let p = f.p.map(spot);
    const burst = lerp(A.burst, B.burst, w), pop = w > 0 && w < 1 ? sin(w * Math.PI) * 0.05 : 0;
    if (burst > 0.001 || pop) {
      const h = pieces.get(f.cell), c = h ? [h[0] / h[2], h[1] / h[2]] : p.reduce((s, q) => [s[0] + q[0] / p.length, s[1] + q[1] / p.length], [0, 0]), a = (noise(f.cell) - 0.5) * 0.9 * burst, size = 1 - 0.1 * burst;
      const far = (0.14 + 0.3 * noise(f.cell + 40)) * burst + pop, o = [(c[0] - v.x) * far + (noise(f.cell + 9) - 0.5) * k * 0.1 * burst, (c[1] - v.y) * far + (noise(f.cell + 21) - 0.5) * k * 0.1 * burst];
      const [s, q] = [sin(a), cos(a)];
      p = p.map(([x, y]) => [c[0] + ((x - c[0]) * q - (y - c[1]) * s) * size + o[0], c[1] + ((x - c[0]) * s + (y - c[1]) * q) * size + o[1]]);
    }
    let cold = 0;
    if ((v.now === 'limit' || v.was === 'limit') && f.step !== 'done' && f.step !== 'next') { // frozen from the top down
      const y = (p[0][1] + p[2 % p.length][1]) / 2;
      cold = smooth(clamp((v.y - y) / v.k * 2.2 + 0.55)) * (v.now === 'limit' ? w : 1 - w);
    }
    const tint = (l) => mix(mix(l.lo, l.hi, f.tone), L.c.ground, 1 - l.fill * 0.97);
    let color = mix(tint(A), tint(B), w);
    if (cold) color = mix(color, mix(L.c.iceLo, L.c.ice, f.tone), cold * 0.85);
    const heat = f.hot ? 0.75 * v.glow : v.glow * exp(-((near(f.u, v.go) / 0.085) ** 2)) * 0.62;
    if (heat > 0.01) color = mix(color, [255, 250, 238], heat);
    const solid = f.solid ?? 1;
    if (solid < 1) color = mix(L.c.ground, color, solid);
    g.globalAlpha = v.alpha * lerp(A.veil ?? 1, B.veil ?? 1, w);
    g.fillStyle = ink(color);
    path(p);
    g.fill();
    if ((f.bare || f.quiet) && burst < 0.5 && (f.bare || lerp(A.fill, B.fill, w) > 0.5)) { g.strokeStyle = g.fillStyle; g.lineWidth = 0.7; g.stroke(); return; }
    g.globalAlpha = v.alpha * lerp(A.line, B.line, w);
    g.strokeStyle = ink(cold > 0.4 ? mix(mix(A.edge, B.edge, w), L.c.ice, 0.35) : mix(A.edge, B.edge, w));
    g.lineWidth = thin * (lerp(A.fill, B.fill, w) < 0.5 ? 1.15 : 1);
    g.stroke();
  };
  const ball = (f) => {
    const [x, y] = spot(f.ball), [fx, fy] = spot(f.foot), r = f.r * k;
    g.globalAlpha = v.alpha * 0.3; g.fillStyle = '#000';
    g.beginPath(); g.ellipse(fx, fy, r * 0.9, r * 0.45, 0, 0, TAU); g.fill();
    g.globalAlpha = v.alpha;
    g.fillStyle = ink(L.c.clayLo); g.beginPath(); g.arc(x, y, r, 0, TAU); g.fill();
    g.fillStyle = ink([255, 250, 238]); g.beginPath(); g.arc(x - r * 0.12, y - r * 0.14, r * 0.82, 0, TAU); g.fill();
  };
  g.lineJoin = 'round'; g.lineCap = 'round';
  for (const f of geo.faces) face(f);
  const broken = v.now === 'failed' ? smooth(clamp(v.wave * 3)) : v.was === 'failed' ? 1 - smooth(clamp(v.wave * 3 - 2)) : 0;
  if (geo.over && broken < 0.99) for (const o of geo.over) {
    g.save();
    g.beginPath();
    for (const p of o.clip) { p.map(spot).forEach((q, i) => (i ? g.lineTo(q[0], q[1]) : g.moveTo(q[0], q[1]))); g.closePath(); }
    g.clip();
    // The beam below is cut a little on both sides, as in a drawing of a knot: over and under read at once.
    g.globalAlpha = v.alpha * (1 - broken); g.strokeStyle = ink(L.c.ground); g.lineCap = 'butt'; g.lineWidth = max(1.4, k * 0.03);
    g.beginPath(); for (const e of o.edges) { const [a, b] = e.map(spot); g.moveTo(a[0], a[1]); g.lineTo(b[0], b[1]); } g.stroke();
    const was = v.alpha;
    v.alpha *= 1 - broken;
    for (const f of o.faces) face(f);
    v.alpha = was;
    g.restore();
  }
  if (geo.lines && broken < 0.99) {
    const w = smooth(v.wave), [A, B] = [L[v.was], L[v.now]];
    g.globalAlpha = v.alpha * (1 - broken) * lerp(A.line, B.line, w); g.strokeStyle = ink(mix(A.fill ? A.lo : A.edge, B.fill ? mix(B.lo, B.hi, 0.12) : B.edge, w)); g.lineWidth = thin * 1.5;
    for (const l of geo.lines) { g.beginPath(); l.map(spot).forEach((q, i) => (i ? g.lineTo(q[0], q[1]) : g.moveTo(q[0], q[1]))); g.stroke(); }
  }
  // The sign says the state without colour.
  if (v.sign > 0.01) {
    const open = v.open ?? 0, on = geo.tag && spot(geo.tag);
    g.globalAlpha = v.alpha * min(1, v.sign * 1.5); g.strokeStyle = g.fillStyle = ink(L.c.light);
    if (v.now === 'needs') {
      const [x, y] = on ?? [v.x + (v.tip?.[0] ?? 0) * v.k, v.y + (v.tip?.[1] ?? -0.8) * v.k], h = (geo.tall ? geo.tall * k : v.k * 0.5) * v.sign, w = h * 0.78, wind = v.wind * h * 0.09;
      g.lineWidth = max(1.4, v.k * 0.028); g.beginPath(); g.moveTo(x, y); g.lineTo(x, y - h); g.stroke();
      g.beginPath(); g.moveTo(x, y - h); g.quadraticCurveTo(x + w / 2, y - h + wind, x + w, y - h * 0.74 - wind);
      g.quadraticCurveTo(x + w / 2, y - h * 0.5 + wind, x, y - h * 0.46); g.closePath(); g.fill();
    } else if (MARKS[v.now]) {
      const r = v.k * (v.bold ? 0.27 : 0.13) * v.sign;
      const [ax, ay] = [v.x + v.k * (v.at ?? (v.now === 'failed' ? 1.3 : 1.08)), v.y - v.k * (v.at ?? 1.0)];
      g.save(); g.translate(on ? lerp(ax, spot([geo.right, 0])[0] + r * 2.4, open) : ax, on ? lerp(ay, on[1], open) : ay);
      if (v.bold) { g.lineWidth = r * 1.5; g.strokeStyle = ink(L.c.ground); g.beginPath(); MARKS[v.now](g, r); g.stroke(); g.strokeStyle = ink(L.c.light); }
      g.lineWidth = max(1.5, r * 0.32); g.beginPath(); MARKS[v.now](g, r); g.stroke(); g.restore();
    }
  }
  g.globalAlpha = 1;
}
const TIP = { talk: [0, -0.78], job: [0.02, -0.62], assistant: [-0.55, -0.72], human: [0, -0.8] };

// mini draws a still sign for lists and axes, at the size the canvas has on the page.
export function mini(canvas, item) {
  const w = canvas.clientWidth || canvas.width || 28, h = canvas.clientHeight || canvas.height || w, dpr = min(3, globalThis.devicePixelRatio || 1);
  canvas.width = round(w * dpr); canvas.height = round(h * dpr);
  const g = canvas.getContext('2d'), k = min(w, h) / 2 * (item.state === 'failed' ? 0.74 : 0.9), small = k < 30;
  g.setTransform(dpr, 0, 0, dpr, 0, 0);
  g.clearRect(0, 0, w, h);
  const marked = Boolean(MARKS[item.state]), flag = item.state === 'needs', size = k * (flag ? 0.88 : marked && small ? 0.86 : 1), off = marked && small ? k * 0.14 : 0;
  const geo = form(item.shape, {}, { parts: small ? 1 : 3, fat: small, apart: item.state === 'failed', steps: small && item.steps ? { total: min(8, item.steps.total), done: down(item.steps.done / max(1, item.steps.total) * min(8, item.steps.total)) } : item.steps });
  // On small signs the lines inside a bar are only noise.
  if (small) for (const f of [...geo.faces, ...(geo.over ?? []).flatMap((o) => o.faces)]) if (item.state !== 'failed') f.quiet = true;
  paint(g, geo, { x: w / 2 - off, y: h / 2 + (flag ? k * 0.14 : off), k: size, at: small ? 0.98 : undefined, alpha: 1, was: item.state, now: item.state, wave: 1, glow: 0, go: 0, sign: 1, wind: 0, bold: small ? 1.15 : undefined, tip: TIP[item.shape] }, looks(canvas));
}

// floor draws the still ground of the scene: the lines of a table seen by the same eye.
export function floor(canvas, { line = 'rgba(255,255,255,.055)', strong = 'rgba(255,255,255,.12)' } = {}) {
  const [w, h, dpr] = [canvas.clientWidth, canvas.clientHeight, min(2, globalThis.devicePixelRatio || 1)];
  canvas.width = round(w * dpr); canvas.height = round(h * dpr);
  const g = canvas.getContext('2d'), cam = camera(0.6, 0.47), k = 26 + w / 60, n = Math.ceil((w + h * 2) / k);
  g.setTransform(dpr, 0, 0, dpr, w / 2 * dpr, h * 0.62 * dpr);
  for (const heavy of [false, true]) {
    g.beginPath();
    for (let i = -n; i <= n; i++) if ((i % 5 === 0) === heavy) for (const [a, b] of [[[i, 0, -n], [i, 0, n]], [[-n, 0, i], [n, 0, i]]]) {
      const [p, q] = [cam.at(a), cam.at(b)];
      g.moveTo(p[0] * k, p[1] * k); g.lineTo(q[0] * k, q[1] * k);
    }
    g.strokeStyle = heavy ? strong : line; g.lineWidth = 1; g.stroke();
  }
}

// These sway round their best side instead of going all the way round, so that the paradox is always in front.
const SWAY = { flow: 0.42, job: 0.2 };

// --- The stage: all forms on one canvas, one loop, and the loop stands when nothing moves.

export function stage(canvas, { reduced = false } = {}) {
  const g = canvas.getContext('2d'), doc = canvas.ownerDocument ?? globalThis.document, forms = new Map(), rings = [];
  let L = looks(canvas), focused = null, over = null, paused = false, dead = false, raf = 0, due = 0, last = 0, size = [0, 0], first = true, marks = [], mouse = null, waits = [];
  const still = () => reduced || paused;
  const now = () => performance.now();

  function fit() {
    const [w, h, dpr] = [canvas.clientWidth, canvas.clientHeight, min(1.5, globalThis.devicePixelRatio || 1)]; // 1.5 is enough for lines and costs half of 2
    if (canvas.width !== round(w * dpr) || canvas.height !== round(h * dpr)) { canvas.width = round(w * dpr); canvas.height = round(h * dpr); }
    g.setTransform(dpr, 0, 0, dpr, 0, 0);
    size = [w, h];
    marks = [[0, 0, w, h]];
  }

  // --- Places and moves.

  const target = (a) => {
    const b = a.item.box, k = min(b.w, b.h) / 2 * 0.86, alpha = focused && focused !== a.key ? 0 : 1;
    return { x: b.x + b.w / 2, y: b.y + b.h / 2, k: focused && focused !== a.key ? k * 0.86 : k, alpha, open: focused === a.key && a.item.shape === 'flow' ? 1 : 0 };
  };
  function pose(a, t) {
    const m = a.move;
    if (!m) return a.to;
    const u = clamp((t - m.t0) / m.ms), e = m.fall ? drop(u) : glide(u), o = {};
    for (const key of ['x', 'y', 'k', 'open']) o[key] = lerp(m.from[key], a.to[key], key === 'open' ? smooth(u) : e);
    o.alpha = lerp(m.from.alpha, a.to.alpha, clamp(u * (a.to.alpha < m.from.alpha ? 2.6 : 2)));
    o.y -= sin(Math.PI * smooth(u)) * m.arc;
    if (u >= 1) { a.move = null; if (m.ring && !still()) rings.push({ x: a.to.x, y: a.to.y + a.to.k * 0.95, k: a.to.k, t0: t }); m.end?.(); }
    return o;
  }
  function send(a, to, { from = null, ms = 0, arc = null, end = null, fall = false, wait = 0 } = {}) {
    const start = from ?? (a.to ? pose(a, now()) : { ...to, alpha: 0, k: to.k * 0.8 }), way = hypot(start.x - to.x, start.y - to.y);
    const same = way < 0.5 && abs(start.k - to.k) < 0.3 && start.alpha === to.alpha && start.open === to.open;
    if (a.move && a.to && ['x', 'y', 'k', 'alpha', 'open'].every((key) => abs(a.to[key] - to[key]) < 0.01)) return; // already on the way there
    a.to = to;
    if (still() || same) { a.move = null; end?.(); return; }
    a.move = { from: start, t0: now() + wait, ms: ms || min(1250, 560 + way * 0.45 + abs(start.open - to.open) * 520), arc: arc ?? (to.open || start.open ? 0 : min(80, way * 0.14)), end, fall, ring: fall };
  }
  const settled = () => new Promise((yes) => {
    if (dead || (!still() && [...forms.values()].some((a) => a.move))) { if (dead) return yes(); waits.push(yes); wake(); } else { wake(); yes(); }
  });

  function set(items, { exit = {} } = {}) {
    L = looks(canvas);
    const here = new Set();
    let late = 0;
    for (const item of items) {
      here.add(item.key);
      let a = forms.get(item.key);
      const born = !a || a.leaving;
      if (born) {
        a = { key: item.key, was: 'none', now: item.state, t0: now(), yaw: 0, roll: 0, twist: 0, spin: 0, go: noise(item.key.length + forms.size), glow: 0, sign: 0, lift: 0, tx: 0, ty: 0, bead: 0, push: 0 };
        forms.set(item.key, a);
      }
      const shape = a.item?.shape;
      a.item = item;
      if (shape && shape !== item.shape) a.was = 'none';
      if (!born && a.now !== item.state) { a.was = a.now; a.now = item.state; a.t0 = still() ? -1e9 : now(); a.sign = 0; }
      const stepped = item.steps?.done;
      if (!born && a.done !== stepped && !still()) a.flash = now(); // a step came out: a light runs over it
      a.done = stepped;
      const to = target(a);
      if (!born) send(a, to);
      else if (first || still()) { const wait = first ? 90 * late++ : 0; a.t0 = still() ? -1e9 : now() + wait; send(a, to, { wait }); if (still()) a.was = item.state; }
      else send(a, to, { from: { ...to, y: to.y - max(90, to.k * 1.1), k: to.k * 1.08, alpha: 0 }, fall: true, arc: 0, ms: 720 });
    }
    for (const a of forms.values()) if (!here.has(a.key) && !a.leaving) {
      a.leaving = true;
      const end = () => { if (forms.get(a.key) === a) forms.delete(a.key); }, p = a.to, b = exit[a.key];
      if (b) send(a, { x: b.x + b.w / 2, y: b.y + b.h / 2, k: min(b.w, b.h) / 2, alpha: 1, open: 0 }, { ms: 950, arc: 90, end });
      else send(a, { ...p, k: p.k * 0.8, alpha: 0, open: 0 }, { ms: 280, arc: 0, end });
    }
    if (focused && !here.has(focused)) focused = null;
    first = false;
    wake();
  }
  const aim = (key) => { focused = key; for (const a of forms.values()) if (!a.leaving) send(a, target(a)); return settled(); };

  // --- Drawing.

  function draw(a, t, dt) {
    const p = pose(a, t), it = a.item, work = a.now === 'working' && !a.leaving, ease = (v, to, ms) => (still() ? to : v + (to - v) * min(1, dt / ms));
    a.spin = ease(a.spin, work && !still() ? 1 : 0, 420);
    a.glow = ease(a.glow, work ? 1 : 0, 300);
    a.bead = ease(a.bead, work && !(it.size === 'small') ? 1 : 0, 260);
    a.sign = ease(a.sign, t - a.t0 > 420 && !a.leaving ? 1 : 0, 130);
    const near2 = over === a.key && !a.leaving, tilt = near2 && mouse ? [clamp((mouse[0] - p.x) / p.k / 2 + 0.5) - 0.5, clamp((mouse[1] - p.y) / p.k / 2 + 0.5) - 0.5] : [0, 0];
    a.lift = ease(a.lift, near2 ? 1 : 0, 120); a.tx = ease(a.tx, tilt[0], 140); a.ty = ease(a.ty, tilt[1], 140);
    if (!still()) {
      const rate = a.spin * dt / 1000;
      a.go = turn(a.go + rate / (it.shape === 'flow' ? 9 : it.shape === 'assistant' ? 3.2 : 6.5));
      a.push *= exp(-dt / 500);
      if (it.shape === 'talk' || it.shape === 'assistant') a.roll += rate * 0.2 + a.push * dt / 1000;
      else {
        a.yaw += rate * 0.3; a.twist += a.push * dt / 1000;
        const round2 = it.shape === 'job' ? TAU / 4 : TAU; // what a hand has turned goes back to a good side
        if (abs(a.push) < 0.3) a.twist += (round(a.twist / round2) * round2 - a.twist) * min(1, dt / 500);
      }
      if (!work && abs(a.push) < 0.05 && a.spin < 0.5) { // at rest a form comes back to its best side
        const [key, round1] = it.shape === 'talk' ? ['roll', TAU / 3] : it.shape === 'assistant' ? ['roll', TAU] : ['yaw', SWAY[it.shape] ? TAU / 3 : TAU];
        a[key] += (round(a[key] / round1) * round1 - a[key]) * min(1, dt / 420);
      }
    } else if (reduced) { a.yaw = a.roll = a.twist = 0; a.go = 0.12; }
    const breathe = a.spin * (it.shape === 'talk' ? 0.1 : it.shape === 'assistant' ? 0.3 : 0.05), [bx, by] = still() ? [0, 0] : [sin(t / 2300) * breathe, cos(t / 3100) * breathe * 0.6];
    const small = p.k < 44, rows = it.rows?.map((y) => (y - p.y) / p.k);
    const geo = form(it.shape, { yaw: a.twist + (SWAY[it.shape] ? SWAY[it.shape] * sin(a.yaw * 1.5) : a.yaw), roll: a.roll, tiltX: bx + a.tx * 0.5, tiltY: by + a.ty * 0.36, go: a.go, bead: a.bead }, { parts: small ? 2 : it.shape === 'job' ? 3 : 4, fat: small, apart: a.now === 'failed' || (a.was === 'failed' && t - a.t0 < 900), steps: it.steps, open: p.open, rows });
    const y = p.y - a.lift * p.k * 0.06 - (still() ? 0 : sin(t / 1500 + a.key.length) * a.spin * p.k * 0.025), shade = 1 - p.open;
    // It floats: the shadow stays on the table when the form goes up.
    if (shade > 0.02) {
      g.globalAlpha = p.alpha * shade * (0.3 - a.lift * 0.08); g.fillStyle = '#000';
      g.beginPath(); g.ellipse(p.x + p.k * 0.12, p.y + p.k * 1.04, p.k * (0.62 + a.lift * 0.05), p.k * 0.13, 0, 0, TAU); g.fill();
    }
    const wave = clamp((t - a.t0) / 900), flash = a.flash ? clamp((t - a.flash) / 1100) : 1;
    paint(g, geo, { x: p.x, y, k: p.k, alpha: p.alpha, was: a.was, now: a.now, wave, glow: max(a.glow, flash < 1 ? sin(flash * Math.PI) : 0), go: flash < 1 ? flash : a.go, sign: a.sign, open: smooth(p.open), wind: still() ? 0 : sin(t / 180) * clamp(1.5 - (t - a.t0) / 4000 + a.lift), tip: TIP[it.shape] }, L);
    const r = p.k * (a.now === 'failed' || a.was === 'failed' ? 1.9 : 1.6) + 12, tall = p.open ? max(r, it.box.h / 2 + 60 + p.k * 0.5) : r;
    marks.push([p.x - r, y - tall, 2 * r, 2 * tall + p.k * 0.2]);
    const rest = it.shape === 'talk' ? abs(sin(a.roll * 1.5)) : (SWAY[it.shape] ? abs(sin(a.yaw * 1.5)) : abs(sin((a.yaw + a.roll) / 2))) + abs(sin(a.twist * (it.shape === 'job' ? 2 : 0.5)));
    const moving = a.move || wave < 1 || flash < 1 || abs(a.push) > 0.02 || abs(a.lift - (near2 ? 1 : 0)) > 0.01 || abs(a.tx - tilt[0]) + abs(a.ty - tilt[1]) > 0.004 || abs(a.twist) % (TAU / 4) > 0.01 || (!work && (a.spin > 0.01 || rest > 0.003 || a.glow > 0.01)) || (a.sign < 0.99 && !a.leaving) || (a.now === 'needs' && t - a.t0 < 6000);
    return moving ? 2 : work ? 1 : 0;
  }

  function frame() {
    raf = 0;
    if (dead) return;
    const t = now(), gap = busy === 2 ? 1000 / 60 : doc?.hasFocus?.() === false ? 1000 / 15 : 1000 / 30;
    if (!still() && t < due - 1.5) { raf = requestAnimationFrame(frame); return; }
    due = max(due + gap, t);
    const dt = min(60, t - last || 16);
    last = t;
    if (canvas.clientWidth !== size[0] || canvas.clientHeight !== size[1]) fit();
    for (const m of marks) g.clearRect(...m);
    marks = [];
    busy = rings.length ? 2 : 0;
    for (let i = rings.length; i--;) {
      const r = rings[i], u = (t - r.t0) / 700;
      if (u >= 1) { rings.splice(i, 1); continue; }
      const far = r.k * (0.5 + 1.1 * (1 - (1 - u) ** 3));
      g.globalAlpha = (1 - u) * 0.45; g.strokeStyle = ink(L.c.light); g.lineWidth = 1.5;
      g.beginPath(); g.ellipse(r.x, r.y, far, far * 0.34, 0, 0, TAU); g.stroke(); g.globalAlpha = 1;
      marks.push([r.x - far - 3, r.y - far * 0.4 - 3, far * 2 + 6, far * 0.8 + 6]);
    }
    // What flies is drawn last.
    for (const a of [...forms.values()].sort((x, y) => !!x.move - !!y.move)) busy = max(busy, draw(a, t, dt));
    if (waits.length && ![...forms.values()].some((a) => a.move)) { const list = waits; waits = []; for (const yes of list) yes(); }
    if (busy && !still() && !doc?.hidden) raf = requestAnimationFrame(frame);
  }
  let busy = 2;
  function wake() {
    if (dead) return;
    busy = 2;
    if (still()) { due = 0; frame(); } else if (!raf && !doc?.hidden) { due = 0; raf = requestAnimationFrame(frame); }
  }

  const seen = () => { last = now(); wake(); };
  const move = (e) => { const r = canvas.getBoundingClientRect(); mouse = [e.clientX - r.left, e.clientY - r.top]; if (over) wake(); };
  doc?.addEventListener('visibilitychange', seen);
  doc?.addEventListener('pointermove', move, { passive: true });
  const eye = typeof ResizeObserver === 'function' ? new ResizeObserver(() => { fit(); wake(); }) : null;
  eye?.observe(canvas);
  fit();

  return {
    set,
    focus: (key) => aim(forms.has(key) ? key : null),
    home: () => aim(null),
    hit(x, y) {
      let best = null, way = Infinity;
      for (const a of forms.values()) {
        if (a.leaving || !a.to.alpha) continue;
        const b = a.item.box, d = hypot(x - a.to.x, y - a.to.y);
        if (x >= b.x && x <= b.x + b.w && y >= b.y && y <= b.y + b.h && d < way) [best, way] = [a.key, d];
      }
      return best;
    },
    hover(key) { if (over !== (key ?? null)) { over = key ?? null; wake(); } },
    // turn pushes a form round by hand: dx in pixels.
    turn(key, dx) { const a = forms.get(key); if (a && !still()) { a[a.item.shape === 'talk' || a.item.shape === 'assistant' ? 'roll' : 'twist'] += dx * 0.01; a.push = dx * 0.12; wake(); } },
    pause(on) { paused = Boolean(on); if (paused) { for (const a of forms.values()) { a.move?.end?.(); a.move = null; a.t0 = -1e9; a.flash = 0; a.push = 0; } rings.length = 0; const list = waits; waits = []; for (const yes of list) yes(); } last = now(); wake(); },
    destroy() {
      dead = true;
      if (raf) cancelAnimationFrame(raf);
      eye?.disconnect();
      doc?.removeEventListener('visibilitychange', seen);
      doc?.removeEventListener('pointermove', move);
      for (const yes of waits) yes();
      waits = []; forms.clear();
    },
  };
}
