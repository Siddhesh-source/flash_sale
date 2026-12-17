const apiOrigin = (new URLSearchParams(window.location.search).get("api") || window.location.origin).replace(/\/$/, "");
const stateKey = "night-signals:admin";
const state = JSON.parse(localStorage.getItem(stateKey) || "null") || {};
const $ = (id) => document.getElementById(id);

function save() { localStorage.setItem(stateKey, JSON.stringify(state)); }
function headers() { return { Accept: "application/json", ...(state.token ? { Authorization: `Bearer ${state.token}` } : {}) }; }
function setFeed(label, connected = false) {
  $("feed-status").textContent = label;
  $("feed-dot").classList.toggle("is-live", connected);
  $("feed-time").textContent = connected ? new Date().toLocaleTimeString("en-IN", { hour: "2-digit", minute: "2-digit" }) : "";
}
function showLogin(message = "") { $("admin-login").classList.remove("is-hidden"); $("admin-dashboard").classList.add("is-hidden"); $("admin-login-error").textContent = message; }
function showDashboard() { $("admin-login").classList.add("is-hidden"); $("admin-dashboard").classList.remove("is-hidden"); }
function formatWindow(start, end) { return `${new Date(start).toLocaleString("en-IN", { dateStyle: "medium", timeStyle: "short" })} – ${new Date(end).toLocaleTimeString("en-IN", { timeStyle: "short" })}`; }
function renderSale(result) {
  const sale = result.sale || result;
  const stats = result.stats || {};
  $("sale-name").textContent = sale.name || "Unnamed sale";
  $("sale-window").textContent = sale.start_time && sale.end_time ? formatWindow(sale.start_time, sale.end_time) : "Window unavailable";
  $("sale-state").textContent = sale.status || "Unknown state";
  $("metric-sold").textContent = stats.total != null && stats.available != null && stats.reserved != null ? stats.total - stats.available - stats.reserved : "—";
  $("metric-held").textContent = stats.reserved ?? "—";
  $("metric-available").textContent = stats.available ?? "—";
  $("admin-message").textContent = "Inventory values are from the sale snapshot. Operational signals show only values supplied by the server.";
  renderSignals(result.signals || {});
}
function renderSignals(signals) {
  const values = [["signal-queue", signals.queue_depth], ["signal-admitted", signals.admitted_users], ["signal-bots", signals.blocked_bots], ["signal-drift", signals.reconciliation_drift], ["signal-payments", signals.payment_failures]];
  values.forEach(([id, value]) => { $(id).textContent = value ?? "—"; });
  $("signal-health").textContent = signals.service_health || "Unknown";
}
async function loadSale() {
  const id = $("sale-id").value.trim();
  if (!id) return;
  state.saleId = id; save();
  const response = await fetch(`${apiOrigin}/api/sales/${encodeURIComponent(id)}`, { headers: headers() });
  if (!response.ok) { $("admin-message").textContent = "That sale could not be loaded. Check the ID and try again."; return; }
  renderSale(await response.json());
  connectFeed();
}
async function connectFeed() {
  try {
    if (!state.saleId) { setFeed("Select a sale for live signals"); return; }
    const response = await fetch(`${apiOrigin}/admin/stream?sale_id=${encodeURIComponent(state.saleId)}`, { headers: headers() });
    if (!response.ok) throw new Error("unavailable");
    const result = await response.json();
    renderSignals(result.signals || {});
    setFeed("Live snapshot connected", true);
  } catch (_) {
    setFeed("Snapshot feed not connected");
  }
}
async function login(event) {
  event.preventDefault();
  const name = $("admin-name").value.trim();
  let response;
  try {
    response = await fetch(`${apiOrigin}/auth/demo-token`, { method: "POST", headers: { "Content-Type": "application/json", Accept: "application/json" }, body: JSON.stringify({ name }) });
  } catch (_) {
    showLogin("The API could not be reached. Open this page with ?api=https://your-api.example.com.");
    return;
  }
  if (response.status === 404 || response.status === 405) {
    showLogin("This static preview has no API attached. Open it with ?api=https://your-api.example.com.");
    return;
  }
  if (!response.ok) { showLogin(response.status === 401 || response.status === 403 ? "This operator identity is not allowed." : "We could not verify that operator identity."); return; }
  const result = await response.json();
  if (result.role !== "admin") { showLogin("This room is for administrators only."); return; }
  state.token = result.token; save(); showDashboard(); if (state.saleId) { $("sale-id").value = state.saleId; await loadSale(); } connectFeed();
}
$("admin-login-form").addEventListener("submit", login);
$("load-sale").addEventListener("click", loadSale);
$("admin-sign-out").addEventListener("click", () => { localStorage.removeItem(stateKey); window.location.reload(); });
if (state.token) { showDashboard(); if (state.saleId) { $("sale-id").value = state.saleId; loadSale(); } connectFeed(); }
