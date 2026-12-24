package main

import (
	"context"
	"fmt"
	"time"

	"github.com/floj/gotimekpr/pkg/quota"
	"github.com/urfave/cli/v3"
)

func printWeekdayHours(ctx context.Context, qm *quota.QuotaManager) error {
	hours, err := qm.GetWeekdayHours(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("Allowed hours\n")
	fmt.Printf("----------------------\n")
	for _, wd := range []int64{1, 2, 3, 4, 5, 6, 0} {
		fmt.Printf("%-10s | %s\n", quota.WeekdayToString(wd), hours[wd])
	}
	return nil
}

func cmdHours() *cli.Command {
	return &cli.Command{
		Name:  "hours",
		Usage: "show and manage the hours of the day when screen time is allowed",
		Action: withQuotaManager(func(ctx context.Context, c *cli.Command, qm *quota.QuotaManager) error {
			return printWeekdayHours(ctx, qm)
		}),
		Commands: []*cli.Command{
			{
				Name:      "set",
				Usage:     "Set the allowed hours of one or more weekdays, in 24-hour time",
				ArgsUsage: "<HH:MM-HH:MM|'any'> <mon|tue|...|all|weekend|workdays> [<mon,tue>, ...]",
				Arguments: []cli.Argument{
					&cli.StringArg{
						Name:   "hours",
						Config: cli.StringConfig{TrimSpace: true},
					},
				},
				Before: func(ctx context.Context, c *cli.Command) (context.Context, error) {
					if c.Args().Len() < 2 {
						return ctx, fmt.Errorf("hours and at least one weekday must be provided")
					}
					return ctx, nil
				},
				Action: withQuotaManager(func(ctx context.Context, c *cli.Command, qm *quota.QuotaManager) error {
					h, err := quota.ParseHours(c.StringArg("hours"))
					if err != nil {
						return err
					}
					weekdays, err := quota.WeekdaysFromStrings(c.Args().Slice())
					if err != nil {
						return err
					}
					if err := qm.SetWeekdayHours(ctx, h, weekdays...); err != nil {
						return err
					}
					return printWeekdayHours(ctx, qm)
				}),
			},
		},
	}
}

func hoursToday(ctx context.Context, qm *quota.QuotaManager) (quota.Hours, error) {
	return qm.HoursAt(ctx, time.Now())
}
