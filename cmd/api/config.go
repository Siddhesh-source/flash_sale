package main

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Siddhesh-source/tatkal-booking-engine/internal/fakepay"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/railapi"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/razorpay"
	"github.com/Siddhesh-source/tatkal-booking-engine/internal/waitingroom"
)

type config struct {
	addr, metricsAddr     string
	databaseURL, redisURL string
	databaseConns         int
	room                  waitingroom.Rules
	api                   railapi.Config
	providers             []*razorpay.Client
	demoProvider          string
	rushBots              int
}

// loadConfig refuses secrets that are missing, short or copied from an
// example, so a careless deployment does not start.
func loadConfig(getenv func(string) string) (config, error) {
	var errs []error
	text := func(name, fallback string) string {
		if v := getenv(name); v != "" {
			return v
		}
		return fallback
	}
	number := func(name string, fallback, low, high float64) float64 {
		v := getenv(name)
		if v == "" {
			return fallback
		}
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || !(n >= low && n <= high) {
			errs = append(errs, fmt.Errorf("%s must be a number from %g to %g", name, low, high))
		}
		return n
	}
	cfg := config{
		addr:          text("API_ADDR", ":8080"),
		metricsAddr:   text("METRICS_ADDR", "127.0.0.1:9091"),
		databaseURL:   getenv("DATABASE_URL"),
		redisURL:      text("REDIS_URL", "redis://localhost:6379"),
		databaseConns: int(number("DATABASE_CONNS", 20, 2, 500)),
		room: waitingroom.Rules{
			Rate:            number("ADMISSION_RATE", 100, 0.1, 10_000),
			Turn:            5 * time.Minute,
			Pause:           time.Duration(number("TURN_PAUSE_SECONDS", 10, 0, 60)) * time.Second,
			FrontPerAddress: int(number("FRONT_PLACES_PER_ADDRESS", 4, 1, 1_000_000)),
		},
		api: railapi.Config{
			Secret:           getenv("SESSION_SECRET"),
			OperatorPassword: getenv("OPERATOR_PASSWORD"),
			ProofBits:        int(number("PROOF_BITS", 14, 1, 24)),
		},
	}
	for _, text := range strings.FieldsFunc(getenv("TRUSTED_PROXIES"), func(c rune) bool { return c == ',' || c == ' ' }) {
		p, err := netip.ParsePrefix(text)
		if err != nil || p.Bits() == 0 {
			errs = append(errs, fmt.Errorf("TRUSTED_PROXIES must list networks such as 10.0.0.0/8, not everyone: %q", text))
			continue
		}
		cfg.api.TrustedProxies = append(cfg.api.TrustedProxies, p.Masked())
	}
	if cfg.databaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL must be set"))
	}
	if len(cfg.api.Secret) < 32 || strings.Contains(cfg.api.Secret, "change-me") {
		errs = append(errs, errors.New("SESSION_SECRET must be at least 32 random characters, for example from: openssl rand -hex 32"))
	}
	if p := cfg.api.OperatorPassword; p != "" && (len(p) < 12 || strings.Contains(p, "change-me")) {
		errs = append(errs, errors.New("OPERATOR_PASSWORD must be at least 12 characters, or unset to turn operator sign-in off"))
	}
	provider := func(c razorpay.Config) {
		client, err := razorpay.New(c)
		if err != nil {
			errs = append(errs, err)
			return
		}
		cfg.providers = append(cfg.providers, client)
	}
	if id := getenv("RAZORPAY_KEY_ID"); id != "" {
		provider(razorpay.Config{
			Name: "razorpay", URL: "https://api.razorpay.com", KeyID: id, KeySecret: getenv("RAZORPAY_KEY_SECRET"),
			WebhookSecrets: []string{getenv("RAZORPAY_WEBHOOK_SECRET"), getenv("RAZORPAY_WEBHOOK_SECRET_PREVIOUS")},
			CheckoutScript: "https://checkout.razorpay.com/v1/checkout.js",
		})
	}
	if url := strings.TrimSuffix(getenv("FAKEPAY_URL"), "/"); url != "" {
		key, hook := getenv("FAKEPAY_KEY_SECRET"), getenv("FAKEPAY_WEBHOOK_SECRET")
		if len(key) < 16 || len(hook) < 16 || strings.Contains(key+hook, "change-me") {
			errs = append(errs, errors.New("FAKEPAY_KEY_SECRET and FAKEPAY_WEBHOOK_SECRET must be at least 16 random characters"))
		}
		provider(razorpay.Config{
			Name: "fakepay", URL: url, KeyID: fakepay.KeyID, KeySecret: key,
			WebhookSecrets: []string{hook}, CheckoutScript: url + "/checkout.js",
		})
	}
	// Without fakepay there is nobody to take the bots' money, so no rush.
	if getenv("FAKEPAY_URL") != "" {
		cfg.rushBots = int(number("RUSH_BOTS", 600, 0, 5000))
	}
	// Visitors pay with Razorpay unless someone asks for the pretend provider.
	cfg.demoProvider = text("DEMO_PROVIDER", "razorpay")
	cfg.api.RunProvider = cfg.demoProvider
	if !slices.ContainsFunc(cfg.providers, func(c *razorpay.Client) bool { return c.Name == cfg.demoProvider }) {
		errs = append(errs, fmt.Errorf("DEMO_PROVIDER is %q, but that provider is not configured: set RAZORPAY_KEY_ID, or FAKEPAY_URL with DEMO_PROVIDER=fakepay", cfg.demoProvider))
	}
	if err := errors.Join(errs...); err != nil {
		return config{}, fmt.Errorf("configuration: %w", err)
	}
	return cfg, nil
}
