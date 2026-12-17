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
  $("admin-message").textContent = "Inventory values are from the sale snapshot. Queue, drift, payment and health signals require /admin/stream.";
}
async function loadSale() {
  const id = $("sale-id").value.trim();
  if (!id) return;
  state.saleId = id; save();
  const response = await fetch(`${apiOrigin}/api/sales/${encodeURIComponent(id)}`, { headers: headers() });
  if (!response.ok) { $("admin-message").textContent = "That sale could not be loaded. Check the ID and try again."; return; }
  renderSale(await response.json());
}
async function connectFeed() {
  try {
    const response = await fetch(`${apiOrigin}/admin/stream`, { headers: headers() });
    if (!response.ok) throw new Error("unavailable");
    setFeed("Live snapshot connected", true);
  } catch (_) {
    setFeed("Snapshot feed not connected");
  }
}
async function login(event) {
  event.preventDefault();
  const name = $("admin-name").value.trim();
  const response = await fetch(`${apiOrigin}/auth/demo-token`, { method: "POST", headers: { "Content-Type": "application/json", Accept: "application/json" }, body: JSON.stringify({ name }) });
  if (!response.ok) { showLogin("We could not verify that operator identity."); return; }
  const result = await response.json();
  if (result.role !== "admin") { showLogin("This room is for administrators only."); return; }
  state.token = result.token; save(); showDashboard(); if (state.saleId) { $("sale-id").value = state.saleId; await loadSale(); } connectFeed();
}
$("admin-login-form").addEventListener("submit", login);
$("load-sale").addEventListener("click", loadSale);
$("admin-sign-out").addEventListener("click", () => { localStorage.removeItem(stateKey); window.location.reload(); });
if (state.token) { showDashboard(); if (state.saleId) { $("sale-id").value = state.saleId; loadSale(); } connectFeed(); }
