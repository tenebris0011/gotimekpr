package quota

import (
	"testing"
	"time"
)

func TestParseHours(t *testing.T) {
	for in, want := range map[string]string{
		"17:00-21:00": "5:00 PM - 9:00 PM",
		"7:30 - 8:15": "7:30 AM - 8:15 AM",
		"00:00-24:00": "any time",
		"any":         "any time",
		"ANY":         "any time",
		"18:00-24:00": "6:00 PM - 12:00 AM",
	} {
		h, err := ParseHours(in)
		if err != nil || h.String() != want {
			t.Errorf("%q: got %q, %v, want %q", in, h, err, want)
		}
	}
	for _, in := range []string{"", "17:00", "21:00-17:00", "17:00-17:00", "17:00-24:01", "25:00-26:00", "5pm-9pm", "17:0-21:00", "17:60-21:00"} {
		if h, err := ParseHours(in); err == nil {
			t.Errorf("%q: got %q, want an error", in, h)
		}
	}
}

func TestCurrentStatus(t *testing.T) {
	evening := Hours{Start: 17 * time.Hour, End: 21 * time.Hour}
	day := time.Date(2026, 12, 24, 0, 0, 0, 0, time.Local)
	unlimited := Usage{Limit: -1, Remaining: -1}
	twoHours := Usage{Limit: 2 * time.Hour, Remaining: 2 * time.Hour}
	for _, c := range []struct {
		name  string
		usg   Usage
		h     Hours
		clock time.Duration
		want  Status
	}{
		{"no rules", unlimited, AnyTime, 12 * time.Hour, Status{Left: -1}},
		{"limit only", twoHours, AnyTime, 12 * time.Hour, Status{Left: 2 * time.Hour}},
		{"used up", Usage{Limit: time.Hour, Exceeded: true}, evening, 18 * time.Hour, Status{Blocked: "You've used up your screen time for today.", Left: -1}},
		{"too early", unlimited, evening, 6 * time.Hour, Status{Blocked: "Screen time starts at 5:00 PM today.", Left: 0}},
		{"too late", unlimited, evening, 22 * time.Hour, Status{Blocked: "Screen time ended at 9:00 PM.", Left: 0}},
		{"at bedtime", unlimited, evening, 21 * time.Hour, Status{Blocked: "Screen time ended at 9:00 PM.", Left: 0}},
		{"bedtime first", twoHours, evening, 20 * time.Hour, Status{Left: time.Hour, Bedtime: true, EndsAt: "9:00 PM"}},
		{"limit first", twoHours, evening, 17 * time.Hour, Status{Left: 2 * time.Hour}},
	} {
		if got := CurrentStatus(c.usg, c.h, day.Add(c.clock)); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestHumanDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Second:                "30 seconds",
		time.Minute:                     "1 minute",
		14*time.Minute + 57*time.Second: "15 minutes",
		3*time.Hour + 5*time.Minute:     "3 hours 5 minutes",
	} {
		if got := HumanDuration(d); got != want {
			t.Errorf("%s: got %q, want %q", d, got, want)
		}
	}
}
