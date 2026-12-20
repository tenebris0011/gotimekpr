package main

import (
	"context"
	"fmt"
	"log/slog"
	"os/exec"
	"runtime"

	"github.com/floj/gotimekpr/pkg/gui"
	"github.com/floj/gotimekpr/pkg/quota"
	"github.com/urfave/cli/v3"
)

func openBrowser(url string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	cmd := exec.Command(opener, url)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			slog.Warn("could not open a browser, open the address manually", "error", err)
		}
	}()
	return nil
}

func cmdGUI() *cli.Command {
	return &cli.Command{
		Name:    "gui",
		Aliases: []string{"g"},
		Usage:   "opens the graphical interface",
		Flags: []cli.Flag{
			&cli.IntFlag{
				Name:  "port",
				Usage: "local port to listen on, 0 picks a free one",
			},
			&cli.BoolFlag{
				Name:  "no-open",
				Usage: "only print the address, do not open a browser",
			},
		},
		Action: withQuotaManager(func(ctx context.Context, c *cli.Command, qm *quota.QuotaManager) error {
			srv := gui.New(qm, gui.Options{
				Version:   version,
				BuildDate: buildDate,
				Install:   install,
			})
			return srv.Run(ctx, c.Int("port"), func(url string) {
				fmt.Printf("gotimekpr is running at %s\nPress Ctrl+C to stop.\n", url)
				if c.Bool("no-open") {
					return
				}
				if err := openBrowser(url); err != nil {
					slog.Warn("could not open a browser, open the address manually", "error", err)
				}
			})
		}),
	}
}
