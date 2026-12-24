package desktopenv

import (
	"errors"
	"fmt"

	"github.com/godbus/dbus/v5"
)

type kdeDesktopEnv struct {
	conn               *dbus.Conn
	lastNotificationID uint32
}

// Logout asks Plasma to log out, falling back to ending the session through logind.
func (d *kdeDesktopEnv) Logout() error {
	errs := []error{}

	// Plasma 6: served by plasma-shutdown under its own bus name.
	err := call(d.conn, "org.kde.Shutdown", "/Shutdown", "org.kde.Shutdown.logout")
	if err == nil {
		return nil
	}
	errs = append(errs, fmt.Errorf("Plasma 6 logout: %w", err))

	// Plasma 5: logout(confirmMode, shutdownType, shutdownMode)
	// confirmMode: 0 = prompt, 1 = no confirm, 2 = force
	// shutdownType: 0 = logout, 1 = shutdown, 2 = reboot
	// shutdownMode: 0 = wait, 1 = try now, 2 = force now
	err = call(d.conn, "org.kde.ksmserver", "/KSMServer", "org.kde.KSMServerInterface.logout", int32(2), int32(0), int32(0))
	if err == nil {
		return nil
	}
	errs = append(errs, fmt.Errorf("Plasma 5 logout: %w", err))

	if err := terminateGraphicalSession(); err != nil {
		return errors.Join(append(errs, fmt.Errorf("logind: %w", err))...)
	}
	return nil
}

func (d *kdeDesktopEnv) LockScreen() error {
	return lockScreen(d.conn,
		[2]string{"org.freedesktop.ScreenSaver", "/ScreenSaver"},
		[2]string{"org.freedesktop.ScreenSaver", "/org/freedesktop/ScreenSaver"},
	)
}

func (d *kdeDesktopEnv) SendNotification(title, message string) error {
	nid, err := sendNotification(d.conn, title, message, d.lastNotificationID)
	if err != nil {
		return err
	}
	d.lastNotificationID = nid
	return nil
}

func (d *kdeDesktopEnv) IsScreenLocked() bool {
	//  KDE-specific interface
	if locked, ok := checkScreenSaver(d.conn, "org.kde.screensaver", "/ScreenSaver"); ok {
		return locked
	}

	// Freedesktop interface
	if locked, ok := checkScreenSaver(d.conn, "org.freedesktop.ScreenSaver", "/org/freedesktop/ScreenSaver"); ok {
		return locked
	}

	return false
}
