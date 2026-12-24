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

// Lane is which part of the crowd a ticket is in. The back lane moves only when
// nobody is left in the front lane.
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

// Ticket is a visitor's part in the queue for one run.
type Ticket struct {
	Run, User uuid.UUID
	Epoch     uint32 // which queue; a queue that was lost starts again with a new one
	Lane      Lane
	Late      uint32 // counts arrivals after opening from 1; 0 means the place is drawn
}

const (
	ticketSize = 16 + 16 + 4 + 1 + 4
	macSize    = 16
)

// Sign returns the ticket as text that only the holder of the key can make.
// The holder of the ticket can read it: the browser works out its own place.
func (t Ticket) Sign(key []byte) string {
	b := make([]byte, 0, ticketSize+sha256.Size)
	b = append(b, t.Run[:]...)
	b = append(b, t.User[:]...)
	b = binary.BigEndian.AppendUint32(b, t.Epoch)
	b = append(b, byte(t.Lane))
	b = binary.BigEndian.AppendUint32(b, t.Late)
	b = append(b, mac(key, b)[:macSize]...)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Read reads a ticket without checking who made it, as its holder does.
func Read(text string) (Ticket, error) {
	t, _, _, err := split(text)
	return t, err
}

// Open reads a ticket that was signed with the key.
func Open(key []byte, text string) (Ticket, error) {
	t, signed, signature, err := split(text)
	if err != nil || !hmac.Equal(signature, mac(key, signed)[:macSize]) {
		return Ticket{}, ErrBadTicket
	}
	return t, nil
}

func split(text string) (t Ticket, signed, signature []byte, err error) {
	b, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || len(b) != ticketSize+macSize {
		return Ticket{}, nil, nil, ErrBadTicket
	}
	t = Ticket{Run: uuid.UUID(b[:16]), User: uuid.UUID(b[16:32]), Epoch: binary.BigEndian.Uint32(b[32:]),
		Lane: Lane(b[36]), Late: binary.BigEndian.Uint32(b[37:])}
	return t, b[:ticketSize], b[ticketSize:], nil
}

// Fingerprint is published before anyone joins.
func Fingerprint(seed []byte) [sha256.Size]byte { return sha256.Sum256(seed) }

// Place returns how many places in its lane are ahead of a ticket. drawn is how
// many tickets of that lane were given out before opening. Two tickets can
// share a place, because nobody compares them; on average there is one each.
func (t Ticket) Place(seed []byte, drawn uint64) uint64 {
	if t.Late > 0 {
		return drawn + uint64(t.Late) - 1
	}
	h := mac(seed, append(t.Run[:], t.User[:]...))
	place, _ := bits.Mul64(binary.BigEndian.Uint64(h), drawn) // a fraction of 2^64, times drawn
	return place
}

func mac(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}
