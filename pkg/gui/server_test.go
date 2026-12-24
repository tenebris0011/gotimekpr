package gui

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/floj/gotimekpr/pkg/config"
	"github.com/floj/gotimekpr/pkg/db"
	"github.com/floj/gotimekpr/pkg/quota"
)

// fakeTools puts stand-ins for systemctl and journalctl on the PATH. It returns
// the file that records the systemctl calls.
func fakeTools(t *testing.T, showOutput string) string {
	t.Helper()
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	systemctl := "#!/bin/sh\n[ \"$2\" = show ] && { printf '" + showOutput + "'; exit; }\necho \"$@\" >> '" + calls + "'\n"
	for name, script := range map[string]string{
		"systemctl":  systemctl,
		"journalctl": "#!/bin/sh\necho \"args: $@\"\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	return calls
}

func newTestServer(t *testing.T) (*quota.QuotaManager, *httptest.Server, *http.Client, *Server) {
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

	qm := quota.NewQuotaManager(dbq)
	s := New(qm, Options{Version: "test", Install: func(context.Context) error { return nil }})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	if code, _ := send(t, client, "GET", ts.URL+"/?token="+s.token, ""); code != http.StatusOK {
		t.Fatalf("opening with the token: got %d", code)
	}
	return qm, ts, client, s
}

func send(t *testing.T, c *http.Client, method, url, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(out)
}

func TestRejectsRequestsWithoutToken(t *testing.T) {
	_, ts, client, _ := newTestServer(t)
	for _, path := range []string{"/", "/?token=wrong", "/api/state"} {
		if code, _ := send(t, http.DefaultClient, "GET", ts.URL+path, ""); code != http.StatusForbidden {
			t.Errorf("%s: got %d, want 403", path, code)
		}
	}

	req, _ := http.NewRequest("POST", ts.URL+"/api/today/set", strings.NewReader(`{"minutes":60}`))
	req.Header.Set("Origin", "http://example.com")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin request: got %d, want 403", res.StatusCode)
	}
}

func TestTodayLimit(t *testing.T) {
	qm, ts, client, _ := newTestServer(t)
	steps := []struct {
		path, body string
		code       int
		want       time.Duration
	}{
		{"/api/today/add", `{"minutes":30}`, http.StatusConflict, -1},
		{"/api/today/set", `{"minutes":120}`, http.StatusNoContent, 2 * time.Hour},
		{"/api/today/add", `{"minutes":30}`, http.StatusNoContent, 150 * time.Minute},
		{"/api/today/add", `{"minutes":0}`, http.StatusBadRequest, 150 * time.Minute},
		{"/api/today/set", `{}`, http.StatusBadRequest, 150 * time.Minute},
		{"/api/today/set", `{"minutes":1441}`, http.StatusBadRequest, 150 * time.Minute},
		{"/api/today/set", `{"minutes":-1}`, http.StatusNoContent, -1},
	}
	for _, s := range steps {
		code, out := send(t, client, "POST", ts.URL+s.path, s.body)
		if code != s.code {
			t.Errorf("%s %s: got %d (%s), want %d", s.path, s.body, code, out, s.code)
		}
		if got := qm.GetDateLimitToday(t.Context()); got != s.want {
			t.Errorf("%s %s: limit is %s, want %s", s.path, s.body, got, s.want)
		}
	}
}

func TestWeekLimits(t *testing.T) {
	qm, ts, client, _ := newTestServer(t)
	if code, out := send(t, client, "POST", ts.URL+"/api/week", `{"minutes":90,"weekdays":[0,6]}`); code != http.StatusNoContent {
		t.Fatalf("got %d: %s", code, out)
	}
	for _, body := range []string{`{"minutes":60,"weekdays":[]}`, `{"minutes":60,"weekdays":[7]}`, `{"weekdays":[1]}`} {
		if code, _ := send(t, client, "POST", ts.URL+"/api/week", body); code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400", body, code)
		}
	}
	limits, err := qm.GetWeekdayLimits(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range limits {
		weekend := l.Weekday == 0 || l.Weekday == 6
		if weekend && l.Duration != 90*time.Minute || !weekend && l.Duration >= 0 {
			t.Errorf("%s: got %s", l.WeekdayName(), l.Duration)
		}
	}
}

func TestAllowedHours(t *testing.T) {
	qm, ts, client, _ := newTestServer(t)
	if code, out := send(t, client, "POST", ts.URL+"/api/hours", `{"weekdays":[1,2],"hours":{"start":1020,"end":1260}}`); code != http.StatusNoContent {
		t.Fatalf("got %d: %s", code, out)
	}
	for _, body := range []string{
		`{"weekdays":[1],"hours":{"start":1260,"end":1020}}`,
		`{"weekdays":[1],"hours":{"start":0,"end":1441}}`,
		`{"weekdays":[],"hours":null}`,
		`{"weekdays":[9],"hours":null}`,
	} {
		if code, _ := send(t, client, "POST", ts.URL+"/api/hours", body); code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400", body, code)
		}
	}
	if code, out := send(t, client, "POST", ts.URL+"/api/hours", `{"weekdays":[2],"hours":null}`); code != http.StatusNoContent {
		t.Fatalf("got %d: %s", code, out)
	}
	hours, err := qm.GetWeekdayHours(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if hours[1].String() != "5:00 PM - 9:00 PM" || !hours[2].AnyTime() || !hours[3].AnyTime() {
		t.Errorf("got %v", hours)
	}

	code, out := send(t, client, "GET", ts.URL+"/api/state", "")
	if code != http.StatusOK || !strings.Contains(out, `"name":"Monday","minutes":-1,"hours":{"start":1020,"end":1260}`) {
		t.Errorf("state: got %d %s", code, out)
	}
}

func TestDaemonOptions(t *testing.T) {
	calls := fakeTools(t, "LoadState=loaded\\nActiveState=active\\nEnvironment=\\n")
	_, ts, client, _ := newTestServer(t)
	if code, out := send(t, client, "POST", ts.URL+"/api/daemon/options", `{"debug":true,"noLogout":false}`); code != http.StatusNoContent {
		t.Fatalf("got %d: %s", code, out)
	}

	confDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	conf, err := os.ReadFile(filepath.Join(confDir, "systemd/user/gotimekpr.service.d/gui.conf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Environment=GOTIMEKPR_DEBUG=true\n", "Environment=GOTIMEKPR_NO_LOGOUT=false\n"} {
		if !strings.Contains(string(conf), want) {
			t.Errorf("drop-in lacks %q:\n%s", want, conf)
		}
	}
	got, _ := os.ReadFile(calls)
	if want := "--user daemon-reload\n--user try-restart gotimekpr.service\n"; string(got) != want {
		t.Errorf("systemctl calls:\n%s\nwant:\n%s", got, want)
	}
}

func TestDaemonOptionsNeedService(t *testing.T) {
	fakeTools(t, "LoadState=not-found\\nActiveState=inactive\\n")
	_, ts, client, _ := newTestServer(t)
	code, out := send(t, client, "POST", ts.URL+"/api/daemon/options", `{"debug":true}`)
	if code != http.StatusInternalServerError || !strings.Contains(out, errNotInstalled.Error()) {
		t.Errorf("got %d: %s", code, out)
	}
}

func TestParseServiceStatus(t *testing.T) {
	got := parseServiceStatus("LoadState=loaded\nActiveState=active\nEnvironment=GOTIMEKPR_NO_LOGOUT=true GOTIMEKPR_DEBUG=true GOTIMEKPR_DEBUG=false\n")
	want := ServiceStatus{Installed: true, State: "active", NoLogout: true}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestLogs(t *testing.T) {
	fakeTools(t, "")
	_, ts, client, _ := newTestServer(t)
	code, out := send(t, client, "GET", ts.URL+"/api/logs?lines=20&follow=true", "")
	if want := "args: --user -u gotimekpr.service --no-pager -n 20 -f\n"; code != http.StatusOK || out != want {
		t.Errorf("got %d %q, want %q", code, out, want)
	}
	if code, _ := send(t, client, "GET", ts.URL+"/api/logs?lines=0", ""); code != http.StatusBadRequest {
		t.Errorf("lines=0: got %d, want 400", code)
	}
}
