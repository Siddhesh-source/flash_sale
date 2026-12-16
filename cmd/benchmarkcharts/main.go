package main

import (
	"encoding/csv"
	"errors"
	"flag"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type point struct {
	label string
	value float64
}

func main() {
	input := flag.String("input", "benchmarks/data.csv", "benchmark data CSV")
	output := flag.String("output-dir", "docs/img", "directory for PNG charts")
	flag.Parse()

	groups, err := readCSV(*input)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(*output, 0o755); err != nil {
		log.Fatal(err)
	}
	charts := []struct {
		category string
		name     string
		title    string
		unit     string
	}{
		{"throughput", "benchmark-throughput.png", "Reserve throughput", "operations per second"},
		{"latency", "benchmark-latency.png", "Stampede latency", "milliseconds"},
		{"overload", "overload-admitted-p99.png", "Overload admitted P99", "milliseconds"},
	}
	for _, chart := range charts {
		if err := writeChart(filepath.Join(*output, chart.name), chart.title, chart.unit, groups[chart.category]); err != nil {
			log.Fatal(err)
		}
	}
}

func readCSV(path string) (map[string][]point, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	reader := csv.NewReader(file)
	if _, err := reader.Read(); err != nil {
		return nil, err
	}
	groups := make(map[string][]point)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return groups, nil
		}
		if err != nil {
			return nil, err
		}
		value, err := strconv.ParseFloat(record[2], 64)
		if err != nil {
			return nil, err
		}
		groups[record[0]] = append(groups[record[0]], point{record[1], value})
	}
}

func writeChart(path, title, unit string, points []point) error {
	const width, height = 1200, 700
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{color.RGBA{248, 250, 252, 255}}, image.Point{}, draw.Src)

	ink := color.RGBA{30, 41, 59, 255}
	grid := color.RGBA{203, 213, 225, 255}
	accent := color.RGBA{14, 116, 144, 255}
	left, top, right, bottom := 130, 110, 1120, 590
	max := 1.0
	for _, point := range points {
		max = math.Max(max, point.value)
	}
	max *= 1.15

	for step := 0; step <= 5; step++ {
		y := bottom - (bottom-top)*step/5
		drawLine(canvas, left, y, right, y, grid)
		drawLabel(canvas, left-90, y-5, format(max*float64(step)/5), ink)
	}
	drawLine(canvas, left, top, left, bottom, ink)
	drawLine(canvas, left, bottom, right, bottom, ink)
	drawLabel(canvas, left, 42, title, ink)
	drawLabel(canvas, left, 70, unit, color.RGBA{71, 85, 105, 255})

	barWidth := (right - left) / (len(points)*2 + 1)
	for index, point := range points {
		x := left + barWidth*(index*2+1)
		barHeight := int((point.value / max) * float64(bottom-top))
		draw.Draw(canvas, image.Rect(x, bottom-barHeight, x+barWidth, bottom), &image.Uniform{accent}, image.Point{}, draw.Src)
		drawLabel(canvas, x, bottom+18, point.label, ink)
		drawLabel(canvas, x, bottom-barHeight-22, format(point.value), ink)
	}

	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return png.Encode(file, canvas)
}

func format(value float64) string {
	return strconv.FormatFloat(value, 'f', 2, 64)
}

func drawLine(img *image.RGBA, x1, y1, x2, y2 int, shade color.Color) {
	for x := x1; x <= x2; x++ {
		img.Set(x, y1, shade)
	}
	for y := y1; y <= y2; y++ {
		img.Set(x1, y, shade)
	}
}

func drawLabel(img *image.RGBA, x, y int, label string, shade color.Color) {
	label = strings.ToUpper(label)
	for index, character := range []byte(label) {
		glyph, ok := font[character]
		if !ok {
			glyph = font[' ']
		}
		for row, pattern := range glyph {
			for column := 0; column < 5; column++ {
				if pattern&(1<<uint(4-column)) != 0 {
					img.Set(x+index*6+column, y+row, shade)
				}
			}
		}
	}
}

var font = map[byte][7]byte{
	' ': {0, 0, 0, 0, 0, 0, 0}, '-': {0, 0, 0, 31, 0, 0, 0}, '.': {0, 0, 0, 0, 0, 0, 16}, '+': {0, 4, 4, 31, 4, 4, 0},
	'0': {14, 17, 19, 21, 25, 17, 14}, '1': {4, 12, 4, 4, 4, 4, 14}, '2': {14, 17, 1, 2, 4, 8, 31}, '3': {30, 1, 1, 14, 1, 1, 30}, '4': {2, 6, 10, 18, 31, 2, 2}, '5': {31, 16, 16, 30, 1, 1, 30}, '6': {14, 16, 16, 30, 17, 17, 14}, '7': {31, 1, 2, 4, 8, 8, 8}, '8': {14, 17, 17, 14, 17, 17, 14}, '9': {14, 17, 17, 15, 1, 1, 14},
	'A': {14, 17, 17, 31, 17, 17, 17}, 'B': {30, 17, 17, 30, 17, 17, 30}, 'C': {14, 17, 16, 16, 16, 17, 14}, 'D': {30, 17, 17, 17, 17, 17, 30}, 'E': {31, 16, 16, 30, 16, 16, 31}, 'F': {31, 16, 16, 30, 16, 16, 16}, 'G': {14, 17, 16, 23, 17, 17, 15}, 'H': {17, 17, 17, 31, 17, 17, 17}, 'I': {14, 4, 4, 4, 4, 4, 14}, 'J': {7, 2, 2, 2, 2, 18, 12}, 'K': {17, 18, 20, 24, 20, 18, 17}, 'L': {16, 16, 16, 16, 16, 16, 31}, 'M': {17, 27, 21, 21, 17, 17, 17}, 'N': {17, 25, 21, 19, 17, 17, 17}, 'O': {14, 17, 17, 17, 17, 17, 14}, 'P': {30, 17, 17, 30, 16, 16, 16}, 'Q': {14, 17, 17, 17, 21, 18, 13}, 'R': {30, 17, 17, 30, 20, 18, 17}, 'S': {15, 16, 16, 14, 1, 1, 30}, 'T': {31, 4, 4, 4, 4, 4, 4}, 'U': {17, 17, 17, 17, 17, 17, 14}, 'V': {17, 17, 17, 17, 17, 10, 4}, 'W': {17, 17, 17, 21, 21, 27, 17}, 'X': {17, 17, 10, 4, 10, 17, 17}, 'Y': {17, 17, 10, 4, 4, 4, 4}, 'Z': {31, 1, 2, 4, 8, 16, 31},
}
