package quota_test

import (
	"testing"
	"time"

	"github.com/floj/gotimekpr/pkg/config"
	"github.com/floj/gotimekpr/pkg/db"
	"github.com/floj/gotimekpr/pkg/quota"
)

func TestUsageWithoutTrackingToday(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	conf, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	dbq, conn, err := db.Open(t.Context(), conf)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	qm := quota.NewQuotaManager(dbq)

	for _, limit := range []time.Duration{6 * time.Hour, 0} {
		if _, err := qm.SetDateLimitToday(t.Context(), limit); err != nil {
			t.Fatal(err)
		}
		usg, err := qm.GetUsage(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := quota.Usage{Limit: limit, Remaining: limit, Exceeded: limit == 0}
		if usg != want {
			t.Errorf("limit %s: got %+v, want %+v", limit, usg, want)
		}
	}
}

// Limits must follow the computer's local date. The test only shows a
// difference while the local and UTC dates differ, so CI runs it in both
// Pacific/Pago_Pago (UTC-11) and Pacific/Kiritimati (UTC+14), which together
// cover every hour of the day.
func TestLimitsFollowLocalDate(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	conf, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	dbq, conn, err := db.Open(t.Context(), conf)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	qm := quota.NewQuotaManager(dbq)

	now := time.Now()
	t.Logf("local time %s, UTC %s", now.Format(time.DateTime), now.UTC().Format(time.DateTime))
	if err := qm.SetWeekdayLimits(t.Context(), 3*time.Hour, int64(now.Weekday())); err != nil {
		t.Fatal(err)
	}
	if got := qm.GetDateLimitToday(t.Context()); got != 3*time.Hour {
		t.Errorf("today's weekday limit: got %s, want 3h", got)
	}

	if _, err := qm.SetDateLimitToday(t.Context(), 90*time.Minute); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := conn.QueryRowContext(t.Context(), "SELECT DATE(limit_date) FROM date_limits").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if want := now.Format(time.DateOnly); stored != want {
		t.Errorf("today's limit was stored for %s, want the local date %s", stored, want)
	}
	if got := qm.GetDateLimitToday(t.Context()); got != 90*time.Minute {
		t.Errorf("today's limit: got %s, want 1h30m", got)
	}
}
