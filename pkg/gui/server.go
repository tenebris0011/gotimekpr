// Package gui serves the graphical interface on a local address.
package gui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"sync"
	"time"

	"github.com/floj/gotimekpr/pkg/quota"
)

//go:embed static
var staticFiles embed.FS

const (
	maxMinutes  = 24 * 60
	maxLogLines = 10000
)

type Options struct {
	Version   string
	BuildDate string
	// Install installs and starts the systemd user service.
	Install func(ctx context.Context) error
}

type Server struct {
	qm     *quota.QuotaManager
	opts   Options
	token  string
	cookie string
	quit   chan struct{}
	stop   func()
	// limitMu keeps the read and write of "add time" together.
	limitMu sync.Mutex
	// serviceMu prevents overlapping changes to the systemd service.
	serviceMu sync.Mutex
}

func New(qm *quota.QuotaManager, opts Options) *Server {
	quit := make(chan struct{})
	return &Server{
		qm:    qm,
		opts:  opts,
		token: rand.Text(),
		// Cookies are shared between ports, so each instance needs its own name.
		cookie: "gotimekpr_" + rand.Text(),
		quit:   quit,
		stop:   sync.OnceFunc(func() { close(quit) }),
	}
}

// Run serves the interface until ctx is done or the user quits from the page.
// ready is called with the address to open once the server is listening.
func (s *Server) Run(ctx context.Context, port int, ready func(url string)) error {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// ends followed logs on shutdown
		BaseContext: func(net.Listener) context.Context { return ctx },
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	ready(fmt.Sprintf("http://%s/?token=%s", ln.Addr(), s.token))

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	case <-s.quit:
	}

	// Let the reply to "quit" go out before requests are cancelled.
	time.AfterFunc(500*time.Millisecond, cancel)
	shutdownCtx, done := context.WithTimeout(context.Background(), 3*time.Second)
	defer done()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return srv.Close()
	}
	return nil
}

func (s *Server) Handler() http.Handler {
	static, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(err) // the directory is embedded, so this cannot happen
	}

	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(static))
	mux.HandleFunc("GET /api/state", s.handleState)
	mux.HandleFunc("POST /api/today/set", s.handleTodaySet)
	mux.HandleFunc("POST /api/today/add", s.handleTodayAdd)
	mux.HandleFunc("POST /api/week", s.handleWeekSet)
	mux.HandleFunc("POST /api/hours", s.handleHoursSet)
	mux.HandleFunc("POST /api/daemon/options", s.handleDaemonOptions)
	mux.HandleFunc("POST /api/daemon/{action}", s.handleDaemonAction)
	mux.HandleFunc("POST /api/install", s.handleInstall)
	mux.HandleFunc("GET /api/logs", s.handleLogs)
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
		s.stop()
	})

	return http.NewCrossOriginProtection().Handler(s.authenticate(mux))
}

// authenticate only admits the browser that was opened with the secret token,
// so other users and web pages on this machine cannot change the limits.
func (s *Server) authenticate(next http.Handler) http.Handler {
	matches := func(v string) bool {
		return subtle.ConstantTimeCompare([]byte(v), []byte(s.token)) == 1
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")

		if r.Method == http.MethodGet && r.URL.Path == "/" && matches(r.URL.Query().Get("token")) {
			http.SetCookie(w, &http.Cookie{
				Name: s.cookie, Value: s.token, Path: "/",
				HttpOnly: true, SameSite: http.SameSiteStrictMode,
			})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if c, err := r.Cookie(s.cookie); err != nil || !matches(c.Value) {
			http.Error(w, "Open gotimekpr with the address printed by `gotimekpr gui`.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hoursJSON is a range of minutes after midnight. It is null for any time.
type hoursJSON struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

func toHoursJSON(h quota.Hours) *hoursJSON {
	if h.AnyTime() {
		return nil
	}
	return &hoursJSON{Start: int64(h.Start / time.Minute), End: int64(h.End / time.Minute)}
}

type dayLimit struct {
	Weekday int64  `json:"weekday"`
	Name    string `json:"name"`
	// Minutes is -1 if there is no limit.
	Minutes int64      `json:"minutes"`
	Hours   *hoursJSON `json:"hours"`
}

type statusJSON struct {
	Blocked string `json:"blocked"`
	// LeftSeconds is -1 if screen time does not end today.
	LeftSeconds int64  `json:"leftSeconds"`
	Bedtime     bool   `json:"bedtime"`
	EndsAt      string `json:"endsAt"`
}

type state struct {
	Version      string        `json:"version"`
	BuildDate    string        `json:"buildDate"`
	LimitMinutes int64         `json:"limitMinutes"`
	UsedSeconds  int64         `json:"usedSeconds"`
	Exceeded     bool          `json:"exceeded"`
	Week         []dayLimit    `json:"week"`
	Hours        *hoursJSON    `json:"hours"`
	Status       statusJSON    `json:"status"`
	Service      ServiceStatus `json:"service"`
}

func toMinutes(d time.Duration) int64 {
	if d < 0 {
		return -1
	}
	return int64(d / time.Minute)
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	usg, err := s.qm.GetUsage(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	limits, err := s.qm.GetWeekdayLimits(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	hours, err := s.qm.GetWeekdayHours(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	now := time.Now()
	today := hours[now.Weekday()]
	status := quota.CurrentStatus(usg, today, now)
	left := int64(-1)
	if status.Left >= 0 {
		left = int64(status.Left / time.Second)
	}

	st := state{
		Version:      s.opts.Version,
		BuildDate:    s.opts.BuildDate,
		LimitMinutes: toMinutes(usg.Limit),
		UsedSeconds:  int64(usg.Used / time.Second),
		Exceeded:     usg.Exceeded,
		Service:      serviceStatus(r.Context()),
		Hours:        toHoursJSON(today),
		Status: statusJSON{
			Blocked:     status.Blocked,
			LeftSeconds: left,
			Bedtime:     status.Bedtime,
			EndsAt:      status.EndsAt,
		},
	}
	for _, wd := range []int{1, 2, 3, 4, 5, 6, 0} {
		l := limits[wd]
		st.Week = append(st.Week, dayLimit{Weekday: l.Weekday, Name: l.WeekdayName(), Minutes: toMinutes(l.Duration), Hours: toHoursJSON(hours[wd])})
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(st); err != nil {
		slog.Debug("failed to write state", "error", err)
	}
}

// parseMinutes converts a limit sent by the page, where -1 means unlimited.
// A missing value is an error, since 0 would block the user right away.
func parseMinutes(m *int64) (time.Duration, error) {
	if m == nil || *m < -1 || *m > maxMinutes {
		return 0, errors.New("the limit must be unlimited or between 0 minutes and 24 hours")
	}
	if *m == -1 {
		return -1, nil
	}
	return time.Duration(*m) * time.Minute, nil
}

func (s *Server) handleTodaySet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Minutes *int64 `json:"minutes"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	d, err := parseMinutes(req.Minutes)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	s.limitMu.Lock()
	defer s.limitMu.Unlock()
	_, err = s.qm.SetDateLimitToday(r.Context(), d)
	finish(w, err)
}

func (s *Server) handleTodayAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Minutes int64 `json:"minutes"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Minutes < 1 || req.Minutes > maxMinutes {
		writeError(w, http.StatusBadRequest, errors.New("the time to add must be between 1 minute and 24 hours"))
		return
	}
	s.limitMu.Lock()
	defer s.limitMu.Unlock()
	// Adding to "unlimited" would turn it into a short limit.
	if s.qm.GetDateLimitToday(r.Context()) < 0 {
		writeError(w, http.StatusConflict, errors.New("today is already unlimited"))
		return
	}
	_, err := s.qm.AddToDateLimitToday(r.Context(), time.Duration(req.Minutes)*time.Minute)
	finish(w, err)
}

func (s *Server) handleWeekSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Minutes  *int64  `json:"minutes"`
		Weekdays []int64 `json:"weekdays"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	d, err := parseMinutes(req.Minutes)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validWeekdays(req.Weekdays); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	finish(w, s.qm.SetWeekdayLimits(r.Context(), d, req.Weekdays...))
}

func validWeekdays(weekdays []int64) error {
	if len(weekdays) == 0 {
		return errors.New("select at least one day")
	}
	for _, wd := range weekdays {
		if wd < 0 || wd > 6 {
			return fmt.Errorf("invalid weekday: %d", wd)
		}
	}
	return nil
}

func (s *Server) handleHoursSet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Weekdays []int64 `json:"weekdays"`
		// Hours is null for any time.
		Hours *hoursJSON `json:"hours"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := validWeekdays(req.Weekdays); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	h := quota.AnyTime
	if req.Hours != nil {
		var err error
		if h, err = quota.HoursFromMinutes(req.Hours.Start, req.Hours.End); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
	}
	finish(w, s.qm.SetWeekdayHours(r.Context(), h, req.Weekdays...))
}

func (s *Server) handleDaemonOptions(w http.ResponseWriter, r *http.Request) {
	var req daemonOptions
	if !readJSON(w, r, &req) {
		return
	}
	s.serviceMu.Lock()
	defer s.serviceMu.Unlock()
	// A closed tab must not interrupt a change halfway.
	finish(w, saveDaemonOptions(context.WithoutCancel(r.Context()), req))
}

func (s *Server) handleDaemonAction(w http.ResponseWriter, r *http.Request) {
	// A closed tab must not interrupt a change halfway.
	ctx := context.WithoutCancel(r.Context())
	var cmd *exec.Cmd
	switch action := r.PathValue("action"); action {
	case "start":
		cmd = exec.CommandContext(ctx, "systemctl", "--user", "start", "gotimekpr.service")
	case "stop":
		cmd = exec.CommandContext(ctx, "systemctl", "--user", "stop", "gotimekpr.service")
	case "restart":
		cmd = exec.CommandContext(ctx, "systemctl", "--user", "restart", "gotimekpr.service")
	default:
		writeError(w, http.StatusNotFound, fmt.Errorf("unknown action: %s", action))
		return
	}
	s.serviceMu.Lock()
	defer s.serviceMu.Unlock()
	_, err := run(cmd)
	finish(w, err)
}

func (s *Server) handleInstall(w http.ResponseWriter, r *http.Request) {
	s.serviceMu.Lock()
	defer s.serviceMu.Unlock()
	finish(w, s.opts.Install(context.WithoutCancel(r.Context())))
}

type flushWriter struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func (f *flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if err != nil {
		return n, err
	}
	return n, f.rc.Flush()
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	lines, err := strconv.Atoi(r.URL.Query().Get("lines"))
	if err != nil || lines < 1 || lines > maxLogLines {
		writeError(w, http.StatusBadRequest, fmt.Errorf("lines must be between 1 and %d", maxLogLines))
		return
	}
	cmd := exec.CommandContext(r.Context(), "journalctl", "--user", "-u", "gotimekpr.service", "--no-pager", "-n", strconv.Itoa(lines))
	if r.URL.Query().Get("follow") == "true" {
		cmd.Args = append(cmd.Args, "-f")
	}

	out := &flushWriter{w: w, rc: http.NewResponseController(w)}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if err := cmd.Wait(); err != nil && r.Context().Err() == nil {
		fmt.Fprintf(out, "\njournalctl failed: %v\n", err)
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request: %w", err))
		return false
	}
	return true
}

func finish(w http.ResponseWriter, err error) {
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeError(w http.ResponseWriter, status int, err error) {
	if status >= http.StatusInternalServerError {
		slog.Error("request failed", "error", err)
	}
	http.Error(w, err.Error(), status)
}
