async function text(path) {
  const r = await fetch(path);
  if (!r.ok) throw new Error(await r.text());
  return await r.text();
}

async function json(path) {
  const r = await fetch(path);
  if (!r.ok) throw new Error(await r.text());
  return await r.json();
}

function escapeHTML(value) {
  return String(value)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

function parseMetrics(body) {
  const out = {};
  for (const line of body.split("\n")) {
    if (!line || line[0] === "#") continue;
    const idx = line.lastIndexOf(" ");
    if (idx === -1) continue;
    out[line.slice(0, idx).trim()] = line.slice(idx + 1).trim();
  }
  return out;
}

function formatDuration(seconds) {
  const s = Number(seconds) || 0;
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${s % 60}s`;
  const h = Math.floor(m / 60);
  return `${h}h ${m % 60}m`;
}

function setHealthPill(state, label) {
  const pill = document.getElementById("health-pill");
  if (!pill) return;
  pill.className = `pill pill-${state}`;
  pill.innerHTML = `<span class="pill-dot"></span>${escapeHTML(label)}`;
}

function renderSummary(status) {
  const rows = [
    ["version", status.version || "dev"],
    ["uptime", formatDuration(status.uptime_s || 0)],
    ["vms", status.vms_managed ?? 0],
    ["lifecycle stops", status.lifecycle_enforced ?? 0],
  ];
  document.getElementById("summary").innerHTML = rows.map(([k, v]) =>
    `<div class="metric"><span class="metric-label">${escapeHTML(k)}</span><div class="metric-value">${escapeHTML(v)}</div></div>`).join("");
}

function renderMetrics(metrics) {
  const entries = Object.entries(metrics);
  const countEl = document.getElementById("metrics-count");
  if (countEl) countEl.textContent = `${entries.length} series`;
  document.getElementById("metrics").innerHTML = entries.map(([k, v]) =>
    `<tr><td><code>${escapeHTML(k)}</code></td><td class="num">${escapeHTML(v)}</td></tr>`).join("");
}

function renderEvents(events) {
  const list = Array.isArray(events) ? events : [];
  const countEl = document.getElementById("events-count");
  if (countEl) countEl.textContent = `${list.length} events`;
  if (list.length === 0) {
    document.getElementById("events").textContent = "No recent events.";
    return;
  }
  document.getElementById("events").textContent = list.map(e => JSON.stringify(e)).join("\n");
}

function updateStatusPills(status, metrics) {
  const storageWarn = Object.keys(metrics).some(k => k.includes('coved_storage_state{state="warn"}'));
  const storageCrit = Object.keys(metrics).some(k => k.includes('coved_storage_state{state="critical"}') || k.includes('coved_storage_state{state="error"}'));
  const stopErrors = Number(metrics.coved_lifecycle_stop_errors_total || status.lifecycle_errors || 0);
  if (storageCrit || stopErrors > 0) {
    setHealthPill("error", "Error");
  } else if (storageWarn) {
    setHealthPill("warning", "Warning");
  } else {
    setHealthPill("running", "Running");
  }
}

async function refresh() {
  try {
    const params = new URLSearchParams(location.search);
    const fleet = params.get("mode") === "fleet";
    const [status, metricsBody, events] = await Promise.all([
      json("/api/status"),
      text("/metrics"),
      json("/api/events"),
    ]);
    const metrics = parseMetrics(metricsBody);
    renderSummary(status);
    renderMetrics(metrics);
    renderEvents(events);
    updateStatusPills(status, metrics);
    if (fleet) {
      document.body.dataset.mode = "fleet";
      document.querySelector("h1").textContent = "coved fleet view";
    }
  } catch (e) {
    setHealthPill("error", "Error");
    document.getElementById("events").textContent = e.message;
  }
}

refresh();
setInterval(refresh, 5000);
