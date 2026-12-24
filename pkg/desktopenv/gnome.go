package desktopenv

import (
	"errors"
	"fmt"

	"github.com/godbus/dbus/v5"
)

type gnomeDesktopEnv struct {
	conn               *dbus.Conn
	lastNotificationID uint32
}

// Logout asks GNOME to log out, falling back to ending the session through logind.
func (d *gnomeDesktopEnv) Logout() error {
	// Logout(mode uint32): 0 = normal, 1 = no confirmation, 2 = force
	err := call(d.conn, "org.gnome.SessionManager", "/org/gnome/SessionManager", "org.gnome.SessionManager.Logout", uint32(2))
	if err == nil {
		return nil
	}
	errs := []error{fmt.Errorf("GNOME logout: %w", err)}

	if err := terminateGraphicalSession(); err != nil {
		return errors.Join(append(errs, fmt.Errorf("logind: %w", err))...)
	}
	return nil
}

func (d *gnomeDesktopEnv) LockScreen() error {
	return lockScreen(d.conn,
		[2]string{"org.gnome.ScreenSaver", "/org/gnome/ScreenSaver"},
		[2]string{"org.freedesktop.ScreenSaver", "/org/freedesktop/ScreenSaver"},
	)
}

func (d *gnomeDesktopEnv) SendNotification(title, message string) error {
	nid, err := sendNotification(d.conn, title, message, d.lastNotificationID)
	if err != nil {
		return err
	}
	d.lastNotificationID = nid
	return nil
}

func (d *gnomeDesktopEnv) IsScreenLocked() bool {
	// GNOME ScreenSaver
	if locked, ok := checkScreenSaver(d.conn, "org.gnome.ScreenSaver", "/org/gnome/ScreenSaver"); ok {
		return locked
	}

	// Freedesktop interface
	if locked, ok := checkScreenSaver(d.conn, "org.freedesktop.ScreenSaver", "/org/freedesktop/ScreenSaver"); ok {
		return locked
	}

	return false
}
