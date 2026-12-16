package websocket

import (
	"testing"
	"time"
)

// barrier returns once the hub has applied every operation submitted before
// it, and the channel receive makes those map writes visible to the test. Hub operations are FIFO, so a probe message arriving proves that.
func barrier(t *testing.T, hub *Hub) {
	t.Helper()
	probe := &Client{hub: hub, send: make(chan []byte, 1)}
	hub.Subscribe("probe", "", probe)
	hub.Publish("probe", []byte("ping"))
	select {
	case <-probe.send:
	case <-time.After(time.Second):
		t.Fatal("hub did not process operations")
	}
	// The probe stays registered: unregistering it would make the hub write
	// its maps while the test reads them.
}

// Regression: a client could be removed twice (slow-consumer drop plus its
// read pump exiting), closing its channel twice, and PublishToUser could send
// on a channel the hub had already closed. Both panicked.
func TestHubDropsSlowClientOnceAndIgnoresLatePublishes(t *testing.T) {
	hub := NewHub()
	go hub.Run(t.Context())

	c := &Client{hub: hub, send: make(chan []byte, 1)}
	hub.Subscribe("sale-1", "user-1", c)
	hub.Publish("sale-1", []byte("first"))
	hub.Publish("sale-1", []byte("overflow")) // buffer of 1 is full: hub drops the client
	hub.Unregister(c)                         // second removal must be a no-op
	hub.PublishToUser("user-1", []byte("late"))
	hub.Publish("sale-1", []byte("late"))
	barrier(t, hub)

	if msg, ok := <-c.send; !ok || string(msg) != "first" {
		t.Fatalf("got %q (open=%v), want \"first\"", msg, ok)
	}
	if _, ok := <-c.send; ok {
		t.Fatal("channel still open after the client was dropped")
	}
}

// Regression: with separate register/unregister channels, select could apply
// an unregister before the register it undoes, leaking the client forever.
func TestHubAppliesUnregisterAfterRegister(t *testing.T) {
	hub := NewHub()
	go hub.Run(t.Context())

	for i := 0; i < 100; i++ {
		c := &Client{hub: hub, send: make(chan []byte, 1)}
		hub.Subscribe("sale-1", "user-1", c)
		hub.Unregister(c)
	}
	barrier(t, hub)

	if n := len(hub.rooms["sale-1"]) + len(hub.userRooms["user-1"]); n != 0 {
		t.Fatalf("%d leaked registrations", n)
	}
}
