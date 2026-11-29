// A notification about a project shows its icon, as a PNG (many platforms
// don't show an SVG): its image, else its initial on its color, as the
// sidebar has it; Dash's own icon when neither can be drawn. The page
// (app/notifications.js) and the service worker (sw.js, for pushes) both draw
// it with this: each loads the image its own way, and this draws it.
//
// A classic script with no DOM, so the service worker can importScripts it
// and the page can import it: it sets globalThis.ProjectIcon. Its names stay
// in the function, so they don't clash with sw.js's own.
(() => {
  const DASH_ICON = "/img/icon-192.png", ICON_PX = 192;

  // iconURL is a promise of the icon's data: URL, drawn once per src, initial
  // and color by draw(src, initial, color); Dash's icon if draw fails.
  const icons = new Map();
  function iconURL(src, initial, color, draw) {
    if (!src && !initial) return Promise.resolve(DASH_ICON);
    const key = `${src}|${initial}|${color}`;
    if (!icons.has(key)) icons.set(key, draw(src, initial, color).catch(() => DASH_ICON));
    return icons.get(key);
  }

  // clip rounds the corners of the ICON_PX square g draws on.
  function clip(g) {
    if (g.roundRect) { g.beginPath(); g.roundRect(0, 0, ICON_PX, ICON_PX, ICON_PX * 0.2); g.clip(); }
  }

  // coverImage draws img (w×h) to fill the size×size square, cropped to it.
  function coverImage(g, img, w, h, size = ICON_PX) {
    if (!w || !h) { g.drawImage(img, 0, 0, size, size); return; } // an SVG with no size of its own
    const s = Math.max(size / w, size / h);
    g.drawImage(img, (size - w * s) / 2, (size - h * s) / 2, w * s, h * s);
  }

  // drawInitial fills the square with color ("#rrggbb"; gray without one) and
  // draws initial on it, dark on a light color, light on a dark one.
  function drawInitial(g, initial, color, size = ICON_PX) {
    const bg = /^#[0-9a-f]{6}$/i.test(color) ? color : "#6b7280";
    const n = parseInt(bg.slice(1), 16);
    const light = 0.299 * (n >> 16) + 0.587 * ((n >> 8) & 255) + 0.114 * (n & 255) > 160;
    g.fillStyle = bg;
    g.fillRect(0, 0, size, size);
    g.fillStyle = light ? "#1f2328" : "#ffffff";
    g.font = `700 ${Math.round(size * 0.56)}px system-ui, -apple-system, "Segoe UI", sans-serif`;
    g.textAlign = "center";
    const m = g.measureText(initial);
    g.fillText(initial, size / 2, size / 2 + (m.actualBoundingBoxAscent - m.actualBoundingBoxDescent) / 2);
  }

  globalThis.ProjectIcon = { DASH_ICON, ICON_PX, iconURL, clip, coverImage, drawInitial };
})();
