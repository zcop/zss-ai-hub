"use strict";
function notice(text, delay = 4500) {
  clearTimeout(noticeTimer);
  $("#notice").textContent = text;
  if (delay) noticeTimer = setTimeout(() => ($("#notice").textContent = ""), delay);
}
const messages = {
  snapshot: "Cannot read the catalog. Run zai doctor to check the installation.",
  history: "Cannot load switch history. Check the local catalog with zai doctor.",
  check: "Check interrupted. Confirm the profile is enabled and no other check is running.",
  interval: "Could not save the monitor interval. Reopen the profile and try again.",
  "clear-hold": "Could not clear the hold. Check whether the profile is still enabled.",
  next: "The switch could not be completed. Check the current candidate and refresh usage.",
  switch: "Switch failed. Check the current selection, finish active turns and refresh usage.",
  import:
    "Import failed. Check the profile name and make sure Codex has a file-based login that isn’t already registered.",
  rename: "Rename failed. Check that the new name is available.",
  start: "Could not complete startup. Review the updated service status and automatic startup setting.",
  stop: "Service could not stop. Close attached clients and check the service status.",
  "proxy-manager": "Could not read the proxy manager. Check the installed zai command.",
  "proxy-check": "Proxy check failed. Reload the proxy manager and try again.",
  "proxy-check-all": "Proxy checks failed. Reload the proxy manager and try again.",
  "proxy-fallback": "Could not save the proxy fallback policy.",
};
async function api(action, fields = {}) {
  const login = action === "session";
  const r = await fetch(login ? "/session" : "/api", {
    method: "POST",
    headers: { Authorization: "Bearer " + key, "Content-Type": "application/json" },
    body: JSON.stringify({ action, ...fields }),
  });
  if (r.status === 403) throw Error("This window’s session has ended. Open zai-desktop again.");
  if (!r.ok)
    throw Error(
      messages[action] || "Could not apply the change. Check the current profile and try again.",
    );
  return r.json();
}
async function update(id) {
  try {
    const fresh = await api("snapshot");
    if (!Array.isArray(fresh.accounts) || !fresh.policy)
      throw Error("Install matching versions of zai and zai-desktop.");
    data = fresh;
    $("#stale").hidden = true;
  } catch (e) {
    if (data) {
      $("#stale").textContent = "Refresh failed. Showing the last saved snapshot. " + errorText(e);
      $("#stale").hidden = false;
    }
    throw e;
  }
  selected = id || selected;
  $("#updated").textContent =
    "Updated " +
    new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
  display();
}
const errorText = (err) =>
  err instanceof TypeError ? "Local connection lost. Open zai-desktop again." : err.message;
function failure(err) {
  const text = errorText(err);
  if (!data) $("#empty").textContent = text;
  else if (dialog.open) $("#failure").textContent = text;
  else if ($("#stale").hidden || !$("#stale").textContent.endsWith(text)) notice(text, 8000);
}
async function work(fn) {
  if (busy) return;
  busy = true;
  $("main").setAttribute("aria-busy", "true");
  try {
    await fn();
  } catch (e) {
    failure(e);
  } finally {
    busy = false;
    $("main").removeAttribute("aria-busy");
  }
}
async function change(action, fields) {
  if (dialog.open) $("#failure").textContent = "Working…";
  else notice(action === "check" ? "Checking usage…" : "Updating…", 0);
  try {
    if (fields.id || action === "policy") {
      const origin = fields.id ? data.accounts.find((p) => p.id === fields.id) : current();
      if (fields.id && !origin) throw Error("Profile unavailable. Reload and select it again.");
      fields.provider = origin?.provider || catalogProvider();
    }
    const result = await api(action, fields);
    dialog.close();
    notice("");
    if (["switch", "next", "import", "rename"].includes(action)) $("#filter").value = "";
    if (action === "import") scope = "codex";
    await update(result.account?.id || fields.id || selected);
    if (["switch", "next", "import", "rename"].includes(action)) selectRow(selected, true);
    if (action === "check") {
      const checked = data.accounts.find((p) => p.id === fields.id);
      notice(
        checked
          ? `Checked ${providerName(checked)} / ${checked.name} · ${health(checked)}`
          : "Profile unavailable. Reload the profile list.",
      );
    }
    if (action === "interval") notice("Monitor interval saved.");
    if (action === "policy") notice("Switching policy saved.");
    if (fields.service || action === "startup") openServices();
  } catch (err) {
    if (fields.service) {
      await update();
      openServices();
    }
    if (action === "clear-hold") dialog.close();
    if (["switch", "next", "clear-hold"].includes(action)) await update();
    throw err;
  }
}
async function open() {
  key = location.hash.slice(1);
  history.replaceState(null, "", "/");
  try {
    let shellNotice;
    if (key) {
      sessionStorage.removeItem("session");
      const session = await api("session");
      key = session.session;
      shellNotice = session.shell_notice;
      sessionStorage.setItem("session", key);
    } else key = sessionStorage.getItem("session");
    if (!key) throw Error("Open zai-desktop to start a private session.");
    await work(() => update());
    if (shellNotice) notice(shellNotice, 10000);
    const refresh = () => {
      if (!busy && !dialog.open && !document.hidden) work(() => update());
    };
    setInterval(refresh, 5000);
    document.addEventListener("visibilitychange", refresh);
    setInterval(() => api("ping").catch(failure), 45000);
  } catch (e) {
    $("#empty").textContent = e.message;
  }
}
open();

function theme(mode) {
  document.documentElement.dataset.theme = mode;
  const label = mode === "light" ? "Use dark theme" : "Use light theme";
  $("#theme").innerHTML = icon(mode === "light" ? "moon" : "sun");
  $("#theme").title = label;
  $("#theme").setAttribute("aria-label", label);
  sessionStorage.setItem("theme", mode);
}
theme(sessionStorage.getItem("theme") === "light" ? "light" : "dark");

function resetList() {
  $("#filter").value = "";
  $("#scroll").scrollTop = 0;
  display();
}
window.addEventListener("resize", () => {
  document.activeElement.closest('#list tr[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
});
document.addEventListener("click", (e) => {
  const el = e.target.closest("button");
  if (el?.id === "theme")
    return theme(document.documentElement.dataset.theme === "light" ? "dark" : "light");
  if (!data || busy) return;
  const row = e.target.closest("[data-row]");
  if (row) selectRow(row.dataset.row);
  if (!el) return;
  const { action, scope: provider, sort, section: tab, jump, problem } = el.dataset;
  if (jump || problem) {
    $("#filter").value = "";
    if (problem) section = "checks";
    roster();
    selectRow(jump || problem, true);
  } else if (provider) {
    scope = provider;
    resetList();
  } else if (sort) {
    descending = order === sort ? !descending : ["short", "weekly", "checked", "credits"].includes(sort);
    order = sort;
    $("#scroll").scrollTop = 0;
    display();
  } else if (tab) {
    section = section === tab ? "" : tab;
    showDetails();
  } else if (action === "accounts") {
    scope = "all";
    section = "";
    resetList();
  } else if (action === "clear") resetList();
  else if (action === "reload")
    work(async () => {
      await update();
      notice("Profile list updated.");
    });
  else if (action) request(action, el);
});
$("#filter").oninput = () => {
  if (data) {
    $("#scroll").scrollTop = 0;
    display();
  }
};
document.addEventListener("keydown", (e) => {
  if (dialog.open || !data || busy || e.altKey || e.isComposing) return;
  if ((e.ctrlKey || e.metaKey) && e.key === "f") {
    e.preventDefault();
    $("#filter").select();
    return;
  }
  if (e.ctrlKey || e.metaKey) return;
  if (e.target === $("#filter")) {
    if (e.key === "Escape") {
      resetList();
      $("#filter").blur();
    }
    if (e.key === "Enter" || e.key === "ArrowDown") {
      e.preventDefault();
      selectRow(selected, true);
    }
    return;
  }
  if (e.key === "/") {
    e.preventDefault();
    $("#filter").select();
    return;
  }
  if (["ArrowDown", "ArrowUp"].includes(e.key)) {
    e.preventDefault();
    const i = rows.findIndex((p) => p.id === selected);
    const next = rows[i + (e.key === "ArrowDown" ? 1 : -1)];
    if (next) selectRow(next.id, true);
    return;
  }
  if (e.key === "Enter" && e.target.closest("button") && !e.target.closest(".select")) return;
  const p = current();
  const action = {
    "?": "help",
    f: "policy",
    m: "manage",
    u: "check",
    r: "next",
    ".": "details",
    v: "pools",
    "!": "checks",
    p: "proxy-manager",
    enter: "switch",
  }[e.key.toLowerCase()];
  if (!action || e.repeat) return;
  if (action === "help" || action === "policy") return request(action);
  if (action === "proxy-manager") return request(action);
  if (!p) return;
  if (["details", "pools", "checks"].includes(action)) {
    section = action === "details" ? (section ? "" : "overview") : action;
    return showDetails();
  }
  if (action === "switch") {
    e.preventDefault();
    if (p.active || p.health !== "ready" || !p.enabled || p.cooldown_until) return;
  }
  if (action === "check" && !p.enabled) return;
  request(action);
});
