package desktopenv

import (
	"errors"
	"os"
	"testing"

	"github.com/godbus/dbus/v5"
)

// These tests need real D-Bus buses, so they only run where
// GOTIMEKPR_DBUS_TESTS is set, such as in the Linux CI job.
func needBus(t *testing.T) {
	t.Helper()
	if os.Getenv("GOTIMEKPR_DBUS_TESTS") == "" {
		t.Skip("set GOTIMEKPR_DBUS_TESTS=1 to run tests against the D-Bus buses")
	}
}

// fakeService serves one method under a bus name on the session bus and
// counts its calls.
func fakeService(t *testing.T, name, path, iface, method string) *int {
	t.Helper()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	calls := new(int)
	err = conn.ExportMethodTable(map[string]any{
		method: func() *dbus.Error { *calls++; return nil },
	}, dbus.ObjectPath(path), iface)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := conn.RequestName(name, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("could not own %s: %v %v", name, reply, err)
	}
	return calls
}

func sessionConn(t *testing.T) *dbus.Conn {
	t.Helper()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestPlasma6Logout(t *testing.T) {
	needBus(t)
	calls := fakeService(t, "org.kde.Shutdown", "/Shutdown", "org.kde.Shutdown", "logout")
	de := &kdeDesktopEnv{conn: sessionConn(t)}
	if err := de.Logout(); err != nil {
		t.Fatal(err)
	}
	if *calls != 1 {
		t.Errorf("Plasma 6 logout called %d times, want 1", *calls)
	}
}

func TestPlasmaLockScreen(t *testing.T) {
	needBus(t)
	calls := fakeService(t, "org.freedesktop.ScreenSaver", "/ScreenSaver", "org.freedesktop.ScreenSaver", "Lock")
	de := &kdeDesktopEnv{conn: sessionConn(t)}
	if err := de.LockScreen(); err != nil {
		t.Fatal(err)
	}
	if *calls != 1 {
		t.Errorf("Lock called %d times, want 1", *calls)
	}
}

// The CI user has no graphical session, so logind must say so, rather than
// fail to look up the user or end some other session.
func TestGraphicalSessionLookup(t *testing.T) {
	needBus(t)
	sys, err := dbus.ConnectSystemBus()
	if err != nil {
		t.Fatal(err)
	}
	defer sys.Close()
	if _, err := graphicalSession(sys); !errors.Is(err, errNoGraphicalSession) {
		t.Errorf("got %v, want %v", err, errNoGraphicalSession)
	}
}
