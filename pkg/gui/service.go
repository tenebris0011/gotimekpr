package gui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	serviceName = "gotimekpr.service"
	envDebug    = "GOTIMEKPR_DEBUG"
	envNoLogout = "GOTIMEKPR_NO_LOGOUT"
)

var errNotInstalled = errors.New("the service is not installed yet")

// ServiceStatus describes the systemd user service that runs the daemon.
type ServiceStatus struct {
	Installed bool   `json:"installed"`
	State     string `json:"state"`
	Debug     bool   `json:"debug"`
	NoLogout  bool   `json:"noLogout"`
	Error     string `json:"error,omitempty"`
}

type daemonOptions struct {
	Debug    bool `json:"debug"`
	NoLogout bool `json:"noLogout"`
}

func systemctl(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return "", fmt.Errorf("systemctl %s: %s", args[0], msg)
		}
		return "", fmt.Errorf("systemctl %s: %w", args[0], err)
	}
	return string(out), nil
}

func serviceStatus(ctx context.Context) ServiceStatus {
	out, err := systemctl(ctx, "show", serviceName, "--property=LoadState,ActiveState,Environment")
	if err != nil {
		return ServiceStatus{State: "unavailable", Error: err.Error()}
	}
	return parseServiceStatus(out)
}

func parseServiceStatus(out string) ServiceStatus {
	st := ServiceStatus{}
	for line := range strings.Lines(out) {
		key, val, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch key {
		case "LoadState":
			st.Installed = val == "loaded"
		case "ActiveState":
			st.State = val
		case "Environment":
			for _, kv := range strings.Fields(val) {
				name, v, _ := strings.Cut(kv, "=")
				enabled, _ := strconv.ParseBool(v)
				switch name {
				case envDebug:
					st.Debug = enabled
				case envNoLogout:
					st.NoLogout = enabled
				}
			}
		}
	}
	return st
}

// saveDaemonOptions stores the options in a systemd drop-in, so they survive
// a reinstall of the unit file, and restarts the daemon if it is running.
func saveDaemonOptions(ctx context.Context, opts daemonOptions) error {
	st := serviceStatus(ctx)
	if st.Error != "" {
		return errors.New(st.Error)
	}
	if !st.Installed {
		return errNotInstalled
	}

	confDir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(confDir, "systemd", "user", serviceName+".d")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	content := fmt.Sprintf("# Written by gotimekpr gui\n[Service]\nEnvironment=%s=%t\nEnvironment=%s=%t\n",
		envDebug, opts.Debug, envNoLogout, opts.NoLogout)
	if err := os.WriteFile(filepath.Join(dir, "gui.conf"), []byte(content), 0644); err != nil {
		return err
	}

	if _, err := systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	_, err = systemctl(ctx, "try-restart", serviceName)
	return err
}
