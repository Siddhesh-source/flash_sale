// News about bookings that are not on screen, until the passenger hides it.

import type { News } from "./api.ts";
import { Link } from "./router.tsx";

const WORDS: Record<News["kind"], string> = {
  promoted: "Your waitlist ticket is confirmed.",
  not_confirmed: "Your waitlist ticket was not confirmed. Your money is on its way back.",
  payment_refunded: "A payment arrived that we could not use. We are returning it.",
  refund_problem: "A refund of yours needs our attention. We have not forgotten it.",
};

export function NewsBar({ news, here = "", hide }: { news: News[]; here?: string; hide: () => void }) {
  if (!news.length) return null;
  return (
    <section id="news" aria-label="News about your bookings" role="status">
      {news.map((n) => <p key={n.booking_id + n.kind}>{WORDS[n.kind]} {n.run_id !== here && <Link href={`/tickets/${n.booking_id}`}>Open it</Link>}</p>)}
      <button type="button" className="plain" onClick={hide}>Hide</button>
    </section>
  );
}
