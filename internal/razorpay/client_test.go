package razorpay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLiveKeysAreRefused(t *testing.T) {
	for _, id := range []string{"rzp_live_abc", "", "abc"} {
		_, err := New(Config{Name: "razorpay", KeyID: id, KeySecret: "secret"})
		assert.Error(t, err, id)
	}
	_, err := New(Config{Name: "razorpay", KeyID: "rzp_test_abc", KeySecret: "secret"})
	assert.NoError(t, err)
}

func TestSignatures(t *testing.T) {
	c, err := New(Config{Name: "fakepay", KeyID: "id", KeySecret: "key", WebhookSecrets: []string{"new", "old"}})
	require.NoError(t, err)
	body := []byte(`{"event":"payment.captured"}`)
	assert.True(t, c.VerifyWebhook(body, Sign(body, "new")))
	assert.True(t, c.VerifyWebhook(body, Sign(body, "old")), "the previous secret works during a change")
	assert.False(t, c.VerifyWebhook(body, Sign(body, "other")))
	assert.False(t, c.VerifyWebhook(append(body, ' '), Sign(body, "new")))
	assert.False(t, c.VerifyWebhook(body, ""))
	assert.True(t, c.VerifyCheckout("order_1", "pay_1", Sign([]byte("order_1|pay_1"), "key")))
	assert.False(t, c.VerifyCheckout("order_2", "pay_1", Sign([]byte("order_1|pay_1"), "key")))

	unset, err := New(Config{Name: "fakepay", KeyID: "id", KeySecret: "key", WebhookSecrets: []string{""}})
	require.NoError(t, err)
	assert.False(t, unset.VerifyWebhook(body, Sign(body, "")), "without a secret nothing is trusted")
}

func TestListsReadEveryPage(t *testing.T) {
	const total = 230
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		skip, _ := strconv.Atoi(r.URL.Query().Get("skip"))
		count, _ := strconv.Atoi(r.URL.Query().Get("count"))
		items := []Payment{}
		for i := skip; i < min(skip+count, total); i++ {
			items = append(items, Payment{ID: strconv.Itoa(i)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	}))
	defer srv.Close()
	c, err := New(Config{Name: "fakepay", URL: srv.URL, KeyID: "id", KeySecret: "key"})
	require.NoError(t, err)
	got, err := c.Payments(t.Context(), time.Now().Add(-time.Hour), time.Now())
	require.NoError(t, err)
	require.Len(t, got, total)
	assert.Equal(t, "229", got[total-1].ID)
}
