package websocket

import (
	"context"
	"log"

	"github.com/Siddhesh-source/flash-sale/internal/metrics"
)

// Hub fans events out to WebSocket clients.
//
// One goroutine (Run) owns every map and is the only code that sends to or
// closes a client's send channel. Everything else talks to it through one
// FIFO channel, so there are no locks, no "send on closed channel", and
// operations apply in the order they were made (an unregister can never
// overtake the register it undoes).
type Hub struct {
	rooms     map[string]map[*Client]bool // sale ID -> clients watching it
	userRooms map[string]map[*Client]bool // user ID -> that user's clients

	ops  chan op
	done chan struct{} // closed when Run returns
}

type opKind int

const (
	opRegister opKind = iota
	opUnregister
	opToSale
	opToUser
)

type op struct {
	kind    opKind
	client  *Client // register, unregister
	key     string  // sale ID or user ID, for messages
	payload []byte
}

func NewHub() *Hub {
	return &Hub{
		rooms:     make(map[string]map[*Client]bool),
		userRooms: make(map[string]map[*Client]bool),
		ops:       make(chan op, 1024),
		done:      make(chan struct{}),
	}
}

// Run processes registrations and messages until ctx is cancelled.
func (h *Hub) Run(ctx context.Context) {
	defer close(h.done)
	for {
		select {
		case <-ctx.Done():
			return
		case o := <-h.ops:
			switch o.kind {
			case opRegister:
				add(h.rooms, o.client.saleID, o.client)
				add(h.userRooms, o.client.userID, o.client)
				metrics.WebSocketConnections.Inc()
			case opUnregister:
				h.remove(o.client)
			case opToSale:
				h.deliver(h.rooms[o.key], o.payload)
			case opToUser:
				h.deliver(h.userRooms[o.key], o.payload)
			}
		}
	}
}

// deliver queues payload for each client. A client whose buffer is full is
// too slow to keep up; it is dropped rather than allowed to stall everyone.
func (h *Hub) deliver(clients map[*Client]bool, payload []byte) {
	for c := range clients {
		select {
		case c.send <- payload:
		default:
			log.Printf("websocket: dropping slow client sale=%s user=%s", c.saleID, c.userID)
			h.remove(c)
		}
	}
}

// remove unregisters c and closes its send channel, at most once per client.
func (h *Hub) remove(c *Client) {
	if !h.rooms[c.saleID][c] && !h.userRooms[c.userID][c] {
		return // already removed
	}
	del(h.rooms, c.saleID, c)
	del(h.userRooms, c.userID, c)
	close(c.send)
	metrics.WebSocketConnections.Dec()
}

func add(m map[string]map[*Client]bool, key string, c *Client) {
	if key == "" {
		return
	}
	if m[key] == nil {
		m[key] = make(map[*Client]bool)
	}
	m[key][c] = true
}

func del(m map[string]map[*Client]bool, key string, c *Client) {
	if clients, ok := m[key]; ok {
		delete(clients, c)
		if len(clients) == 0 {
			delete(m, key)
		}
	}
}

// Subscribe registers client for a sale's events and, if userID is set, for
// that user's events.
func (h *Hub) Subscribe(saleID, userID string, client *Client) {
	client.saleID = saleID
	client.userID = userID
	h.submit(op{kind: opRegister, client: client})
}

// Unregister removes client and closes its send channel. Safe to call twice.
func (h *Hub) Unregister(client *Client) { h.submit(op{kind: opUnregister, client: client}) }

// Publish sends payload to every client watching saleID.
func (h *Hub) Publish(saleID string, payload []byte) {
	h.submit(op{kind: opToSale, key: saleID, payload: payload})
}

// PublishToUser sends payload to every connection of userID.
func (h *Hub) PublishToUser(userID string, payload []byte) {
	h.submit(op{kind: opToUser, key: userID, payload: payload})
}

// submit never blocks forever: once Run has stopped it gives up.
func (h *Hub) submit(o op) {
	select {
	case h.ops <- o:
	case <-h.done:
	}
}
