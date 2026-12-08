// Exorails mark: isometric block, three tools on top, one being added, one rail leaving.
// Drawn in greys on an offscreen canvas, then reduced to ink / accent with a 4x4 ordered dither.
// draw(cv, o) paints one frame; animate(cv, o) loops (hover tool + dial + packet on the rail).
// word(cv, text, o) paints a pixel wordmark on the same grid so the two sit together.
(function () {
  var B = [0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5];
  function paint(u, o) {
    o = o || {};
    var t = o.t || 0;
    var simple = o.simple != null ? o.simple : u < 3;
    var pad = o.pad != null ? o.pad : 1;
    var P0 = function (x, y, z) { return [(x - y) * u, (x + y) * u / 2 - z * u]; };
    // fixed frame (the hovering tool never leaves it), so frames line up when animated
    var corners = [P0(0, 4, 0), P0(4, 0, 4), P0(4, 4, 0), P0(0.4, 0.4, simple ? 4 : 8.2), P0(7.8, 1.55, 1.4)];
    var minx = Math.min.apply(null, corners.map(function (p) { return p[0]; })) - pad;
    var miny = Math.min.apply(null, corners.map(function (p) { return p[1]; })) - pad;
    var W = Math.ceil(Math.max.apply(null, corners.map(function (p) { return p[0]; })) + pad - minx);
    var H = Math.ceil(Math.max.apply(null, corners.map(function (p) { return p[1]; })) + pad - miny);
    var off = paint.off || (paint.off = document.createElement('canvas'));
    off.width = W; off.height = H;
    var g = off.getContext('2d');
    var ox = -minx, oy = -miny;
    var INKM = 'rgb(0,0,255)', ACC = 'rgb(255,0,0)', ACCL = 'rgb(255,0,255)';
    var P = function (x, y, z) { return [ox + (x - y) * u, oy + (x + y) * u / 2 - z * u]; };
    var gray = function (l) { var v = Math.round(Math.max(0, Math.min(1, l)) * 255); return 'rgb(' + v + ',' + v + ',' + v + ')'; };
    var poly = function (pts, fill, stroke) {
      g.beginPath(); pts.forEach(function (p, i) { i ? g.lineTo(p[0], p[1]) : g.moveTo(p[0], p[1]); }); g.closePath();
      if (fill) { g.fillStyle = fill; g.fill(); }
      if (stroke) { g.strokeStyle = stroke; g.lineWidth = 1; g.stroke(); }
    };
    var box = function (x, y, z, w, d, h, s) {
      s = s || {};
      var T = [P(x, y, z + h), P(x + w, y, z + h), P(x + w, y + d, z + h), P(x, y + d, z + h)];
      var R = [P(x + w, y, z), P(x + w, y + d, z), P(x + w, y + d, z + h), P(x + w, y, z + h)];
      var L = [P(x, y + d, z), P(x + w, y + d, z), P(x + w, y + d, z + h), P(x, y + d, z + h)];
      var st = s.stroke === undefined ? INKM : s.stroke;
      poly(T, s.top || gray(0.9), st); poly(R, s.right || gray(0.62), st); poly(L, s.left || gray(0.3), st);
    };
    var onRight = function (X, y0, z0, fn) { var c = P(X, y0, z0); g.save(); g.setTransform(-u, u / 2, 0, -u, c[0], c[1]); fn(); g.restore(); };
    var dash = function (a, b, off) { var n = Math.hypot(b[0] - a[0], b[1] - a[1]); g.fillStyle = INKM; for (var k = off || 0; k < n; k += 2) { var f = k / n; g.fillRect(Math.round(a[0] + (b[0] - a[0]) * f), Math.round(a[1] + (b[1] - a[1]) * f), 1, 1); } };
    g.fillStyle = '#fff'; g.fillRect(0, 0, W, H);
    box(0, 0, 0, 4, 4, 4);
    onRight(4, 0, 0, function () {
      g.fillStyle = gray(0.12); g.fillRect(1.35, 0.7, 1.3, 1.2);
      if (!simple && u >= 6) { g.fillStyle = gray(0.7); g.fillRect(1.6, 1.0, 0.8, 0.12); if (Math.floor(t * 2) % 2 === 0) { g.fillStyle = ACCL; g.fillRect(1.6, 1.3, 0.55, 0.14); } }
    });
    // rail, with a packet travelling out when animated
    box(4, 1.55, 0.9, 3.8, 0.9, 0.5, { top: ACCL, right: ACC, left: ACC, stroke: null });
    if (t) {
      var ph = (t % 2.4) / 2.4, e = ph < .5 ? 2 * ph * ph : 1 - Math.pow(-2 * ph + 2, 2) / 2, px = 4.3 + e * 3.0;
      box(px - 0.3, 1.7, 1.4, 0.6, 0.6, 0.45, { top: gray(0.2), right: gray(0.1), left: gray(0.02), stroke: null });
    }
    if (!simple) {
      [[2.4, 0.4], [0.4, 2.4], [2.4, 2.4]].forEach(function (c) { box(c[0], c[1], 4, 1.2, 1.2, 1.2); });
      var fz = 6.4 + (t ? 0.4 * Math.sin(t * 1.6) : 0);
      dash(P(1, 1, fz), P(1, 1, 4), t ? Math.floor(t * 5) % 2 : 0);
      box(0.4, 0.4, fz, 1.2, 1.2, 1.2);
    }
    var src = g.getImageData(0, 0, W, H).data, px2 = new Uint8Array(W * H);
    for (var j = 0; j < H; j++) for (var i = 0; i < W; i++) {
      var k = (j * W + i) * 4, r = src[k], gg = src[k + 1], b = src[k + 2], th = (B[(j & 3) * 4 + (i & 3)] + 0.5) / 16, c = 0;
      if (r - gg > 60 && b - gg > 60) c = th < 0.5 ? 2 : 0;
      else if (r - gg > 60 && r - b > 60) c = 2;
      else if (b - r > 100 && b - gg > 100) c = 1;
      else c = (r / 255) < th ? 1 : 0;
      px2[j * W + i] = c;
    }
    return { W: W, H: H, px: px2 };
  }
  function blit(cv, r, o) {
    var ink = o.ink || (o.dark ? [255, 255, 255] : [21, 22, 26]);
    var acc = o.accent || (o.dark ? [61, 85, 255] : [10, 47, 255]);
    var bg = o.bg || null;
    if (cv.width !== r.W || cv.height !== r.H) { cv.width = r.W; cv.height = r.H; }
    var ctx = cv.getContext('2d'), img = ctx.createImageData(r.W, r.H), d = img.data;
    for (var i = 0; i < r.W * r.H; i++) { var c = r.px[i] === 1 ? ink : r.px[i] === 2 ? acc : bg; if (c) { d[i * 4] = c[0]; d[i * 4 + 1] = c[1]; d[i * 4 + 2] = c[2]; d[i * 4 + 3] = 255; } }
    ctx.putImageData(img, 0, 0);
    var s = o.scale || 1;
    cv.style.width = (r.W * s) + 'px'; cv.style.height = (r.H * s) + 'px'; cv.style.imageRendering = 'pixelated';
  }
  function draw(cv, o) { o = o || {}; var r = paint(o.u || 6, o); blit(cv, r, o); return r; }
  var loops = new WeakMap();
  function stop(cv) { var l = loops.get(cv); if (l) { cancelAnimationFrame(l.raf); if (l.io) l.io.disconnect(); loops.delete(cv); } }
  function animate(cv, o) {
    o = o || {}; stop(cv);
    var reduce = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    if (reduce) { draw(cv, o); return; }
    var l = { raf: 0, visible: true, t0: performance.now() + (o.phase || 0) * 1000, last: 0 };
    if ('IntersectionObserver' in window) { l.io = new IntersectionObserver(function (es) { l.visible = es[0].isIntersecting; }); l.io.observe(cv); }
    var fps = o.fps || 16;
    var step = function (now) {
      if (!cv.isConnected) { stop(cv); return; }
      if (l.visible && now - l.last >= 1000 / fps) { l.last = now; var oo = Object.assign({}, o, { t: 0.001 + (now - l.t0) / 1000 }); blit(cv, paint(o.u || 6, oo), o); }
      l.raf = requestAnimationFrame(step);
    };
    draw(cv, Object.assign({}, o, { t: 0.001 }));
    l.raf = requestAnimationFrame(step); loops.set(cv, l);
  }
  // pixel wordmark: 5x7 caps on the same pixel size as the mark, dithered edge on the rail side
  var F = {
    E: ['11111', '10000', '10000', '11110', '10000', '10000', '11111'],
    X: ['10001', '10001', '01010', '00100', '01010', '10001', '10001'],
    O: ['01110', '10001', '10001', '10001', '10001', '10001', '01110'],
    R: ['11110', '10001', '10001', '11110', '10100', '10010', '10001'],
    A: ['01110', '10001', '10001', '11111', '10001', '10001', '10001'],
    I: ['11111', '00100', '00100', '00100', '00100', '00100', '11111'],
    L: ['10000', '10000', '10000', '10000', '10000', '10000', '11111'],
    S: ['01111', '10000', '10000', '01110', '00001', '00001', '11110'],
    ' ': ['00000', '00000', '00000', '00000', '00000', '00000', '00000']
  };
  function word(cv, text, o) {
    o = o || {};
    var s = o.scale || 2, gap = 1, chars = (text || 'EXORAILS').toUpperCase().split('');
    var W = chars.length * 6 - gap, H = 7;
    var ink = o.dark ? '#ffffff' : (o.inkHex || '#15161a');
    cv.width = W; cv.height = H;
    var ctx = cv.getContext('2d'); ctx.clearRect(0, 0, W, H); ctx.fillStyle = ink;
    chars.forEach(function (ch, ci) { var gl = F[ch] || F[' ']; for (var y = 0; y < 7; y++) for (var x = 0; x < 5; x++) if (gl[y][x] === '1') ctx.fillRect(ci * 6 + x, y, 1, 1); });
    cv.style.width = (W * s) + 'px'; cv.style.height = (H * s) + 'px'; cv.style.imageRendering = 'pixelated';
    return { W: W, H: H };
  }
  function svg(o) {
    o = o || {};
    var u = o.u || 6, r = paint(u, o), W = r.W, H = r.H;
    var ink = o.inkHex || (o.dark ? '#ffffff' : '#15161a'), acc = o.accentHex || (o.dark ? '#3d55ff' : '#0a2fff');
    var rects = '';
    for (var y = 0; y < H; y++) { var x = 0; while (x < W) { var c = r.px[y * W + x]; if (!c) { x++; continue; } var x2 = x; while (x2 < W && r.px[y * W + x2] === c) x2++; rects += '<rect x="' + x + '" y="' + y + '" width="' + (x2 - x) + '" height="1" fill="' + (c === 1 ? ink : acc) + '"/>'; x = x2; } }
    var s = o.scale || 1;
    return '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ' + W + ' ' + H + '" width="' + (W * s) + '" height="' + (H * s) + '" shape-rendering="crispEdges">' + (o.bgHex ? '<rect width="' + W + '" height="' + H + '" fill="' + o.bgHex + '"/>' : '') + rects + '</svg>';
  }
  function wordSvg(text, o) {
    o = o || {};
    var chars = (text || 'EXORAILS').toUpperCase().split(''), W = chars.length * 6 - 1, H = 7, ink = o.inkHex || (o.dark ? '#ffffff' : '#15161a'), rects = '';
    chars.forEach(function (ch, ci) { var gl = F[ch] || F[' ']; for (var y = 0; y < 7; y++) { var x = 0; while (x < 5) { if (gl[y][x] !== '1') { x++; continue; } var x2 = x; while (x2 < 5 && gl[y][x2] === '1') x2++; rects += '<rect x="' + (ci * 6 + x) + '" y="' + y + '" width="' + (x2 - x) + '" height="1" fill="' + ink + '"/>'; x = x2; } } });
    var s = o.scale || 4;
    return '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ' + W + ' ' + H + '" width="' + (W * s) + '" height="' + (H * s) + '" shape-rendering="crispEdges">' + rects + '</svg>';
  }
  window.ExorailsMark = { draw: draw, animate: animate, stop: stop, word: word, svg: svg, wordSvg: wordSvg, paint: paint };
})();
