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

func TestNoAlertBeforeTrackingStarts(t *testing.T) {
	d, de, _ := newTestDaemon(t)
	if _, err := d.qm.SetDateLimitToday(t.Context(), 6*time.Hour); err != nil {
		t.Fatal(err)
	}
	d.enforce(d.usage(t))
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
		d.enforce(d.usage(t))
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
	d.enforce(d.usage(t))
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
	d.enforce(d.usage(t))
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
