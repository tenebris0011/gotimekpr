package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"

	_ "embed"

	"github.com/urfave/cli/v3"
)

//go:embed gotimekpr.service
var systemdService string

func copyBin() error {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	localBinDir := filepath.Join(homeDir, ".local", "bin")
	if err := os.MkdirAll(localBinDir, 0755); err != nil {
		return err
	}
	executablePath := filepath.Join(localBinDir, "gotimekpr")
	// copy the currently running executable to the local bin directory

	// check if we are running in the same path as the target path, if so, skip copying
	selfPath, err := os.Executable()
	if err != nil {
		return err
	}
	selfPath, err = filepath.EvalSymlinks(selfPath)
	if err != nil {
		return err
	}

	if selfPath == executablePath {
		return nil
	}

	src, err := os.Open(selfPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.Create(executablePath)
	if err != nil {
		return err
	}
	defer dst.Close()

	if _, err := io.Copy(dst, src); err != nil {
		return err
	}

	if err := os.Chmod(executablePath, 0755); err != nil {
		return err
	}
	return nil
}

func copySystemdService() error {
	confDir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	systemdUserDir := filepath.Join(confDir, "systemd", "user")
	if err := os.MkdirAll(systemdUserDir, 0755); err != nil {
		return err
	}
	serviceFile := filepath.Join(systemdUserDir, "gotimekpr.service")
	if err := os.WriteFile(serviceFile, []byte(systemdService), 0644); err != nil {
		return err
	}
	return nil
}

// install copies the binary and the systemd user service into place and starts the service.
func install(ctx context.Context) error {
	// stop the service if it's already running, ignore errors since it might not be installed yet
	slog.Info("stopping gotimekpr.service if it's already running")
	_ = runCmd(exec.CommandContext(ctx, "systemctl", "--user", "stop", "gotimekpr.service"))

	slog.Info("copying executable to local bin directory")
	if err := copyBin(); err != nil {
		return err
	}

	slog.Info("copying systemd service file")
	if err := copySystemdService(); err != nil {
		return err
	}

	slog.Info("reloading systemd user daemon")
	if err := runCmd(exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload")); err != nil {
		return err
	}

	slog.Info("enabling and starting gotimekpr.service")
	if err := runCmd(exec.CommandContext(ctx, "systemctl", "--user", "enable", "--now", "gotimekpr.service")); err != nil {
		return err
	}

	return nil
}

func cmdInstall() *cli.Command {
	return &cli.Command{
		Name:    "install",
		Aliases: []string{"i"},
		Usage:   "installs the gotimekpr systemd user service and starts it",
		Action: func(ctx context.Context, c *cli.Command) error {
			return install(ctx)
		},
	}
}
