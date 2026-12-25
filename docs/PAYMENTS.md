# Payment setup

Two providers speak the same protocol. Each run names the one it uses, and the page tells the passenger which it is. No real money can move: the server refuses to start with a live Razorpay key.

**Visitors pay with Razorpay Test Mode.** `fakepay` is for tests, load runs and the bots of the opening rush, because Razorpay must not be load-tested.

## fakepay, for tests and bots

`cmd/fakepay` is a pretend provider. It needs no account. `DEMO_PROVIDER=fakepay` also puts it on visitor runs, to try faults by hand.

```bash
export FAKEPAY_URL=http://127.0.0.1:8091 DEMO_PROVIDER=fakepay
export FAKEPAY_KEY_SECRET=$(openssl rand -hex 16) FAKEPAY_WEBHOOK_SECRET=$(openssl rand -hex 16)
make run-fakepay &       # same variables for both
make run
```

Make it misbehave while you use the page. Chances go from 0 to 1.

```bash
curl -u "fakepay_test:$FAKEPAY_KEY_SECRET" -X PUT http://127.0.0.1:8091/control/faults \
  -d '{"lose_webhooks":0.5,"duplicate_webhooks":0.5,"delay_webhooks_ms":3000,"lose_replies":0.2,"wrong_amounts":0.1,"fail_refunds":0.3}'
```

Its ledger is in memory. After a restart it no longer knows earlier orders, so checks for those orders fail.

## Razorpay Test Mode

1. Create a Razorpay account and switch the Dashboard to **Test Mode**.
2. Generate a test key. Put it in `.env`, which Git ignores. Never paste keys in an issue, a commit or a chat.

   ```
   RAZORPAY_KEY_ID=rzp_test_...
   RAZORPAY_KEY_SECRET=...
   ```

3. Set payment capture to **automatic** in the Dashboard. We never capture by hand, and an uncaptured payment buys nothing.
4. Unset `DEMO_PROVIDER`, or set it to `razorpay`. New demo runs then use Razorpay.
5. Webhooks need a public address, so they are optional locally: the server also asks Razorpay about each open order every 10 seconds. When hosted, add a webhook for `https://<host>/webhooks/razorpay` with the events `payment.captured`, `payment.failed`, `refund.processed` and `refund.failed`, and set `RAZORPAY_WEBHOOK_SECRET`.
6. To change the webhook secret, set the new one as `RAZORPAY_WEBHOOK_SECRET` and the old one as `RAZORPAY_WEBHOOK_SECRET_PREVIOUS`. Remove the old one a day later, when retries have ended.

## Sandbox checklist

**Partly run.** Steps 3 to 5 still need a person to pay in Checkout. Record the date and result of each step here.

| # | Step | Expected | Result |
|---|---|---|---|
| 1 | Open the page with the browser console showing | Checkout opens and can be used | 2026-12-24: yes. Our policy blocks two inline styles that Checkout adds; it looks right without them, so the policy stays strict |
| 2 | Pay with a test success method | Ticket with a PNR within a few seconds | 2026-12-24: passed with a test card, without a webhook. Razorpay shows one captured payment of the same amount |
| 3 | Pay with a test failure method | "That payment failed", berths still held, second try works | |
| 4 | Close the browser right after paying | Ticket is there on return | |
| 5 | Pay, but release the berths in another tab first | Refund appears in the Dashboard and turns "refunded" on the page | |
| 6 | Create the order twice by asking for payment again | The same order ID | |
| 7 | Send the same receipt twice | Refused, as documented | 2026-12-24: **accepted**, two orders. Both cases are handled and tested |
| 8 | `POST /admin/money/compare` | No unaccounted payments, no unexpected refunds | 2026-12-24: passed with 1 payment |
| 9 | Hosted only: deliver a webhook, then resend it from the Dashboard | One effect | |
| 10 | Dashboard capture setting | Automatic | 2026-12-24: the payment in step 2 was captured without a call from us |

**Lists lag behind.** An order that had just been created was missing from Razorpay's order list for a short time (seen 2026-12-24). A comparison can therefore miss very new payments, and the next one picks them up. Never read an empty list as proof that nothing happened.

## When money needs a person

`GET /admin/money` lists open reviews and refunds, oldest first. `POST /admin/money/{id}/resolve` ends a review with `accept` (only while the berths or the waitlist place are still kept) or `refund`. Each decision is recorded in `operator_actions`.

Watch these metrics. Each should be zero:

- `rail_payments_unaccounted`: captured at the provider, with no place in our records.
- `rail_refunds_unexpected`: refunds we did not ask for.
- `rail_money_needs_attention{overdue="true"}`: failed refunds, and anything open too long.

`rail_comparison_last_success_timestamp_seconds` says when the first two were last checked. An old value means the zeros prove nothing.
