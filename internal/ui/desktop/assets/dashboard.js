"use strict";

// Timestamps are the manager's last observation, independent of UI refreshes.
function age(at) {
  const elapsed = Date.now() - Date.parse(at);
  if (!Number.isFinite(elapsed) || elapsed < 0) return "—";
  const minutes = Math.floor(elapsed / 60000);
  if (minutes < 1) return "now";
  if (minutes < 60) return minutes + "m";
  if (minutes < 1440) return Math.floor(minutes / 60) + "h " + (minutes % 60) + "m";
  return Math.floor(minutes / 1440) + "d";
}
function serviceStatus() {
  const service = (name, label) => {
    const state = data[name + "_status"] || "unknown";
    const error = name === "monitor" && data.monitor_error;
    const tone = error ? "bad" : state === "running" ? "good" : state === "unknown" ? "wait" : "";
    return `<span class="state ${tone}"><i></i><span>${label} <b>${esc(state)}${error ? " · error" : ""}</b></span></span>`;
  };
  const activity =
    data.relay_status === "running"
      ? [
          [data.relay_clients, "client"],
          [data.relay_requests, "request"],
        ]
          .filter(([n]) => Number.isInteger(n))
          .map(([n, word]) => n + " " + word + (n === 1 ? "" : "s"))
          .join(" · ")
      : "";
  $("#services").innerHTML =
    service("monitor", "Monitor") +
    service("relay", data.relay_proxy ? "Proxy" : "Relay") +
    (activity ? `<span class="activity-count">${activity}</span>` : "");
}
function lastSwitch(event) {
  if (!event) return '<span class="last-switch">No switches recorded</span>';
  const from = event.from_name_at_switch || event.from || "None";
  const to = event.to_name_at_switch || event.to || "None";
  const reason = title(event.reason?.replaceAll("_", " "));
  const ageText = age(event.at);
  const elapsed = ageText === "now" || ageText === "—" ? ageText : ageText + " ago";
  return `<span class="last-switch" title="Last switch · ${esc(date(event.at) + " · " + from + " → " + to + " · " + reason)}">
     ${icon("history")}<time><span>Switched </span>${elapsed}</time>
     <span class="switch-path">${esc(from)} → ${esc(to)}</span>
     <span class="switch-reason">${esc(reason)}</span></span>`;
}
function jumpName(p, kind) {
  if (!p) return '<b class="wait">None</b>';
  const problem = isError(p) || p.cooldown_until || ["depleted", "cooldown"].includes(p.health);
  return `<button class="${kind}-name ${problem ? (isError(p) ? "bad" : "wait") : ""}" data-jump="${esc(p.id)}" title="${esc(p.name + " · " + health(p))}">${esc(p.name)}</button>`;
}
function errorCount(profiles) {
  const errors = profiles.filter(isError);
  if (!errors.length) return "";
  const first = errors.find((p) => p.active) || errors[0];
  return `<button class="bad" data-problem="${esc(first.id)}" title="Show checks for ${esc(first.name)}">${errors.length} error${errors.length === 1 ? "" : "s"}</button>`;
}
function providerStatus(provider, pol, event) {
  if (scope !== "all" && provider !== scope) return "";
  // The complete pool stays visible even if a search hides every row.
  const profiles = data.accounts.filter((p) => (p.provider || "codex") === provider);
  if (!profiles.length) return "";
  const current = profiles.find((p) => p.active);
  const next = profiles.find((p) => p.next);
  const count = profiles.filter((p) => p.eligible).length;
  const strategy = pol?.strategy === "round-robin" ? "flat" : pol?.strategy;
  const mode = pol ? [title(pol.mode), title(strategy)].join(" · ") : "Policy unknown";
  return `<div class="pool-status" data-provider="${provider}">
    <strong class="pool-name">${icon(provider === "antigravity" ? "agy" : "codex")}${providerName({ provider })}</strong>
    <div class="rotation"><span>Active</span>${jumpName(current, "current")}${icon("arrow")}<span>Next</span>${jumpName(next, "next")}</div>
    <div class="balance"><span class="${count ? "" : "wait"}">${count} standby</span>${errorCount(profiles)}</div>
    <div class="strategy">${esc(mode)}${pol?.quota_paused ? '<span class="wait">Quota paused</span>' : ""}</div>
    ${lastSwitch(event)}
  </div>`;
}
function summary() {
  const el = $("#summary");
  const focus = document.activeElement.dataset;
  el.innerHTML =
    providerStatus("codex", data.policy, data.last_switch) +
    providerStatus("antigravity", data.agy_policy, data.agy_last_switch);
  if (focus.jump || focus.problem) {
    const attr = focus.jump ? "jump" : "problem";
    el.querySelector(`[data-${attr}="${CSS.escape(focus[attr])}"]`)?.focus({ preventScroll: true });
  }
}
function display() {
  serviceStatus();
  summary();
  roster();
  detailView();
}
