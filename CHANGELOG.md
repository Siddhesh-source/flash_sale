# Changelog

## 0.1.0 (not released yet)

The first version that sells a train from the first click to the ticket.

- **Berths by the stretch.** Two passengers can share a berth when one leaves before the other boards. Postgres refuses any overlap.
- **A hundred trains, every day.** Search between two cities on a date, see what is left in each class, and book from a coach plan that shows which berths are free on your stretch. Your trips and tickets have pages of their own.
- **Berths chosen for people.** Parties sit together, lower berths go to those who need them, and every passenger is told why. When nobody is waiting you can pick berths yourself.
- **Payments.** Razorpay Test Mode, and a pretend provider that loses, repeats and delays messages. Each captured payment ends as a ticket, a waitlist place or a refund.
- **Waitlist, cancellation and charting.** A berth that comes free goes to the next party that fits, in the same transaction.
- **A queue for a crowd.** Places come from a draw that every browser can check. Waiting adds no load on the server.
- **Accounts.** Sign in with Google or a code by email, or stay a guest. A guest who signs in keeps every hold and ticket. See your devices, download your data, delete your account.
- **Pages that remember.** Every step has its own address and survives a reload, a second tab and a lost connection. Browser tests prove it.
- **The rush screen.** Bots rush a train live, and anyone can try to sell a berth twice.
- **Proof.** One million simulated visitors on one laptop, and 89 guards that must each fail a test when removed. See `docs/BENCHMARKS.md`.

Known limits: no public deployment, and request limits that count per server.
