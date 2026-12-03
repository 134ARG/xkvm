package vumeter

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDJDuties(t *testing.T) {
	for _, tt := range []struct {
		elapsed time.Duration
		want    [2]float64
	}{
		{0, [2]float64{46, 46}},
		{500 * time.Millisecond, [2]float64{84, 8}},
		{time.Second, [2]float64{46, 46}},
		{1500 * time.Millisecond, [2]float64{8, 84}},
		{2 * time.Second, [2]float64{46, 46}},
		{24*time.Hour + 500*time.Millisecond, [2]float64{84, 8}},
	} {
		got := DJDuties(tt.elapsed)
		for i := range got {
			if math.Abs(got[i]-tt.want[i]) > 0.001 {
				t.Errorf("DJDuties(%s)[%d] = %v, want %v", tt.elapsed, i, got[i], tt.want[i])
			}
		}
	}
	for elapsed := time.Duration(0); elapsed < 2*time.Second; elapsed += time.Millisecond {
		pair := DJDuties(elapsed)
		opposite := DJDuties(elapsed + time.Second)
		for i, duty := range pair {
			if duty < 8 || duty > 84 || math.IsNaN(duty) {
				t.Fatalf("DJ duty outside calibrated travel at %s: %v", elapsed, pair)
			}
			if math.Abs(duty-opposite[1-i]) > 0.001 {
				t.Fatalf("DJ needles lost half-cycle phase offset at %s", elapsed)
			}
		}
	}
}

func TestDutyCalibration(t *testing.T) {
	for _, tt := range []struct {
		mode string
		util float64
		want float64
	}{
		{Scale100, 0, 0}, {Scale100, 10, 5}, {Scale100, 20, 8},
		{Scale100, 30, 11}, {Scale100, 40, 14}, {Scale100, 50, 18},
		{Scale100, 60, 23}, {Scale100, 70, 28}, {Scale100, 80, 33},
		{Scale100, 90, 38}, {Scale100, 100, 43},
		{FullRange, 0, 0}, {FullRange, 50.1187, 43},
		{FullRange, 56.2341, 49}, {FullRange, 63.0957, 55},
		{FullRange, 70.7946, 63}, {FullRange, 79.4328, 73},
		{FullRange, 89.1251, 84}, {FullRange, 100, 97},
		{Scale100, -1, 0}, {Scale100, 150, 43},
		{FullRange, 150, 97}, {FullRange, math.NaN(), 0},
	} {
		if got := Duty(tt.util, tt.mode); math.Abs(got-tt.want) > 0.001 {
			t.Errorf("Duty(%v, %s) = %v, want %v", tt.util, tt.mode, got, tt.want)
		}
	}
	for _, mode := range []string{Scale100, FullRange} {
		previous := 0.0
		for i := 0; i <= 1000; i++ {
			got := Duty(float64(i)/10, mode)
			if got < previous || got > 97 {
				t.Fatalf("%s: non-monotone or out-of-range duty at %v: %v", mode, float64(i)/10, got)
			}
			previous = got
		}
	}
}

func fakeChip(t *testing.T, period int) string {
	t.Helper()
	chip := t.TempDir()
	path := filepath.Join(chip, "pwm0")
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"npwm": "1", "pwm0/period": strconv.Itoa(period),
		"pwm0/duty_cycle": strconv.Itoa(period), "pwm0/enable": "1",
		"pwm0/polarity": "inversed",
	}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(chip, name), []byte(value), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return chip
}

func readSetting(t *testing.T, chip, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(chip, "pwm0", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func TestOutputLifecycle(t *testing.T) {
	for _, initialPeriod := range []int{0, 2_000_000} {
		t.Run(strconv.Itoa(initialPeriod), func(t *testing.T) {
			chip := fakeChip(t, initialPeriod)
			output, err := Open(chip, 0)
			if err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]string{
				"period": "1000000", "duty_cycle": "0", "enable": "1", "polarity": "normal",
			} {
				if got := readSetting(t, chip, name); got != want {
					t.Errorf("%s = %s, want %s", name, got, want)
				}
			}
			for _, mode := range []string{Scale100, FullRange} {
				if err := output.Set(Duty(100, mode)); err != nil {
					t.Fatal(err)
				}
				want := "430000"
				if mode == FullRange {
					want = "970000"
				}
				if got := readSetting(t, chip, "duty_cycle"); got != want {
					t.Errorf("%s duty_cycle = %s, want %s", mode, got, want)
				}
			}
			if err := output.Set(math.NaN()); err == nil {
				t.Fatal("accepted NaN duty")
			}
			if err := output.Close(); err != nil {
				t.Fatal(err)
			}
			if got := readSetting(t, chip, "duty_cycle"); got != "0" {
				t.Errorf("closed duty_cycle = %s, want 0", got)
			}
			if got := readSetting(t, chip, "enable"); got != "1" {
				t.Errorf("closed enable = %s, want 1", got)
			}
		})
	}
}

func TestRejectInvalidChannel(t *testing.T) {
	chip := fakeChip(t, 1_000_000)
	for _, channel := range []int{-1, 1} {
		if _, err := Open(chip, channel); err == nil {
			t.Errorf("accepted invalid channel %d", channel)
		}
	}
	if got := readSetting(t, chip, "duty_cycle"); got != "1000000" {
		t.Errorf("invalid channel changed duty_cycle: %s", got)
	}
}
