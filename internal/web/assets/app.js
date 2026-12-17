const query = new URLSearchParams(window.location.search);
const saleId = window.location.pathname.match(/\/event\/([^/]+)/)?.[1] || query.get("sale");
const apiOrigin = (query.get("api") || window.location.origin).replace(/\/$/, "");
const stateKey = saleId ? `flash-sale:${saleId}` : "flash-sale:preview";
const state = JSON.parse(localStorage.getItem(stateKey) || "null") || {};
const bagKey = "night-signals:bag";
const bag = JSON.parse(localStorage.getItem(bagKey) || "[]");
let positionTimer;
let paymentTimer;
let expiryTimer;
let socket;

const elements = {
  discovery: document.querySelector("#discovery-view"), eventView: document.querySelector("#event-view"),
  status: document.querySelector("#sale-status"), message: document.querySelector("#sale-message"), price: document.querySelector("#event-price"),
  stock: document.querySelector("#event-stock"), window: document.querySelector("#event-window"), countdownLabel: document.querySelector("#countdown-label"),
  countdown: document.querySelector("#event-countdown"), action: document.querySelector("#sale-action"), error: document.querySelector("#error-state"),
  errorMessage: document.querySelector("#error-message"), retry: document.querySelector("#retry-button"), journey: document.querySelector("#status"),
  identity: document.querySelector("#identity-step"), identityForm: document.querySelector("#identity-form"), identityName: document.querySelector("#user-name"),
  identityError: document.querySelector("#identity-error"), queue: document.querySelector("#queue-state"), queueLabel: document.querySelector("#queue-label"),
  queueTitle: document.querySelector("#queue-title"), queueMessage: document.querySelector("#queue-message"), queuePosition: document.querySelector("#queue-position"),
  queueTotal: document.querySelector("#queue-total"), admission: document.querySelector("#admission-check"), admissionMessage: document.querySelector("#admission-message"),
  reserve: document.querySelector("#reserve-button"), leaveQueue: document.querySelector("#leave-queue"), reservation: document.querySelector("#reservation-state"),
  reservationLabel: document.querySelector("#reservation-label"), reservationTitle: document.querySelector("#reservation-title"), reservationMessage: document.querySelector("#reservation-message"),
  reservationID: document.querySelector("#reservation-id"), reservationExpiry: document.querySelector("#reservation-expiry"), confirm: document.querySelector("#confirm-button"),
  release: document.querySelector("#release-button"), bagButton: document.querySelector("#bag-button"), bagDrawer: document.querySelector("#bag-drawer"),
  bagClose: document.querySelector("#bag-close"), bagItems: document.querySelector("#bag-items"), bagEmpty: document.querySelector("#bag-empty"), cartCount: document.querySelector("#cart-count"), toast: document.querySelector("#toast")
};

const saveState = () => localStorage.setItem(stateKey, JSON.stringify(state));
const authHeaders = () => state.token ? { Authorization: `Bearer ${state.token}` } : {};
const formatMoney = (cents) => new Intl.NumberFormat("en-IN", { style: "currency", currency: "INR", maximumFractionDigits: 0 }).format(cents / 100);
const formatWindow = (start, end) => `${new Intl.DateTimeFormat("en-IN", { timeStyle: "short", timeZone: "Asia/Kolkata" }).format(new Date(start))}–${new Intl.DateTimeFormat("en-IN", { timeStyle: "short", timeZone: "Asia/Kolkata" }).format(new Date(end))}`;
const formatRemaining = (target) => {
  const seconds = Math.max(0, Math.floor((new Date(target).getTime() - Date.now()) / 1000));
  return `${String(Math.floor(seconds / 60)).padStart(2, "0")} : ${String(seconds % 60).padStart(2, "0")}`;
};
const scrollTo = (element, block = "start") => element?.scrollIntoView({ behavior: window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "auto" : "smooth", block });

function request(path, options = {}) {
  const headers = { Accept: "application/json", ...authHeaders(), ...(options.headers || {}) };
  return fetch(`${apiOrigin}${path}`, { ...options, headers });
}

function configureView() {
  elements.discovery.classList.toggle("is-hidden", Boolean(saleId));
  elements.eventView.classList.toggle("is-hidden", !saleId);
}

function showToast(message) {
  elements.toast.textContent = message;
  elements.toast.classList.add("is-visible");
  window.clearTimeout(showToast.timer);
  showToast.timer = window.setTimeout(() => elements.toast.classList.remove("is-visible"), 2600);
}

function renderBag() {
  elements.cartCount.textContent = bag.length;
  elements.bagItems.innerHTML = bag.map((item) => `<li>${item}</li>`).join("");
  elements.bagEmpty.classList.toggle("is-hidden", bag.length > 0);
}

function setupBag() {
  renderBag();
  elements.bagButton.addEventListener("click", () => {
    const open = elements.bagDrawer.classList.toggle("is-open");
    elements.bagDrawer.setAttribute("aria-hidden", String(!open));
    elements.bagButton.setAttribute("aria-expanded", String(open));
  });
  elements.bagClose.addEventListener("click", () => {
    elements.bagDrawer.classList.remove("is-open");
    elements.bagDrawer.setAttribute("aria-hidden", "true");
    elements.bagButton.setAttribute("aria-expanded", "false");
  });
  document.querySelectorAll(".add-to-bag").forEach((button) => button.addEventListener("click", () => {
    bag.push(button.dataset.product);
    localStorage.setItem(bagKey, JSON.stringify(bag));
    renderBag();
    showToast("Added to your bag");
  }));
}

function setupDiscovery() {
  if (saleId) return;
  const cards = [...document.querySelectorAll(".event-tile")];
  const search = document.querySelector("#event-search");
  const count = document.querySelector("#result-count");
  const empty = document.querySelector("#empty-events");
  const filter = (category = "all") => {
    const queryText = search.value.trim().toLowerCase();
    let visible = 0;
    cards.forEach((card) => {
      const matches = (category === "all" || card.dataset.category === category) && (!queryText || card.dataset.search.includes(queryText));
      card.classList.toggle("is-hidden", !matches);
      if (matches) visible += 1;
    });
    count.textContent = `${visible} event${visible === 1 ? "" : "s"}`;
    empty.classList.toggle("is-hidden", visible > 0);
  };
  document.querySelectorAll(".category-button").forEach((button) => button.addEventListener("click", () => {
    document.querySelectorAll(".category-button").forEach((item) => item.classList.remove("is-active"));
    button.classList.add("is-active");
    if (button.dataset.category === "merch") scrollTo(document.querySelector("#merch"));
    filter(button.dataset.category === "merch" ? "none" : button.dataset.category);
  }));
  search.addEventListener("input", () => filter(document.querySelector(".category-button.is-active").dataset.category));
  document.querySelectorAll("[data-event-link]").forEach((link) => link.addEventListener("click", (event) => {
    event.preventDefault();
    showToast("Open an event link with a sale ID to start the live queue");
  }));
}

function setSaleState(label, message, actionLabel, disabled = false) {
  elements.status.textContent = label;
  elements.message.textContent = message;
  elements.action.textContent = actionLabel;
  elements.action.setAttribute("aria-disabled", String(disabled));
  if (disabled) elements.action.removeAttribute("href");
  else elements.action.href = "#status";
}

function showJourney(step) {
  elements.journey.classList.remove("is-hidden");
  elements.identity.classList.toggle("is-hidden", step !== "identity");
  elements.queue.classList.toggle("is-hidden", step !== "queue");
  elements.reservation.classList.toggle("is-hidden", step !== "reservation");
  if (step === "identity") elements.identityName.focus();
  scrollTo(elements.journey);
}

function setError(message) {
  elements.identityError.textContent = message;
  elements.errorMessage.textContent = message;
  elements.error.classList.remove("is-hidden");
}

async function authenticate(name) {
  const response = await request("/auth/demo-token", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ name }) });
  if (!response.ok) throw new Error("We could not start your session. Try again.");
  const result = await response.json();
  state.token = result.token;
  state.userName = name;
  saveState();
}

async function startJourney(event) {
  event?.preventDefault();
  if (!saleId) return;
  showJourney(state.token ? "queue" : "identity");
  if (state.token) await joinQueue();
}

async function joinQueue() {
  showJourney("queue");
  elements.queueLabel.textContent = "Waiting room";
  elements.queueTitle.textContent = "Joining the room.";
  elements.queueMessage.textContent = "We are placing you in the same fair line as everyone else.";
  try {
    const response = await request(`/api/sales/${encodeURIComponent(saleId)}/waitlist`, { method: "POST" });
    if (response.status === 409) {
      elements.queueLabel.textContent = "Places are open";
      elements.queueTitle.textContent = "You can reserve now.";
      elements.queueMessage.textContent = "There is no queue to wait in. Your place will still be held safely before payment is verified.";
      elements.admission.classList.remove("is-hidden");
      elements.admissionMessage.textContent = "No admission check is needed while places are open.";
      elements.reserve.textContent = "Reserve my place";
      return;
    }
    if (!response.ok && response.status !== 201) throw new Error("The waiting room is not available right now.");
    const joined = await response.json();
    state.joined = true;
    state.position = joined.position;
    saveState();
    pollPosition();
    openSocket();
  } catch (error) {
    setError(error.message);
  }
}

async function pollPosition() {
  window.clearTimeout(positionTimer);
  try {
    const response = await request(`/api/sales/${encodeURIComponent(saleId)}/waitlist/position`);
    if (!response.ok) throw new Error("Your waiting-room position is unavailable.");
    const position = await response.json();
    if (position.admission_token) {
      state.admissionToken = position.admission_token;
      state.admissionChallenge = position.admission_challenge;
      state.proofDifficulty = position.proof_difficulty;
      saveState();
      elements.queueLabel.textContent = "Admission ready";
      elements.queueTitle.textContent = "It is your turn.";
      elements.queueMessage.textContent = "Your place is open now. Complete the admission check, then reserve one place.";
      elements.admission.classList.remove("is-hidden");
      elements.admissionMessage.textContent = position.proof_difficulty ? "Completing a quick access check…" : "Your access is ready. No extra step is needed.";
      state.proof = position.proof_difficulty ? await solveProof(position.admission_challenge, position.proof_difficulty) : "ready";
      saveState();
      elements.admissionMessage.textContent = "Your access is ready. Stock is held only when you reserve.";
      elements.reserve.disabled = false;
    } else {
      elements.queuePosition.textContent = position.position || state.position || "—";
      elements.queueTotal.textContent = position.total_waiting ? `${position.total_waiting} people waiting` : "Position updates automatically";
      state.position = position.position;
      saveState();
      positionTimer = window.setTimeout(pollPosition, 2000);
    }
  } catch (_) {
    elements.queueMessage.textContent = "We lost the latest position update. Retrying without losing your place.";
    positionTimer = window.setTimeout(pollPosition, 3000);
  }
}

async function solveProof(challenge, difficulty) {
  const encoder = new TextEncoder();
  for (let nonce = 0; ; nonce += 1) {
    const proof = String(nonce);
    const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", encoder.encode(`${challenge}:${proof}`)));
    let leading = 0;
    for (const byte of digest) {
      if (byte === 0) { leading += 8; continue; }
      for (let bit = 0x80; bit && !(byte & bit); bit >>= 1) leading += 1;
      break;
    }
    if (leading >= difficulty) return proof;
    if (nonce % 1000 === 0) await new Promise((resolve) => window.setTimeout(resolve, 0));
  }
}

async function reserve() {
  elements.reserve.disabled = true;
  elements.reserve.textContent = "Holding your place…";
  try {
    state.idempotencyKey ||= crypto.randomUUID();
    const headers = { "Content-Type": "application/json", "Idempotency-Key": state.idempotencyKey };
    if (state.admissionToken) {
      headers["X-Admission-Token"] = state.admissionToken;
      headers["X-Admission-Proof"] = state.proof;
    }
    const response = await request(`/api/sales/${encodeURIComponent(saleId)}/reservations`, { method: "POST", headers });
    if (!response.ok) throw new Error(response.status === 409 ? "You already have a reservation or the last place was taken." : "We could not hold a place. Try again.");
    const reservation = await response.json();
    state.reservationId = reservation.id;
    saveState();
    showReservation(reservation);
    watchReservation();
  } catch (error) {
    elements.reserve.disabled = false;
    elements.reserve.textContent = "Reserve my place";
    setError(error.message);
  }
}

function showReservation(reservation) {
  window.clearTimeout(positionTimer);
  window.clearInterval(expiryTimer);
  showJourney("reservation");
  elements.reservationID.textContent = reservation.id;
  elements.reservationExpiry.textContent = `Held for ${formatRemaining(reservation.expires_at)}`;
  elements.reservationTitle.textContent = reservation.status === "reserved" ? "Your place is held." : "Your reservation is being checked.";
  elements.reservationMessage.textContent = "Payment is verified separately. This screen will change only when the service confirms it.";
  elements.confirm.disabled = false;
  elements.confirm.textContent = "Continue to payment";
  expiryTimer = window.setInterval(() => { elements.reservationExpiry.textContent = `Held for ${formatRemaining(reservation.expires_at)}`; }, 1000);
}

async function confirmReservation() {
  elements.confirm.disabled = true;
  elements.confirm.textContent = "Waiting for payment verification…";
  elements.reservationLabel.textContent = "Payment pending";
  elements.reservationTitle.textContent = "We are verifying your payment.";
  elements.reservationMessage.textContent = "Do not refresh to retry. We will show confirmation only after the backend accepts the payment result.";
  try {
    const response = await request(`/api/reservations/${encodeURIComponent(state.reservationId)}/confirm`, { method: "POST" });
    if (!response.ok) throw new Error(response.status === 410 ? "This hold expired before payment could be verified." : "Payment could not start. Your hold is unchanged.");
    watchReservation();
  } catch (error) {
    elements.confirm.disabled = false;
    elements.confirm.textContent = "Try payment again";
    elements.reservationLabel.textContent = "Payment needs attention";
    elements.reservationTitle.textContent = "Payment did not start.";
    elements.reservationMessage.textContent = error.message;
  }
}

async function watchReservation() {
  window.clearInterval(paymentTimer);
  const check = async () => {
    try {
      const response = await request(`/api/reservations/${encodeURIComponent(state.reservationId)}`);
      if (!response.ok) throw new Error("Reservation status is unavailable.");
      const reservation = await response.json();
      if (reservation.status === "paid") {
        elements.reservationLabel.textContent = "Confirmed payment";
        elements.reservationTitle.textContent = "You are in.";
        elements.reservationMessage.textContent = "Your place is confirmed. Keep this reference for the night.";
        elements.confirm.classList.add("is-hidden");
        elements.release.classList.add("is-hidden");
        window.clearInterval(paymentTimer);
      } else if (reservation.status === "failed") {
        elements.reservationLabel.textContent = "Payment failed";
        elements.reservationTitle.textContent = "Your place was released safely.";
        elements.reservationMessage.textContent = "No payment was accepted. You can return to the event and try again while places remain.";
        elements.confirm.classList.add("is-hidden");
        elements.release.classList.add("is-hidden");
        window.clearInterval(paymentTimer);
      } else if (reservation.status === "expired") {
        elements.reservationLabel.textContent = "Hold expired";
        elements.reservationTitle.textContent = "This place is available again.";
        elements.reservationMessage.textContent = "The hold ended before payment was confirmed. Return to the waiting room for the next available place.";
        elements.confirm.classList.add("is-hidden");
        window.clearInterval(paymentTimer);
      }
    } catch (_) {
      elements.reservationMessage.textContent = "We are reconnecting to payment verification. Your reservation identity is preserved.";
    }
  };
  await check();
  paymentTimer = window.setInterval(check, 1500);
}

async function releaseReservation() {
  elements.release.disabled = true;
  try {
    const response = await request(`/api/reservations/${encodeURIComponent(state.reservationId)}`, { method: "DELETE" });
    if (!response.ok) throw new Error("We could not release this place. Try again.");
    delete state.reservationId;
    saveState();
    elements.queueMessage.textContent = "Your place was released. You can join again when you are ready.";
    showJourney("queue");
    joinQueue();
  } catch (error) {
    elements.reservationMessage.textContent = error.message;
    elements.release.disabled = false;
  }
}

async function leaveQueue() {
  await request(`/api/sales/${encodeURIComponent(saleId)}/waitlist`, { method: "DELETE" });
  state.joined = false;
  saveState();
  elements.queueTitle.textContent = "You have left the line.";
  elements.queueMessage.textContent = "Your place was not held. Join again whenever you are ready.";
  elements.leaveQueue.classList.add("is-hidden");
}

function openSocket() {
  if (socket || !state.token) return;
  const socketOrigin = apiOrigin.replace(/^http/, "ws");
  socket = new WebSocket(`${socketOrigin}/ws/sales/${encodeURIComponent(saleId)}?access_token=${encodeURIComponent(state.token)}`);
  socket.onmessage = (event) => {
    for (const message of event.data.split("\n")) {
      try {
        const payload = JSON.parse(message);
        if (payload.event === "queue_position") elements.queuePosition.textContent = payload.data.position || "—";
        if (payload.event === "reservation_expiring") elements.reservationMessage.textContent = `Your hold expires in ${payload.data.expires_in_seconds} seconds.`;
      } catch (_) { }
    }
  };
  socket.onclose = () => { socket = null; };
}

async function loadSale() {
  if (!saleId) { setSaleState("Preview", "Open the event link with a sale ID to see live availability.", "Event details", true); return; }
  try {
    const response = await request(`/api/sales/${encodeURIComponent(saleId)}`);
    if (!response.ok) throw new Error(response.status === 404 ? "This event is no longer available." : "Please try again in a moment.");
    const payload = await response.json();
    const sale = payload;
    const stats = payload.stats || {};
    elements.price.textContent = formatMoney(sale.price_cents);
    elements.stock.textContent = sale.status === "ended" || stats.available === 0 ? (sale.status === "ended" ? "Ended" : "Sold out") : `${stats.available} of ${stats.total} left`;
    elements.window.textContent = formatWindow(sale.start_time, sale.end_time);
    document.title = `${sale.name} — Flash Sale`;
    const startsAt = new Date(sale.start_time).getTime();
    const endsAt = new Date(sale.end_time).getTime();
    setSaleState(sale.status === "active" && Date.now() < startsAt ? "Opening soon" : sale.status, sale.status === "active" ? "Places are available. Join the fair queue before you reserve." : "The waiting room will open before the sale. You can see the time and availability now.", "Join the waiting room", sale.status === "ended" || stats.available === 0);
    if (state.token && state.reservationId) {
      const reservationResponse = await request(`/api/reservations/${encodeURIComponent(state.reservationId)}`);
      if (reservationResponse.ok) showReservation(await reservationResponse.json());
    }
    elements.countdownLabel.textContent = Date.now() < startsAt ? "Opens in" : "Closes in";
    window.setInterval(() => {
      const remaining = Math.max(0, Math.floor(((Date.now() < startsAt ? startsAt : endsAt) - Date.now()) / 1000));
      elements.countdown.textContent = `${String(Math.floor(remaining / 3600)).padStart(2, "0")}:${String(Math.floor((remaining % 3600) / 60)).padStart(2, "0")}:${String(remaining % 60).padStart(2, "0")}`;
    }, 1000);
  } catch (error) {
    elements.error.classList.remove("is-hidden");
    elements.errorMessage.textContent = error.message;
  }
}

elements.identityForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const name = elements.identityName.value.trim();
  if (!name) return;
  try { await authenticate(name); await joinQueue(); } catch (error) { setError(error.message); }
});
elements.reserve.addEventListener("click", reserve);
elements.confirm.addEventListener("click", confirmReservation);
elements.release.addEventListener("click", releaseReservation);
elements.leaveQueue.addEventListener("click", leaveQueue);
elements.action.addEventListener("click", startJourney);
elements.retry.addEventListener("click", () => { elements.error.classList.add("is-hidden"); loadSale(); });
configureView();
setupBag();
setupDiscovery();
if (saleId) loadSale();
