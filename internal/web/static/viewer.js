import * as pdfjsLib from "/static/pdfjs/pdf.min.mjs";

pdfjsLib.GlobalWorkerOptions.workerSrc = "/static/pdfjs/pdf.worker.min.mjs";

const $ = (id) => document.getElementById(id);
const viewer = $("viewer");
const docPath = decodeURIComponent(location.pathname.replace(/^\/view\//, ""));
const encodePath = (p) => p.split("/").map(encodeURIComponent).join("/");
const fileURL = "/files/" + encodePath(docPath);
const posURL = "/v1/positions/" + encodePath(docPath);
const ANCHOR = 0.25;
const MOVE_THRESHOLD = 0.05;
const MAX_CANVAS_PIXELS = 16_000_000;

function load(key, fallback) {
  try {
    const v = localStorage.getItem(key);
    return v ? JSON.parse(v) : fallback;
  } catch {
    return fallback;
  }
}

function save(key, value) {
  try {
    localStorage.setItem(key, JSON.stringify(value));
  } catch {}
}

function randomId() {
  const b = new Uint8Array(8);
  crypto.getRandomValues(b);
  return Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
}

function guessDeviceName() {
  const ua = navigator.userAgent;
  if (/iPhone/.test(ua)) return "iPhone";
  if (/iPad/.test(ua) || (/Macintosh/.test(ua) && navigator.maxTouchPoints > 1)) return "iPad";
  if (/Android/.test(ua)) return "Android";
  if (/Macintosh|Mac OS/.test(ua)) return "Mac";
  if (/Windows/.test(ua)) return "Windows";
  if (/Linux/.test(ua)) return "Linux";
  return "Browser";
}

const device = load("gosync.device", null) || { id: randomId(), name: guessDeviceName() };
const requestedName = new URLSearchParams(location.search).get("device");
if (requestedName) device.name = requestedName.slice(0, 64);
save("gosync.device", device);

function cmp(a, b) {
  if (a.wall !== b.wall) return a.wall < b.wall ? -1 : 1;
  if (a.logical !== b.logical) return a.logical < b.logical ? -1 : 1;
  if (a.node !== b.node) return a.node < b.node ? -1 : 1;
  return 0;
}

function same(a, b) {
  return !!a && !!b && cmp(a, b) === 0;
}

const clock = {
  now() {
    const s = load("gosync.hlc", { wall: 0, logical: 0 });
    const pt = Date.now();
    if (pt > s.wall) {
      s.wall = pt;
      s.logical = 0;
    } else {
      s.logical++;
    }
    save("gosync.hlc", s);
    return { wall: s.wall, logical: s.logical, node: device.id };
  },
  update(r) {
    if (!r) return;
    const s = load("gosync.hlc", { wall: 0, logical: 0 });
    const pt = Date.now();
    const wall = Math.max(s.wall, r.wall, pt);
    let logical = 0;
    if (wall === s.wall && wall === r.wall) logical = Math.max(s.logical, r.logical) + 1;
    else if (wall === s.wall) logical = s.logical + 1;
    else if (wall === r.wall) logical = r.logical + 1;
    save("gosync.hlc", { wall, logical });
  },
};

const stateKey = "gosync.pos:" + docPath;
const st = Object.assign({ page: 1, offset: 0, clock: null, lastSeen: null, pending: false }, load(stateKey, {}));
const saveState = () => save(stateKey, st);

let pdf = null;
let pages = [];
let scale = 1;
let zoom = load("gosync.zoom", 1);
let inflight = false;
let flushTimer = 0;
let conflict = null;
let wroteSinceConflict = false;

function setSync(kind, text) {
  const el = $("sync");
  el.className = "sync " + kind;
  el.title = text || { ok: "Synced", pending: "Saving position…", offline: "Offline, will retry" }[kind] + " as " + device.name;
}

let toastTimer = 0;
function toast(text) {
  const el = $("toast");
  el.textContent = text;
  el.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (el.hidden = true), 3500);
}

function ago(wall) {
  const s = Math.max(0, (Date.now() - wall) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return Math.floor(s / 60) + " min ago";
  if (s < 172800) return Math.floor(s / 3600) + " h ago";
  return Math.floor(s / 86400) + " days ago";
}

function targetScale() {
  return scale * Math.min(window.devicePixelRatio || 1, 3);
}

function layout() {
  const avail = Math.max(200, Math.min(viewer.clientWidth - 16, 900));
  scale = (avail / pages[0].w) * zoom;
  for (const p of pages) {
    p.el.style.width = Math.floor(p.w * scale) + "px";
    p.el.style.height = Math.floor(p.h * scale) + "px";
  }
  for (const p of pages) if (p.visible) render(p);
}

async function render(p) {
  const want = targetScale();
  if (p.renderedAt === want || p.task) return;
  const page = await pdf.getPage(p.num);
  let s = want;
  const full = page.getViewport({ scale: s });
  if (full.width * full.height > MAX_CANVAS_PIXELS) s *= Math.sqrt(MAX_CANVAS_PIXELS / (full.width * full.height));
  const vp = page.getViewport({ scale: s });
  const canvas = document.createElement("canvas");
  canvas.width = Math.floor(vp.width);
  canvas.height = Math.floor(vp.height);
  p.task = page.render({ canvasContext: canvas.getContext("2d"), viewport: vp });
  try {
    await p.task.promise;
  } catch (e) {
    canvas.width = canvas.height = 0;
    if (e && e.name === "RenderingCancelledException") return;
    console.error(e);
    return;
  } finally {
    p.task = null;
  }
  if (!p.visible) {
    canvas.width = canvas.height = 0;
    return;
  }
  if (p.canvas) {
    p.canvas.width = p.canvas.height = 0;
    p.canvas.remove();
  }
  p.el.prepend(canvas);
  p.canvas = canvas;
  p.renderedAt = want;
  if (p.renderedAt !== targetScale()) render(p);
}

function release(p) {
  if (p.task) {
    p.task.cancel();
    p.task = null;
  }
  if (p.canvas) {
    p.canvas.width = p.canvas.height = 0;
    p.canvas.remove();
    p.canvas = null;
  }
  p.renderedAt = 0;
}

function currentPos() {
  const top = viewer.scrollTop + viewer.clientHeight * ANCHOR;
  let lo = 0;
  let hi = pages.length - 1;
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1;
    if (pages[mid].el.offsetTop <= top) lo = mid;
    else hi = mid - 1;
  }
  const el = pages[lo].el;
  const offset = Math.min(1, Math.max(0, (top - el.offsetTop) / el.offsetHeight));
  return { page: lo + 1, offset: Math.round(offset * 1000) / 1000 };
}

function scrollToPos(page, offset) {
  const p = pages[Math.min(pages.length, Math.max(1, page)) - 1];
  viewer.scrollTop = p.el.offsetTop + offset * p.el.offsetHeight - viewer.clientHeight * ANCHOR;
}

function showPage(page) {
  if (document.activeElement !== $("page")) $("page").value = page;
}

function goTo(page, offset) {
  scrollToPos(page, offset);
  const m = currentPos();
  st.page = m.page;
  st.offset = m.offset;
  saveState();
  showPage(m.page);
}

function recordMove(pos) {
  st.page = pos.page;
  st.offset = pos.offset;
  st.clock = clock.now();
  st.pending = true;
  saveState();
  setSync("pending");
  scheduleFlush(1200);
}

function onScroll() {
  const pos = currentPos();
  showPage(pos.page);
  if (pos.page !== st.page || Math.abs(pos.offset - st.offset) >= MOVE_THRESHOLD) recordMove(pos);
}

function scheduleFlush(ms) {
  clearTimeout(flushTimer);
  flushTimer = setTimeout(flush, ms);
}

async function flush() {
  clearTimeout(flushTimer);
  if (!st.pending || inflight || !pdf) return;
  inflight = true;
  const sent = {
    page: st.page,
    pages: pdf.numPages,
    offset: st.offset,
    device: device.name,
    hlc: st.clock,
    base: st.lastSeen || null,
  };
  try {
    const res = await fetch(posURL, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(sent),
      keepalive: true,
      credentials: "same-origin",
    });
    if (!res.ok) throw new Error(res.status + " " + (await res.text()));
    handleResult(sent, await res.json());
  } catch (e) {
    console.warn("position sync failed", e);
    setSync("offline");
  } finally {
    inflight = false;
  }
  if (st.pending && !same(st.clock, sent.hlc)) scheduleFlush(300);
}

function handleResult(sent, res) {
  const cur = res.current;
  if (cur) clock.update(cur.hlc);
  const unchanged = same(st.clock, sent.hlc);
  switch (res.status) {
    case "accepted":
    case "duplicate":
      st.lastSeen = sent.hlc;
      if (unchanged) st.pending = false;
      if (conflict) wroteSinceConflict = true;
      break;
    case "kept":
      st.lastSeen = cur.hlc;
      if (unchanged) applyRemote(cur, "policy");
      break;
    case "conflict":
      st.lastSeen = cur.hlc;
      if (unchanged) st.pending = false;
      showConflict(cur);
      break;
  }
  saveState();
  setSync(st.pending ? "pending" : "ok");
}

function applyRemote(cur, reason) {
  st.clock = cur.hlc;
  st.lastSeen = cur.hlc;
  st.pending = false;
  if (pages.length) goTo(cur.page, cur.offset);
  else Object.assign(st, { page: cur.page, offset: cur.offset });
  saveState();
  setSync("ok");
  if (reason !== "open" && cur.page !== undefined) toast(`Synced to page ${cur.page} from ${cur.device || "another device"}`);
}

function onRemote(cur, reason) {
  clock.update(cur.hlc);
  if (same(cur.hlc, st.lastSeen) || same(cur.hlc, st.clock)) {
    st.lastSeen = cur.hlc;
    saveState();
    if (st.pending) flush();
    else setSync("ok");
    return;
  }
  if (conflict) {
    showConflict(cur);
    return;
  }
  if (!st.pending) {
    applyRemote(cur, reason);
    return;
  }
  flush();
}

async function fetchRemote() {
  try {
    const res = await fetch(posURL, { cache: "no-store", credentials: "same-origin" });
    if (res.status === 404) return null;
    if (!res.ok) throw new Error(String(res.status));
    return await res.json();
  } catch (e) {
    setSync("offline");
    return undefined;
  }
}

async function checkRemote(reason) {
  const cur = await fetchRemote();
  if (cur === undefined) return;
  if (cur === null) {
    if (st.pending) flush();
    else setSync("ok");
    return;
  }
  onRemote(cur, reason);
}

function showConflict(cur) {
  if (!conflict) wroteSinceConflict = false;
  conflict = cur;
  $("banner-text").textContent = `On ${cur.device || "another device"} you reached page ${cur.page} (${ago(cur.hlc.wall)}). Here you're on page ${st.page}.`;
  $("banner-jump").textContent = `Jump to ${cur.page}`;
  $("banner-stay").textContent = `Stay on ${st.page}`;
  $("banner").hidden = false;
}

function closeConflict() {
  conflict = null;
  $("banner").hidden = true;
}

$("banner-jump").addEventListener("click", () => {
  const cur = conflict;
  closeConflict();
  if (!cur) return;
  if (!wroteSinceConflict && same(st.lastSeen, cur.hlc) && !st.pending) {
    applyRemote(cur, "open");
  } else {
    goTo(cur.page, cur.offset);
    recordMove(currentPos());
  }
});

$("banner-stay").addEventListener("click", () => {
  closeConflict();
  recordMove(currentPos());
});

function navigate(page) {
  if (!pages.length) return;
  const p = pages[Math.min(pages.length, Math.max(1, page)) - 1];
  viewer.scrollTop = p.el.offsetTop - 8;
}

$("prev").addEventListener("click", () => navigate(currentPos().page - 1));
$("next").addEventListener("click", () => navigate(currentPos().page + 1));
$("goto").addEventListener("submit", (e) => {
  e.preventDefault();
  const n = parseInt($("page").value, 10);
  if (n > 0) navigate(n);
  $("page").blur();
});
$("page").addEventListener("blur", () => showPage(currentPos().page));

function setZoom(z) {
  if (!pages.length) return;
  const pos = currentPos();
  zoom = Math.min(4, Math.max(0.5, z));
  save("gosync.zoom", zoom);
  layout();
  scrollToPos(pos.page, pos.offset);
}
$("zoom-in").addEventListener("click", () => setZoom(zoom * 1.2));
$("zoom-out").addEventListener("click", () => setZoom(zoom / 1.2));

document.addEventListener("keydown", (e) => {
  if (e.target === $("page")) return;
  if (e.key === "ArrowRight") navigate(currentPos().page + 1);
  else if (e.key === "ArrowLeft") navigate(currentPos().page - 1);
  else if ((e.ctrlKey || e.metaKey) && (e.key === "=" || e.key === "+")) {
    e.preventDefault();
    setZoom(zoom * 1.2);
  } else if ((e.ctrlKey || e.metaKey) && e.key === "-") {
    e.preventDefault();
    setZoom(zoom / 1.2);
  }
});

let scrollFrame = 0;
viewer.addEventListener(
  "scroll",
  () => {
    if (scrollFrame || !pages.length) return;
    scrollFrame = requestAnimationFrame(() => {
      scrollFrame = 0;
      onScroll();
    });
  },
  { passive: true },
);

let resizeTimer = 0;
window.addEventListener("resize", () => {
  clearTimeout(resizeTimer);
  resizeTimer = setTimeout(() => setZoom(zoom), 150);
});

document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "hidden") flush();
  else checkRemote("resume");
});
window.addEventListener("pagehide", () => flush());
window.addEventListener("online", () => checkRemote("resume"));
setInterval(() => {
  if (st.pending && !inflight) flush();
}, 30000);

function listen() {
  if (!window.EventSource) return;
  const es = new EventSource("/v1/events");
  let opened = false;
  es.addEventListener("open", () => {
    if (opened) checkRemote("resume");
    opened = true;
  });
  es.addEventListener("position", (e) => {
    try {
      const p = JSON.parse(e.data);
      if (p.path === docPath) onRemote(p, "live");
    } catch {}
  });
}

async function pageSizes() {
  const sizes = [];
  for (let start = 1; start <= pdf.numPages; start += 40) {
    const batch = [];
    for (let i = start; i < Math.min(start + 40, pdf.numPages + 1); i++) {
      batch.push(pdf.getPage(i).then((pg) => pg.getViewport({ scale: 1 })));
    }
    for (const vp of await Promise.all(batch)) sizes.push({ w: vp.width, h: vp.height });
  }
  return sizes;
}

async function open() {
  const name = docPath.split("/").pop();
  $("title").textContent = name;
  document.title = name + " · GoSync";
  setSync(st.pending ? "pending" : "ok");
  const remote = fetchRemote();
  try {
    pdf = await pdfjsLib.getDocument({
      url: fileURL,
      cMapUrl: "/static/pdfjs/cmaps/",
      cMapPacked: true,
      standardFontDataUrl: "/static/pdfjs/standard_fonts/",
      wasmUrl: "/static/pdfjs/wasm/",
    }).promise;
  } catch (e) {
    viewer.innerHTML = "";
    const msg = document.createElement("p");
    msg.className = "error";
    msg.textContent = "Could not open this PDF: " + (e && e.message ? e.message : e);
    viewer.append(msg);
    $("title").textContent = name;
    return;
  }
  $("pages").textContent = "/ " + pdf.numPages;
  const sizes = await pageSizes();
  const observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        const p = entry.target._page;
        p.visible = entry.isIntersecting;
        if (p.visible) render(p);
        else release(p);
      }
    },
    { root: viewer, rootMargin: "150% 0px" },
  );
  const frag = document.createDocumentFragment();
  pages = sizes.map((s, i) => {
    const el = document.createElement("div");
    el.className = "page";
    const num = document.createElement("span");
    num.className = "num";
    num.textContent = i + 1;
    el.append(num);
    const p = { num: i + 1, w: s.w, h: s.h, el, canvas: null, task: null, renderedAt: 0, visible: false };
    el._page = p;
    frag.append(el);
    return p;
  });
  viewer.append(frag);
  layout();
  pages.forEach((p) => observer.observe(p.el));
  goTo(st.page || 1, st.offset || 0);
  const cur = await remote;
  if (cur) onRemote(cur, "open");
  else if (st.pending) flush();
  listen();
  viewer.focus({ preventScroll: true });
}

open();
