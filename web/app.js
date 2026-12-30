// checkdiff web UI client. Talks to the daemon's JSON API using
// the Bearer token stored in localStorage. The token persists
// across page reloads so the user signs in once per browser;
// the "Sign out" button clears it.

const TOKEN_KEY = "checkdiff.token";
const THEME_KEY = "checkdiff.theme";

let sources = [];
let states = {};
let config = {};
let filter = "all";
let query = "";
let running = new Set();
let busy = new Set();
let lastFocus = null;
let drawerMode = null;
let drawerCopyValue = "";
let currentContentItems = [];
let currentMonoClass = "";
let rotatedToken = "";
let contentRequestSeq = 0;
let lastLoadedAt = 0;
let pollErrorShown = "";
let confirmAction = null;
let pollTimer = null;
let bootLoading = false;
let lastOverviewSig = "";
let tabIndicatorReady = false;
let drawerCloseTimer = null;

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));
const body = document.getElementById("sources-body");
const hotKeySearch = document.getElementById("search-input");
const drawer = document.getElementById("drawer");
const drawerContent = document.getElementById("drawer-content");
const backdrop = document.getElementById("backdrop");
const confirmDialog = document.getElementById("confirm-dialog");
const tabs = document.getElementById("filter-tabs");

const ICONS = {
  json: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M8 4H6a2 2 0 0 0-2 2v4a2 2 0 0 1-2 2 2 2 0 0 1 2 2v4a2 2 0 0 0 2 2h2M16 4h2a2 2 0 0 1 2 2v4a2 2 0 0 0 2 2 2 2 0 0 0-2 2v4a2 2 0 0 1-2 2h-2"/></svg>',
  html: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="m8 9-4 3 4 3M16 9l4 3-4 3M13.5 5l-3 14"/></svg>',
  llm: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M12 3v3M12 18v3M3 12h3M18 12h3M5.6 5.6l2.1 2.1M16.3 16.3l2.1 2.1M18.4 5.6l-2.1 2.1M7.7 16.3l-2.1 2.1"/><circle cx="12" cy="12" r="3.5"/></svg>',
  amazon: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M4 7h16l-1.2 12H5.2L4 7Z"/><path d="M8 9c0-3 8-3 8 0"/></svg>',
  track: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M3 7h11v10H3zM14 10h4l3 3v4h-7z"/><circle cx="7" cy="17" r="2"/><circle cx="17" cy="17" r="2"/></svg>',
  git: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="6" cy="5" r="2"/><circle cx="6" cy="19" r="2"/><circle cx="18" cy="8" r="2"/><path d="M6 7v10M18 10c0 4-12 1-12 7"/></svg>',
  costco: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M12 3 3 8l9 5 9-5-9-5ZM3 12l9 5 9-5M3 16l9 5 9-5"/></svg>',
  misc: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M4 6h16v12H4zM8 10h8M8 14h5"/></svg>',
  play: '<svg class="icon" viewBox="0 0 24 24" fill="currentColor"><path d="M8 5.5v13l11-6.5-11-6.5Z"/></svg>',
  pause: '<svg class="icon" viewBox="0 0 24 24" fill="currentColor"><path d="M7 5h3v14H7zM14 5h3v14h-3z"/></svg>',
  close: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="m6 6 12 12M18 6 6 18"/></svg>',
  warn: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><path d="M12 8v5M12 16.5v.2"/><path d="M10.3 4.7 2.8 18a1.6 1.6 0 0 0 1.4 2.4h15.6a1.6 1.6 0 0 0 1.4-2.4L13.7 4.7a1.9 1.9 0 0 0-3.4 0Z"/></svg>',
  check: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round"><path d="m5 12 4 4L19 6"/></svg>',
  info: '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round"><circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 7.5v.2"/></svg>',
  copy: '<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/></svg>',
  trash: '<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3"/></svg>'
};

function esc(s) {
  return String(s == null ? "" : s)
    .replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;").replaceAll("'", "&#39;");
}

const SPIN_SVG = '<svg class="icon" viewBox="0 0 24 24" fill="none" aria-hidden="true"><circle cx="12" cy="12" r="9" stroke="currentColor" stroke-opacity=".25" stroke-width="2.5"/><path d="M21 12a9 9 0 0 0-9-9" stroke="currentColor" stroke-width="2.5" stroke-linecap="round"/></svg>';

function loadingBtnInner(label) {
  return '<span class="load-label">' + esc(label) + '</span>' +
    '<span class="load-ic load-spin" aria-hidden="true">' + SPIN_SVG + '</span>' +
    '<span class="load-ic load-done" aria-hidden="true">' + ICONS.check + '</span>';
}
function copyBtnInner(label) {
  return '<span class="copy-slot"><span class="copy-ic">' + ICONS.copy + '</span><span class="copy-ck">' + ICONS.check + '</span></span>' +
    (label ? '<span class="copy-label">' + esc(label) + '</span>' : '');
}
const sleep = (ms) => new Promise(resolve => setTimeout(resolve, ms));
function cssMs(name, fallback) {
  const v = parseFloat(getComputedStyle(document.documentElement).getPropertyValue(name));
  return Number.isFinite(v) ? v : fallback;
}
function shake(el) {
  if (!el) return;
  el.classList.remove("is-shaking");
  void el.offsetWidth;
  el.classList.add("is-shaking");
  setTimeout(() => el.classList.remove("is-shaking"), 360);
}
async function runWithLoading(btn, task, opts = {}) {
  const showDone = opts.showDone !== false;
  if (!btn) {
    try { await task(); return { ok: true }; } catch (error) { return { ok: false, error }; }
  }
  if (btn.getAttribute("aria-busy") === "true") return { ok: false, skipped: true };
  btn.setAttribute("aria-busy", "true");
  let shownAt = null;
  const reveal = setTimeout(() => {
    if (!btn.isConnected) return;
    btn.dataset.state = "loading";
    shownAt = performance.now();
  }, cssMs("--loading-btn-delay", 300));
  let error = null;
  try { await task(); } catch (err) { error = err; }
  clearTimeout(reveal);
  if (shownAt !== null) {
    const left = cssMs("--loading-btn-min", 500) - (performance.now() - shownAt);
    if (left > 0) await sleep(left);
  }
  if (error) {
    btn.removeAttribute("aria-busy");
    if (btn.isConnected) btn.dataset.state = "idle";
    return { ok: false, error };
  }
  btn.removeAttribute("aria-busy");
  if (showDone && btn.isConnected) {
    btn.dataset.state = "done";
    await sleep(opts.doneHold || 1100);
  }
  if (btn.isConnected) btn.dataset.state = "idle";
  return { ok: true };
}
function overviewSignature(data) {
  const st = (data && data.state && typeof data.state === "object") ? data.state : {};
  const lite = {};
  Object.keys(st).sort().forEach(k => {
    const x = st[k] || {};
    lite[k] = [x.items_count || 0, x.last_added || 0, x.last_removed || 0, x.last_run || "", x.next_run || "", x.last_error || ""];
  });
  return JSON.stringify({
    sources: data.sources || [],
    state: lite,
    defaultInterval: (data.config && data.config.check && data.config.check.interval) || ""
  });
}
function setStatNumber(id, text, value) {
  const el = document.getElementById(id);
  if (!el) return;
  const prev = el.dataset.num;
  if (prev === undefined) {
    el.dataset.num = text; el.dataset.val = String(value);
    el.textContent = text;
    return;
  }
  if (prev === text) { el.dataset.val = String(value); return; }
  const prevVal = Number(el.dataset.val) || 0;
  const dir = value >= prevVal ? "1" : "-1";
  el.dataset.num = text; el.dataset.val = String(value);
  el.classList.remove("is-animating");
  el.style.setProperty("--subtle-dir", dir);
  el.setAttribute("aria-label", text);
  const sameLen = prev.length === text.length;
  el.replaceChildren();
  [...text].forEach((ch, i) => {
    if (!/[0-9]/.test(ch) || (sameLen && prev[i] === ch)) { el.append(ch); return; }
    const slot = document.createElement("span");
    slot.className = "t-subtle-slot";
    if (sameLen && /[0-9]/.test(prev[i])) {
      const old = document.createElement("span");
      old.className = "t-subtle-old"; old.setAttribute("aria-hidden", "true"); old.textContent = prev[i];
      slot.append(old);
    }
    const fresh = document.createElement("span");
    fresh.className = "t-subtle-new"; fresh.textContent = ch;
    slot.append(fresh);
    el.append(slot);
  });
  void el.offsetHeight;
  el.classList.add("is-animating");
}
function captureBodyFocus() {
  const el = document.activeElement;
  if (!el || el === document.body || !body.contains(el)) return null;
  const row = el.closest("tr[data-id]");
  return { id: row ? row.dataset.id : null, action: el.dataset ? el.dataset.action : null, view: el.classList.contains("src-name") };
}
function restoreBodyFocus(f) {
  if (!f || !f.id) return;
  const rows = Array.from(body.querySelectorAll("tr[data-id]")).filter(r => r.dataset.id === f.id);
  for (const row of rows) {
    const target = (f.action && row.querySelector('[data-action="' + f.action + '"]')) || (f.view && row.querySelector(".src-name"));
    if (target) { target.focus({ preventScroll: true }); return; }
  }
}
function skeletonRowsHTML() {
  const row = '<tr class="row skel-row" aria-hidden="true">' +
    '<td class="cell-source"><div class="src"><span class="skel-box"></span><div class="src-copy"><span class="skel-bar" style="width:56%"></span><span class="skel-bar skel-sub" style="width:34%"></span></div></div></td>' +
    '<td class="cell-status"><span class="skel-pill"></span></td>' +
    '<td class="cell-schedule"><span class="skel-bar" style="width:50%"></span><span class="skel-bar skel-sub" style="width:36%"></span></td>' +
    '<td class="cell-change"><span class="skel-pill skel-chip"></span><span class="skel-bar skel-sub" style="width:46%"></span></td>' +
    '<td class="cell-actions"><div class="row-actions"><span class="skel-btn"></span><span class="skel-btn"></span><span class="skel-dot"></span></div></td></tr>';
  return row.repeat(7);
}
function previewSkeletonHTML() {
  return '<div class="preview-skel" aria-hidden="true"><span class="skel-bar" style="width:30%"></span>' +
    '<div class="preview-skel-card"><span class="skel-bar" style="width:62%"></span><span class="skel-bar" style="width:84%"></span><span class="skel-bar" style="width:46%"></span></div></div>' +
    '<span class="sr-only" role="status">Loading current content…</span>';
}
function showCopied(btn) {
  if (!btn) return;
  if (btn._copyTimer) clearTimeout(btn._copyTimer);
  btn.dataset.copied = "true";
  const labelEl = btn.querySelector(".copy-label");
  if (labelEl) {
    if (!btn.dataset.copyLabel) btn.dataset.copyLabel = labelEl.textContent;
    if (labelEl.textContent !== "Copied") {
      labelEl.classList.add("is-swap");
      setTimeout(() => { labelEl.textContent = "Copied"; labelEl.classList.remove("is-swap"); }, cssMs("--copy-text", 180));
    }
  } else {
    if (!btn.dataset.copyAria) btn.dataset.copyAria = btn.getAttribute("aria-label") || "";
    btn.setAttribute("aria-label", "Copied");
  }
  btn._copyTimer = setTimeout(() => {
    btn.dataset.copied = "false";
    if (labelEl) {
      labelEl.classList.add("is-swap");
      setTimeout(() => { labelEl.textContent = btn.dataset.copyLabel || "Copy"; labelEl.classList.remove("is-swap"); }, cssMs("--copy-text", 180));
    } else {
      btn.setAttribute("aria-label", btn.dataset.copyAria || "Copy");
    }
    btn._copyTimer = null;
  }, cssMs("--copy-revert", 1500));
}

function typeClass(type) {
  return ({
    json: "t-json", json_value: "t-json", html: "t-html", page_llm: "t-llm",
    amazon: "t-amazon", track17: "t-track", parcel: "t-track", github_file: "t-git",
    github_trending: "t-git", costco: "t-costco"
  })[type] || "";
}
function typeKey(type) {
  return ({
    json: "json", json_value: "json", html: "html", page_llm: "llm",
    amazon: "amazon", track17: "track", parcel: "track", github_file: "git",
    github_trending: "git", costco: "costco"
  })[type] || "misc";
}
function typeIcon(type) { return ICONS[typeKey(type)] || ICONS.misc; }
function typeIconBig(type) { return '<span class="type-icon ' + typeClass(type) + '">' + typeIcon(type) + "</span>"; }
function isEnabled(src) { return src.enabled !== false; }

function parseDate(v) { if (!v) return null; const d = new Date(v); return isNaN(d.getTime()) ? null : d; }
function relTime(v) {
  const d = parseDate(v); if (!d) return "—";
  const diff = d.getTime() - Date.now();
  const abs = Math.abs(diff);
  let text;
  if (abs < 60000) text = Math.max(1, Math.round(abs / 1000)) + "s";
  else if (abs < 3600000) text = Math.round(abs / 60000) + "m";
  else if (abs < 86400000) {
    const totalMinutes = Math.round(abs / 60000);
    const h = Math.floor(totalMinutes / 60), m = totalMinutes % 60;
    text = h >= 24 ? "1d" : (m ? h + "h " + m + "m" : h + "h");
  }
  else text = Math.round(abs / 86400000) + "d";
  return diff >= 0 ? "in " + text : text + " ago";
}
function isCron(iv) { return /\s/.test(String(iv || "").trim()); }
function intervalLabel(src) {
  const iv = String(src.check_interval || "").trim();
  if (iv) return isCron(iv) ? "cron " + iv : "every " + iv;
  const def = String((config.check && config.check.interval) || "1h").trim();
  return isCron(def) ? "cron " + def : "every " + def;
}
function plural(n, word) { return n + " " + word + (n === 1 ? "" : "s"); }

/* ---------- auth & API ---------- */
function authHeaders() {
  return { "Authorization": "Bearer " + (localStorage.getItem(TOKEN_KEY) || ""), "Content-Type": "application/json" };
}

async function api(path, options = {}) {
  const headers = { ...authHeaders(), ...(options.headers || {}) };
  const resp = await fetch(path, { ...options, headers });
  if (resp.status === 401) {
    localStorage.removeItem(TOKEN_KEY);
    closeDrawer();
    showLogin("Token rejected. Please sign in again.");
    return null;
  }
  if (!resp.ok) {
    const text = await resp.text();
    throw new Error(text.trim() || (resp.status + " " + resp.statusText));
  }
  if (resp.status === 204) return null;
  const text = await resp.text();
  if (!text) return true;
  try { return JSON.parse(text); } catch (_) { return text; }
}

function showLogin(error) {
  bootLoading = false;
  const appEl = document.getElementById("app");
  appEl.hidden = true;
  appEl.classList.remove("is-loading", "has-boot-error");
  const bootErr = document.getElementById("boot-error");
  if (bootErr) bootErr.hidden = true;
  const view = document.getElementById("login-view");
  view.hidden = false;
  const err = document.getElementById("login-error");
  if (error) { err.textContent = error; err.hidden = false; }
  else { err.textContent = ""; err.hidden = true; }
  const input = document.getElementById("token-input");
  setTimeout(() => { if (!view.hidden) input.focus(); }, 0);
}

function showBootLoading() {
  bootLoading = true;
  tabIndicatorReady = false;
  const appEl = document.getElementById("app");
  appEl.classList.remove("has-boot-error", "is-revealed");
  appEl.classList.add("is-loading");
  const contentEl = document.querySelector(".content");
  if (contentEl) contentEl.classList.remove("is-revealed");
  const err = document.getElementById("boot-error");
  if (err) err.hidden = true;
  const addBtn = document.getElementById("add-btn");
  if (addBtn) addBtn.disabled = true;
  document.getElementById("brand-count").textContent = "";
  document.getElementById("live-text").textContent = "Connecting…";
  document.getElementById("table-foot-text").textContent = "Loading sources…";
  document.getElementById("clear-filters").hidden = true;
  document.getElementById("sources-panel").classList.remove("is-empty");
  const ind = document.getElementById("tab-indicator");
  if (ind) ind.style.opacity = "0";
  document.getElementById("boot-status").textContent = "Loading sources…";
  body.innerHTML = skeletonRowsHTML();
}

function revealContent() {
  const contentEl = document.querySelector(".content");
  if (!contentEl) return;
  contentEl.classList.remove("is-revealed");
  void contentEl.offsetWidth;
  contentEl.classList.add("is-revealed");
}

function finishBootLoading() {
  bootLoading = false;
  const appEl = document.getElementById("app");
  appEl.classList.remove("is-loading", "has-boot-error");
  const err = document.getElementById("boot-error");
  if (err) err.hidden = true;
  const addBtn = document.getElementById("add-btn");
  if (addBtn) addBtn.disabled = false;
  document.getElementById("boot-status").textContent = "";
}

function showBootError(message) {
  bootLoading = false;
  const appEl = document.getElementById("app");
  appEl.classList.remove("is-loading");
  appEl.classList.add("has-boot-error");
  body.innerHTML = "";
  document.getElementById("boot-error-text").textContent = message || "The server didn’t answer.";
  document.getElementById("boot-error").hidden = false;
  document.getElementById("boot-status").textContent = "Couldn’t load sources.";
  const addBtn = document.getElementById("add-btn");
  if (addBtn) addBtn.disabled = false;
  document.getElementById("live-text").textContent = "Offline";
  requestAnimationFrame(() => {
    const retry = document.getElementById("boot-retry-btn");
    if (retry) retry.focus({ preventScroll: true });
  });
}

function showApp() {
  document.getElementById("login-view").hidden = true;
  document.getElementById("app").hidden = false;
}

function applyOverview(data) {
  sources = Array.isArray(data.sources) ? data.sources.map(s => ({ ...s })) : [];
  states = (data.state && typeof data.state === "object") ? data.state : {};
  config = (data.config && typeof data.config === "object") ? data.config : {};
}

async function connect(ev) {
  if (ev) ev.preventDefault();
  const input = document.getElementById("token-input");
  const btn = document.getElementById("connect-btn");
  const errEl = document.getElementById("login-error");
  const t = input.value.trim();
  if (!t) { errEl.textContent = "Token cannot be empty"; errEl.hidden = false; shake(errEl); return; }
  errEl.hidden = true;
  const res = await runWithLoading(btn, async () => {
    const resp = await fetch("/api/overview", { headers: { "Authorization": "Bearer " + t } });
    if (resp.status === 401) {
      const e = new Error("Token rejected. Check the token and try again.");
      e.auth = true;
      throw e;
    }
    if (!resp.ok) {
      const text = await resp.text();
      throw new Error(text.trim() || (resp.status + " " + resp.statusText));
    }
    const data = await resp.json();
    localStorage.setItem(TOKEN_KEY, t);
    applyOverview(data);
    finishBootLoading();
    showApp();
    lastOverviewSig = overviewSignature(data);
    render();
    revealContent();
    lastLoadedAt = Date.now();
    startPolling();
    updateLive();
  }, { showDone: false });
  if (!res.ok && !res.skipped) {
    const msg = res.error && res.error.auth ? res.error.message : "Sign-in failed: " + (res.error ? res.error.message : "unknown error");
    errEl.textContent = msg;
    errEl.hidden = false;
    shake(errEl);
  }
}

function logout() {
  localStorage.removeItem(TOKEN_KEY);
  closeDrawer();
  document.getElementById("token-input").value = "";
  document.getElementById("login-error").hidden = true;
  showLogin();
}

let loadSeq = 0;
async function loadAll(opts = {}) {
  if (bootLoading) return false;
  const seq = ++loadSeq;
  try {
    const data = await api("/api/overview");
    if (!data) return false;
    if (seq !== loadSeq || !localStorage.getItem(TOKEN_KEY)) return false;
    const sig = overviewSignature(data);
    const changed = sig !== lastOverviewSig;
    lastOverviewSig = sig;
    if (changed) {
      applyOverview(data);
      const appEl = document.getElementById("app");
      if (appEl.classList.contains("has-boot-error")) {
        finishBootLoading();
        revealContent();
        startPolling();
      }
      render();
    }
    lastLoadedAt = Date.now();
    pollErrorShown = "";
    updateLive();
    return true;
  } catch (err) {
    if (!opts.silent) {
      toast({ kind: "err", title: "Couldn’t refresh", body: err.message });
    } else if (pollErrorShown !== err.message) {
      pollErrorShown = err.message;
      toast({ kind: "err", title: "Connection problem", body: err.message, timeout: 4500 });
    }
    return false;
  }
}

function startPolling() {
  if (pollTimer) clearInterval(pollTimer);
  pollTimer = setInterval(() => {
    if (document.hidden) return;
    if (!localStorage.getItem(TOKEN_KEY)) return;
    loadAll({ silent: true });
  }, 5000);
}

function updateLive() {
  const el = document.getElementById("live-text");
  if (!el) return;
  if (bootLoading) return;
  if (document.getElementById("app").classList.contains("has-boot-error")) return;
  if (!lastLoadedAt) { el.textContent = "Live"; return; }
  const sec = Math.max(0, Math.round((Date.now() - lastLoadedAt) / 1000));
  const rel = sec < 5 ? "just now" : sec < 60 ? sec + "s ago" : Math.round(sec / 60) + "m ago";
  el.textContent = "Live · updated " + rel;
}

/* ---------- rendering ---------- */
function statusOf(src, st) {
  if (running.has(src.id)) return { key: "running", label: "Running…", cls: "run" };
  if (st.last_error) return { key: "error", label: "Error", cls: "err" };
  if (!isEnabled(src)) return { key: "paused", label: "Paused", cls: "paused" };
  if (!st.last_run) return { key: "baseline", label: "Baseline", cls: "baseline" };
  return { key: "active", label: "Active", cls: "ok" };
}
function pillHTML(status) {
  if (status.key === "running") return '<span class="pill run"><span class="dot"></span>' + status.label + "</span>";
  if (status.key === "paused") return '<span class="pill paused">' + ICONS.pause.replace('class="icon"', 'class="icon" style="width:11px;height:11px"') + status.label + "</span>";
  if (status.key === "error") return '<span class="pill err"><span class="dot"></span>' + status.label + "</span>";
  if (status.key === "baseline") return '<span class="pill baseline"><span class="dot"></span>' + status.label + "</span>";
  return '<span class="pill ok"><span class="dot"></span>' + status.label + "</span>";
}

function counts() {
  const active = sources.filter(s => isEnabled(s)).length;
  const paused = sources.length - active;
  const errors = sources.filter(s => (states[s.id] || {}).last_error).length;
  return { all: sources.length, active, paused, errors };
}
function renderSummary() {
  const enabledSources = sources.filter(isEnabled);
  const active = enabledSources.length;
  const paused = sources.length - active;
  const items = sources.reduce((sum, s) => sum + ((states[s.id] || {}).items_count || 0), 0);
  const added = enabledSources.reduce((sum, s) => sum + ((states[s.id] || {}).last_added || 0), 0);
  const removed = enabledSources.reduce((sum, s) => sum + ((states[s.id] || {}).last_removed || 0), 0);
  const changed = enabledSources.filter(s => { const st = states[s.id] || {}; return (st.last_added || 0) || (st.last_removed || 0); }).length;
  const types = new Set(sources.map(s => s.type).filter(Boolean)).size;
  const errors = sources.filter(s => (states[s.id] || {}).last_error).length;
  document.getElementById("brand-count").textContent = plural(sources.length, "source");
  setStatNumber("stat-active", String(active), active);
  document.getElementById("stat-total").textContent = "/ " + sources.length + " total";
  document.getElementById("stat-paused").textContent = paused + " paused";
  setStatNumber("stat-items", items.toLocaleString("en-US"), items);
  document.getElementById("stat-types").textContent = "across " + plural(types, "source type");
  setStatNumber("stat-added", "+" + added, added);
  setStatNumber("stat-removed", "−" + removed, removed);
  document.getElementById("stat-changed").textContent = plural(changed, "source") + " changed";
  const health = document.getElementById("stat-health");
  const healthLine = document.getElementById("stat-health-line");
  if (!sources.length) {
    health.textContent = "No sources";
    health.className = "stat-value num";
    healthLine.textContent = "Add a source to start checking";
  } else if (errors === 0) {
    health.textContent = "All clear";
    health.className = "stat-value num ok";
    healthLine.textContent = "0 errors · " + plural(sources.length, "source");
  } else {
    health.textContent = errors === 1 ? "1 issue" : errors + " issues";
    health.className = "stat-value num danger";
    healthLine.textContent = plural(errors, "error") + " · " + plural(sources.length, "source");
  }
}

function renderTabs() {
  if (bootLoading) return;
  const c = counts();
  $$(".tab", tabs).forEach(btn => {
    const f = btn.dataset.filter;
    btn.setAttribute("aria-selected", f === filter ? "true" : "false");
    const count = btn.querySelector(".tab-count");
    if (count) count.textContent = c[f];
  });
  const selected = tabs.querySelector('.tab[aria-selected="true"]');
  const panel = document.getElementById("sources-panel");
  if (selected && panel) panel.setAttribute("aria-labelledby", selected.id);
  requestAnimationFrame(() => updateTabIndicator(true));
}
function updateTabIndicator(animate = true) {
  const ind = document.getElementById("tab-indicator");
  if (!ind) return;
  const active = tabs.querySelector('.tab[aria-selected="true"]');
  if (!active) { ind.style.opacity = "0"; return; }
  const snap = !animate || !tabIndicatorReady;
  if (snap) ind.style.transition = "none";
  ind.style.opacity = "1";
  ind.style.width = active.offsetWidth + "px";
  ind.style.transform = "translateX(" + active.offsetLeft + "px)";
  if (snap) {
    void ind.offsetWidth;
    ind.style.transition = "";
    tabIndicatorReady = true;
  }
}

function filteredSources() {
  const q = query.trim().toLowerCase();
  return sources.filter(src => {
    const st = states[src.id] || {};
    if (filter === "active" && !isEnabled(src)) return false;
    if (filter === "paused" && isEnabled(src)) return false;
    if (filter === "errors" && !st.last_error) return false;
    if (q) {
      const hay = [src.name, src.id, src.type, src.url].filter(Boolean).join(" ").toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
}

function changeHTML(src, st) {
  const added = st.last_added || 0;
  const removed = st.last_removed || 0;
  const single = ["json_value", "amazon", "page_llm"].includes(src.type);
  let chips;
  if (single && (added || removed)) {
    chips = '<span class="chip changed" title="Value changed in the last check">Changed</span>';
  } else if (added || removed) {
    chips = (added ? '<span class="chip add" title="' + added + ' added in the last check">+' + added + "</span>" : "") +
            (removed ? '<span class="chip rem" title="' + removed + ' removed in the last check">−' + removed + "</span>" : "");
  } else {
    chips = '<span class="chip neutral">No change</span>';
  }
  const items = st.items_count || 0;
  const sub = plural(items, "item");
  return '<div class="change">' + chips + '</div><div class="change-sub">' + esc(sub) + "</div>";
}

function renderRows() {
  if (bootLoading) return;
  const list = filteredSources();
  const wrap = document.getElementById("sources-panel");
  if (wrap) wrap.classList.toggle("is-empty", !sources.length);
  if (!sources.length) {
    body.innerHTML = '<tr class="empty-row"><td colspan="5"><div class="empty-state">' +
      '<strong>No sources yet</strong><span>Add your first source to start watching for changes.</span></div></td></tr>';
    return;
  }
  if (!list.length) {
    body.innerHTML = '<tr class="empty-row"><td colspan="5"><div class="empty-state">' +
      '<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="11" cy="11" r="6.5"/><path d="m16 16 4.5 4.5"/></svg>' +
      '<strong>No sources match</strong><span>' + (query ? "Nothing matches “" + esc(query) + "”." : "Try another filter.") + "</span>" +
      '<button class="btn sm" data-action="clear-filters">Clear filters</button></div></td></tr>';
    return;
  }
  body.innerHTML = list.map(src => {
    const st = states[src.id] || {};
    const status = statusOf(src, st);
    const enabled = isEnabled(src);
    const isRunning = running.has(src.id);
    const isToggling = busy.has("toggle:" + src.id);
    const nxt = parseDate(st.next_run);
    const scheduleMain = !enabled ? "Paused" : (!nxt ? "—" : (nxt.getTime() <= Date.now() ? "due now" : relTime(st.next_run)));
    const scheduleSub = intervalLabel(src);
    const runBtn = st.last_error ? "" : '<button class="btn sm run-btn loading-btn" data-action="run" data-state="' + (isRunning ? "loading" : "idle") + '"' + (isRunning ? ' aria-busy="true"' : "") + ">" + loadingBtnInner("Run") + "</button>";
    const toggleBtn = '<button class="btn sm" data-action="toggle" title="' + (enabled ? "Pause scheduled checks" : "Resume scheduled checks") + '"' + (isToggling ? " disabled" : "") + ">" +
      (enabled ? ICONS.pause + "Pause" : ICONS.play + "Resume") + "</button>";
    const deleteBtn = '<button class="icon-btn danger-icon" data-action="delete" aria-label="Delete ' + esc(src.name || src.id) + '" title="Delete source">' + ICONS.trash + "</button>";
    const row = '<tr class="row' + (!enabled ? " paused-row" : "") + '" data-id="' + esc(src.id) + '">' +
      '<td class="cell-source"><div class="src">' +
        '<span class="type-icon ' + typeClass(src.type) + '">' + typeIcon(src.type) + "</span>" +
        '<div class="src-copy">' +
          '<button class="src-name" data-action="view" title="' + esc((src.name || src.id) + " — open details") + '">' + esc(src.name || src.id) + "</button>" +
          '<div class="src-sub"><span class="id">' + esc(src.id) + '</span><span class="type-tag">' + esc(src.type || "—") + "</span>" +
          (src.url ? '<span class="src-url">' + esc(src.url) + "</span>" : "") + "</div>" +
        "</div></div></td>" +
      '<td class="cell-status">' + pillHTML(status) + "</td>" +
      '<td class="cell-schedule"><div class="sched-main num">' + esc(scheduleMain) + '</div><div class="sched-sub">' + esc(scheduleSub) + "</div></td>" +
      '<td class="cell-change">' + changeHTML(src, st) + "</td>" +
      '<td class="cell-actions"><div class="row-actions">' + runBtn + toggleBtn + deleteBtn + "</div></td>" +
    "</tr>";
    const errorRow = st.last_error ? '<tr class="error-row" data-id="' + esc(src.id) + '"><td colspan="5">' +
      '<div class="error-box">' + ICONS.warn +
      '<div><strong>Check failed' + (st.last_run ? " " + esc(relTime(st.last_run)) : "") + '</strong><span>' + esc(st.last_error) + "</span></div>" +
      '<div class="error-actions"><button class="btn sm run-btn loading-btn" data-action="run" data-state="idle"' + (isRunning ? " disabled" : "") + ">" + loadingBtnInner("Run again") + "</button></div>" +
      "</div></td></tr>" : "";
    return row + errorRow;
  }).join("");
}

function renderTableFoot() {
  if (bootLoading) return;
  const total = sources.length;
  const shown = filteredSources().length;
  const foot = document.getElementById("table-foot-text");
  const clear = document.getElementById("clear-filters");
  if (shown !== total) foot.textContent = "Showing " + shown + " of " + total + " sources";
  else foot.textContent = plural(total, "source");
  clear.hidden = !(filter !== "all" || query.trim() !== "");
}

function render() {
  if (document.getElementById("app").hidden) return;
  if (bootLoading) return;
  const focus = captureBodyFocus();
  renderSummary();
  renderTabs();
  renderRows();
  renderTableFoot();
  restoreBodyFocus(focus);
}

/* ---------- toasts ---------- */
function toast(opts) {
  const wrap = document.getElementById("toasts");
  while (wrap.children.length >= 3) wrap.removeChild(wrap.firstElementChild);
  const el = document.createElement("div");
  el.className = "toast " + (opts.kind || "info");
  const icon = opts.kind === "ok" ? ICONS.check : opts.kind === "err" ? ICONS.warn : ICONS.info;
  el.innerHTML = '<span class="badge">' + icon + "</span>" +
    '<div class="toast-copy"><div class="toast-title">' + esc(opts.title || "") + "</div>" +
    (opts.body ? '<div class="toast-body">' + esc(opts.body) + "</div>" : "") + "</div>" +
    (opts.actionLabel ? '<button class="toast-action" type="button">' + esc(opts.actionLabel) + "</button>" : "") +
    '<button class="toast-close" type="button" aria-label="Dismiss">' + ICONS.close + "</button>";
  const remove = () => {
    if (el.classList.contains("hide")) return;
    el.classList.add("hide");
    setTimeout(() => el.remove(), cssMs("--toast-close", 250) + 20);
  };
  let timer = null;
  const arm = () => { clearTimeout(timer); timer = setTimeout(remove, opts.timeout || 5500); };
  el.querySelector(".toast-close").addEventListener("click", remove);
  const action = el.querySelector(".toast-action");
  if (action) action.addEventListener("click", () => { remove(); if (opts.onAction) opts.onAction(); });
  el.addEventListener("mouseenter", () => clearTimeout(timer));
  el.addEventListener("mouseleave", arm);
  wrap.appendChild(el);
  requestAnimationFrame(() => el.classList.add("show"));
  arm();
  return el;
}

/* ---------- clipboard ---------- */
async function copyText(text, label, btn) {
  if (!text) return;
  try {
    if (navigator.clipboard && window.isSecureContext) await navigator.clipboard.writeText(text);
    else {
      const ta = document.createElement("textarea");
      ta.value = text; ta.style.position = "fixed"; ta.style.opacity = "0";
      document.body.appendChild(ta); ta.select();
      try { document.execCommand("copy"); } catch (_) {}
      ta.remove();
    }
    showCopied(btn || null);
    toast({ kind: "ok", title: label || "Copied to clipboard", timeout: 2500 });
  } catch (err) {
    toast({ kind: "err", title: "Couldn’t copy", body: String(err && err.message ? err.message : err) });
  }
}

/* ---------- confirm dialog ---------- */
function showConfirm(opts) {
  document.getElementById("confirm-title").textContent = opts.title || "Confirm";
  document.getElementById("confirm-text").textContent = opts.text || "";
  const btn = document.getElementById("confirm-btn");
  btn.textContent = opts.confirmLabel || "Confirm";
  btn.className = "btn " + (opts.danger === false ? "primary" : "danger");
  confirmAction = opts.onConfirm || null;
  confirmDialog.returnValue = "";
  confirmDialog.showModal();
}
confirmDialog.addEventListener("close", () => {
  const fn = confirmAction;
  confirmAction = null;
  if (confirmDialog.returnValue === "confirm" && fn) fn();
});

/* ---------- source actions ---------- */
function setRowStatus(id, runningNow) {
  const row = Array.from(body.querySelectorAll("tr.row[data-id]")).find(r => r.dataset.id === id);
  if (!row) return;
  const cell = row.querySelector(".cell-status");
  if (!cell) return;
  if (runningNow) {
    cell.innerHTML = pillHTML({ key: "running", label: "Running…", cls: "run" });
  } else {
    const src = sources.find(s => s.id === id) || { id };
    cell.innerHTML = pillHTML(statusOf(src, states[id] || {}));
  }
}

async function runSource(id, btn) {
  if (running.has(id)) return;
  const src = sources.find(s => s.id === id);
  if (!src) return;
  const target = btn || Array.from(document.querySelectorAll("#sources-body .run-btn")).find(b => {
    const row = b.closest("tr[data-id]");
    return row && row.dataset.id === id && b.offsetParent !== null;
  });
  if (target && target.getAttribute("aria-busy") === "true") return;
  running.add(id);
  setRowStatus(id, true);
  const res = await runWithLoading(target, async () => {
    const out = await api("/api/sources/" + encodeURIComponent(id) + "/run", { method: "POST" });
    if (out === null) throw new Error("Signed out");
    await sleep(700);
  }, { showDone: true, doneHold: 1000 });
  running.delete(id);
  if (!res.ok && !res.skipped) {
    toast({ kind: "err", title: "Couldn’t run source", body: res.error && res.error.message ? res.error.message : "Request failed" });
    await loadAll({ silent: true });
    render();
    return;
  }
  if (res.skipped) { render(); return; }
  await loadAll({ silent: true });
  render();
  toast({ kind: "ok", title: "Check triggered", body: src.name || id, timeout: 3200 });
}

async function toggleEnabled(id) {
  if (busy.has("toggle:" + id)) return;
  const src = sources.find(s => s.id === id);
  if (!src) return;
  const nextEnabled = !isEnabled(src);
  busy.add("toggle:" + id);
  render();
  try {
    const res = await api("/api/sources/" + encodeURIComponent(id), {
      method: "PUT",
      body: JSON.stringify({ ...src, enabled: nextEnabled })
    });
    if (res === null && !localStorage.getItem(TOKEN_KEY)) return;
    await loadAll({ silent: true });
    render();
    toast({ kind: "ok", title: nextEnabled ? "Source resumed" : "Source paused", body: src.name || id, timeout: 3200 });
  } catch (err) {
    toast({ kind: "err", title: "Couldn’t update source", body: err.message });
  } finally {
    busy.delete("toggle:" + id);
    render();
  }
}

function confirmDelete(src) {
  showConfirm({
    title: "Delete source?",
    text: "“" + (src.name || src.id) + "” will be removed from the config and its baseline state deleted. You can undo this right after.",
    confirmLabel: "Delete source",
    onConfirm: () => performDelete(src)
  });
}

async function performDelete(src) {
  const snapshot = JSON.parse(JSON.stringify(src));
  try {
    const res = await api("/api/sources/" + encodeURIComponent(src.id), { method: "DELETE" });
    if (res === null && !localStorage.getItem(TOKEN_KEY)) return;
    await loadAll({ silent: true });
    render();
    toast({
      kind: "info", title: "Source deleted", body: snapshot.name || snapshot.id, actionLabel: "Undo", timeout: 6500,
      onAction: async () => {
        try {
          const restored = await api("/api/sources", { method: "POST", body: JSON.stringify(snapshot) });
          if (restored === null && !localStorage.getItem(TOKEN_KEY)) return;
          await loadAll({ silent: true });
          render();
          toast({ kind: "ok", title: "Source restored", body: snapshot.name || snapshot.id, timeout: 2800 });
        } catch (err) {
          toast({ kind: "err", title: "Couldn’t restore source", body: err.message });
        }
      }
    });
  } catch (err) {
    toast({ kind: "err", title: "Couldn’t delete source", body: err.message });
  }
}

/* ---------- modal helpers ---------- */
function setBackgroundInert(on) {
  const appEl = document.getElementById("app");
  const loginEl = document.getElementById("login-view");
  if ("inert" in appEl) {
    appEl.inert = on;
    if (loginEl) loginEl.inert = on;
  } else if (on) {
    appEl.setAttribute("aria-hidden", "true");
  } else {
    appEl.removeAttribute("aria-hidden");
  }
  document.body.classList.toggle("modal-open", on);
}
function showDrawer(html, mode) {
  if (drawerCloseTimer) { clearTimeout(drawerCloseTimer); drawerCloseTimer = null; }
  lastFocus = document.activeElement;
  drawerContent.innerHTML = html;
  drawerMode = mode;
  drawer.classList.toggle("narrow", !!(mode && (mode.type === "settings" || (mode.type === "source" && !mode.id))));
  drawer.classList.remove("is-closing");
  drawer.classList.add("open");
  drawer.setAttribute("aria-hidden", "false");
  backdrop.classList.add("open");
  setBackgroundInert(true);
  requestAnimationFrame(() => {
    const bodyEl = drawerContent.querySelector(".drawer-body");
    if (bodyEl) bodyEl.scrollTop = 0;
    const target = drawerContent.querySelector("[data-autofocus]") || drawerContent.querySelector(".drawer-close") || drawerContent.querySelector('button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])');
    if (target) target.focus({ preventScroll: true });
  });
}
function closeDrawer() {
  if (!drawer.classList.contains("open") && !drawer.classList.contains("is-closing")) return;
  contentRequestSeq++;
  const wasOpen = drawer.classList.contains("open");
  drawer.classList.remove("open");
  if (wasOpen) drawer.classList.add("is-closing");
  backdrop.classList.remove("open");
  drawerMode = null;
  currentContentItems = [];
  setBackgroundInert(false);
  const toFocus = lastFocus;
  lastFocus = null;
  if (toFocus && typeof toFocus.focus === "function" && toFocus.isConnected) toFocus.focus({ preventScroll: true });
  if (drawerCloseTimer) clearTimeout(drawerCloseTimer);
  drawerCloseTimer = setTimeout(() => {
    drawerCloseTimer = null;
    if (!drawer.classList.contains("open")) {
      drawer.classList.remove("is-closing");
      drawer.setAttribute("aria-hidden", "true");
    }
  }, cssMs("--modal-close-dur", 150) + 30);
}
backdrop.addEventListener("click", closeDrawer);

function buildContentPreview(src, c, loadError) {
  const st = states[src.id] || {};
  drawerCopyValue = "";
  currentContentItems = [];
  currentMonoClass = "";
  let html = "";
  if (st.last_error) {
    html += '<div class="error-box">' + ICONS.warn +
      '<div><strong>Check failed ' + esc(st.last_run ? relTime(st.last_run) : "") + '</strong><span>' + esc(st.last_error) + "</span></div>" +
      '<div class="error-actions"><button type="button" class="btn sm" data-daction="drawer-run">Run again</button></div></div>';
  }
  if (loadError) {
    html += '<div class="error-box">' + ICONS.warn +
      '<div><strong>Couldn’t load current content</strong><span>' + esc(loadError) + "</span></div>" +
      '<div class="error-actions"><button type="button" class="btn sm" data-daction="reload-content">Try again</button></div></div>';
    return html;
  }
  const t = src.type;
  if (t === "json_value") {
    const value = (c && c.value) || "";
    drawerCopyValue = value;
    html += '<div class="value-card"><div class="value-head"><span class="mini-label">Current value</span><button type="button" class="btn sm ghost copy-btn" data-daction="copy-value">' + copyBtnInner("Copy") + '</button></div>' +
      '<div class="value-text">' + esc(value || "(empty)") + "</div>" +
      '<div class="value-meta">Path: ' + esc(src.path || "?") + "</div></div>" +
      '<p class="hint">Single-value source. A notification fires with the old → new value whenever this changes.</p>';
  } else if (t === "amazon") {
    const value = (c && c.value) || "";
    drawerCopyValue = value;
    const m = /Step (\d+) of (\d+) \((\d+)%\)/.exec(value);
    if (m) {
      const step = Number(m[1]), of = Number(m[2]), pct = Number(m[3]);
      html += '<div class="value-card"><div class="value-head"><span class="mini-label">Shipment status</span><button type="button" class="btn sm ghost copy-btn" data-daction="copy-value">' + copyBtnInner("Copy") + '</button></div>' +
        '<div class="value-text small">' + esc(value) + "</div>" +
        '<div class="progress" aria-label="' + pct + '% along"><span style="width:' + Math.max(0, Math.min(100, pct)) + '%"></span></div>' +
        '<div class="value-meta">Step ' + step + " of " + of + " · " + pct + "%</div></div>" +
        '<p class="hint">A notification fires when the status or progress changes.</p>';
    } else {
      html += '<div class="value-card"><div class="value-head"><span class="mini-label">Amazon value</span><button type="button" class="btn sm ghost copy-btn" data-daction="copy-value">' + copyBtnInner("Copy") + '</button></div>' +
        '<div class="value-text small">' + esc(value || "(no content yet)") + "</div></div>" +
        '<p class="hint">Amazon shipment/product page. A notification fires when the status or availability changes.</p>';
    }
  } else if (t === "page_llm") {
    const value = (c && c.value) || "";
    drawerCopyValue = value;
    html += '<div class="value-card"><div class="value-head"><span class="mini-label">Watched page text</span><button type="button" class="btn sm ghost copy-btn" data-daction="copy-value">' + copyBtnInner("Copy") + '</button></div>' +
      '<pre class="page-text">' + esc(value || "(no content yet — first run hasn’t completed)") + "</pre>" +
      '<div class="value-meta">Selector: ' + esc(src.selector || "main") + " · summarized on change</div></div>" +
      '<p class="hint">On change, the LLM summarizes old vs new into a 2–3 sentence notification. Boilerplate-only edits stay quiet.</p>';
  } else if (t === "github_file") {
    const commit = c && c.commit;
    if (commit) {
      const msg = (commit.commit && commit.commit.message) || "(no message)";
      const author = (commit.commit && commit.commit.author && commit.commit.author.name) || "unknown";
      const date = (commit.commit && commit.commit.author && commit.commit.author.date) || "";
      const sha = (commit.sha || "").slice(0, 7);
      const url = commit.html_url || "#";
      html += '<div class="commit-card">' +
        '<div class="mini-label">Last commit</div>' +
        '<pre class="commit-msg">' + esc(msg) + "</pre>" +
        '<div class="commit-meta"><span>' + esc(author) + '</span><span>·</span><span>' + esc(date ? relTime(date) : "") + '</span><span>·</span>' +
        '<a href="' + esc(url) + '" target="_blank" rel="noopener">' + esc(sha) + "</a></div></div>";
    }
    const fp = (c && c.items && c.items[0] && c.items[0].id) || "(none)";
    drawerCopyValue = fp;
    html += '<div class="fingerprint"><span class="mini-label">Fingerprint</span><code>' + esc(fp) + '</code><button type="button" class="btn sm ghost copy-btn copy-only" data-daction="copy-value" aria-label="Copy fingerprint">' + copyBtnInner("") + "</button></div>" +
      '<p class="hint">The git blob SHA is the diff key — a notification fires when the file content changes.</p>';
  } else {
    const items = (c && Array.isArray(c.items)) ? c.items : [];
    currentContentItems = items;
    currentMonoClass = ["json", "github_trending", "track17", "parcel"].includes(t) ? " mono" : " normal";
    html += '<div class="drawer-search"><label class="search" aria-label="Filter items">' +
      '<svg class="icon icon-sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><circle cx="11" cy="11" r="6.5"/><path d="m16 16 4.5 4.5"/></svg>' +
      '<input id="content-filter" type="search" placeholder="Filter ' + items.length + ' items…" autocomplete="off"></label></div>' +
      '<div class="drawer-list-meta" id="content-count"></div>' +
      '<div class="mini-list" id="content-list"></div>';
  }
  return html;
}

function renderContentList() {
  const listEl = document.getElementById("content-list");
  const countEl = document.getElementById("content-count");
  if (!listEl || !countEl) return;
  const q = (document.getElementById("content-filter")?.value || "").trim().toLowerCase();
  const total = currentContentItems.length;
  const matches = q ? currentContentItems.filter(it => String(it.title || it.id || "").toLowerCase().includes(q)) : currentContentItems;
  const limit = 150;
  const shown = matches.slice(0, limit);
  if (!total) {
    countEl.textContent = "0 items";
    listEl.innerHTML = '<div class="mini-empty">No items tracked yet — first run hasn’t completed.</div>';
    return;
  }
  if (!matches.length) {
    countEl.textContent = "0 of " + total + " items";
    listEl.innerHTML = '<div class="mini-empty">No items match “' + esc(q) + "”.</div>";
    return;
  }
  const itemWord = total === 1 ? "item" : "items";
  countEl.textContent = q ? (matches.length + " of " + total + " " + itemWord) : (total + " " + itemWord + (total > limit ? " · showing first " + limit + " · type to filter" : ""));
  listEl.innerHTML = shown.map((it, i) =>
    '<div class="mini-item" title="' + esc(it.title || it.id || "") + '">' +
    '<span class="idx">' + String(i + 1).padStart(2, "0") + "</span>" +
    '<span class="name' + currentMonoClass + '">' + esc(it.title || it.id || "") + "</span></div>"
  ).join("");
}

/* ---------- source form ---------- */
const TYPE_OPTIONS = [
  ["json", "json — items from a JSON API"],
  ["html", "html — CSS-selected page elements"],
  ["github_file", "github_file — file in a GitHub repo"],
  ["json_value", "json_value — single JSON field"],
  ["amazon", "amazon — shipment or product page"],
  ["github_trending", "github_trending — trending digest"],
  ["page_llm", "page_llm — page summarized by LLM"],
  ["nfvl", "nfvl — esportsdesk team schedule"],
  ["costco", "costco — Costco search catalog"],
  ["parcel", "parcel — eTower shipment tracking"],
  ["track17", "track17 — 17TRACK buyer account"]
];
const TYPE_FIELDS = {
  github_file: [["owner", "owner", "e.g. anomalyco"], ["repo", "repo", "e.g. opencode"], ["ref", "ref", "HEAD"], ["path", "path", "path inside the repo"]],
  html: [["selector", "selector", "h1, title, or li.attachedfile"]],
  json: [["items_path", "items_path", "default data"], ["id_field", "id_field", "default id"], ["title_field", "title_field", "default name"], ["link_field", "link_field", "optional per-item URL field"]],
  json_value: [["path", "path", "dot path, e.g. body.button_status.notification"]],
  amazon: [["cookies", "cookies", "Cookie header value (only for tracking pages)"], ["referer", "referer", "optional Referer"]],
  github_trending: [["forget_after", "forget_after", "default 720h"]],
  page_llm: [["selector", "selector", "default main"], ["llm_model", "llm_model", "blank = global model"], ["prompt", "prompt", "optional extra instruction for the summarizer", "textarea"]],
  nfvl: [["league_id", "league_id", "e.g. 6972"], ["team_id", "team_id", "e.g. 677054"], ["client_id", "client_id", "default 2768"]],
  costco: [],
  parcel: [["tracking_no", "tracking_no", "comma or newline separated numbers"], ["server_name", "server_name", "default shipper.ubismartparcel.com"]],
  track17: [["cookies", "cookies", "logged-in .17track.net Cookie header"]]
};
const TYPE_HINTS = {
  parcel: "tracking_no holds the shipment number(s). Each new scan notifies; link is where the notification clicks through.",
  track17: "Watches every parcel in a 17TRACK buyer account. Cookies are the logged-in admin.17track.net Cookie header.",
  page_llm: "Selector defaults to main. On change, the LLM summarizes old vs new into a 2–3 sentence notification.",
  github_trending: "One digest across daily, weekly and monthly windows. Repos not seen for forget_after (default 720h) are forgotten.",
  nfvl: "esportsdesk league + team IDs from stats_1team.cfm links. URL is optional for the canonical schedule.",
  amazon: "Tracking pages need the Cookie header from your browser. Product stock pages work anonymously.",
  costco: "Paste a Costco search URL. Tracks typeahead suggestions for its keyword.",
  json: "items_path locates the array; id_field and title_field pick the stable identifier and display name."
};
const ALL_TYPE_FIELD_NAMES = Array.from(new Set(Object.values(TYPE_FIELDS).flat().map(f => f[0])));

function fieldHTML(name, label, value, placeholder, kind) {
  const val = esc(value == null ? "" : value);
  if (kind === "textarea") {
    return '<label class="field">' + esc(label) + '<textarea name="' + esc(name) + '" id="tf-' + esc(name) + '" placeholder="' + esc(placeholder || "") + '">' + val + "</textarea></label>";
  }
  return '<label class="field">' + esc(label) + '<input name="' + esc(name) + '" id="tf-' + esc(name) + '" value="' + val + '" placeholder="' + esc(placeholder || "") + '" autocomplete="off" spellcheck="false"></label>';
}
function typeFieldsHTML(type, values) {
  const fields = TYPE_FIELDS[type] || [];
  let html = fields.map(f => fieldHTML(f[0], f[1], values && values[f[0]], f[2], f[3])).join("");
  const hint = TYPE_HINTS[type];
  if (hint) html += '<p class="hint">' + esc(hint) + "</p>";
  if (!fields.length && hint) html = '<p class="hint">' + esc(hint) + "</p>";
  if (!fields.length && !hint) html = '<p class="hint">No type-specific fields.</p>';
  return html;
}
function sourceFormFieldsHTML(s, isEdit) {
  const typeOptions = TYPE_OPTIONS.map(([v, label]) => '<option value="' + esc(v) + '"' + ((s.type || "json") === v ? " selected" : "") + ">" + esc(label) + "</option>").join("");
  return '<div class="form-error" id="form-error" role="alert" hidden></div>' +
    '<section class="form-section"><h3>Basics</h3>' +
      '<label class="field">Name<input id="f-name" value="' + esc(s.name || "") + '" placeholder="Human-friendly name" autocomplete="off"' + (isEdit ? "" : " data-autofocus") + "></label>" +
      '<label class="field">ID<input id="f-id" value="' + esc(s.id || "") + '" placeholder="stable-url-safe-slug" autocomplete="off" spellcheck="false"' + (isEdit ? " readonly" : "") + "></label>" +
      '<label class="field">Type<select id="f-type">' + typeOptions + "</select></label>" +
      '<label class="field">URL<input id="f-url" value="' + esc(s.url || "") + '" placeholder="https://example.com/page" autocomplete="off" spellcheck="false"></label>' +
      '<p class="hint">Placeholders: <code>{{.UnixMilli}}</code> <code>{{.Unix}}</code> <code>{{.ISO}}</code> <code>{{.Date}}</code> <code>{{.UUID}}</code></p>' +
    "</section>" +
    '<section class="form-section"><h3>Routing &amp; schedule</h3>' +
      '<label class="field">Link<input id="f-link" value="' + esc(s.link || "") + '" placeholder="static click target for notifications" autocomplete="off" spellcheck="false"></label>' +
      '<label class="field">ntfy topic<input id="f-topic" value="' + esc(s.topic || "") + '" placeholder="blank = global topic" autocomplete="off"></label>' +
      '<label class="field">Interval<input id="f-interval" value="' + esc(s.check_interval || "") + '" placeholder="e.g. 30m or 0 */6 * * * (blank = global default)" autocomplete="off"></label>' +
      '<p class="hint">Accepts a duration (<code>30m</code>, <code>1h</code>) or a 5-field cron expression (<code>0 */6 * * *</code>).</p>' +
    "</section>" +
    '<section class="form-section"><h3>Behavior</h3>' +
      '<label class="check-field"><input type="checkbox" id="f-enabled"' + (isEnabled(s) ? " checked" : "") + "><span>Enabled<small>Include this source in scheduled checks</small></span></label>" +
      '<label class="check-field"><input type="checkbox" id="f-ignore"' + (s.ignore_removals ? " checked" : "") + "><span>Ignore removals<small>Removal-only diffs stay quiet; mixed diffs notify additions only</small></span></label>" +
      '<label class="check-field"><input type="checkbox" id="f-hide"' + (s.hide_source ? " checked" : "") + "><span>Hide source URL<small>Omit the Source: &lt;url&gt; trailer from notification bodies</small></span></label>" +
    "</section>" +
    '<section class="form-section"><h3>Type-specific fields</h3><div id="type-fields">' + typeFieldsHTML(s.type || "json", s) + "</div></section>";
}
function collectSourceForm(existing) {
  const val = id => (document.getElementById(id)?.value || "").trim();
  const data = existing ? JSON.parse(JSON.stringify(existing)) : {};
  ALL_TYPE_FIELD_NAMES.forEach(name => { delete data[name]; });
  data.id = val("f-id");
  data.name = val("f-name");
  data.type = val("f-type");
  data.url = val("f-url");
  data.link = val("f-link");
  data.topic = val("f-topic");
  data.check_interval = val("f-interval");
  data.enabled = document.getElementById("f-enabled")?.checked !== false;
  data.ignore_removals = !!document.getElementById("f-ignore")?.checked;
  data.hide_source = !!document.getElementById("f-hide")?.checked;
  const type = data.type;
  const fields = TYPE_FIELDS[type] || [];
  fields.forEach(f => {
    const name = f[0];
    const el = document.getElementById("tf-" + name);
    if (!el) return;
    const v = el.value.trim();
    if (v === "") return;
    if (["league_id", "team_id", "client_id"].includes(name)) {
      const n = parseInt(v, 10);
      if (!isNaN(n)) data[name] = n;
    } else {
      data[name] = v;
    }
  });
  if (type === "json_value" && data.path === undefined) data.path = "";
  return data;
}
function attachSourceForm(existing) {
  const form = document.getElementById("source-form");
  if (!form) return;
  const isEdit = !!existing;
  form.addEventListener("change", (e) => {
    if (e.target && e.target.id === "f-type") {
      const newType = e.target.value;
      const values = (existing && existing.type === newType) ? existing : {};
      document.getElementById("type-fields").innerHTML = typeFieldsHTML(newType, values);
    }
  });
  form.addEventListener("input", (e) => {
    const t = e.target;
    if (t && t.matches && t.matches("input, select, textarea")) t.removeAttribute("aria-invalid");
  });
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const errEl = document.getElementById("form-error");
    const submitBtn = document.querySelector('button[form="source-form"]');
    if (submitBtn && submitBtn.getAttribute("aria-busy") === "true") return;
    const fail = (msg, field) => {
      errEl.textContent = msg; errEl.hidden = false;
      errEl.scrollIntoView({ block: "center" });
      shake(errEl);
      if (field) { field.setAttribute("aria-invalid", "true"); shake(field); }
      toast({ kind: "err", title: "Couldn’t save source", body: msg });
    };
    const data = collectSourceForm(existing);
    if (!data.id) return fail("ID is required.", document.getElementById("f-id"));
    if (!isEdit && sources.some(x => x.id === data.id)) return fail("A source with ID “" + data.id + "” already exists.", document.getElementById("f-id"));
    errEl.hidden = true;
    const res = await runWithLoading(submitBtn, async () => {
      const out = isEdit
        ? await api("/api/sources/" + encodeURIComponent(existing.id), { method: "PUT", body: JSON.stringify(data) })
        : await api("/api/sources", { method: "POST", body: JSON.stringify(data) });
      if (out === null) throw new Error("Signed out or request failed.");
    }, { showDone: false });
    if (!res.ok) {
      if (res.skipped) return;
      if (document.getElementById("app").hidden) return;
      fail(res.error && res.error.message ? res.error.message : "Save failed.");
      return;
    }
    closeDrawer();
    await loadAll({ silent: true });
    render();
    toast({
      kind: "ok", title: isEdit ? "Source saved" : "Source added", body: data.name || data.id,
      actionLabel: "Open", onAction: () => openSourceModal(data.id)
    });
  });
}

async function openSourceModal(id) {
  const isEdit = id != null && id !== "";
  const src = isEdit ? sources.find(s => s.id === id) : null;
  if (isEdit && !src) { toast({ kind: "err", title: "Source not found", body: String(id) }); return; }
  const s = src || { type: "json", enabled: true };
  const st = src ? (states[src.id] || {}) : null;
  drawerCopyValue = "";
  currentContentItems = [];
  currentMonoClass = "";
  let bodyHtml = "";
  if (isEdit) {
    const t = src.type;
    const previewTitle = ["json_value", "amazon", "page_llm"].includes(t) ? "Current value" : (t === "github_file" ? "Current file" : "Current content");
    bodyHtml += '<section class="content-preview"><h3 class="modal-section-title">' + previewTitle + '</h3>' +
      '<div id="preview-body">' + previewSkeletonHTML() + '</div></section>' +
      '<div class="modal-divider"></div>';
  }
  bodyHtml += '<h3 class="modal-section-title">' + (isEdit ? "Settings" : "New source settings") + "</h3>" +
    '<form id="source-form" novalidate>' + sourceFormFieldsHTML(s, isEdit) + "</form>";
  const meta = isEdit
    ? esc(src.type || "—") + " · " + esc(src.id) + " · last run " + esc(st.last_run ? relTime(st.last_run) : "never") + " · " + esc(plural(st.items_count || 0, "item"))
    : "New entry in daemon config";
  const title = isEdit ? esc(src.name || src.id) : "Add source";
  const headerIcon = isEdit ? typeIconBig(src.type) : "";
  const html = '<div class="drawer-head">' + headerIcon + '<div><h2 class="drawer-title" id="drawer-title">' + title + "</h2>" +
    '<div class="drawer-meta">' + meta + "</div></div>" +
    '<button type="button" class="icon-btn drawer-close" data-daction="close-drawer" aria-label="Close">' + ICONS.close + "</button></div>" +
    '<div class="drawer-body">' + bodyHtml + "</div>" +
    '<div class="drawer-footer"><button type="button" class="btn" data-daction="close-drawer">Cancel</button>' +
    '<button type="submit" form="source-form" class="btn primary loading-btn" data-state="idle">' + loadingBtnInner(isEdit ? "Save changes" : "Add source") + "</button></div>";
  showDrawer(html, { type: "source", id: isEdit ? src.id : null });
  attachSourceForm(src || null);
  if (isEdit) fetchContentForModal(src, ++contentRequestSeq);
}

async function fetchContentForModal(src, seq) {
  const initial = document.getElementById("preview-body");
  if (initial && !initial.querySelector(".preview-skel")) initial.innerHTML = previewSkeletonHTML();
  try {
    const data = await api("/api/sources/" + encodeURIComponent(src.id) + "/content");
    if (seq !== contentRequestSeq) return;
    if (!drawerMode || drawerMode.type !== "source" || drawerMode.id !== src.id) return;
    if (data === null) return;
    const previewBody = document.getElementById("preview-body");
    if (!previewBody) return;
    previewBody.innerHTML = buildContentPreview(src, data, null);
    previewBody.classList.remove("is-revealing");
    void previewBody.offsetWidth;
    previewBody.classList.add("is-revealing");
    if (!drawer.contains(document.activeElement)) {
      const close = drawerContent.querySelector(".drawer-close");
      if (close) close.focus({ preventScroll: true });
    }
    if (document.getElementById("content-list")) renderContentList();
  } catch (err) {
    if (seq !== contentRequestSeq) return;
    if (!drawerMode || drawerMode.type !== "source" || drawerMode.id !== src.id) return;
    const previewBody = document.getElementById("preview-body");
    if (previewBody) previewBody.innerHTML = buildContentPreview(src, null, err.message);
  }
}

/* ---------- settings ---------- */
function openSettingsDrawer() {
  rotatedToken = "";
  const c = config;
  const html = '<div class="drawer-head"><div><h2 class="drawer-title" id="drawer-title">Settings</h2><div class="drawer-meta">ntfy, defaults, LLM and web security</div></div>' +
    '<button type="button" class="icon-btn drawer-close" data-daction="close-drawer" aria-label="Close">' + ICONS.close + "</button></div>" +
    '<div class="drawer-body">' +
      '<form id="settings-form" novalidate>' +
      '<div class="form-error" id="settings-error" role="alert" hidden></div>' +
      '<section class="form-section"><h3>Notifications</h3>' +
        '<label class="field">ntfy server<input id="s-server" value="' + esc(c.ntfy?.server || "") + '" placeholder="https://ntfy.sh" autocomplete="off" spellcheck="false"></label>' +
        '<label class="field">ntfy topic<input id="s-topic" value="' + esc(c.ntfy?.topic || "") + '" placeholder="global topic" autocomplete="off" spellcheck="false"></label>' +
        '<p class="hint">Per-source <code>topic</code> overrides route only that source to a different channel; the server stays the same.</p>' +
      "</section>" +
      '<section class="form-section"><h3>Defaults</h3>' +
        '<label class="field">Default interval<input id="s-interval" value="' + esc(c.check?.interval || "") + '" placeholder="e.g. 1h" autocomplete="off"></label>' +
        '<label class="field">Web listen address<input id="s-listen" value="' + esc(c.web?.listen || "") + '" placeholder="127.0.0.1:8765" autocomplete="off" spellcheck="false"></label>' +
        '<p class="hint">Token and listen changes take effect on save. Other ntfy changes apply on the next config reload.</p>' +
      "</section>" +
      '<section class="form-section"><h3>LLM summarizer <span class="mini-label">page_llm sources</span></h3>' +
        '<label class="field">Provider<input id="s-llm-provider" value="' + esc(c.llm?.provider || "") + '" placeholder="openai, anthropic, or responses" autocomplete="off"></label>' +
        '<label class="field">Server<input id="s-llm-server" value="' + esc(c.llm?.server || "") + '" placeholder="https://opencode.ai/zen/go/v1" autocomplete="off" spellcheck="false"></label>' +
        '<label class="field">Model<input id="s-llm-model" value="' + esc(c.llm?.model || "") + '" placeholder="e.g. glm-5.3-flash" autocomplete="off"></label>' +
        '<label class="field">API key env<input id="s-llm-env" value="' + esc(c.llm?.api_key_env || "") + '" placeholder="e.g. OPENCODE_API_KEY" autocomplete="off" spellcheck="false"></label>' +
        '<label class="field">API key file<input id="s-llm-file" value="' + esc(c.llm?.api_key_file || "") + '" placeholder="path to key file (raw or JSON)" autocomplete="off" spellcheck="false"></label>' +
        '<label class="field">API key path<input id="s-llm-path" value="' + esc(c.llm?.api_key_path || "") + '" placeholder="e.g. opencode-go.key" autocomplete="off" spellcheck="false"></label>' +
        '<p class="hint">The key itself is never stored in the daemon config — only the env var name / file path.</p>' +
      "</section>" +
      '<section class="form-section"><h3>Web security</h3>' +
        '<label class="field">Web token<input id="s-token" type="password" value="" placeholder="leave blank to keep current token" autocomplete="new-password"></label>' +
        '<div><button type="button" class="btn" id="rotate-token-btn">Rotate token</button> <span class="hint">Generates a new random token, writes it to the daemon config and updates this browser.</span></div>' +
        '<div class="token-box" id="token-box" hidden><span class="mini-label">New token — copy it now</span>' +
          '<div class="token-box-row"><code id="rotated-token"></code><button type="button" class="btn sm copy-btn" id="copy-token-btn">' + copyBtnInner("Copy") + '</button></div></div>' +
      "</section>" +
      "</form>" +
    "</div>" +
    '<div class="drawer-footer"><button type="button" class="btn" data-daction="close-drawer">Cancel</button>' +
    '<button type="submit" form="settings-form" class="btn primary loading-btn" data-state="idle">' + loadingBtnInner("Save settings") + '</button></div>';
  showDrawer(html, { type: "settings" });
  const form = document.getElementById("settings-form");
  document.getElementById("rotate-token-btn").addEventListener("click", () => {
    showConfirm({
      title: "Rotate web token?",
      text: "The old token is invalidated immediately. Other browsers signed in with it will be signed out.",
      confirmLabel: "Rotate token",
      onConfirm: rotateToken
    });
  });
  document.getElementById("copy-token-btn").addEventListener("click", (e) => copyText(rotatedToken, "Token copied", e.currentTarget));
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const errEl = document.getElementById("settings-error");
    const submitBtn = document.querySelector('button[form="settings-form"]');
    if (submitBtn && submitBtn.getAttribute("aria-busy") === "true") return;
    const val = id => (document.getElementById(id)?.value || "").trim();
    const body = {
      ntfy: { server: val("s-server"), topic: val("s-topic") },
      check: { interval: val("s-interval") },
      web: { listen: val("s-listen") },
      llm: {
        provider: val("s-llm-provider"), server: val("s-llm-server"), model: val("s-llm-model"),
        api_key_env: val("s-llm-env"), api_key_file: val("s-llm-file"), api_key_path: val("s-llm-path")
      }
    };
    const token = val("s-token");
    if (token) body.web.token = token;
    errEl.hidden = true;
    const res = await runWithLoading(submitBtn, async () => {
      const out = await api("/api/settings", { method: "PUT", body: JSON.stringify(body) });
      if (out === null) throw new Error("Signed out or request failed.");
      if (token) localStorage.setItem(TOKEN_KEY, token);
    }, { showDone: false });
    if (!res.ok) {
      if (res.skipped) return;
      if (document.getElementById("app").hidden) return;
      const msg = res.error && res.error.message ? res.error.message : "Save failed.";
      errEl.textContent = msg; errEl.hidden = false;
      errEl.scrollIntoView({ block: "center" });
      shake(errEl);
      toast({ kind: "err", title: "Couldn’t save settings", body: msg });
      return;
    }
    closeDrawer();
    await loadAll({ silent: true });
    render();
    toast({ kind: "ok", title: "Settings saved", body: "Changes applied to the running daemon." });
  });
}

async function rotateToken() {
  try {
    const res = await api("/api/rotate-token", { method: "POST" });
    if (!res || !res.token) return;
    localStorage.setItem(TOKEN_KEY, res.token);
    rotatedToken = res.token;
    const box = document.getElementById("token-box");
    const code = document.getElementById("rotated-token");
    if (box) box.hidden = false;
    if (code) code.textContent = rotatedToken;
    toast({ kind: "info", title: "Token rotated", body: "Copy the new token — it won’t be shown again.", actionLabel: "Copy", onAction: () => copyText(rotatedToken, "Token copied") });
  } catch (err) {
    toast({ kind: "err", title: "Couldn’t rotate token", body: err.message });
  }
}

/* ---------- delegated events ---------- */
body.addEventListener("click", (e) => {
  const actionEl = e.target.closest("[data-action]");
  const row = e.target.closest("tr[data-id]");
  if (!actionEl && row && row.classList.contains("row")) {
    openSourceModal(row.dataset.id);
    return;
  }
  if (!actionEl) return;
  const action = actionEl.dataset.action;
  const id = actionEl.closest("tr[data-id]")?.dataset.id || row?.dataset.id;
  if (action === "view" && id) openSourceModal(id);
  else if (action === "run" && id) runSource(id, actionEl);
  else if (action === "toggle" && id) toggleEnabled(id);
  else if (action === "delete" && id) { const src = sources.find(s => s.id === id); if (src) confirmDelete(src); }
  else if (action === "add") openSourceModal(null);
  else if (action === "clear-filters") { filter = "all"; query = ""; hotKeySearch.value = ""; render(); }
});
hotKeySearch.addEventListener("input", () => { query = hotKeySearch.value; renderRows(); renderTableFoot(); });
document.getElementById("clear-filters").addEventListener("click", () => { filter = "all"; query = ""; hotKeySearch.value = ""; render(); });
tabs.addEventListener("click", (e) => {
  const btn = e.target.closest(".tab"); if (!btn) return;
  filter = btn.dataset.filter;
  renderTabs(); renderRows(); renderTableFoot();
});
tabs.addEventListener("keydown", (e) => {
  if (e.key !== "ArrowLeft" && e.key !== "ArrowRight" && e.key !== "Home" && e.key !== "End") return;
  const btn = e.target.closest(".tab"); if (!btn) return;
  e.preventDefault();
  const list = $$(".tab", tabs);
  const i = list.indexOf(btn);
  const next = e.key === "Home" ? list[0] : e.key === "End" ? list[list.length - 1] : list[(i + (e.key === "ArrowRight" ? 1 : list.length - 1)) % list.length];
  next.focus(); filter = next.dataset.filter; renderTabs(); renderRows(); renderTableFoot();
});

drawerContent.addEventListener("click", (e) => {
  const btn = e.target.closest("[data-daction]");
  if (!btn) return;
  const action = btn.dataset.daction;
  if (action === "close-drawer") closeDrawer();
  else if (action === "copy-value") copyText(drawerCopyValue, "Copied to clipboard", btn);
  else if (action === "reload-content") {
    const src = sources.find(s => s.id === (drawerMode && drawerMode.id));
    if (!src) return;
    const pb = document.getElementById("preview-body");
    if (pb) pb.innerHTML = previewSkeletonHTML();
    fetchContentForModal(src, ++contentRequestSeq);
  } else if (action === "drawer-run") {
    const id = drawerMode && drawerMode.id;
    closeDrawer();
    if (id) {
      const target = Array.from(document.querySelectorAll("#sources-body .run-btn")).find(b => {
        const row = b.closest("tr[data-id]");
        return row && row.dataset.id === id && b.offsetParent !== null;
      });
      runSource(id, target);
    }
  }
});
drawerContent.addEventListener("input", (e) => {
  if (e.target && e.target.id === "content-filter") renderContentList();
});

document.getElementById("theme-btn").addEventListener("click", () => {
  const root = document.documentElement;
  const next = root.dataset.theme === "dark" ? "light" : "dark";
  root.dataset.theme = next;
  try { localStorage.setItem(THEME_KEY, next); } catch (_) {}
});
document.getElementById("refresh-btn").addEventListener("click", async (e) => {
  const icon = document.getElementById("refresh-icon");
  const btn = e.currentTarget;
  if (icon.classList.contains("spin")) return;
  icon.classList.add("spin");
  btn.setAttribute("aria-busy", "true");
  try {
    const ok = await loadAll();
    if (ok) toast({ kind: "ok", title: "Refreshed", body: plural(sources.length, "source") + " checked", timeout: 2600 });
  } finally {
    icon.classList.remove("spin");
    btn.removeAttribute("aria-busy");
  }
});
document.getElementById("settings-btn").addEventListener("click", openSettingsDrawer);
document.getElementById("add-btn").addEventListener("click", () => openSourceModal(null));
document.getElementById("logout-btn").addEventListener("click", logout);
document.getElementById("login-form").addEventListener("submit", connect);
document.getElementById("boot-retry-btn").addEventListener("click", () => { if (!bootLoading) bootLoad(); });
document.getElementById("boot-logout-btn").addEventListener("click", logout);
window.addEventListener("resize", () => updateTabIndicator(false));
document.addEventListener("touchstart", () => {}, { passive: true });

/* ---------- keyboard ---------- */
document.addEventListener("keydown", (e) => {
  const tag = (e.target && e.target.tagName || "").toLowerCase();
  const typing = ["input", "textarea", "select"].includes(tag) || (e.target && e.target.isContentEditable);
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
    e.preventDefault(); hotKeySearch.focus(); hotKeySearch.select(); return;
  }
  if (e.key === "/" && !typing) {
    e.preventDefault(); hotKeySearch.focus(); hotKeySearch.select(); return;
  }
  if (e.key === "Escape") {
    if (confirmDialog.open) return;
    if (drawer.classList.contains("open")) { e.preventDefault(); closeDrawer(); return; }
    if (document.activeElement === hotKeySearch && hotKeySearch.value) {
      hotKeySearch.value = ""; query = ""; renderRows(); renderTableFoot(); return;
    }
  }
  if (e.key === "Tab" && drawer.classList.contains("open")) {
    const focusables = $$('button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])', drawer)
      .filter(el => !el.disabled && el.offsetParent !== null);
    if (!focusables.length) return;
    const first = focusables[0], last = focusables[focusables.length - 1];
    if (!drawer.contains(document.activeElement)) { e.preventDefault(); first.focus(); return; }
    if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
  }
});

/* ---------- boot ---------- */
function initTheme() {
  const media = window.matchMedia ? window.matchMedia("(prefers-color-scheme: light)") : null;
  const preferred = () => {
    try {
      const stored = localStorage.getItem(THEME_KEY);
      if (stored === "light" || stored === "dark") return stored;
    } catch (_) {}
    return media && media.matches ? "light" : "dark";
  };
  document.documentElement.dataset.theme = preferred();
  if (media) {
    const onChange = () => {
      try { if (localStorage.getItem(THEME_KEY)) return; } catch (_) { return; }
      document.documentElement.dataset.theme = media.matches ? "light" : "dark";
    };
    if (media.addEventListener) media.addEventListener("change", onChange);
    else if (media.addListener) media.addListener(onChange);
  }
}

async function bootLoad() {
  showBootLoading();
  try {
    const data = await api("/api/overview");
    if (!data) return;
    if (!localStorage.getItem(TOKEN_KEY)) return;
    applyOverview(data);
    finishBootLoading();
    lastOverviewSig = overviewSignature(data);
    render();
    revealContent();
    lastLoadedAt = Date.now();
    startPolling();
    updateLive();
  } catch (err) {
    showBootError(err && err.message ? err.message : String(err));
  }
}

async function boot() {
  initTheme();
  // Older links share ?token=...; capture it, then strip it from the address bar.
  const params = new URLSearchParams(location.search);
  const initialToken = params.get("token");
  if (initialToken) {
    try { localStorage.setItem(TOKEN_KEY, initialToken); } catch (_) {}
    history.replaceState(null, "", location.pathname + location.hash);
  }
  if (!localStorage.getItem(TOKEN_KEY)) {
    showLogin();
    return;
  }
  showApp();
  await bootLoad();
}

document.addEventListener("visibilitychange", () => {
  if (!document.hidden && !bootLoading && !document.getElementById("app").hidden && localStorage.getItem(TOKEN_KEY)) {
    loadAll({ silent: true });
  }
});
setInterval(updateLive, 5000);
boot();
