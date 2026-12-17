const saleId = window.location.pathname.match(/^\/event\/([^/]+)/)?.[1] || new URLSearchParams(window.location.search).get("sale");
const apiOrigin = new URLSearchParams(window.location.search).get("api") || window.location.origin;
const elements = {
  status: document.querySelector("#sale-status"),
  message: document.querySelector("#sale-message"),
  price: document.querySelector("#event-price"),
  stock: document.querySelector("#event-stock"),
  window: document.querySelector("#event-window"),
  countdownLabel: document.querySelector("#countdown-label"),
  countdown: document.querySelector("#event-countdown"),
  date: document.querySelector("#event-date"),
  action: document.querySelector("#sale-action"),
  heroAction: document.querySelector("#hero-action"),
  error: document.querySelector("#error-state"),
  errorMessage: document.querySelector("#error-message"),
  retry: document.querySelector("#retry-button"),
};

let countdownTimer;

const formatDate = (value) => new Intl.DateTimeFormat("en-IN", { dateStyle: "medium", timeZone: "Asia/Kolkata" }).format(new Date(value));
const formatMoney = (cents) => new Intl.NumberFormat("en-IN", { style: "currency", currency: "INR", maximumFractionDigits: 0 }).format(cents / 100);
const formatWindow = (start, end) => `${new Intl.DateTimeFormat("en-IN", { timeStyle: "short", timeZone: "Asia/Kolkata" }).format(new Date(start))}–${new Intl.DateTimeFormat("en-IN", { timeStyle: "short", timeZone: "Asia/Kolkata" }).format(new Date(end))}`;

function setState(label, message, actionLabel, disabled = false) {
  elements.status.textContent = label;
  elements.message.textContent = message;
  elements.action.textContent = actionLabel;
  elements.action.setAttribute("aria-disabled", String(disabled));
  if (disabled) {
    elements.action.removeAttribute("href");
    elements.action.classList.add("is-disabled");
  } else {
    elements.action.href = saleId ? `/event/${saleId}#status` : "#status";
    elements.action.classList.remove("is-disabled");
  }
}

function showError(error) {
  elements.error.classList.remove("is-hidden");
  elements.errorMessage.textContent = error;
  elements.status.textContent = "Unavailable";
  elements.message.textContent = "The latest sale state is not available right now.";
  elements.action.removeAttribute("href");
  elements.action.setAttribute("aria-disabled", "true");
}

async function loadSale() {
  if (!saleId) {
    setState("Preview", "Open the event link with a sale ID to see live availability.", "Event details", true);
    return;
  }
  try {
    const response = await fetch(`${apiOrigin}/api/sales/${encodeURIComponent(saleId)}`, { headers: { Accept: "application/json" } });
    if (!response.ok) throw new Error(response.status === 404 ? "This event is no longer available." : "Please try again in a moment.");
    const payload = await response.json();
    const sale = payload;
    const stats = payload.stats || {};
    elements.price.textContent = formatMoney(sale.price_cents);
    elements.stock.textContent = sale.status === "ended" || stats.available === 0 ? (sale.status === "ended" ? "Ended" : "Sold out") : `${stats.available} of ${stats.total} left`;
    elements.window.textContent = formatWindow(sale.start_time, sale.end_time);
    elements.date.textContent = formatDate(sale.start_time);
    document.title = `${sale.name} — Flash Sale`;
    const now = Date.now();
    const startsAt = new Date(sale.start_time).getTime();
    const endsAt = new Date(sale.end_time).getTime();
    const isBeforeStart = now < startsAt;
    const isAfterEnd = now >= endsAt;
    updateCountdown(isBeforeStart ? startsAt : endsAt, isBeforeStart ? "Opens in" : "Closes in");
    if (sale.status === "pending" || isBeforeStart) setState("Opening soon", "The waiting room will open before the sale. You can see the time and availability now.", "Join the waiting room");
    else if (sale.status === "paused") setState("Paused", "Admission is paused while we check the room. Your place is not being sold around you.", "Check again");
    else if (sale.status === "ended" || isAfterEnd) setState("Ended", "This sale has ended. We will keep the event details here for reference.", "Sale ended", true);
    else if (stats.available === 0) setState("Sold out", "All places are currently spoken for. No more reservations can be created.", "Sold out", true);
    else setState("Open", "Places are available. Join the fair queue before you reserve.", "Join the waiting room");
  } catch (error) {
    showError(error.message);
  }
}

function updateCountdown(target, label) {
  window.clearInterval(countdownTimer);
  elements.countdownLabel.textContent = label;
  const render = () => {
    const remaining = Math.max(0, target - Date.now());
    const seconds = Math.floor(remaining / 1000);
    const hours = String(Math.floor(seconds / 3600)).padStart(2, "0");
    const minutes = String(Math.floor((seconds % 3600) / 60)).padStart(2, "0");
    const remainder = String(seconds % 60).padStart(2, "0");
    elements.countdown.textContent = `${hours}:${minutes}:${remainder}`;
  };
  render();
  countdownTimer = window.setInterval(render, 1000);
}

elements.retry.addEventListener("click", () => {
  elements.error.classList.add("is-hidden");
  loadSale();
});
loadSale();
