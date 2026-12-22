"use strict";
function show(name, body) {
  $("#dialog-title").textContent = name;
  $("#body").innerHTML = body;
  $("#failure").textContent = "";
  if (!dialog.open) dialog.showModal();
}
function form(button, body) {
  return `<form>${body}<div class="buttons"><button type="button" data-action="cancel">Cancel</button>
 <button type="submit" class="primary">${button}</button></div></form>`;
}
function onSave(action, fields) {
  $("dialog form").onsubmit = (e) => {
    e.preventDefault();
    const patch = fields(new FormData(e.target));
    if (patch === null) return dialog.close();
    work(() => change(action, patch));
  };
}
function openServices() {
  const proxy = data.relay_proxy;
  const available =
    !proxy && [data.monitor_status, data.relay_status].every((s) => ["running", "stopped"].includes(s));
  const bothStopped = data.monitor_status === "stopped" && data.relay_status === "stopped";
  const services = ["monitor", "relay"].map((service) => {
    const status = data[service + "_status"],
      on = status === "running";
    let note = "";
    if (service === "monitor") {
      if (data.monitor_foreground) note = " · In terminal dashboard";
      if (data.monitor_watch) note += " · Watching quota errors";
    }
    if (service === "relay" && on)
      note = `${data.relay_temporary ? " · Temporary" : ""} · ${data.relay_clients} attached · ${data.relay_requests} in progress`;
    const jointStart = data.auto_start && bothStopped;
    return `<div class="switchline"><div><h3>${service === "monitor" ? "Usage monitor" : proxy ? "Linked Codex HTTP proxy" : "Codex HTTPS relay"}</h3>
   <small>${esc(title(status) + note)}</small></div>${
     jointStart || (proxy && service === "relay")
       ? ""
       : `<button data-action="${on ? "stop" : "start"}" data-service="${service}"
    class="outline" ${on || (status === "stopped" && (!data.auto_start || available)) ? "" : "disabled"}>${on ? "Stop" : "Start"}</button>`
   }</div>`;
  });
  show(
    "Services",
    `<p>Services keep running after this window closes. The monitor checks usage and applies your switching policy.</p>
 ${data.monitor_error ? `<p class="bad">${esc(data.monitor_error)}</p>` : ""}
 ${services.join("")}
 ${
   data.switch_supported
     ? `<div class="switchline"><div><h3>Automatic startup</h3>
 <small>${data.auto_start ? "On" : "Off"} · Start both when opening the terminal dashboard or starting either service.</small></div>
 <button class="outline" data-action="startup" data-mode="${data.auto_start ? "disable" : "enable"}">${data.auto_start ? "Disable" : "Enable"}</button></div>`
     : ""
 }
 ${bothStopped ? '<button class="primary" data-action="start" data-service="both">Start both services</button>' : ""}
 <p>${
   proxy
     ? "Run <code>zai disable proxy</code> and <code>zai stop proxy</code> to return to direct Codex access."
     : "Codex switches affect all attached Codex clients. Run <code>zai launch codex --relay</code> in a terminal, then type <code>//zai help</code> in Codex."
 }</p>`,
  );
}
let proxyData;
async function openProxyManager() {
  proxyData = await api("proxy-overview");
  renderProxyManager();
}
function proxyStatusTone(status) {
  return status === "ready" ? "good" : status === "cooldown" ? "wait" : status === "disabled" ? "muted" : "bad";
}
function renderProxyManager() {
  if (!proxyData) return;
  const endpoints = proxyData.endpoints || [];
  const profiles = proxyData.profiles || [];
  const policy = proxyData.policy || {};
  const fallback = policy.proxy_fallback || "kill-switch";
  const endpointRows = endpoints.map((p) => `<tr><td><strong>${esc(p.name)}</strong><small>${esc(p.url)}</small></td><td>${esc(p.pool)}</td><td>${p.members}/${p.seats}</td><td><span class="state ${proxyStatusTone(p.status)}"><i></i>${esc(p.status || "unknown")}</span></td><td><button class="subtle" data-action="proxy-${p.enabled ? "disable" : "enable"}" data-name="${esc(p.name)}">${p.enabled ? "Disable" : "Enable"}</button></td></tr>`).join("");
  const routeRows = profiles.map((p) => `<tr><td><strong>${esc(p.profile)}</strong></td><td>${esc(p.mode)}</td><td>${esc(p.proxy || "Direct")}</td><td>${p.direct_fallback ? "Direct fallback" : p.available ? "Assigned" : "Unavailable"}</td></tr>`).join("");
  show("Proxy Manager", `<div class="proxy-tabs" role="tablist"><button type="button" data-proxy-tab="0" class="active">Overview</button><button type="button" data-proxy-tab="1">Routes</button><button type="button" data-proxy-tab="2">Health</button><button type="button" data-proxy-tab="3">Policy</button></div>
    <section class="proxy-pane" data-proxy-pane="0"><div class="proxy-summary"><strong>${endpoints.length}</strong><span>saved endpoints</span><strong>${endpoints.filter((p) => p.status === "ready").length}</strong><span>ready</span><strong>${esc(proxyData.default || "direct")}</strong><span>new profile route</span></div><table class="proxy-table"><thead><tr><th>Endpoint</th><th>Pool</th><th>Seats</th><th>Status</th><th></th></tr></thead><tbody>${endpointRows || '<tr><td colspan="5">No outbound proxies configured.</td></tr>'}</tbody></table></section>
    <section class="proxy-pane" data-proxy-pane="1" hidden><table class="proxy-table"><thead><tr><th>Profile</th><th>Route</th><th>Proxy</th><th>Status</th></tr></thead><tbody>${routeRows || '<tr><td colspan="4">No profile routes configured.</td></tr>'}</tbody></table></section>
    <section class="proxy-pane" data-proxy-pane="2" hidden><p>Checks test the configured proxy first hop. They do not send an OpenAI request.</p><div class="proxy-checks">${endpoints.map((p) => `<div class="switchline"><div><h3>${esc(p.name)}</h3><small>${esc(p.status || "unknown")}${p.retry_at ? " · retry " + esc(date(p.retry_at)) : ""}</small></div><button class="outline" data-action="proxy-check" data-name="${esc(p.name)}">Check</button></div>`).join("") || "<p>No outbound proxies configured.</p>"}</div></section>
    <section class="proxy-pane" data-proxy-pane="3" hidden><div class="switchline"><div><h3>Proxy failover</h3><small>${esc(policy.proxy_failover || "strict")}</small></div></div><div class="switchline"><div><h3>Unavailable proxy fallback</h3><small>${fallback === "direct" ? "Direct networking is allowed after proxy failure." : "Requests are blocked when the assigned proxy is unavailable."}</small></div><button class="outline" data-action="proxy-fallback">${fallback === "direct" ? "Use kill-switch" : "Allow direct fallback"}</button></div></section>
    <div class="buttons"><button type="button" data-action="proxy-check-all" class="outline">Check all</button><button type="button" data-action="proxy-manager" class="outline">Refresh</button><button type="button" data-action="cancel">Close</button></div>`);
  document.querySelectorAll("[data-proxy-tab]").forEach((button) => {
    button.onclick = () => {
      document.querySelectorAll("[data-proxy-tab]").forEach((item) => item.classList.toggle("active", item === button));
      document.querySelectorAll("[data-proxy-pane]").forEach((pane) => (pane.hidden = pane.dataset.proxyPane !== button.dataset.proxyTab));
    };
  });
}
function editPolicy() {
  const p = policy();
  if (!p) return notice("Install matching versions of zai and zai-desktop.");
  const agy = isAGY();
  const quota = p.quota_paused ? "off" : "on";
  const options = (values) => values.map(([k, v]) => `<option value="${k}">${v}</option>`).join("");
  const percent = (name, label, value) =>
    `<label>${label} (%)<input name="${name}" required type="number" min="0" max="100" step="any" value="${esc(value)}"></label>`;
  // Older CLIs omit these fields and do not accept the corresponding flags.
  const routes = Number.isFinite(p.alternate_threshold_percent) && !!p.family_fallback;
  const daemonPolicy = !agy && ["graceful", "restart", "ignore"].includes(p.daemon_policy);
  const thresholds = agy
    ? `<div class="threshold-fields">
         ${percent("threshold", "Gemini threshold", p.threshold_percent)}
         ${percent("reviewThreshold", "Claude / GPT threshold", p.alternate_threshold_percent)}
       </div><small>Both 5h and weekly limits apply. Automatic selection uses Gemini.</small>`
    : routes
      ? `<div class="threshold-fields">
         ${percent("threshold", "Codex 5h threshold", p.threshold_percent)}
         ${percent("reviewThreshold", "Review 5h threshold", p.alternate_threshold_percent)}
       </div>
       <label>Default route fallback<select name="fallback">${options([
         ["same-family-first", "Same quota family first"],
         ["same-account-first", "Same account first"],
         ["strict-family", "Requested family only"],
       ])}</select></label>`
      : percent("threshold", "Five-hour threshold", p.threshold_percent);
  show(
    (agy ? "Antigravity" : "Codex") + " switching",
    form(
      "Save changes",
      `<label>Mode<select name="mode">
 ${options([
   ["manual", "Manual"],
   ["auto", "Automatic"],
 ])}</select></label>
 <label>Strategy<select name="strategy">${options([
   ["flat", "Sequential profile list (flat)"],
   ["smart", "Equalize weekly quota (smart)"],
   ["round-robin", "Sequential profile list (legacy round-robin)"],
 ])}</select></label>
 ${thresholds}
 ${
   daemonPolicy
     ? `<label>Daemon handling<select name="daemonPolicy">${options([
         ["graceful", "Restart only when idle"],
         ["restart", "Restart even when busy"],
         ["ignore", "Require daemon stopped"],
       ])}</select></label>`
     : ""
 }
 <label>Quota switching<select name="quota" aria-describedby="quota-note">
 ${options([
   ["on", "Enabled"],
   ["off", "Paused"],
 ])}</select>
 <small id="quota-note">Pausing keeps your quota rules. In automatic mode, configured health checks can still trigger a switch.</small></label>
 <p>Automatic switching can continue a conversation under another account. Use only trusted profiles.</p>
 <small>${p.pools ? "Quota pools take priority for standby selection. " : ""}Edit advanced rules in the terminal dashboard.</small>`,
    ),
  );
  $('select[name="mode"]').value = p.mode;
  $('select[name="strategy"]').value = p.strategy;
  if (routes && !agy) $('select[name="fallback"]').value = p.family_fallback;
  if (daemonPolicy) $('select[name="daemonPolicy"]').value = p.daemon_policy;
  $('select[name="quota"]').value = quota;
  onSave("policy", (fields) => {
    const mode = fields.get("mode");
    const strategy = fields.get("strategy");
    const threshold = Number(fields.get("threshold"));
    const patch = {};
    if (mode !== p.mode || strategy !== p.strategy || threshold !== p.threshold_percent)
      Object.assign(patch, { mode, strategy, threshold });
    if (routes || agy) {
      const reviewThreshold = Number(fields.get("reviewThreshold"));
      if (reviewThreshold !== p.alternate_threshold_percent) patch.reviewThreshold = reviewThreshold;
      if (!agy && fields.get("fallback") !== p.family_fallback) patch.fallback = fields.get("fallback");
    }
    if (fields.get("quota") !== quota) patch.quota = fields.get("quota");
    if (daemonPolicy && fields.get("daemonPolicy") !== p.daemon_policy)
      patch.daemonPolicy = fields.get("daemonPolicy");
    return Object.keys(patch).length ? patch : null;
  });
}
function profileForm(p) {
  const adding = !p;
  show(
    adding ? "Import current login" : "Rename profile",
    form(
      adding ? "Import login" : "Rename",
      `
 ${adding ? "<p>Register the file-based login in your current Codex home. Your conversations stay in that home.</p>" : ""}
 <label>Profile name<input name="name" value="${esc(p?.name)}" autocomplete="off" required maxlength="64" pattern="[a-z0-9][a-z0-9_\\-]{0,63}">
 <small>Use lowercase letters, numbers, hyphens or underscores. Start with a letter or number.</small></label>
 ${adding ? "<p>To sign in with a new account, run <code>zai login codex work</code> in your terminal.</p>" : ""}`,
    ),
  );
  onSave(adding ? "import" : "rename", (fields) => ({ id: p?.id, name: fields.get("name") }));
  $("dialog input").select();
}
function editInterval(p) {
  // The CLI stores a Go duration and accepts whole seconds.
  const maxSeconds = 9223372036;
  const maxMinutes = Math.floor(maxSeconds / 60);
  show(
    "Monitor interval",
    form(
      "Save interval",
      `<p>How often should the monitor check usage for <strong>${esc(p.name)}</strong>?</p>
 <div class="interval-fields">
   <label>Minutes<input name="minutes" required type="number" inputmode="numeric" min="1" max="${maxMinutes}" step="1" aria-describedby="interval-note"></label>
   <label>Seconds<input name="seconds" required type="number" inputmode="numeric" min="0" max="59" step="1" aria-describedby="interval-note"></label>
 </div>
 <button type="button" class="subtle" id="default-interval">Use default (30 min)</button>
 <p id="interval-note">Minimum 1 minute. Shorter intervals can bring the next check forward. Longer intervals apply after the next successful check.</p>
 ${p.enabled ? "" : "<small>The monitor skips disabled profiles.</small>"}`,
    ),
  );
  const minutes = $('input[name="minutes"]');
  const seconds = $('input[name="seconds"]');
  const limitSeconds = () => {
    seconds.max = minutes.valueAsNumber === maxMinutes ? maxSeconds % 60 : 59;
  };
  function fill(value) {
    minutes.value = Math.floor(value / 60);
    seconds.value = value % 60;
    limitSeconds();
    minutes.focus();
    minutes.select();
  }
  fill(p.refresh_interval_seconds);
  minutes.oninput = limitSeconds;
  $("#default-interval").onclick = () => fill(1800);
  onSave("interval", (fields) => ({
    id: p.id,
    intervalSeconds: Number(fields.get("minutes")) * 60 + Number(fields.get("seconds")),
  }));
}
function request(action, el) {
  const p = current();
  switch (action) {
    case "proxy-manager":
      return work(openProxyManager);
    case "proxy-check":
      return work(async () => {
        await api("proxy-check", { name: el.dataset.name });
        proxyData = await api("proxy-overview");
        renderProxyManager();
      });
    case "proxy-check-all":
      return work(async () => {
        await api("proxy-check-all");
        proxyData = await api("proxy-overview");
        renderProxyManager();
      });
    case "proxy-enable":
    case "proxy-disable":
      return work(async () => {
        await api(action, { name: el.dataset.name });
        proxyData = await api("proxy-overview");
        renderProxyManager();
      });
    case "proxy-fallback":
      return work(async () => {
        const fallback = proxyData?.policy?.proxy_fallback === "direct" ? "kill-switch" : "direct";
        await api("proxy-fallback", { proxyFallback: fallback });
        proxyData = await api("proxy-overview");
        renderProxyManager();
      });
    case "cancel":
      dialog.close();
      return;
    case "add":
      show(
        "Add profile",
        `
        <div class="switchline"><div><h3>Codex</h3><small>Import your current file-based login.</small></div><button data-action="import" class="primary">Import login</button></div>
        <p>For a new login, run one of these commands in your terminal. Replace <code>work</code> with a profile name.</p>
        <div class="switchline"><h3>Codex</h3><code>zai login codex work</code></div>
        <div class="switchline"><h3>Antigravity</h3><code>zai login agy work</code></div>
        <small>Reload the profile list after sign-in.</small>`,
      );
      return;
    case "help":
      show(
        "Keyboard shortcuts",
        [
          ["Find profile", "/"],
          ["Select profile", "↑ ↓"],
          ["Review activation", "Enter"],
          ["Switch to next", "R"],
          ["Check usage", "U"],
          ["Toggle details", "."],
          ["Show quota pools", "V"],
          ["Show check results", "!"],
          ["Manage profile", "M"],
          ["Switching policy", "F"],
          ["Keyboard shortcuts", "?"],
          ["Close dialog", "Esc"],
        ]
          .map(([action, key]) => `<div class="switchline">${action}<kbd>${key}</kbd></div>`)
          .join(""),
      );
      return;
    case "import":
      profileForm();
      return;
    case "rename":
      profileForm(p);
      return;
    case "interval":
      editInterval(p);
      return;
    case "manage":
      show(
        p.name,
        `<p>Profile controls</p>
   <div class="switchline">Name<button class="outline" data-action="rename">Rename</button></div>
   ${monitorInterval(p) ? `<div class="switchline"><div>Monitor interval<small>${monitorInterval(p)}</small></div><button class="outline" data-action="interval" aria-label="Edit monitor interval">Edit</button></div>` : ""}
   ${p.enabled ? `<div class="switchline">Temporary hold<button class="outline" data-action="${p.cooldown_until ? "clear-hold" : "hold"}">${p.cooldown_until ? "Clear hold" : "Hold for 1 hour"}</button></div>` : ""}
   <div class="switchline">Profile access<button class="outline" data-action="${p.enabled ? "disable" : "enable"}">${p.enabled ? "Disable" : "Enable"}</button></div>
   <p>To renew this login, run <code>zai relogin ${isAGY() ? "agy" : "codex"} ${esc(p.name)}</code> in the terminal.</p>`,
      );
      return;
    case "policy":
      editPolicy();
      return;
    case "services":
      openServices();
      return;
    case "history":
      return work(async () => {
        const result = await api("history", { provider: catalogProvider() });
        show(
          (isAGY() ? "Antigravity" : "Codex") + " switch history",
          (result.history || [])
            .map(
              (h) =>
                `<div class="switchline"><div>${esc(h.from_name_at_switch || h.from || "None")} → <b>${esc(h.to_name_at_switch || h.to || "None")}</b><small>${esc(title(h.reason.replaceAll("_", " ")))}</small></div><small>${date(h.at)}</small></div>`,
            )
            .join("") || "<p>No profile switches yet.</p>",
        );
      });
    case "next":
    case "switch": {
      const target = action === "next" ? choice() : p;
      if (!target || !canSwitch())
        return notice("No available standby. Check the provider and refresh usage.");
      show(
        "Switch to " + target.name + "?",
        form(
          "Switch profile",
          `<p>${isAGY() ? "This changes the profile for all Antigravity workspaces. Resuming this conversation requires shared history." : data.relay_running ? "The next request from every attached relay client will use this account." : "This changes the login in your shared Codex home. Finish active turns first."} A resumed conversation can share previous messages with this account.</p>`,
        ),
      );
      onSave(action, () => ({ id: target.id }));
      return;
    }
    case "disable":
      show(
        "Disable " + p.name + "?",
        form(
          "Disable profile",
          "<p>Disabling removes the profile from rotation and clears its selection if active. Its saved login stays on disk.</p>",
        ),
      );
      onSave("disable", () => ({ id: p.id }));
      return;
    case "start":
    case "stop":
      return work(() => change(action, { service: el.dataset.service, autoStart: data.auto_start }));
    case "startup":
      return work(() => change(action, { mode: el.dataset.mode }));
    case "check":
    case "hold":
    case "clear-hold":
    case "enable":
      return work(() => change(action, { id: p.id }));
  }
}
