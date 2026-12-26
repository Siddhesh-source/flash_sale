package main

type edit struct{ file, old, new string }

// guard is one thing that keeps the promise, how to remove it, and the test
// that must notice. want is part of what the test then says, so that a test
// failing for another reason does not count.
type guard struct {
	name  string
	edits []edit
	pkg   string
	test  string
	want  string
}

const (
	bookingDir = "internal/booking"
	schema     = "migrations/00002_rail_inventory.sql"
	money      = "migrations/00004_payments.sql"
)

var (
	berthCheck = edit{bookingDir + "/berths.go", "if b.taken&journey != 0 {", "if b.taken&journey != 0 && n < 0 {"}
	overlap    = edit{schema, "EXCLUDE USING gist (berth_id WITH =, legs WITH &&) WHERE (active)", "CHECK (true)"}
)

func one(file, old, new string) []edit { return []edit{{file, old, new}} }

var guards = []guard{
	// What viewers see. These are the slowest, so they go first.
	{"the page never skips a change", one("web/src/live.ts", `if (revision > this.revision + 1) return "gap";`, ""),
		"internal/railapi", "TestLiveGridMatchesTheDatabase", "TestLiveGridMatchesTheDatabase"},
	{"the page notices a lost last change", one("web/src/live.ts", "if (!grid || revision > grid.revision) return reconnect();", "if (!grid) return reconnect();"),
		"internal/railapi", "TestLiveGridMatchesTheDatabase", "TestLiveGridMatchesTheDatabase"},

	// Berths, in the engine.
	{"the run lock", one(bookingDir+"/store.go", " FOR UPDATE`, runID).QueryRow(", "`, runID).QueryRow("),
		bookingDir, "TestClosingTimeIsCheckedAfterTheLockWait", "booking is not open"},
	{"choosing only free berths", []edit{berthCheck},
		bookingDir, "TestOneBerthCarriesTwoPassengersOnDifferentLegs", "berth_never_double_sold"},
	{"free berths and the overlap constraint together", []edit{berthCheck, overlap},
		bookingDir, "TestContentionNeverSellsABerthTwice", " twice"},
	{"reading the clock after the lock", one(bookingDir+"/store.go", "SELECT clock_timestamp(), EXISTS (", "SELECT now(), EXISTS ("),
		bookingDir, "TestClosingTimeIsCheckedAfterTheLockWait", "booking is not open"},
	{"a repeated request finds its booking", one(bookingDir+"/hold.go", "if now.first != nil {", "if now.first != nil && false {"),
		bookingDir, "TestRetryReturnsTheSameBooking", "already has an active booking"},
	{"a key belongs to one request", one(bookingDir+"/hold.go", "if !bytes.Equal(now.firstHash, hash) {", "if !bytes.Equal(now.firstHash, hash) && false {"),
		bookingDir, "TestRetryReturnsTheSameBooking", "idempotency key"},
	{"bookings are private", one(bookingDir+"/store.go", "WHERE k.id = $1 AND k.user_id = $2`", "WHERE k.id = $1 AND $2::uuid IS NOT NULL`"),
		bookingDir, "TestHoldGivesBerthsFareAndDeadlines", "stays hidden"},
	{"agents wait", one(bookingDir+"/hold.go", "if now.agent && ", "if false && now.agent && "),
		bookingDir, "TestAgentsWaitForTheirWindow", "agents cannot book yet"},
	{"bookings per address", one(bookingDir+"/hold.go", "now.live >= s.rules.MaxLivePerClient || ", ""),
		bookingDir, "TestOneAddressCannotLockUpATrain", "too many bookings"},
	{"live bookings of an account, on all trains", one(bookingDir+"/hold.go", "now.mine >= s.rules.MaxLivePerAccount", "now.mine > 1<<30"),
		bookingDir, "TestLimitsHoldAcrossTrains", "one account"},
	{"live bookings of an address, on all trains", one(bookingDir+"/hold.go", "now.liveEverywhere >= s.rules.MaxLiveEverywhere || ", ""),
		bookingDir, "TestLimitsHoldAcrossTrains", "one address with many accounts"},
	{"the account lock", one(bookingDir+"/hold.go", " FOR NO KEY UPDATE`, req.UserID)", "`, req.UserID)"),
		bookingDir, "TestLimitsHoldAcrossTrains", "one account"},
	{"the address lock", one(bookingDir+"/hold.go", "pg_advisory_xact_lock(hashtextextended(encode($1, 'hex'), 0))", "length(encode($1, 'hex'))"),
		bookingDir, "TestLimitsHoldAcrossTrains", "one address with many accounts"},
	{"a picked berth must be free", one(bookingDir+"/berths.go", "case berths[i].taken&legMask(from, to) == 0:", "case from < to:"),
		bookingDir, "TestManyPeoplePickOneBerth", "0 active berths for 1 passengers"},
	{"nothing is sold before the berths are there", one(bookingDir+"/store.go", "r.hasBerths && ", ""),
		bookingDir, "TestNothingIsSoldBeforeTheBerthsAreThere", "TestNothingIsSoldBeforeTheBerthsAreThere"},
	{"expiry ends only what is due", one(bookingDir+"/end.go", " AND k.hold_expires_at <= $2`, runID", " AND $2::timestamptz IS NOT NULL`, runID"),
		bookingDir, "TestDeadlineIsExact", "not due stays"},
	{"expiry leaves tickets alone", one(bookingDir+"/end.go", "AND k.status IN ('held', 'wl_offered') AND k.hold_expires_at", "AND k.hold_expires_at"),
		bookingDir, "TestDeadlineIsExact", "a ticket has no deadline"},

	// Berths, in the schema.
	{"the overlap constraint", []edit{overlap},
		bookingDir, "TestDatabaseRefusesBadRows", "overlap_on_one_berth"},
	{"a ticket has its berths", one(schema, "IF b.berths <> (CASE", "IF false AND b.berths <> (CASE"),
		bookingDir, "TestDatabaseRefusesBadRows", "ticket_loses_its_berth"},
	{"a booking has its passengers", one(schema, "IF b.people <> b.party_size THEN", "IF false THEN"),
		bookingDir, "TestDatabaseRefusesBadRows", "passenger_without_a_berth"},
	{"one berth per passenger", one(schema, "CREATE UNIQUE INDEX allocations_one_berth_per_passenger", "CREATE INDEX allocations_one_berth_per_passenger"),
		bookingDir, "TestDatabaseRefusesBadRows", "two_berths_for_one_passenger"},
	{"a berth is in its run", one(schema, "FOREIGN KEY (berth_id, run_id) REFERENCES berths (id, run_id),", ""),
		bookingDir, "TestDatabaseRefusesBadRows", "berth_from_another_run"},
	{"a passenger is in their booking", one(schema, "FOREIGN KEY (passenger_id, booking_id) REFERENCES passengers (id, booking_id),", ""),
		bookingDir, "TestDatabaseRefusesBadRows", "another_booking's_passenger"},
	{"a berth is kept for the booked legs", one(schema, "FOREIGN KEY (booking_id, run_id, legs) REFERENCES bookings (id, run_id, legs),", ""),
		bookingDir, "TestDatabaseRefusesBadRows", "different_legs_from_the_booking"},
	{"a journey stays on the route", one(schema, "AND lower(legs) >= 0 AND upper(legs) <= leg_count", ""),
		bookingDir, "TestDatabaseRefusesBadRows", "journey_beyond_the_route"},

	{"one run for a train, date and class", one("migrations/00010_hundred_trains.sql", "CREATE UNIQUE INDEX runs_one_per_date", "CREATE INDEX runs_one_per_date"),
		bookingDir, "TestServersMakeOneSetOfRuns", "An error is expected but got nil"},

	// Money.
	{"a payment settles once", one(bookingDir+"/payment.go", "if settled {", "if settled && false {"),
		bookingDir, "TestCaptureInEveryState", "TestCaptureInEveryState/held"},
	{"late money goes back", one(bookingDir+"/payment.go", "case !b.unpaid():", "case false && !b.unpaid():"),
		bookingDir, "TestEveryOrderOfEvents", "has 0 active berths for 1 passengers"},
	{"the amount must match", one(bookingDir+"/payment.go", "case p.AmountPaise != o.AmountPaise || p.Currency != Currency:", "case false:"),
		bookingDir, "TestCaptureInEveryState", "TestCaptureInEveryState/wrong_amount"},
	{"one payment buys a ticket", one(money, "CREATE UNIQUE INDEX payments_one_per_ticket", "CREATE INDEX payments_one_per_ticket"),
		bookingDir, "TestDatabaseRefusesImpossibleMoney", "payments_one_per_ticket"},
	{"one refund per payment", one(money, "payment_id         UUID        NOT NULL UNIQUE,", "payment_id         UUID        NOT NULL,"),
		bookingDir, "TestDatabaseRefusesImpossibleMoney", "refunds_payment_id_key"},
	{"a refund is within the payment", one(money, "CHECK (amount_paise <= payment_paise)", "CHECK (true)"),
		bookingDir, "TestDatabaseRefusesImpossibleMoney", "refund_within_payment"},
	{"captured money has a place", one(money, "CHECK ((status = 'captured') = (disposition IS NOT NULL))", "CHECK (true)"),
		bookingDir, "TestDatabaseRefusesImpossibleMoney", "captured_money_has_a_place"},
	{"webhooks are signed", one("internal/cashier/cashier.go", "client == nil || !client.VerifyWebhook(body, signature)", "client == nil"),
		"internal/cashier", "TestWebhooksNeedASignature", "signature does not match"},
	{"checkout replies are signed", one("internal/cashier/cashier.go", "if !client.VerifyCheckout(orderID, paymentID, signature) {", "if !client.VerifyCheckout(orderID, paymentID, signature) && false {"),
		"internal/cashier", "TestCheckoutReplyOnlyTriggersACheck", "signature does not match"},
	{"a refund with a lost reply is found", one("internal/cashier/cashier.go", "for _, x := range existing {", "for _, x := range existing[:0] {"),
		"internal/cashier", "TestRefundsGoOutOnce", "TestRefundsGoOutOnce/lost_replies"},

	// Waitlist.
	{"freed berths go to the waitlist", one(bookingDir+"/store.go", "(run.waiting && freed) {\n\t\t\treturn true", "(run.waiting && freed) {\n\t\t\treturn false"),
		bookingDir, "TestFreedBerthsGoToTheNextPartyThatFits", "does not block"},
	{"a party that does not fit is passed over", one(bookingDir+"/waitlist.go", "if chosen == nil {\n\t\t\tcontinue", "if chosen == nil {\n\t\t\tbreak"),
		bookingDir, "TestFreedBerthsGoToTheNextPartyThatFits", "does not block"},
	{"the waitlist is limited", one(bookingDir+"/hold.go", "now.waitlist >= run.waitlistLimit", "now.waitlist > 1<<30"),
		bookingDir, "TestWaitlistIsForPartiesThatDoNotFit", "nobody pays for a full list"},
	{"nobody cancels on terms they did not see", one(bookingDir+"/waitlist.go", "if now != seen {", "if now != seen && false {"),
		bookingDir, "TestPromotionRacesCancel", "Not equal"},
	{"nothing is cancelled after the chart", one(bookingDir+"/waitlist.go", "if run.charted {\n\t\t\treturn nil, ErrCharted", "if false {\n\t\t\treturn nil, ErrCharted"),
		bookingDir, "TestChartingSurvivesACrash", "the chart is prepared"},

	// Getting in.
	{"a turn is needed", one("internal/railapi/handlers.go", "if p.State != waitingroom.Admitted {\n\t\treturn errNotAdmitted\n\t}\n\tif !p.Verified", "if false {\n\t\treturn errNotAdmitted\n\t}\n\tif !p.Verified"),
		"internal/railapi", "TestNobodyBooksWithoutATurn", "not_admitted"},
	{"a checked code is needed", one("internal/railapi/handlers.go", "if !p.Verified {", "if false {"),
		"internal/railapi", "TestNobodyBooksWithoutATurn", "otp_required"},
	{"being fast wins nothing", one("internal/railapi/handlers.go", "if time.Now().Before(p.BooksFrom) {", "if false {"),
		"internal/railapi", "TestBeingFastWinsNothing", "TestBeingFastWinsNothing"},
	{"joining costs work", one("internal/railapi/handlers.go", "if !admission.ValidProof(", "if false && !admission.ValidProof("),
		"internal/railapi", "TestNobodyBooksWithoutATurn", "proof_required"},
	{"operator routes are for operators", one("internal/railapi/accounts.go", " || s.Operator != (cookie == operatorCookie)", ""),
		"internal/railapi", "TestOperatorsNeedTwoFactors", "unauthorized"},
	{"sessions are signed", one("internal/identity/session.go", "err != nil || !hmac.Equal(given, mac(key, payload))", "err != nil || len(given) < 0"),
		"internal/identity", "TestSessionRefusesForgeries", "unauthorized"},
	{"tickets are signed", one("internal/draw/draw.go", "err != nil || !hmac.Equal(signature, mac(key, signed)[:macSize])", "err != nil || len(signed) < len(signature)"),
		"internal/draw", "TestTicketsCannotBeForged", "TestTicketsCannotBeForged"},
	{"a ticket is for one person", one("internal/waitingroom/room.go", " || ticket.User != user {", " {"),
		"internal/waitingroom", "TestTicketsAreForOnePersonAndOneQueue", "someone else's ticket"},
	{"a ticket is for one queue", one("internal/waitingroom/room.go", "if line.Epoch != ticket.Epoch {", "if line.Epoch == 0 {"),
		"internal/waitingroom", "TestTicketsAreForOnePersonAndOneQueue", "a ticket of the lost queue"},
	{"the draw is secret until opening", one("internal/waitingroom/room.go", "if got[1] == 1 {", "if got[1] >= 0 {"),
		"internal/waitingroom", "TestTheDrawCanBeChecked", "secret until opening"},
	{"a crowded address waits behind", one("internal/waitingroom/queue.lua", "count > tonumber(ARGV[6]) and 1 or 0", "0"),
		"internal/waitingroom", "TestCrowdedAddressWaitsBehind", "Not equal"},
	{"a quiet spell saves nothing up", one("internal/waitingroom/queue.lua", "math.min(drawn[i] + late[i] - line[i], due)", "due"),
		"internal/waitingroom", "TestQuietSpellDoesNotSaveUpAdmissions", "is not less than"},
	{"a returning crowd is let in slowly", one("internal/waitingroom/queue.lua", "if here < 1 or everywhere < 1 then", "if false then"),
		"internal/waitingroom", "TestReturningCrowdIsLetInSlowly", "Max difference"},
	{"trains share one budget", one("internal/waitingroom/queue.lua", " / math.max(1, redis.call('ZCARD', busy))\nredis", "\nredis"),
		"internal/waitingroom", "TestRunsShareOneBudget", "an equal part"},
	{"turns share one budget", one("internal/waitingroom/queue.lua", "if here < 1 or everywhere < 1 then", "if here < 1 then"),
		"internal/waitingroom", "TestTurnsShareOneBudget", "Max difference"},
	{"nobody picks berths in a crowd", one("internal/railapi/handlers.go", "if line.Waiting() {", "if line.Waiting() && false {"),
		"internal/railapi", "TestPickingBerths", "picking_closed"},
	{"only trusted proxies name the client", one("internal/railapi/limit.go", "i >= 0 && a.trusts(client)", "i >= 0"),
		"internal/railapi", "TestOnlyTrustedProxiesNameTheClient", "Not equal"},
	{"five guesses per code", one("internal/waitingroom/room.go", "attempts.Val() > codeAttempts", "attempts.Val() > 1000"),
		"internal/waitingroom", "TestOneTimeCode", "guesses are used up"},

	// Accounts.
	{"the state is the one we sent", one("internal/identity/google.go", "[]byte(state)) != 1", "[]byte(state)) < 0"),
		"internal/railapi", "TestGoogleAnswersWeRefuse", "wrong_state"},
	{"the nonce is the one we sent", one("internal/identity/google.go", "[]byte(id.Nonce)) != 1", "[]byte(id.Nonce)) < 0"),
		"internal/railapi", "TestGoogleAnswersWeRefuse", "wrong_nonce"},
	{"the token is for us", one("internal/identity/google.go", "&oidc.Config{ClientID: config.ClientID}", "&oidc.Config{SkipClientIDCheck: true}"),
		"internal/railapi", "TestGoogleAnswersWeRefuse", "wrong_audience"},
	{"an old token is no use", one("internal/identity/google.go", "&oidc.Config{ClientID: config.ClientID}", "&oidc.Config{ClientID: config.ClientID, SkipExpiryCheck: true}"),
		"internal/railapi", "TestGoogleAnswersWeRefuse", "expired_token"},
	{"an unchecked address joins nothing", one("internal/identity/google.go", "claims.Verified && ", ""),
		"internal/railapi", "TestAccountsDoNotJoinByAClaimedAddress", "did not check this address"},
	{"an address that changes hands joins nothing", one("internal/identity/google.go", `strings.HasSuffix(email, "@gmail.com")`, "true"),
		"internal/railapi", "TestAccountsDoNotJoinByAClaimedAddress", "gives addresses to new people"},
	{"sign-in returns to our pages only", one("internal/railapi/pages.go", ` || u.IsAbs() || u.Host != "" || u.User != nil || path.Clean(u.Path) != u.Path || !isPage(u.Path)`, ""),
		"internal/railapi", "TestSignInReturnsOnlyToOurPages", "TestSignInReturnsOnlyToOurPages"},
	{"only accounts keep passengers", one("internal/booking/accounts.go", "WHERE id = $1 AND verified_at IS NOT NULL AND closed_at IS NULL`, user, list", "WHERE id = $1 AND closed_at IS NULL`, user, list"),
		"internal/railapi", "TestSavedPassengers", "TestSavedPassengers"},
	{"answers match the API document", one("internal/railapi/accounts.go", `map[string]any{"passengers": list}`, `map[string]any{"people": list}`),
		"internal/railapi", "TestSavedPassengers", "differs from api/rail.yaml"},
	{"a session can be ended", one("internal/identity/users.go", "if ended || s.Account && !known {", "if s.Account && !known {"),
		"internal/railapi", "TestASignedOutSessionCannotBook", "unauthorized"},
	{"people end only their own sessions", one("internal/identity/users.go", "WHERE id = $1 AND user_id = $2 AND ended_at IS NULL", "WHERE id = $1 AND $2::uuid IS NOT NULL AND ended_at IS NULL"),
		"internal/railapi", "TestASignedOutSessionCannotBook", "strangers sign nobody out"},
	{"a guest's cookie does not open the account", one("internal/identity/users.go", "verified_at IS NOT NULL AND NOT $3", "verified_at IS NULL AND closed_at IS NOT NULL AND NOT $3"),
		"internal/railapi", "TestGuestBecomesANewAccount", "unauthorized"},
	{"a guest who has joined cannot book", one("internal/booking/hold.go", " AND closed_at IS NULL FOR NO KEY UPDATE", " FOR NO KEY UPDATE"),
		"internal/railapi", "TestABookingIsNotLostWhileAGuestJoins", "TestABookingIsNotLostWhileAGuestJoins"},
	{"five guesses per email code", one("internal/identity/email.go", "emailCodeAttempts = 5", "emailCodeAttempts = 1000"),
		"internal/railapi", "TestEmailCodes", "wrong_code"},
	{"an email code runs out", one("internal/identity/email.go", "AND expires_at > now() AND attempts", "AND attempts"),
		"internal/railapi", "TestEmailCodes", "wrong_code"},
	{"few codes for one address", one("internal/identity/email.go", "emailCodesPerHour = 5", "emailCodesPerHour = 1000"),
		"internal/railapi", "TestEmailCodes", "too_many_codes"},
	{"an email code works once", []edit{{"internal/identity/email.go", "WHERE id = $1 AND used_at IS NULL AND expires_at", "WHERE id = $1 AND expires_at"},
		{"internal/identity/email.go", "SET used_at = now() WHERE id = $1 AND used_at IS NULL", "SET used_at = now() WHERE id = $1"}},
		"internal/railapi", "TestEmailCodes", "wrong_code"},
	{"other sites cannot act for people", one("internal/railapi/api.go", ", a.foreign.Handler)", ")"),
		"internal/railapi", "TestRequestsFromOtherSitesAreRefused", "foreign_origin"},
	{"waiting asks the database nothing", one("internal/railapi/api.go", "r.Use(a.signedIn(sessionCookie), a.limit(accountRule)", "r.Use(a.signedIn(sessionCookie), a.notSignedOut, a.limit(accountRule)"),
		"internal/railapi", "TestJoiningAndWaitingAskTheDatabaseNothing", "sessions"},
	{"operators need a second factor", one("internal/identity/operator.go", "\treturn ErrUnauthorized\n", "\treturn nil\n"),
		"internal/railapi", "TestOperatorsNeedTwoFactors", "unauthorized"},
	{"an operator code works once", one("internal/identity/operator.go", "tag.RowsAffected() == 1", "tag.RowsAffected() >= 0"),
		"internal/railapi", "TestOperatorsNeedTwoFactors", "unauthorized"},
	{"nobody deletes an account with tickets", one("internal/booking/accounts.go", "if open {", "if open && false {"),
		"internal/railapi", "TestDownloadAndDelete", "tickets_open"},
	{"guests wait behind accounts", one("internal/waitingroom/room.go", `"guests:", draw.Middle`, `"guests:", draw.Front`),
		"internal/waitingroom", "TestGuestsWaitBehindAccounts", "Not equal"},
	{"mail travels encrypted", one("internal/mail/mail.go", "c.StartTLS(config); err != nil", "c.StartTLS(config); err != nil && false"),
		"internal/mail", "TestSendRefusesToTalkInTheClear", "An error is expected"},
	{"nobody adds headers to our mail", one("internal/mail/mail.go", "strings.ContainsAny(to+subject", `strings.ContainsAny(""`),
		"internal/mail", "TestSendRefusesExtraHeaders", "line break"},

	{"applied webhooks keep nothing about the payer", one(bookingDir+"/payment.go", "CASE WHEN $3 = '' THEN ''::bytea ELSE body END", "CASE WHEN $3 = '' THEN body ELSE body END"),
		"internal/cashier", "TestSavedWebhookSurvivesACrash", "keeps nothing about the payer"},

	// The rush.
	{"faults only on rush runs", one("migrations/00007_rush.sql", "FOREIGN KEY (run_id, kind) REFERENCES runs (id, kind)", "FOREIGN KEY (run_id) REFERENCES runs (id)"),
		"internal/rush", "TestFaultsAndRestartsNeverTouchVisitors", "refuses faults on a visitor run"},
	{"bots and people never share a run", one(bookingDir+"/hold.go", "!run.open() || req.Simulated != (run.kind == Rush)", "!run.open()"),
		"internal/rush", "TestFaultsAndRestartsNeverTouchVisitors", "booking is not open"},
}
