package daemon

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/floj/gotimekpr/pkg/config"
	"github.com/floj/gotimekpr/pkg/db"
	"github.com/floj/gotimekpr/pkg/quota"
)

type fakeDesktop struct {
	locked        bool
	logoutErr     error
	logouts       int
	locks         int
	notifications []string
}

func (f *fakeDesktop) Logout() error     { f.logouts++; return f.logoutErr }
func (f *fakeDesktop) LockScreen() error { f.locks++; return nil }
func (f *fakeDesktop) IsScreenLocked() bool {
	return f.locked
}
func (f *fakeDesktop) SendNotification(title, message string) error {
	f.notifications = append(f.notifications, message)
	return nil
}

func newTestDaemon(t *testing.T) (*Daemon, *fakeDesktop, *sql.DB) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	conf, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	dbq, conn, err := db.Open(t.Context(), conf)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	de := &fakeDesktop{}
	return newDaemon(t.Context(), conf, quota.NewQuotaManager(dbq), de), de, conn
}

func (d *Daemon) usage(t *testing.T) quota.Usage {
	t.Helper()
	usg, err := d.qm.GetUsage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return usg
}

func (d *Daemon) check(t *testing.T) {
	t.Helper()
	st, err := d.status()
	if err != nil {
		t.Fatal(err)
	}
	d.enforce(st)
}

func TestNoAlertBeforeTrackingStarts(t *testing.T) {
	d, de, _ := newTestDaemon(t)
	if _, err := d.qm.SetDateLimitToday(t.Context(), 6*time.Hour); err != nil {
		t.Fatal(err)
	}
	d.check(t)
	if len(de.notifications) != 0 || de.logouts != 0 {
		t.Errorf("got notifications %q and %d logouts, want none", de.notifications, de.logouts)
	}
}

func TestLogoutIsNotRepeatedEveryTick(t *testing.T) {
	d, de, _ := newTestDaemon(t)
	if _, err := d.qm.SetDateLimitToday(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for _, step := range []struct {
		after   time.Duration
		logouts int
	}{{0, 1}, {3 * time.Second, 1}, {27 * time.Second, 1}, {31 * time.Second, 2}} {
		d.now = func() time.Time { return start.Add(step.after) }
		d.check(t)
		if de.logouts != step.logouts {
			t.Errorf("after %s: %d logouts, want %d", step.after, de.logouts, step.logouts)
		}
	}
	if de.locks != 0 {
		t.Errorf("locked the screen %d times, want 0", de.locks)
	}
}

func TestLocksScreenWhenLogoutFails(t *testing.T) {
	d, de, _ := newTestDaemon(t)
	de.logoutErr = errors.New("no logout method worked")
	if _, err := d.qm.SetDateLimitToday(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	d.check(t)
	if de.logouts != 1 || de.locks != 1 {
		t.Errorf("got %d logouts and %d locks, want 1 and 1", de.logouts, de.locks)
	}
}

func TestNoLogoutOption(t *testing.T) {
	d, de, _ := newTestDaemon(t)
	d.conf.NoLogout = true
	if _, err := d.qm.SetDateLimitToday(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	d.check(t)
	if de.logouts != 0 || len(de.notifications) != 1 {
		t.Errorf("got %d logouts and notifications %q, want 0 and one", de.logouts, de.notifications)
	}
}

func TestSleepIsNotCounted(t *testing.T) {
	d, _, _ := newTestDaemon(t)
	first, err := d.track(db.Tracking{ID: -1})
	if err != nil {
		t.Fatal(err)
	}
	same, err := d.track(first)
	if err != nil {
		t.Fatal(err)
	}
	if same.ID != first.ID {
		t.Fatalf("a normal tick started record %d, want %d", same.ID, first.ID)
	}

	// Pretend the computer slept for an hour since the last tick.
	d.lastTick = d.lastTick.Add(-time.Hour)
	next, err := d.track(same)
	if err != nil {
		t.Fatal(err)
	}
	if next.ID == first.ID {
		t.Errorf("kept record %d after the computer slept, want a new one", next.ID)
	}
}

func TestNewRecordAfterMidnight(t *testing.T) {
	d, _, conn := newTestDaemon(t)
	if _, err := d.qm.SetDateLimitToday(t.Context(), 6*time.Hour); err != nil {
		t.Fatal(err)
	}
	yesterday, err := d.qm.TrackNew(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(),
		"UPDATE tracking SET created_at = datetime('now', '-1 day') WHERE id = ?", yesterday.ID); err != nil {
		t.Fatal(err)
	}
	yesterday.CreatedAt = yesterday.CreatedAt.AddDate(0, 0, -1)
	d.lastTick = d.now()

	// Before the fix, today had no record, which left "remaining" at -1ns.
	rec, err := d.track(yesterday)
	if err != nil {
		t.Fatal(err)
	}
	if rec.ID == yesterday.ID {
		t.Fatalf("kept yesterday's record %d", rec.ID)
	}
	if usg := d.usage(t); usg.Remaining <= 0 || usg.Used > time.Minute {
		t.Errorf("got %+v, want close to 6h remaining", usg)
	}
}

// at returns a time today at the given clock time.
func at(hour, minute int) time.Time {
	y, m, dd := time.Now().Date()
	return time.Date(y, m, dd, hour, minute, 0, 0, time.Local)
}

func setTodayHours(t *testing.T, d *Daemon, hours string) {
	t.Helper()
	h, err := quota.ParseHours(hours)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.qm.SetWeekdayHours(t.Context(), h, int64(time.Now().Weekday())); err != nil {
		t.Fatal(err)
	}
}

func TestLogoutOutsideAllowedHours(t *testing.T) {
	d, de, _ := newTestDaemon(t)
	setTodayHours(t, d, "17:00-21:00")
	for _, c := range []struct {
		hour    int
		logouts int
		msg     string
	}{{6, 1, "Screen time starts at 5:00 PM today."}, {18, 1, ""}, {21, 2, "Screen time ended at 9:00 PM."}} {
		d.now = func() time.Time { return at(c.hour, 0) }
		d.check(t)
		if de.logouts != c.logouts {
			t.Errorf("at %d:00: %d logouts, want %d", c.hour, de.logouts, c.logouts)
		}
		if c.msg != "" && de.notifications[len(de.notifications)-1] != c.msg {
			t.Errorf("at %d:00: notified %q, want %q", c.hour, de.notifications[len(de.notifications)-1], c.msg)
		}
	}
}

func TestBedtimeWarnings(t *testing.T) {
	d, de, _ := newTestDaemon(t)
	setTodayHours(t, d, "17:00-21:00")
	for _, c := range []struct {
		minute int
		want   int
	}{{30, 0}, {44, 0}, {46, 1}, {50, 1}, {56, 2}, {58, 2}} {
		d.now = func() time.Time { return at(20, c.minute) }
		d.check(t)
		if len(de.notifications) != c.want {
			t.Errorf("at 20:%02d: %d notifications, want %d: %q", c.minute, len(de.notifications), c.want, de.notifications)
		}
	}
	d.now = func() time.Time { return at(20, 59).Add(30 * time.Second) }
	d.check(t)
	if got, want := de.notifications[len(de.notifications)-1], "30 seconds left - screen time ends at 9:00 PM."; got != want {
		t.Errorf("last minute: got %q, want %q", got, want)
	}
	if de.logouts != 0 {
		t.Errorf("logged out %d times before bedtime", de.logouts)
	}
}

func TestEarliestEndWins(t *testing.T) {
	d, de, _ := newTestDaemon(t)
	setTodayHours(t, d, "17:00-21:00")
	if _, err := d.qm.SetDateLimitToday(t.Context(), 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	d.now = func() time.Time { return at(18, 0) }
	d.check(t)
	if want := "10 minutes left - you're close to your screen time limit for today."; len(de.notifications) != 1 || de.notifications[0] != want {
		t.Errorf("got %q, want %q", de.notifications, want)
	}
}
