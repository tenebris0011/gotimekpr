package desktopenv

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	notifyDbusInterface = "org.freedesktop.Notifications"
	notifyDbusPath      = "/org/freedesktop/Notifications"

	login1Dest = "org.freedesktop.login1"

	// callTimeout keeps a hanging desktop service from blocking the daemon.
	callTimeout = 10 * time.Second
)

var errNoGraphicalSession = errors.New("no graphical login session found for this user")

func call(conn *dbus.Conn, dest, path, method string, args ...any) error {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return conn.Object(dest, dbus.ObjectPath(path)).CallWithContext(ctx, method, 0, args...).Err
}

func checkScreenSaver(conn *dbus.Conn, dest, path string) (locked bool, ok bool) {
	obj := conn.Object(dest, dbus.ObjectPath(path))
	call := obj.Call(dest+".GetActive", 0)
	if call.Err != nil {
		return false, false
	}

	active := false
	if err := call.Store(&active); err != nil {
		return false, false
	}

	return active, true
}

// lockScreen tries each screen saver until one locks the screen.
func lockScreen(conn *dbus.Conn, savers ...[2]string) error {
	errs := []error{}
	for _, s := range savers {
		dest, path := s[0], s[1]
		err := call(conn, dest, path, dest+".Lock")
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", dest, err))
	}
	return errors.Join(errs...)
}

// graphicalSession finds the user's graphical login session. The daemon runs
// as a systemd user service outside any session, so logind's "self" does not
// work for it.
func graphicalSession(sys *dbus.Conn) (dbus.ObjectPath, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()

	var userPath dbus.ObjectPath
	err := sys.Object(login1Dest, "/org/freedesktop/login1").
		CallWithContext(ctx, login1Dest+".Manager.GetUser", 0, uint32(os.Getuid())).
		Store(&userPath)
	if err != nil {
		return "", fmt.Errorf("looking up the user: %w", err)
	}

	prop, err := sys.Object(login1Dest, userPath).GetProperty(login1Dest + ".User.Display")
	if err != nil {
		return "", fmt.Errorf("looking up the graphical session: %w", err)
	}
	var display struct {
		ID   string
		Path dbus.ObjectPath
	}
	if err := prop.Store(&display); err != nil {
		return "", fmt.Errorf("reading the graphical session: %w", err)
	}
	if display.ID == "" || display.Path == "/" {
		return "", errNoGraphicalSession
	}
	return display.Path, nil
}

// terminateGraphicalSession ends the user's graphical session through logind,
// which lets the owner of a session end it without a password prompt.
func terminateGraphicalSession() error {
	sys, err := dbus.ConnectSystemBus()
	if err != nil {
		return fmt.Errorf("connecting to the system bus: %w", err)
	}
	defer sys.Close()

	path, err := graphicalSession(sys)
	if err != nil {
		return err
	}
	return call(sys, login1Dest, string(path), login1Dest+".Session.Terminate")
}

func sendNotification(conn *dbus.Conn, title, message string, replaceID uint32) (uint32, error) {
	obj := conn.Object(notifyDbusInterface, notifyDbusPath)
	call := obj.Call(
		notifyDbusInterface+".Notify",
		0,
		"Screentime Limit", // app_name
		replaceID,          // replaces_id
		"",                 // app_icon (empty = default)
		title,              // summary
		message,            // body
		[]string{},         // actions
		map[string]dbus.Variant{ // hints
			"urgency":   dbus.MakeVariant(byte(1)), // normal urgency
			"transient": dbus.MakeVariant(true),
		},
		int32(-1), // expire_timeout (-1 = default)
	)
	if call.Err != nil {
		return 0, call.Err
	}

	notificationID := uint32(0)
	if err := call.Store(&notificationID); err != nil {
		return 0, err
	}

	return notificationID, nil
}
