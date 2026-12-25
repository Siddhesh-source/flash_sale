package booking

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// DemoTrain is the train that rushes and operator runs use. It is not in the
// timetable, so whatever happens on it, the trains that people book are left
// alone. A migration adds it.
var DemoTrain = uuid.MustParse("7a7ca100-0000-4000-8000-000000000001")

//go:embed timetable.txt
var timetableText string

var timetable = mustParseTimetable(timetableText)

type timetableData struct {
	cities    []Place
	corridors map[string][]string // city codes along each
	trains    []train
}

type train struct {
	id     uuid.UUID
	number string
	name   string
	stops  []stop
}

// stop has times in minutes after midnight, Indian time, on the day the train
// leaves its origin. Past 1440 is the next day.
type stop struct {
	code             string
	km               int
	arrives, departs int
}

func mustParseTimetable(text string) timetableData {
	t, err := parseTimetable(text)
	if err != nil {
		panic(err) // the file is compiled in, and a test reads it
	}
	return t
}

// parseTimetable reads the format that timetable.txt describes.
func parseTimetable(text string) (timetableData, error) {
	t := timetableData{corridors: map[string][]string{}}
	for i, line := range strings.Split(text, "\n") {
		kind, rest, _ := strings.Cut(line, " ")
		var err error
		switch kind {
		case "", "#":
		case "city":
			code, name, _ := strings.Cut(rest, " ")
			t.cities = append(t.cities, Place{Code: code, Name: name})
		case "corridor":
			name, codes, _ := strings.Cut(rest, ": ")
			t.corridors[name] = strings.Fields(codes)
		case "train":
			var tr train
			tr, err = parseTrain(rest)
			t.trains = append(t.trains, tr)
		default:
			err = fmt.Errorf("unknown line %q", kind)
		}
		if err != nil {
			return timetableData{}, fmt.Errorf("timetable line %d: %w", i+1, err)
		}
	}
	return t, nil
}

func parseTrain(text string) (train, error) {
	head, stops, _ := strings.Cut(text, ": ")
	number, name, _ := strings.Cut(head, " ")
	t := train{id: uuid.NewSHA1(DemoTrain, []byte("train "+number)), number: number, name: name}
	for _, s := range strings.Split(stops, ", ") {
		f := strings.Fields(s)
		if len(f) != 4 {
			return train{}, fmt.Errorf("stop %q needs a city, a distance and two times", s)
		}
		km, err := strconv.Atoi(f[1])
		if err != nil {
			return train{}, err
		}
		arrives, err := parseMinutes(f[2])
		if err != nil {
			return train{}, err
		}
		departs, err := parseMinutes(f[3])
		if err != nil {
			return train{}, err
		}
		t.stops = append(t.stops, stop{code: f[0], km: km, arrives: arrives, departs: departs})
	}
	return t, nil
}

// parseMinutes reads 05:20, or 1+05:20 for the next day.
func parseMinutes(text string) (int, error) {
	days := 0
	if day, clock, later := strings.Cut(text, "+"); later {
		var err error
		if days, err = strconv.Atoi(day); err != nil {
			return 0, err
		}
		text = clock
	}
	at, err := time.Parse("15:04", text)
	if err != nil {
		return 0, err
	}
	return days*24*60 + at.Hour()*60 + at.Minute(), nil
}
