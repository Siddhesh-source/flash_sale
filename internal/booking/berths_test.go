package booking

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func numbers(berths []berth) []int {
	var n []int
	for _, b := range berths {
		n = append(n, b.number)
	}
	return n
}

func TestChooseBerths(t *testing.T) {
	const legs = 4
	b := func(number, bay int, taken uint64) berth {
		return berth{coach: "B1", number: number, bay: bay, taken: taken}
	}
	tests := []struct {
		name        string
		berths      []berth
		from, to, n int
		want        []int
	}{
		{"lowest number when equal", []berth{b(2, 1, 0), b(1, 1, 0)}, 0, 2, 1, []int{1}},
		{"adjacent journeys share a berth", []berth{b(1, 1, 0b0011)}, 2, 4, 1, []int{1}},
		{"an overlap is refused", []berth{b(1, 1, 0b0011)}, 1, 3, 1, nil},
		{"tightest gap before lowest number", []berth{b(1, 1, 0), b(2, 1, 0b0011)}, 2, 4, 1, []int{2}},
		{"party stays in one bay", []berth{b(1, 1, 0), b(9, 2, 0), b(10, 2, 0)}, 0, 4, 2, []int{9, 10}},
		{"all or nothing", []berth{b(1, 1, 0), b(2, 1, 0b1111)}, 0, 4, 2, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, numbers(chooseBerths(tt.berths, tt.from, tt.to, legs, make([]person, tt.n))))
		})
	}
}

func TestEveryLegHasRoomSpotsFragmentation(t *testing.T) {
	berths := []berth{{number: 1, taken: 0b01}, {number: 2, taken: 0b10}}
	assert.Nil(t, chooseBerths(berths, 0, 2, 2, make([]person, 1)))
	assert.True(t, everyLegHasRoom(berths, 0, 2, 1))
	assert.False(t, everyLegHasRoom(berths, 0, 2, 2))
}
