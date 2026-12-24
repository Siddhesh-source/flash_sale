// A stand-in for Razorpay's checkout.js, with the same shape: the page makes a
// Razorpay object, listens for failures and calls open().
(() => {
  const origin = new URL(document.currentScript.src).origin;

  window.Razorpay = class {
    constructor(options) {
      this.options = options;
      this.listeners = {};
    }

    on(name, fn) {
      this.listeners[name] = fn;
    }

    open() {
      const { key, order_id, amount, handler, modal } = this.options;
      const make = (tag, text, style = {}) => {
        const el = document.createElement(tag);
        el.textContent = text;
        Object.assign(el.style, { font: "1rem/1.5 system-ui, sans-serif", color: "#111" }, style);
        return el;
      };
      const dialog = make("dialog", "", { border: "2px solid #111", padding: "1.5rem", maxWidth: "22rem", background: "#fff" });
      const title = make("h2", "Simulated payment", { fontSize: "1.25rem", margin: "0 0 .5rem", fontWeight: "600" });
      title.id = "fakepay-title";
      dialog.setAttribute("aria-labelledby", title.id);
      const note = make("p", `fakepay, a pretend provider. No real money moves. Amount: ₹${(amount / 100).toLocaleString("en-IN")}`, { margin: "0 0 1rem" });
      const problem = make("p", "", { margin: "0 0 1rem", color: "#b3261e" });
      problem.setAttribute("role", "alert");
      const row = make("div", "", { display: "grid", gap: ".5rem" });
      let paid = false;

      const button = (text, run) => {
        const b = make("button", text, { minHeight: "2.75rem", border: "1px solid #111", background: "#fff", cursor: "pointer" });
        b.type = "button";
        b.addEventListener("click", run);
        row.append(b);
      };
      const pay = async (succeed) => {
        for (const b of row.children) b.disabled = true;
        try {
          const res = await fetch(`${origin}/pay`, {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ key_id: key, order_id, succeed }),
          });
          const body = await res.json();
          if (res.ok) {
            paid = true;
            dialog.close();
            handler(body);
            return;
          }
          problem.textContent = body.error.description;
          this.listeners["payment.failed"]?.({ error: body.error });
        } catch {
          problem.textContent = "The simulated provider did not answer.";
        }
        for (const b of row.children) b.disabled = false;
      };
      button("Pay", () => pay(true));
      button("Make this payment fail", () => pay(false));
      button("Close", () => dialog.close());

      dialog.append(title, note, problem, row);
      dialog.addEventListener("close", () => {
        dialog.remove();
        if (!paid) modal?.ondismiss?.();
      });
      document.body.append(dialog);
      dialog.showModal();
    }
  };
})();
