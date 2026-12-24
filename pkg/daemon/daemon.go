package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/floj/gotimekpr/pkg/config"
	"github.com/floj/gotimekpr/pkg/db"
	"github.com/floj/gotimekpr/pkg/desktopenv"
	"github.com/floj/gotimekpr/pkg/quota"
	"github.com/godbus/dbus/v5"
)

// logoutRetry is how long to wait before asking for a logout again,
// so the desktop has time to finish one.
const logoutRetry = 30 * time.Second

// warnings are when to warn before screen time ends, besides every tick of
// the last NotifyBefore.
var warnings = []time.Duration{15 * time.Minute, 5 * time.Minute}

type Daemon struct {
	conf config.Config
	ctx  context.Context
	conn *dbus.Conn
	de   desktopenv.DesktopEnv
	qm   *quota.QuotaManager

	// now returns the wall clock time. Unlike the monotonic clock, it keeps
	// running while the computer sleeps.
	now        func() time.Time
	lastTick   time.Time
	nextLogout time.Time
	// warned is the last warning sent, 0 if none since time was added.
	warned time.Duration
}

func NewDaemon(ctx context.Context, conf config.Config, qm *quota.QuotaManager) (*Daemon, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}

	de, err := desktopenv.New(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}

	d := newDaemon(ctx, conf, qm, de)
	d.conn = conn
	return d, nil
}

func newDaemon(ctx context.Context, conf config.Config, qm *quota.QuotaManager, de desktopenv.DesktopEnv) *Daemon {
	return &Daemon{
		conf: conf,
		ctx:  ctx,
		de:   de,
		qm:   qm,
		now:  func() time.Time { return time.Now().Round(0) },
	}
}

func (d *Daemon) Close() error {
	errs := []error{}

	if err := d.conn.Close(); err != nil {
		errs = append(errs, fmt.Errorf("error closing dbus connection: %w", err))
	}

	return errors.Join(errs...)
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Local().Date()
	by, bm, bd := b.Local().Date()
	return ay == by && am == bm && ad == bd
}

func (d *Daemon) track(lastRec db.Tracking) (db.Tracking, error) {
	if d.de.IsScreenLocked() {
		slog.Debug("not tracking this time")
		return db.Tracking{ID: -1}, nil
	}

	now := d.now()
	if lastRec.ID >= 0 {
		switch {
		case now.Sub(d.lastTick) > 3*d.conf.TrackingInterval:
			// The computer slept, so the time since the last tick was not screen time.
			slog.Info("tracking paused, starting a new record", "paused", now.Sub(d.lastTick).Round(time.Second))
			lastRec = db.Tracking{ID: -1}
		case !sameDay(lastRec.CreatedAt, now):
			// Usage counts per day, so a session running past midnight needs a new record.
			if _, err := d.qm.TrackUpdate(d.ctx, lastRec); err != nil {
				slog.Error("failed to update tracking record", "error", err)
			}
			slog.Info("new day, starting a new record")
			lastRec = db.Tracking{ID: -1}
		}
	}
	d.lastTick = now

	if lastRec.ID < 0 {
		rec, err := d.qm.TrackNew(d.ctx)
		if err != nil {
			return lastRec, fmt.Errorf("error adding new tracking record: %w", err)
		}
		slog.Info("started tracking", "id", rec.ID, "created_at", rec.CreatedAt)
		return rec, nil
	}

	rec, err := d.qm.TrackUpdate(d.ctx, lastRec)
	if err != nil {
		return lastRec, fmt.Errorf("error updating tracking record: %w", err)
	}

	return rec, nil
}

// status combines today's usage with the allowed hours.
func (d *Daemon) status() (quota.Status, error) {
	usg, err := d.qm.GetUsage(d.ctx)
	if err != nil {
		return quota.Status{}, err
	}
	now := d.now()
	hours, err := d.qm.HoursAt(d.ctx, now)
	if err != nil {
		return quota.Status{}, err
	}
	slog.Debug("current usage", "used", usg.Used, "remaining", usg.Remaining, "limit", usg.Limit, "hours", hours)
	return quota.CurrentStatus(usg, hours, now), nil
}

// enforce warns the user before screen time ends and logs them out once it has.
func (d *Daemon) enforce(st quota.Status) {
	if st.Blocked == "" {
		d.nextLogout = time.Time{}
		d.warn(st)
		return
	}

	now := d.now()
	if now.Before(d.nextLogout) {
		return
	}
	d.nextLogout = now.Add(logoutRetry)

	if err := d.de.SendNotification("Logout", st.Blocked); err != nil {
		slog.Error("failed to send notification", "error", err)
	}
	if d.conf.NoLogout {
		slog.Info("no-logout flag is set, not logging out user", "reason", st.Blocked)
		return
	}
	slog.Info("logging out user", "reason", st.Blocked)
	if err := d.de.Logout(); err != nil {
		slog.Error("failed to logout, locking the screen instead", "error", err)
		if err := d.de.LockScreen(); err != nil {
			slog.Error("failed to lock the screen", "error", err)
		}
	}
}

func (d *Daemon) warn(st quota.Status) {
	if st.Left < 0 {
		d.warned = 0
		return
	}
	if d.warned != 0 && st.Left >= d.warned {
		d.warned = 0 // time was added
	}
	if st.Left < d.conf.NotifyBefore {
		d.notify(st)
		return
	}
	for _, w := range warnings {
		if st.Left < w && (d.warned == 0 || w < d.warned) {
			d.warned = w
			d.notify(st)
			return
		}
	}
}

func (d *Daemon) notify(st quota.Status) {
	slog.Info("screen time ending soon, sending notification", "left", st.Left)
	if err := d.de.SendNotification("Screentime Alert", st.Warning()); err != nil {
		slog.Error("failed to send notification", "error", err)
	}
}

func (d *Daemon) Run() error {
	ticker := time.NewTicker(d.conf.TrackingInterval)
	defer ticker.Stop()

	lastRec := db.Tracking{ID: -1}
	var err error
	for {
		select {
		case <-ticker.C:
			lastRec, err = d.track(lastRec)
			if err != nil {
				slog.Error("error tracking time", "error", err)
				continue
			}

			st, err := d.status()
			if err != nil {
				slog.Error("error checking limit", "error", err)
				continue
			}
			d.enforce(st)
		case <-d.ctx.Done():
			if lastRec.ID > 0 {
				_, err := d.qm.TrackUpdate(context.Background(), lastRec) // final update
				if err != nil {
					slog.Error("failed to update final tracking record", "error", err)
				}
			}
			slog.Info("shutting down daemon")
			return nil
		}
	}
}
