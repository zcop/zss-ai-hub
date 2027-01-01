"use strict";
let scope = "all",
  order = "rank",
  descending = false,
  section = "",
  rows = [];
const columns = [
  ["name", "Name"],
  ["provider", "Provider"],
  ["rank", "Role"],
  ["label", "Health"],
  ["short", "5h left"],
  ["weekly", "Weekly left"],
  ["checked", "Checked"],
  ["reset", "Resets in"],
  ["credits", "Refills"],
  ["plan", "Plan"],
];
const rank = (p) => (p.active ? 0 : p.next ? 1 : p.eligible ? 2 : p.enabled ? 3 : 4);
const pool = (p) => p.quota_family || (p.provider === "antigravity" ? "gemini" : "codex");
const showQuotaValues = (p) => !p.cached || p.deferred_quota;
const refillCount = (p) => showQuotaValues(p) ? p.quota?.reset_credits : null;
function reading(p, window) {
  if (showQuotaValues(p)) return p.quota?.windows?.find((w) => w.pool === pool(p) && w.window === window);
}
function valueFor(p) {
  switch (order) {
    case "rank":
      return rank(p);
    case "short":
    case "weekly":
      return reading(p, order)?.remaining_percent;
    case "reset":
      return Date.parse(reading(p, "short")?.reset_at) || null;
    case "checked":
      return p.enabled ? Date.parse(p.live?.checked_at) || null : null;
    case "credits":
      return refillCount(p);
    case "plan":
      return p.quota?.plan || null;
    default:
      return p[order];
  }
}
function compare(a, b) {
  const av = valueFor(a),
    bv = valueFor(b);
  if (av == null || bv == null) return (av == null) - (bv == null);
  const cmp = typeof av === "string" ? av.localeCompare(bv) : av - bv;
  return descending ? -cmp : cmp;
}
function roleLabel(p) {
  if (p.active) return "Active";
  if (!p.enabled) return "—";
  if (p.provider === "antigravity" && p.status === "saved" && !p.live) return "Manual";
  return p.role;
}
function status(p) {
  let tone = "";
  if (isError(p)) tone = "bad";
  else if (p.enabled && p.health === "ready" && !p.cooldown_until) tone = "good";
  else if (p.enabled && !["pending", "unsupported"].includes(p.health)) tone = "wait";
  return `<span class="state ${tone}" title="${esc(health(p))}"><i></i><span>${esc(healthLabel(p))}</span></span>`;
}
function meter(w, type) {
  const n = w?.remaining_percent;
  if (!Number.isFinite(n) || n < 0 || n > 100) return '<span class="unknown">—</span>';
  const value = n > 0 && n < 1 ? "&lt;1" : n > 99 && n < 100 ? "&gt;99" : +n.toFixed(1);
  return `<span class="meter ${esc(type)} ${n === 0 ? "empty" : n <= 10 ? "low" : ""}">
    <progress max="100" value="${n}" aria-label="${type === "short" ? "5 hours" : esc(title(type))} remaining"></progress>
    <b>${value}<small>%</small></b></span>`;
}
function countdown(w, now = Date.now()) {
  const ms = Date.parse(w?.reset_at) - now;
  if (!Number.isFinite(ms)) return '<span class="unknown">—</span>';
  const text = ms <= 0 ? "Due" : duration(ms).replace(/([hm])/g, "<small>$1</small>");
  return `<span title="${esc(date(w.reset_at))}">${text}</span>`;
}
function profileRow(p) {
  const id = esc(p.id),
    name = esc(p.name);
  const a = reading(p, "short"),
    b = reading(p, "weekly");
  const plan = p.quota?.plan ? esc(title(p.quota.plan)) : "—";
  const checked = p.enabled ? p.live?.checked_at : null;
  const quotaNow = Date.now() + (p.quota_offset_seconds || 0) * 1000;
  const quota = !showQuotaValues(p)
    ? '<td class="cached" colspan="2">Cached</td>'
    : `<td class="short-left">${meter(a, "short")}</td><td class="weekly-left">${meter(b, "weekly")}</td>`;
  return `<tr data-row="${id}" class="${p.enabled ? "" : "disabled"}" aria-selected="${selected === p.id}">
    <td><button class="select" data-id="${id}" aria-current="${selected === p.id}" title="${name}">
      <strong>${name}</strong>${p.next ? '<span class="next">Next</span>' : ""}</button></td>
    <td><span class="provider" title="${providerName(p)}">${icon(p.provider === "antigravity" ? "agy" : "codex")}${providerName(p)}</span></td>
    <td><span class="role ${p.active ? "active" : ""}">${esc(roleLabel(p))}</span></td>
    <td>${status(p)}</td>
    ${quota}
    <td class="checked" title="${esc(date(checked))}">${age(checked).replace(/(\d)([dhm])/g, "$1<small>$2</small>")}</td>
    <td class="reset"><div class="times" title="5h / Weekly reset">${countdown(a, quotaNow)}<i></i>${countdown(b, quotaNow)}</div></td>
    <td class="credits">${esc(refillCount(p) ?? "—")}</td>
    <td class="plan" title="${plan}">${plan}</td>
    <td><button class="square" data-action="manage" aria-label="Manage ${name}" title="Manage profile">${icon("more")}</button></td>
  </tr>`;
}
function roster() {
  const query = $("#filter").value.trim().toLowerCase();
  rows = data.accounts
    .filter(
      (p) =>
        (scope === "all" || (p.provider || "codex") === scope) && p.name.toLowerCase().includes(query),
    )
    .sort(compare);
  // A refresh may reorder the table. Keep the selected stable ID in view.
  const previous = selected;
  if (!rows.some((p) => p.id === selected)) selected = (rows.find((p) => p.active) || rows[0])?.id;
  $("#count").textContent = rows.length;
  document
    .querySelectorAll("[data-scope]")
    .forEach((b) => b.setAttribute("aria-pressed", b.dataset.scope === scope));
  const focus = document.activeElement?.dataset;
  const focusedRow = document.activeElement.closest("[data-row]")?.dataset.row;
  $("#columns").innerHTML =
    columns
      .map(
        ([field, label]) =>
          `<th scope="col" class="col-${field}" aria-sort="${field !== order ? "none" : descending ? "descending" : "ascending"}">
       <button data-sort="${field}" title="Sort by ${label}">${label}${field === "reset" ? "<span>5h / Weekly</span>" : ""}${icon(field === order ? (descending ? "down" : "up") : "sort")}</button>
     </th>`,
      )
      .join("") + '<th aria-label="Actions"></th>';
  $("#list").innerHTML = rows.map(profileRow).join("");
  $("table").hidden = !rows.length;
  if (selected && selected !== previous) $("#scroll").scrollTop = 0;
  $("#empty").hidden = !!rows.length;
  if (!rows.length) {
    $("#empty").innerHTML = query
      ? `${icon("search")}<h2>No matching profiles</h2><button class="outline" data-action="clear">Clear search</button>`
      : `<img src="/mark.svg" alt="" width="44" height="44"><h2>${scope === "all" ? "Add your first profile" : "No " + providerName({ provider: scope }) + " profiles"}</h2>
       <p>Import an existing Codex login or sign in from the terminal.</p><button class="primary" data-action="add">${icon("plus")}Add profile</button>`;
  }
  if (focusedRow && focus.action === "manage") {
    $("#list")
      .querySelector(`[data-row="${CSS.escape(focusedRow)}"] [data-action="manage"]`)
      ?.focus({ preventScroll: true });
  } else if (focus?.id || focus?.sort) {
    const attr = focus.id ? "id" : "sort";
    document
      .querySelector(`[data-${attr}="${CSS.escape(focus[attr])}"]`)
      ?.focus({ preventScroll: true });
  }
}
function selectRow(id, focus = false) {
  if (!rows.some((p) => p.id === id)) return;
  selected = id;
  for (const row of $("#list").rows) {
    const on = row.dataset.row === id;
    row.setAttribute("aria-selected", on);
    row.querySelector(".select").setAttribute("aria-current", on);
    if (on && focus) {
      row.querySelector(".select").focus({ preventScroll: true });
    }
  }
  showDetails();
}
function showDetails() {
  detailView();
  // Expanding the inspector can change the visible height of the list.
  $('#list tr[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
}
