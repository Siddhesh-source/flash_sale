package booking

import "time"

// IST is a fixed offset, so it works on machines without timezone data.
var IST = time.FixedZone("IST", 5*60*60+30*60)

// Class is a travel class.
type Class string

const (
	ThreeAC Class = "3A"
	Sleeper Class = "SL"
)

// Tariff prices one class. Amounts are in paise.
type Tariff struct {
	PerKm         int64
	TatkalPercent int64
	TatkalMin     int64
	TatkalMax     int64
}

// Fare is the base fare plus the Tatkal charge, both rounded up to a whole
// rupee, for the whole party.
func (t Tariff) Fare(km, passengers int) int64 {
	base := wholeRupees(t.PerKm * int64(km))
	charge := wholeRupees(base * t.TatkalPercent / 100)
	charge = min(max(charge, t.TatkalMin), t.TatkalMax)
	return (base + charge) * int64(passengers)
}

func wholeRupees(paise int64) int64 { return (paise + 99) / 100 * 100 }

// Rules are the configurable limits. docs/RAIL.md §3 and §4.1 say where each
// value comes from and which ones still need an official source.
type Rules struct {
	MaxParty    int
	PayWindow   time.Duration // hold start to pay_by, shown to the passenger
	SettleGrace time.Duration // extra time for a slow payment confirmation
	AgentDelay  time.Duration // agents may not book this long after opening
	LastPayment time.Duration // no payment may start this close to pay_by
	Tariffs     map[Class]Tariff

	WaitlistPerCoach  int   // parties that may wait, for each coach
	WaitlistDeduction int64 // kept per passenger when a waitlisted ticket is refunded

	WatchOrders time.Duration // how long an order may still be paid late
	ReviewLimit time.Duration // a review or refund open longer is overdue
	RefundLimit time.Duration

	// Limits on bookings that are live on trains without a chart yet. An account
	// has one for all trains. An address, which many people may share, has one
	// for each train and one for all trains, so free guest accounts lock up
	// neither. Holds it let expire count for a while too.
	MaxLivePerAccount    int
	MaxLivePerClient     int // on one train
	MaxExpiredPerClient  int
	MaxLiveEverywhere    int // of one address, on all trains
	MaxExpiredEverywhere int
	ExpiredWindow        time.Duration
}

// DefaultRules returns the demo rules. Per-kilometre fares are fictional.
func DefaultRules() Rules {
	return Rules{
		MaxParty:    4,
		PayWindow:   8 * time.Minute,
		SettleGrace: 2 * time.Minute,
		AgentDelay:  30 * time.Minute,
		LastPayment: time.Minute,

		WaitlistPerCoach:  10,
		WaitlistDeduction: 60_00,

		// Razorpay may authorise a payment up to three days late.
		WatchOrders: 4 * 24 * time.Hour,
		ReviewLimit: 24 * time.Hour,
		RefundLimit: 7 * 24 * time.Hour,

		MaxLivePerAccount:    4, // there and back, with one change
		MaxLivePerClient:     6,
		MaxExpiredPerClient:  6,
		MaxLiveEverywhere:    24, // six accounts' worth: a big household, or a small office
		MaxExpiredEverywhere: 12,
		ExpiredWindow:        30 * time.Minute,

		Tariffs: map[Class]Tariff{
			ThreeAC: {PerKm: 120, TatkalPercent: 30, TatkalMin: 300_00, TatkalMax: 400_00},
			Sleeper: {PerKm: 45, TatkalPercent: 30, TatkalMin: 100_00, TatkalMax: 200_00},
		},
	}
}

// OpensAt is when Tatkal booking opens: the day before the train leaves its
// origin, at 10:00 IST for AC classes and 11:00 IST for the rest.
func OpensAt(departure time.Time, class Class) time.Time {
	d := departure.In(IST)
	hour := 11
	if class == ThreeAC {
		hour = 10
	}
	return time.Date(d.Year(), d.Month(), d.Day()-1, hour, 0, 0, 0, IST)
}

// ChartAt is when the chart is prepared: 21:00 IST the previous day for
// departures from 05:00 to 14:00, otherwise eight hours before departure.
func ChartAt(departure time.Time) time.Time {
	d := departure.In(IST)
	minutes := d.Hour()*60 + d.Minute()
	if minutes >= 5*60 && minutes <= 14*60 {
		return time.Date(d.Year(), d.Month(), d.Day()-1, 21, 0, 0, 0, IST)
	}
	return d.Add(-8 * time.Hour)
}
