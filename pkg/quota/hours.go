package quota

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/floj/gotimekpr/pkg/db"
)

const day = 24 * time.Hour

// Hours is the part of a day when screen time is allowed, as offsets from
// local midnight. 0 to 24h means any time.
type Hours struct {
	Start time.Duration
	End   time.Duration
}

var AnyTime = Hours{Start: 0, End: day}

func (h Hours) AnyTime() bool {
	return h == AnyTime
}

func (h Hours) valid() bool {
	return h.Start >= 0 && h.End <= day && h.Start < h.End &&
		h.Start%time.Minute == 0 && h.End%time.Minute == 0
}

// clock formats an offset from midnight as a time of day, such as 5:00 PM.
func clock(d time.Duration) string {
	return time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Add(d).Format("3:04 PM")
}

// String gives the hours as a person reads them, such as "5:00 PM - 9:00 PM".
func (h Hours) String() string {
	if h.AnyTime() {
		return "any time"
	}
	return clock(h.Start) + " - " + clock(h.End)
}

func parseClock(s string) (time.Duration, error) {
	hh, mm, ok := strings.Cut(strings.TrimSpace(s), ":")
	var hours, minutes int
	if _, err := fmt.Sscanf(hh, "%d", &hours); err != nil || !ok {
		return 0, fmt.Errorf("invalid time %q, use HH:MM", s)
	}
	if _, err := fmt.Sscanf(mm, "%d", &minutes); err != nil || len(mm) != 2 || minutes > 59 || hours < 0 {
		return 0, fmt.Errorf("invalid time %q, use HH:MM", s)
	}
	return time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute, nil
}

// ParseHours reads "any" or a range in 24-hour time, such as "17:00-21:00".
func ParseHours(s string) (Hours, error) {
	if strings.EqualFold(strings.TrimSpace(s), "any") {
		return AnyTime, nil
	}
	from, to, ok := strings.Cut(s, "-")
	if !ok {
		return Hours{}, fmt.Errorf("invalid hours %q, use HH:MM-HH:MM or 'any'", s)
	}
	start, err := parseClock(from)
	if err != nil {
		return Hours{}, err
	}
	end, err := parseClock(to)
	if err != nil {
		return Hours{}, err
	}
	h := Hours{Start: start, End: end}
	if !h.valid() {
		return Hours{}, fmt.Errorf("invalid hours %q: the start must come before the end, within one day", s)
	}
	return h, nil
}

// HoursFromMinutes builds hours from minutes after midnight and checks them.
func HoursFromMinutes(start, end int64) (Hours, error) {
	h := Hours{Start: time.Duration(start) * time.Minute, End: time.Duration(end) * time.Minute}
	if !h.valid() {
		return Hours{}, fmt.Errorf("the start must come before the end, within one day")
	}
	return h, nil
}

// At reports whether screen time is allowed at t, and how long until it ends.
func (h Hours) At(t time.Time) (allowed bool, left time.Duration) {
	hh, mm, ss := t.Clock()
	offset := time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute + time.Duration(ss)*time.Second
	return offset >= h.Start && offset < h.End, h.End - offset
}

// GetWeekdayHours returns the allowed hours indexed by weekday, Sunday first.
func (qm *QuotaManager) GetWeekdayHours(ctx context.Context) ([]Hours, error) {
	rows, err := qm.dbq.GetWeekdayHours(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get allowed hours: %w", err)
	}
	hours := []Hours{AnyTime, AnyTime, AnyTime, AnyTime, AnyTime, AnyTime, AnyTime}
	for _, r := range rows {
		if !isValidWeekday(r.Weekday) {
			continue
		}
		h := Hours{Start: time.Duration(r.StartMinute) * time.Minute, End: time.Duration(r.EndMinute) * time.Minute}
		if h.valid() {
			hours[r.Weekday] = h
		}
	}
	return hours, nil
}

// HoursAt returns the allowed hours for the day of t, in local time.
func (qm *QuotaManager) HoursAt(ctx context.Context, t time.Time) (Hours, error) {
	hours, err := qm.GetWeekdayHours(ctx)
	if err != nil {
		return AnyTime, err
	}
	return hours[t.Local().Weekday()], nil
}

func (qm *QuotaManager) SetWeekdayHours(ctx context.Context, h Hours, weekdays ...int64) error {
	for _, wd := range weekdays {
		if !isValidWeekday(wd) {
			return fmt.Errorf("invalid weekday: %d", wd)
		}
	}
	if h.AnyTime() {
		return qm.dbq.ClearWeekdayHours(ctx, weekdays)
	}
	if !h.valid() {
		return fmt.Errorf("invalid hours: %s", h)
	}
	for _, wd := range weekdays {
		err := qm.dbq.SetWeekdayHours(ctx, db.SetWeekdayHoursParams{
			Weekday:     wd,
			StartMinute: int64(h.Start / time.Minute),
			EndMinute:   int64(h.End / time.Minute),
		})
		if err != nil {
			return fmt.Errorf("failed to set allowed hours: %w", err)
		}
	}
	return nil
}

// Status is what the user may do right now, from the daily limit and the
// allowed hours together.
type Status struct {
	// Blocked explains why screen time is over. Empty while it is allowed.
	Blocked string
	// Left is the time until screen time ends, or -1 if it does not end today.
	Left time.Duration
	// Bedtime is set when the allowed hours end before the daily limit runs out.
	Bedtime bool
	EndsAt  string
}

func CurrentStatus(usg Usage, h Hours, now time.Time) Status {
	st := Status{Left: -1}
	if usg.Limit >= 0 {
		if usg.Exceeded {
			st.Blocked = "You've used up your screen time for today."
			return st
		}
		st.Left = usg.Remaining
	}
	if h.AnyTime() {
		return st
	}
	allowed, left := h.At(now)
	if !allowed {
		if left > h.End-h.Start {
			st.Blocked = fmt.Sprintf("Screen time starts at %s today.", clock(h.Start))
		} else {
			st.Blocked = fmt.Sprintf("Screen time ended at %s.", clock(h.End))
		}
		st.Left = 0
		return st
	}
	if st.Left < 0 || left < st.Left {
		st.Left = left
		st.Bedtime = true
		st.EndsAt = clock(h.End)
	}
	return st
}

// HumanDuration rounds a time span for a notification, such as "15 minutes".
func HumanDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d seconds", int(d.Round(time.Second)/time.Second))
	}
	minutes := int((d + time.Minute - 1) / time.Minute)
	if minutes == 1 {
		return "1 minute"
	}
	if minutes < 120 {
		return fmt.Sprintf("%d minutes", minutes)
	}
	return fmt.Sprintf("%d hours %d minutes", minutes/60, minutes%60)
}

// Warning is the notification text for the time left.
func (s Status) Warning() string {
	if s.Bedtime {
		return fmt.Sprintf("%s left - screen time ends at %s.", HumanDuration(s.Left), s.EndsAt)
	}
	return fmt.Sprintf("%s left - you're close to your screen time limit for today.", HumanDuration(s.Left))
}
