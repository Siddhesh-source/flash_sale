// Package draw gives everyone in a crowd a place without storing anything for
// them.
//
// A visitor who joins before opening gets a signed ticket. At opening the seed
// of the draw is published, and with it every ticket has a place that anyone
// can work out: the visitor's browser, our server, or someone checking us. The
// seed's fingerprint is published before anyone joins, so we cannot choose a
// seed that favours somebody.
package draw

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math/bits"

	"github.com/google/uuid"
)

var ErrBadTicket = errors.New("the ticket is not valid")

// Lane is which part of the crowd a ticket is in. Everyone in the front lane
// comes before everyone in the back lane.
type Lane byte

const (
	Front Lane = iota
	Back       // beyond the number of front places one address can have
)

// LaneFor puts the first tickets of an address in the front lane. nth counts
// from 1. People who share a network are moved back, never refused.
func LaneFor(nth, perAddress int64) Lane {
	if nth > perAddress {
		return Back
	}
	return Front
}

// Ticket is a visitor's part in the draw for one run.
type Ticket struct {
	Run, User uuid.UUID
	Lane      Lane
}

const (
	ticketSize = 16 + 16 + 1
	macSize    = 16
)

// Sign returns the ticket as text that only the holder of the key can make.
func (t Ticket) Sign(key []byte) string {
	b := make([]byte, 0, ticketSize+sha256.Size)
	b = append(b, t.Run[:]...)
	b = append(b, t.User[:]...)
	b = append(b, byte(t.Lane))
	b = append(b, mac(key, b)[:macSize]...)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Open reads a signed ticket.
func Open(key []byte, text string) (Ticket, error) {
	b, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || len(b) != ticketSize+macSize || !hmac.Equal(b[ticketSize:], mac(key, b[:ticketSize])[:macSize]) {
		return Ticket{}, ErrBadTicket
	}
	return Ticket{Run: uuid.UUID(b[:16]), User: uuid.UUID(b[16:32]), Lane: Lane(b[32])}, nil
}

// Fingerprint is published before anyone joins.
func Fingerprint(seed []byte) [sha256.Size]byte { return sha256.Sum256(seed) }

// Crowd is how many tickets each lane had at opening.
type Crowd struct{ Front, Back uint64 }

// Place returns how many places are ahead of a ticket, from 0. Two tickets can
// share a place, because nobody compares them; on average there is one each.
func (c Crowd) Place(seed []byte, t Ticket) uint64 {
	h := mac(seed, append(t.Run[:], t.User[:]...))
	drawn := binary.BigEndian.Uint64(h)
	size, before := c.Front, uint64(0)
	if t.Lane == Back {
		size, before = c.Back, c.Front
	}
	place, _ := bits.Mul64(drawn, size) // drawn as a fraction of 2^64, times size
	return before + place
}

func mac(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}
