"use strict";
const $ = (s) => document.querySelector(s);
const esc = (v) =>
  String(v ?? "").replace(
    /[&<>"']/g,
    (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c],
  );
const title = (s) => (s ? s[0].toUpperCase() + s.slice(1) : "Unknown");
const paths = {
  users:
    "M16 21v-2a5 5 0 0 0-5-5H7a5 5 0 0 0-5 5v2 M13 7a4 4 0 1 1-8 0a4 4 0 1 1 8 0 M17 3.5a4 4 0 0 1 0 7.2 M18 14a5 5 0 0 1 4 5v2",
  sun: "M17 12a5 5 0 1 1-10 0a5 5 0 1 1 10 0M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5",
  moon: "M21 13A9 9 0 1 1 11 3a8 8 0 0 0 10 10Z",
  help: "M22 12a10 10 0 1 1-20 0a10 10 0 1 1 20 0M9 9a3 3 0 1 1 5 2.2q-2 1-2 2.8M12 17v.1",
  codex: "M6 18a5 5 0 0 1-1.5-9.8A7.8 7.8 0 0 1 19.6 9 4.6 4.6 0 0 1 18 18H6ZM8 10l2.5 2.5L8 15m5 0h3",
  agy: "M2 19Q6 18 9 8c1.5-5 4.5-5 6 0q3 10 7 11",
  down: "M6 9l6 6 6-6",
  up: "M6 15l6-6 6 6",
  sort: "M8 9l4-4 4 4m0 6-4 4-4-4",
  more: "M5 12h.3M12 12h.3M19 12h.3",
  arrow: "M4 12h16m-6-6 6 6-6 6",
  check: "M5 12l5 5 9-10",
  terminal: "M4 6l6 6-6 6m9 0h7",
  layer: "M2 7l10-5 10 5-10 5zM2 12l10 5 10-5M2 17l10 5 10-5",
  key: "M14 15a6 6 0 1 0-5-5L2 17v5h5v-3h3zM16 7h.1",
  chevron: "M9 5l7 7-7 7",

  history: "M3 5v6h6 M3 11a9 9 0 1 1 2 7 M12 7v5l3 2",
  settings:
    "M3 7h5m4 0h9M3 17h9m4 0h5 M8 7a2 2 0 1 0 4 0a2 2 0 1 0 -4 0 M12 17a2 2 0 1 0 4 0a2 2 0 1 0 -4 0",
  activity: "M2 12h5l3-9 4 18 3-9h5",
  plus: "M12 5v14M5 12h14",
  search: "M17 17l4 4 M18 11a7 7 0 1 1 -14 0a7 7 0 1 1 14 0",
  close: "M6 6l12 12M18 6L6 18",
  clock: "M21 12a9 9 0 1 1 -18 0a9 9 0 1 1 18 0 M12 7v5l3 2",
  refresh: "M3 11A9 9 0 0 1 19 6l2 3m0-6v6h-6 M21 13A9 9 0 0 1 5 18l-2-3m0 6v-6h6",
  edits: "M3 21l5-1L21 7l-4-4L4 16l-1 5 M14 6l4 4",
  switch: "M3 7h18l-4-4 M21 17H3l4 4",
  credit: "M4 6h16v4q-4 2 0 4v4H4v-4q4-2 0-4z M13 6v3m0 3v1m0 3v2",
};
const icon = (name) =>
  name === "agy"
    ? `<img class="icon agy" src="/antigravity.svg" alt="" aria-hidden="true">`
    : `<svg class="icon ${name}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" stroke-width="1.8" aria-hidden="true"><path d="${paths[name]}"/></svg>`;
document.querySelectorAll("i[data-icon]").forEach((i) => (i.outerHTML = icon(i.dataset.icon)));

let data,
  selected,
  key,
  busy = false,
  noticeTimer;
const dialog = $("dialog");
const providerName = (p) => (p?.provider === "antigravity" ? "Antigravity" : "Codex");
const isAGY = () => (current()?.provider || scope) === "antigravity";
const catalogProvider = () => (isAGY() ? "antigravity" : "codex");
const policy = () => (isAGY() ? data.agy_policy : data.policy);
const active = () =>
  data.accounts.find((p) => p.active && (p.provider || "codex") === catalogProvider());
const current = () => data.accounts.find((p) => p.id === selected);
const choice = () => data.accounts.find((p) => p.next && (p.provider || "codex") === catalogProvider());
const date = (v) =>
  v
    ? new Date(v).toLocaleString([], {
        month: "short",
        day: "numeric",
        hour: "numeric",
        minute: "2-digit",
      })
    : "—";
function duration(ms) {
  const minutes = Math.max(1, Math.ceil(ms / 60000)),
    h = Math.floor(minutes / 60);

  return h ? h + "h " + (minutes % 60) + "m" : minutes + "m";
}
function monitorInterval(p) {
  const seconds = p.refresh_interval_seconds;
  if (!Number.isInteger(seconds) || seconds < 60) return "";
  const minutes = Math.floor(seconds / 60);
  return minutes + " min" + (seconds % 60 ? " " + (seconds % 60) + " sec" : "");
}
const agyLoginIssue = (p) =>
  p.provider === "antigravity" && ["auth_required", "verification_required"].includes(p.health);
function healthLabel(p) {
  if (!p.enabled) return "Disabled";
  if (agyLoginIssue(p)) return title(p.label);
  if (p.cooldown_until && !["cooldown", "depleted"].includes(p.label))
    return p.label.startsWith("HTTP ") || p.live?.http_status === 429
      ? "On hold · " + title(p.label)
      : "On hold";
  return title(p.label);
}
const health = (p) => healthLabel(p) + (p.cached ? " · Cached" : "");
const isError = (p) =>
  p.enabled &&
  ((p.status && p.status !== "saved") ||
    (!["cooldown", "depleted"].includes(p.label) &&
      !["ready", "pending", "depleted", "cooldown", "deferred", "stale", "unsupported", "refresh_needed"].includes(
        p.health,
      )));
function advice(p) {
  if (!p.enabled) return "Enable this profile to include it in usage checks and switching.";
  if (p.provider === "antigravity" && p.status === "saved") {
    switch (p.health) {
      case "verification_required": return "Verify your Google account, then refresh usage.";
      case "local_error": return "Check that the AGY CLI is installed and available on PATH.";
      case "network_error": return "Check your network connection, then retry.";
      case "rate_limited": return "Requests are rate limited. Try again later.";
      case "unavailable": return "The AGY service is unavailable. Try again later.";
      case "forbidden": return "Check that your Google account has access to AGY.";
      case "model_error": return "Check the selected AGY model.";
      case "request_error": return "Review the rejected request before trying again.";
      case "timeout": return "The request timed out. Check the connection and try again.";
      case "capacity": return "The model is at capacity. Try again later.";
    }
  }
  if (p.cooldown_until && !agyLoginIssue(p)) return "On hold until " + date(p.cooldown_until) + ".";
  if (p.health === "route_error")
    return "Codex could not verify this workspace for the relay. Check the saved login and Codex version.";
  if (p.health === "unsupported") return "Live quota checks are unavailable for this login.";
  if (["auth_required", "refresh_failed"].includes(p.health))
    return (
      "Re-login required. Run zai relogin " + (p.provider === "antigravity" ? "agy " : "codex ") + p.name + "."
    );
  if (p.label === "depleted") return "Weekly quota is empty. Check again after the weekly reset.";
  if (p.label === "deferred") return "Usage check deferred until this profile moves up the queue or its next check is due.";
  if (p.live?.http_status === 429) {
    if (p.label === "cooldown") return "Five-hour quota is empty. Wait for the reset.";
    if (p.live.retry_at && new Date(p.live.retry_at) > Date.now())
      return "Try again after " + date(p.live.retry_at) + ".";
    if (p.label === "overloaded") return "The model is overloaded. Try again later.";
    if (p.label === "rate limited") return "Requests are rate limited. Try again later.";
    return "Sync usage to verify the latest quota.";
  }
  if (isError(p))
    return (
      "The last check failed. " +
      (p.live?.retry_at
        ? "Try again after " + date(p.live.retry_at) + "."
        : "Sync usage again or review the profile in the terminal.")
    );
  if (p.health === "pending" || p.cached) return "Sync usage for a current reading.";
  if (p.health === "depleted") return "This profile has no usable quota right now.";
  return "";
}

function facts(items) {
  return `<dl>${items.map(([k, v]) => `<div><dt>${esc(k)}</dt><dd title="${esc(v)}">${esc(v || "—")}</dd></div>`).join("")}</dl>`;
}
function infoPanel(p) {
  const q = p.quota,
    live = p.live,
    relay = p.relay;
  if (section === "pools") {
    if (!q?.windows?.length) return "<p>No saved balances. Sync usage for a current reading.</p>";
    return `<div class="pool-list">${q.windows
      .map(
        (w) =>
          `<div><span>${esc(w.pool_label || title(w.pool))}</span><b>${esc(w.label || (w.window === "short" ? "5 hours" : title(w.window)))}</b>
       ${meter(w, w.window)}<span>${w.reset_at ? "Resets " + esc(date(w.reset_at)) : "Reset unknown"}</span></div>`,
      )
      .join("")}</div>`;
  }
  if (section === "checks") {
    const result =
      relay?.health === "quota_exhausted"
        ? "Quota exhausted"
        : title(relay?.health?.replaceAll("_", " "));
    const items = [
      ["Last check", date(live?.checked_at)],
      ["Last reading", date(q?.observed_at)],
      [
        "Next check",
        data.monitor_running && p.enabled && !p.cooldown_until ? date(live?.next_check_at) : "—",
      ],
      [
        "Last outcome",
        live?.http_status ? "HTTP " + live.http_status : title(live?.health?.replaceAll("_", " ")),
      ],
      ["Failures", String(live?.consecutive_failures ?? "—")],
      ["Token refreshed", date(p.last_token_refresh)],
    ];
    if (live?.retry_at) items.push(["Retry after", date(live.retry_at)]);
    if (p.queue_position) items.push(["Projected standby", "#" + p.queue_position]);
    if (live?.fresh_until && live.deferred_for) items.push(["Quota fresh until", date(live.fresh_until)]);
    if (live?.limit_reset_at) items.push(["Reported reset", date(live.limit_reset_at)]);
    if (relay)
      items.push(
        ["Relay outcome", result + (relay.http_status ? " (HTTP " + relay.http_status + ")" : "")],
        ["Relay checked", date(relay.checked_at)],
      );
    return facts(items);
  }
  const auth =
    { chatgpt: "ChatGPT", google_oauth: "Google", apikey: "API key" }[p.auth_mode] || p.auth_mode;
  const items = [
    ["Provider", providerName(p)],
    ["Sign-in", auth],
    ["Plan", q?.plan ? title(q.plan) : "—"],
    ["Last check", date(live?.checked_at)],
    ["Check interval", monitorInterval(p)],
    isAGY() ? ["Quota family", "Gemini"] : ["Reset credits", String(q?.reset_credits ?? "—")],
    ["Active profile", active()?.name || "None"],
    ["Next profile", choice()?.name || "None eligible"],
    ["Switching", policy()?.mode === "auto" ? "Automatic" : "Manual"],
  ];
  return facts(items);
}
function canSwitch() {
  return isAGY() || (data.switch_supported && data.relay_status !== "unknown");
}
function rotation(p) {
  let action, label;
  if (!p.enabled) [action, label] = ["enable", "Enable profile"];
  else if (p.cooldown_until) [action, label] = ["clear-hold", "Clear hold"];
  else if (canSwitch() && p.active && choice()) [action, label] = ["next", "Switch to next"];
  else if (canSwitch() && !p.active && p.health === "ready") [action, label] = ["switch", "Use profile"];
  if (!action) return "";
  return `<button class="primary" data-action="${action}">${icon(action === "enable" ? "check" : "switch")}${label}</button>`;
}
function detailView() {
  const p = current(),
    panel = $("#content");
  panel.hidden = !p;
  if (!p) {
    panel.innerHTML = "";
    return;
  }
  const focus = panel.contains(document.activeElement) && document.activeElement.dataset;
  const tabs = [
    ["overview", "Overview"],
    ["pools", p.cached ? "Cached quota" : "Quota pools"],
    ["checks", "Checks"],
  ];
  const note = advice(p);
  const scroll = panel.querySelector(".information")?.scrollTop;
  const keepScroll = panel.dataset.profile === p.id && panel.dataset.openSection === section;
  panel.dataset.profile = p.id;
  panel.dataset.openSection = section;
  panel.innerHTML = `<div class="inspector">
    <div class="identity" title="${providerName(p)}">${icon(isAGY() ? "agy" : "codex")}<h2 title="${esc(p.name)}">${esc(p.name)}</h2></div>
    <div class="tabs" role="group" aria-label="Profile information">${tabs.map(([id, label]) => `<button data-section="${id}" aria-controls="details" aria-expanded="${id === section}">${label}${icon(id === section ? "down" : "up")}</button>`).join("")}</div>
    <div class="buttons">
      <button data-action="manage" class="square" aria-label="Manage profile" title="Manage profile">${icon("edits")}</button>
      <button class="outline" data-action="check" ${p.enabled ? "" : "disabled"}>${icon("refresh")}Sync usage</button>
      ${rotation(p)}
    </div>
  </div>
  <div id="details" class="information" ${section ? "" : "hidden"}>${section && note ? `<p class="message">${esc(note)}</p>` : ""}${section ? infoPanel(p) : ""}</div>`;
  if (keepScroll && scroll) $("#details").scrollTop = scroll;
  if (focus?.action || focus?.section) {
    const attr = focus.action ? "action" : "section";
    panel.querySelector(`[data-${attr}="${CSS.escape(focus[attr])}"]`)?.focus({ preventScroll: true });
  }
}
