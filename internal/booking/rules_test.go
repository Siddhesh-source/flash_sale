package booking

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestFareAddsABoundedTatkalCharge(t *testing.T) {
	tariff := Tariff{PerKm: 100, TatkalPercent: 30, TatkalMin: 300_00, TatkalMax: 400_00}
	tests := []struct {
		name           string
		km, passengers int
		want           int64
	}{
		{"minimum charge", 500, 1, 500_00 + 300_00},
		{"percentage", 1200, 1, 1200_00 + 360_00},
		{"maximum charge", 2000, 1, 2000_00 + 400_00},
		{"whole party", 1200, 4, 4 * (1200_00 + 360_00)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { assert.Equal(t, tt.want, tariff.Fare(tt.km, tt.passengers)) })
	}
	assert.Equal(t, int64(2_00+300_00), Tariff{PerKm: 101, TatkalMin: 300_00, TatkalMax: 400_00}.Fare(1, 1), "part rupees round up")
}

func TestOpeningAndChartTimes(t *testing.T) {
	ist := func(day, hour, minute int) time.Time { return time.Date(2026, 3, day, hour, minute, 0, 0, IST) }

	assert.True(t, ist(9, 10, 0).Equal(OpensAt(ist(10, 16, 35), ThreeAC)))
	assert.True(t, ist(9, 11, 0).Equal(OpensAt(ist(10, 16, 35), Sleeper)))
	// 19:30 UTC on the 9th is already the 10th in India.
	assert.True(t, ist(9, 10, 0).Equal(OpensAt(time.Date(2026, 3, 9, 19, 30, 0, 0, time.UTC), ThreeAC)))

	assert.True(t, ist(10, 8, 35).Equal(ChartAt(ist(10, 16, 35))))
	assert.True(t, ist(9, 21, 0).Equal(ChartAt(ist(10, 5, 0))))
	assert.True(t, ist(9, 21, 0).Equal(ChartAt(ist(10, 14, 0))))
	assert.True(t, ist(10, 6, 1).Equal(ChartAt(ist(10, 14, 1))))
	assert.True(t, ist(9, 20, 59).Equal(ChartAt(ist(10, 4, 59))))
}
