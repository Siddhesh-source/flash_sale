// The frame around every page, and which page an address shows.

import { Component, lazy, Suspense, useEffect, useRef, type ReactNode } from "react";
import { Trouble } from "./parts.tsx";
import { Link, usePath, useTitle } from "./router.tsx";
import SearchPage from "./search.tsx";
import { useSession, whoAmI } from "./session.ts";

const TrainsPage = lazy(() => import("./trains.tsx"));
const TrainPage = lazy(() => import("./train.tsx"));
const BookPage = lazy(() => import("./book/page.tsx"));
const TicketPage = lazy(() => import("./ticket.tsx"));
const TripsPage = lazy(() => import("./trips.tsx"));
const AccountPage = lazy(() => import("./account.tsx"));

const NAV = [["/search", "Trains"], ["/trips", "My trips"], ["/account", "Account"]] as const;
const Waiting = () => <main id="page" className="find" tabIndex={-1}><p role="status">One moment…</p></main>;

export function App() {
  const path = usePath();
  const { asked, problem } = useSession();
  useEffect(() => { whoAmI(); }, []);

  // A new page starts at its top, also for a screen reader.
  const first = useRef(true);
  useEffect(() => {
    if (first.current) { first.current = false; return; }
    scrollTo(0, 0);
    document.getElementById("page")?.focus({ preventScroll: true });
  }, [path]);

  const [, name = "", id = ""] = path.split("/").map(decodeURIComponent);
  const isOpen = ["search", "trains"].includes(name); // these need no session
  return (
    <>
      <a className="skip" href="#page">Skip to the page</a>
      <header>
        <Link className="train" href="/search">Tatkal booking</Link>
        <nav className="pages" aria-label="Pages">
          {NAV.map(([href, words]) => <Link key={href} href={href} aria-current={path === href || href === "/search" && name === "trains" && !id ? "page" : undefined}>{words}</Link>)}
          <a href="/rush">Opening rush</a>
        </nav>
        <p className="sandbox">Fictional trains. Please do not enter real details.</p>
      </header>
      <Safe key={path}>
        <Suspense fallback={<Waiting />}>
          {isOpen || asked ? <Page name={name} id={id} />
            : problem ? <main id="page" className="find" tabIndex={-1}><Trouble message={problem} again={whoAmI} /></main> : <Waiting />}
        </Suspense>
      </Safe>
    </>
  );
}

function Page({ name, id }: { name: string; id: string }) {
  switch (name) {
    case "search": return <SearchPage />;
    case "trains": return id ? <TrainPage key={id} id={id} /> : <TrainsPage />;
    case "book": return <BookPage id={id} />;
    case "tickets": return <TicketPage key={id} reference={id} />;
    case "trips": return <TripsPage />;
    case "account": return <AccountPage />;
    default: return <Lost />;
  }
}

function Lost() {
  useTitle("Page not found");
  return <main id="page" className="find" tabIndex={-1}><h1>There is no such page</h1><p><Link href="/search">Find a train</Link></p></main>;
}

// Safe shows words instead of an empty page if a page breaks, or if its script
// is gone because the site has just been updated.
class Safe extends Component<{ children: ReactNode }, { broken: boolean }> {
  override state = { broken: false };
  static getDerivedStateFromError = () => ({ broken: true });
  override render() {
    if (!this.state.broken) return this.props.children;
    return <main id="page" className="find" tabIndex={-1}><Trouble message="This page did not load. What you hold is safe." again={() => location.reload()} /></main>;
  }
}
