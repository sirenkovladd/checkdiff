// checkdiff web UI client. Talks to the daemon's JSON API using
// the Bearer token stored in localStorage. The token persists
// across page reloads so the user signs in once per browser;
// the "Sign out" button clears it.

const TOKEN_KEY = "checkdiff.token";

const $ = (sel) => document.querySelector(sel);

function authHeaders() {
  const t = localStorage.getItem(TOKEN_KEY) || "";
  return { "Authorization": "Bearer " + t, "Content-Type": "application/json" };
}

async function api(path, options = {}) {
  options.headers = { ...authHeaders(), ...(options.headers || {}) };
  const resp = await fetch(path, options);
  if (resp.status === 401) {
    localStorage.removeItem(TOKEN_KEY);
    showLogin("Token rejected. Please sign in again.");
    return null;
  }
  if (!resp.ok) {
    const text = await resp.text();
    throw new Error(`${resp.status} ${resp.statusText}: ${text}`);
  }
  if (resp.status === 204) return null;
  return resp.json();
}

function showLogin(error) {
  $("#login-section").hidden = false;
  $("#main-section").hidden = true;
  if (error) {
    $("#login-error").textContent = error;
    $("#login-error").hidden = false;
  } else {
    $("#login-error").hidden = true;
  }
}

function showMain() {
  $("#login-section").hidden = true;
  $("#main-section").hidden = false;
  loadAll();
}

async function connect() {
  const t = $("#token-input").value.trim();
  if (!t) {
    showLogin("Token cannot be empty");
    return;
  }
  localStorage.setItem(TOKEN_KEY, t);
  // Verify the token by hitting /api/state. If it 401s, the api()
  // helper will clear localStorage and show the login form.
  try {
    const state = await api("/api/state");
    if (state !== null) showMain();
  } catch (e) {
    showLogin("Sign-in failed: " + e.message);
  }
}

function logout() {
  localStorage.removeItem(TOKEN_KEY);
  $("#token-input").value = "";
  showLogin();
}

async function loadAll() {
  // The 5-second poll hits a single endpoint that returns
  // the source list, the per-source runtime state, and the
  // (token-masked) config in one response. The three
  // individual endpoints (/api/sources, /api/state,
  // /api/config) are still available for external
  // consumers.
  const data = await api("/api/overview");
  if (!data) return;
  renderSources(data.sources || [], data.state || {});
  // Cache the current settings for the Settings dialog. The web
  // token comes back masked ("****") so we don't overwrite the
  // user's input on every reload.
  $("#settings-server").value = data.config?.ntfy?.server || "";
  $("#settings-topic").value = data.config?.ntfy?.topic || "";
  $("#settings-interval").value = data.config?.check?.interval || "";
  $("#settings-listen").value = data.config?.web?.listen || "";
  $("#settings-llm-provider").value = data.config?.llm?.provider || "";
  $("#settings-llm-server").value = data.config?.llm?.server || "";
  $("#settings-llm-model").value = data.config?.llm?.model || "";
  $("#settings-llm-api-key-env").value = data.config?.llm?.api_key_env || "";
  $("#settings-llm-api-key-file").value = data.config?.llm?.api_key_file || "";
  $("#settings-llm-api-key-path").value = data.config?.llm?.api_key_path || "";
}

function renderSources(sources, state) {
  const tbody = $("#sources-tbody");
  tbody.innerHTML = "";
  for (const src of sources) {
    const s = state[src.id] || {};
    const tr = document.createElement("tr");
    tr.appendChild(td(src.id));
    tr.appendChild(td(src.name));
    // type can be undefined for a misconfigured source; show
    // a clear "(no type)" rather than an empty cell so the
    // user notices and can fix it in the Edit dialog.
    tr.appendChild(td(src.type || "—"));
    tr.appendChild(td(src.url || ""));
    tr.appendChild(td(src.check_interval || ""));
    tr.appendChild(td(src.enabled !== false ? "yes" : "no"));
    tr.appendChild(td(s.last_run ? new Date(s.last_run).toLocaleString() : "—"));
    tr.appendChild(td(s.next_run ? new Date(s.next_run).toLocaleString() : "—"));
    tr.appendChild(td(s.items_count != null ? String(s.items_count) : "—"));
    tr.appendChild(td(`+${s.last_added || 0} / -${s.last_removed || 0}`));
    const actions = document.createElement("td");
    const viewBtn = btn("View", () => openContentDialog(src));
    const runBtn = btn("Run now", () => runNow(src.id));
    const editBtn = btn("Edit", () => openSourceDialog(src));
    const delBtn = btn("Delete", () => deleteSource(src.id));
    actions.append(viewBtn, runBtn, editBtn, delBtn);
    tr.appendChild(actions);
    tbody.appendChild(tr);
    if (s.last_error) {
      const errRow = document.createElement("tr");
      const errCell = document.createElement("td");
      errCell.colSpan = 11;
      errCell.className = "error";
      errCell.textContent = "Error: " + s.last_error;
      errRow.appendChild(errCell);
      tbody.appendChild(errRow);
    }
  }
}

function td(text, attrs) {
  const e = document.createElement("td");
  e.textContent = text;
  if (attrs) {
    for (const k of Object.keys(attrs)) {
      e.setAttribute(k, attrs[k]);
    }
  }
  return e;
}

function btn(label, onclick) {
  const e = document.createElement("button");
  e.className = "action";
  e.textContent = label;
  e.onclick = onclick;
  return e;
}

// openContentDialog fetches /api/sources/{id}/content and
// renders the result in a dialog. The shape depends on the
// source type:
//
//	json_value  - a single highlighted value
//	html/json   - a scrollable list of item IDs
//	github_file - the list plus a "Last commit" section with
//	              the most recent commit's SHA, message,
//	              author, date, and a link to GitHub.
//
// The endpoint reuses the auth headers from authHeaders(),
// so the call goes through the same Bearer-token path as
// every other API call.
async function openContentDialog(src) {
  const dlg = $("#content-dialog");
  $("#content-title").textContent = src.name || src.id;
  $("#content-body").innerHTML = '<p class="hint">Loading…</p>';
  dlg.showModal();
  let resp;
  try {
    resp = await api(`/api/sources/${encodeURIComponent(src.id)}/content`);
  } catch (e) {
    $("#content-body").innerHTML = `<p class="error">Failed to load: ${escapeHtml(e.message)}</p>`;
    return;
  }
  if (!resp) return; // api() handles 401 by clearing localStorage and showing login
  $("#content-body").innerHTML = "";
  if (resp.type === "json_value") {
    const box = document.createElement("div");
    box.className = "value-box";
    box.textContent = resp.value || "(empty)";
    $("#content-body").appendChild(box);
    const meta = document.createElement("p");
    meta.className = "hint";
    meta.textContent = "Path: " + (src.path || "?");
    $("#content-body").appendChild(meta);
  } else if (resp.type === "amazon" || resp.type === "page_llm") {
    // The amazon fetcher returns a single Item whose ID is
    // the formatted status string ("Out for delivery; Step 3
    // of 4 (51%)"). The page_llm fetcher returns the
    // normalized page text. Display either the same way as
    // json_value so the user can see the current state at a
    // glance.
    const box = document.createElement("div");
    box.className = "value-box";
    box.textContent = resp.value || "(no content yet — first run hasn't completed)";
    $("#content-body").appendChild(box);
    const meta = document.createElement("p");
    meta.className = "hint";
    meta.textContent = resp.type === "amazon"
      ? "Amazon shipment tracking. A notification fires when the status changes."
      : "Page content watched by selector. On change, the LLM summarizes the diff into the notification.";
    $("#content-body").appendChild(meta);
  } else if (resp.type === "html" || resp.type === "json") {
    const count = document.createElement("p");
    count.className = "hint";
    count.textContent = `${resp.items.length} item${resp.items.length === 1 ? "" : "s"}`;
    $("#content-body").appendChild(count);
    if (resp.items.length === 0) {
      const empty = document.createElement("p");
      empty.className = "hint";
      empty.textContent = "(no items yet — first run hasn't completed)";
      $("#content-body").appendChild(empty);
    } else {
      const list = document.createElement("ul");
      list.className = "item-list";
      for (const it of resp.items) {
        const li = document.createElement("li");
        li.textContent = it.title || it.id;
        list.appendChild(li);
      }
      $("#content-body").appendChild(list);
    }
  } else if (resp.type === "github_file") {
    if (resp.commit) {
      const sec = document.createElement("div");
      sec.className = "commit-section";
      const heading = document.createElement("h3");
      heading.textContent = "Last commit";
      sec.appendChild(heading);
      const msg = document.createElement("pre");
      msg.className = "commit-message";
      msg.textContent = (resp.commit.commit && resp.commit.commit.message) || "(no message)";
      sec.appendChild(msg);
      const meta = document.createElement("p");
      meta.className = "hint";
      const author = (resp.commit.commit && resp.commit.commit.author && resp.commit.commit.author.name) || "unknown";
      const date = (resp.commit.commit && resp.commit.commit.author && resp.commit.commit.author.date) || "";
      const shortSha = (resp.commit.sha || "").slice(0, 7);
      const link = document.createElement("a");
      link.href = resp.commit.html_url || "#";
      link.target = "_blank";
      link.rel = "noopener";
      link.textContent = shortSha;
      meta.appendChild(document.createTextNode(`${author} \u00b7 ${date} \u00b7 `));
      meta.appendChild(link);
      sec.appendChild(meta);
      $("#content-body").appendChild(sec);
    }
    const count = document.createElement("p");
    count.className = "hint";
    count.textContent = `File content fingerprint: ${(resp.items[0] && resp.items[0].id) || "(none)"}`;
    $("#content-body").appendChild(count);
  }
}

function escapeHtml(s) {
  return String(s)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#39;");
}

async function runNow(id) {
  await api(`/api/sources/${encodeURIComponent(id)}/run`, { method: "POST" });
  setTimeout(loadAll, 500); // give the goroutine a moment to update state
}

async function deleteSource(id) {
  if (!confirm(`Delete source ${id}?`)) return;
  await api(`/api/sources/${encodeURIComponent(id)}`, { method: "DELETE" });
  loadAll();
}

function openSourceDialog(src) {
  const dlg = $("#source-dialog");
  const isEdit = !!src;
  $("#source-dialog-title").textContent = isEdit ? "Edit source" : "Add source";
  $("#source-type").value = src?.type || "json";
  $("#source-id").value = src?.id || "";
  $("#source-id").readOnly = isEdit; // ID is the lookup key; don't let it change.
  $("#source-name").value = src?.name || "";
  $("#source-url").value = src?.url || "";
  $("#source-link").value = src?.link || "";
  $("#source-topic").value = src?.topic || "";
  $("#source-interval").value = src?.check_interval || "";
  $("#source-enabled").checked = src?.enabled !== false;
  $("#source-ignore-removals").checked = !!src?.ignore_removals;
  $("#source-hide-source").checked = !!src?.hide_source;
  renderTypeFields(src);
  dlg.showModal();
}

function renderTypeFields(src) {
  const type = $("#source-type").value;
  const container = $("#source-type-fields");
  container.innerHTML = "";
  const fields = {
    github_file: ["owner", "repo", "ref", "path"],
    html: ["selector"],
    json: ["items_path", "id_field", "title_field", "link_field"],
    json_value: ["path"],
    amazon: ["cookies", "referer"],
    github_trending: ["forget_after"],
    page_llm: ["selector", "prompt", "llm_model"],
    nfvl: ["league_id", "team_id", "client_id"],
    costco: [],
    parcel: ["tracking_no", "server_name"],
    track17: ["cookies"],
  }[type] || [];
  for (const f of fields) {
    const label = document.createElement("label");
    label.textContent = f;
    const input = document.createElement("input");
    input.name = f;
    input.id = "source-" + f;
    input.value = src?.[f] || "";
    label.appendChild(input);
    container.appendChild(label);
  }
  // parcel-specific hint: where the numbers go and what a
  // notification looks like.
  if (type === "parcel") {
    const hint = document.createElement("p");
    hint.className = "hint";
    hint.textContent = "tracking_no holds the shipment number(s), comma or newline separated. server_name defaults to shipper.ubismartparcel.com (UBI); use your forwarder's shipper host. Each new scan notifies; link is where the notification clicks through (e.g. a 17track page).";
    container.appendChild(hint);
  }
  if (type === "track17") {
    const hint = document.createElement("p");
    hint.className = "hint";
    hint.textContent = "Watches every parcel in a 17TRACK buyer account. cookies must be the admin.17track.net Cookie header (uid, _yq_rc_, csrf_token); run ~/ai/scripts/track17 --refresh to sync it from Brave. New events, status changes, memo/category edits, and newly attached parcels notify.";
    container.appendChild(hint);
  }
  // page_llm-specific hint: explain the selector default and
  // that the notification text comes from the LLM.
  if (type === "page_llm") {
    const hint = document.createElement("p");
    hint.className = "hint";
    hint.textContent = "Selector defaults to main (whole main content). On change, the LLM summarizes old vs new into a 2-3 sentence notification. prompt focuses the summary; llm_model overrides the global [llm] model for this source.";
    container.appendChild(hint);
  }
  // github_trending-specific hint: explain the digest and
  // the sliding forget window.
  if (type === "github_trending") {
    const hint = document.createElement("p");
    hint.className = "hint";
    hint.textContent = "One daily digest across the daily, weekly, and monthly windows. A repo notifies once, globally; re-sighting resets its timer, and repos absent longer than forget_after (default 720h) are forgotten. Use check_interval 0 9 * * * for a 9am digest.";
    container.appendChild(hint);
  }
  // nfvl-specific hint: explain where the IDs come from.
  if (type === "nfvl") {
    const hint = document.createElement("p");
    hint.className = "hint";
    hint.textContent = "esportsdesk league + team IDs (find them in stats_1team.cfm links, e.g. league 6972, team 677054 for El Fuego NE). client_id defaults to 2768 (nfvl.ca). URL is optional — leave blank for the canonical schedule URL.";
    container.appendChild(hint);
  }
  // amazon-specific hint: explain why cookies are
  // required for tracking pages (but not product pages).
  if (type === "amazon") {
    const hint = document.createElement("p");
    hint.className = "hint";
    hint.textContent = "Tracking page or product page (e.g. https://www.amazon.ca/dp/...). Tracking pages need the Cookie header value from your browser's dev tools (Network tab → request → Request Headers); product stock pages work anonymously.";
    container.appendChild(hint);
  }
  // costco-specific hint: explain the URL shape and the
  // empty-baseline behavior.
  if (type === "costco") {
    const hint = document.createElement("p");
    hint.className = "hint";
    hint.textContent = "Paste the Costco search URL (e.g. https://www.costco.ca/s?keyword=leatherman). Tracks typeahead suggestions for its keyword; empty today records a quiet baseline, new suggestions notify.";
    container.appendChild(hint);
  }
}

$("#source-type").addEventListener("change", () => renderTypeFields(null));

$("#source-form").addEventListener("submit", async (e) => {
  if (e.submitter?.value !== "default") return; // Cancel button
  e.preventDefault();
  const data = collectSourceForm();
  const id = data.id;
  const isEdit = $("#source-id").readOnly;
  const resp = isEdit
    ? await api(`/api/sources/${encodeURIComponent(id)}`, { method: "PUT", body: JSON.stringify(data) })
    : await api(`/api/sources`, { method: "POST", body: JSON.stringify(data) });
  if (resp !== null) {
    $("#source-dialog").close();
    loadAll();
  }
});

function collectSourceForm() {
  const get = (id) => $(id).value;
  const data = {
    type: get("#source-type"),
    id: get("#source-id").trim(),
    name: get("#source-name").trim(),
    url: get("#source-url").trim(),
    link: get("#source-link").trim(),
    topic: get("#source-topic").trim(),
    check_interval: get("#source-interval").trim(),
    enabled: $("#source-enabled").checked,
    ignore_removals: $("#source-ignore-removals").checked,
    hide_source: $("#source-hide-source").checked,
  };
  // Type-specific fields.
  const type = data.type;
  for (const f of ["owner", "repo", "ref", "path", "selector", "items_path", "id_field", "title_field", "link_field", "cookies", "referer", "prompt", "llm_model", "forget_after"]) {
    const el = $("#source-" + f);
    if (el && el.value) data[f] = el.value;
  }
  // Numeric fields: the server decodes these as JSON numbers,
  // so strings would fail validation. Send numbers or omit.
  for (const f of ["league_id", "team_id", "client_id"]) {
    const el = $("#source-" + f);
    if (el && el.value.trim() !== "") {
      const n = parseInt(el.value, 10);
      if (!Number.isNaN(n)) data[f] = n;
    }
  }
  // For json_value, an empty path would fail server-side
  // validation. Surface the field even when blank so the user
  // gets a clear error from the server rather than a missing-
  // field surprise.
  if (type === "json_value" && !data.path) {
    data.path = "";
  }
  return data;
}

$("#settings-btn").addEventListener("click", () => {
  // The token field is intentionally left blank on open — typing
  // a new value rotates the token, leaving it blank keeps the
  // current one (the server sees the absence of the field and
  // leaves the existing token alone). The masked value from
  // /api/config is "****" so we can't pre-fill.
  $("#settings-token").value = "";
  $("#settings-rotated").hidden = true;
  $("#settings-error").hidden = true;
  $("#settings-dialog").showModal();
});

$("#settings-rotate").addEventListener("click", async () => {
  // Confirm before rotating — the old token is invalidated
  // immediately and any other browser signed in will be
  // signed out on their next request.
  if (!confirm("Rotate the web token? Other browsers signed in with the current token will be signed out.")) {
    return;
  }
  try {
    const resp = await api("/api/rotate-token", { method: "POST" });
    if (resp && resp.token) {
      // Persist in this browser immediately so the next API
      // call doesn't 401.
      localStorage.setItem(TOKEN_KEY, resp.token);
      $("#settings-token").value = "";
      const el = $("#settings-rotated");
      el.textContent = "New token: " + resp.token + " (copy it now — this is the only time it will be shown)";
      el.hidden = false;
    }
  } catch (err) {
    const el = $("#settings-error");
    el.textContent = err.message;
    el.hidden = false;
  }
});

$("#settings-form").addEventListener("submit", async (e) => {
  if (e.submitter?.value !== "default") return;
  e.preventDefault();
  const body = {
    ntfy: { server: $("#settings-server").value, topic: $("#settings-topic").value },
    check: { interval: $("#settings-interval").value },
    web:   { listen: $("#settings-listen").value },
    llm:   {
      provider: $("#settings-llm-provider").value.trim(),
      server: $("#settings-llm-server").value.trim(),
      model: $("#settings-llm-model").value.trim(),
      api_key_env: $("#settings-llm-api-key-env").value.trim(),
      api_key_file: $("#settings-llm-api-key-file").value.trim(),
      api_key_path: $("#settings-llm-api-key-path").value.trim(),
    },
  };
  // Only include the token in the body if the user typed something.
  // An empty input means "don't change the token".
  if ($("#settings-token").value) {
    body.web.token = $("#settings-token").value;
  }
  try {
    await api("/api/settings", { method: "PUT", body: JSON.stringify(body) });
    $("#settings-dialog").close();
    // The token may have changed; the next request will be 401 if
    // the new token is required, and the api() helper will clear
    // localStorage and re-prompt. We re-store in case the user
    // rotated to a new token and the server is now using it.
    if (body.web.token) {
      localStorage.setItem(TOKEN_KEY, body.web.token);
    }
    loadAll();
  } catch (err) {
    $("#settings-error").textContent = err.message;
    $("#settings-error").hidden = false;
  }
});

$("#connect-btn").addEventListener("click", connect);
$("#token-input").addEventListener("keydown", (e) => { if (e.key === "Enter") connect(); });
$("#refresh").addEventListener("click", loadAll);
$("#logout-btn").addEventListener("click", logout);

// On load: if the URL has ?token=..., capture it into
// localStorage so the user doesn't have to retype it. The
// server-side auth middleware already accepts the query token
// for this request; the JS just needs to remember it for
// subsequent ones. Then strip the token from the URL so it
// doesn't leak into browser history, referer headers, share
// links, or the address bar.
const initialToken = new URLSearchParams(location.search).get("token");
if (initialToken) {
  localStorage.setItem(TOKEN_KEY, initialToken);
  history.replaceState(null, "", location.pathname + location.hash);
}

// On load: try the stored token; fall back to the login form.
if (localStorage.getItem(TOKEN_KEY)) {
  api("/api/state").then((s) => { if (s !== null) showMain(); });
} else {
  showLogin();
}

// Auto-refresh the main view every 5 seconds while signed in.
setInterval(() => {
  if (!$("#main-section").hidden) loadAll();
}, 5000);
