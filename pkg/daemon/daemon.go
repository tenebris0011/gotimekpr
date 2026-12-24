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

// enforce warns the user when the limit is near and logs them out once it is reached.
func (d *Daemon) enforce(usg quota.Usage) {
	if usg.Limit < 0 {
		return
	}

	if !usg.Exceeded {
		d.nextLogout = time.Time{}
		if usg.Remaining < d.conf.NotifyBefore {
			slog.Info("limit approaching, sending notification", "remaining", usg.Remaining)
			if err := d.de.SendNotification("Screentime Alert", fmt.Sprintf("%s remaining - you're close to your screen time limit for today.", usg.Remaining)); err != nil {
				slog.Error("failed to send notification", "error", err)
			}
		}
		return
	}

	now := d.now()
	if now.Before(d.nextLogout) {
		return
	}
	d.nextLogout = now.Add(logoutRetry)

	if err := d.de.SendNotification("Logout", "You've exceeded your screen time limit for today!"); err != nil {
		slog.Error("failed to send notification", "error", err)
	}
	if d.conf.NoLogout {
		slog.Info("no-logout flag is set, not logging out user")
		return
	}
	slog.Info("logging out user")
	if err := d.de.Logout(); err != nil {
		slog.Error("failed to logout, locking the screen instead", "error", err)
		if err := d.de.LockScreen(); err != nil {
			slog.Error("failed to lock the screen", "error", err)
		}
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

			usg, err := d.qm.GetUsage(d.ctx)
			if err != nil {
				slog.Error("error checking limit", "error", err)
				continue
			}
			slog.Debug("current usage", "used", usg.Used, "remaining", usg.Remaining, "limit", usg.Limit)
			d.enforce(usg)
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
