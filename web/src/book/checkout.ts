// The provider's payment window. Its script comes from the provider and is
// loaded only when someone pays.

import { Problem } from "../api.ts";
import type { components } from "../schema.d.ts";

export const TERMS = "2026-12-24.2"; // the refund terms shown beside the button

type Paid = { razorpay_payment_id: string; razorpay_order_id: string; razorpay_signature: string };
type Checkout = { on(event: "payment.failed", fn: () => void): void; open(): void };
declare global {
  interface Window { Razorpay?: new (options: Record<string, unknown>) => Checkout }
}

const load = (src: string) => new Promise<void>((done, failed) => {
  if (window.Razorpay) return done();
  const el = document.createElement("script");
  el.src = src;
  el.onload = () => done();
  el.onerror = () => {
    el.remove();
    failed(new Problem("payment_unavailable", "The payment window did not load. What you hold is still yours. Try again."));
  };
  document.head.append(el);
});

export async function openCheckout(order: components["schemas"]["Checkout"], description: string, on: { paid: (answer: Paid) => void; closed: () => void }) {
  await load(order.script);
  const checkout = new window.Razorpay!({
    key: order.key_id, order_id: order.order_id, amount: order.amount_paise, currency: order.currency, name: "Tatkal booking", description,
    handler: ({ razorpay_payment_id, razorpay_order_id, razorpay_signature }: Paid) => on.paid({ razorpay_payment_id, razorpay_order_id, razorpay_signature }),
    modal: { ondismiss: on.closed },
  });
  checkout.on("payment.failed", on.closed);
  checkout.open();
}
