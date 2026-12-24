<p align="center">
  <img src="logo.png" alt="a gophger tracking screentime with a stopwatch" width="300"/>
</p>

# gotimekpr

A screen time tracking and limiting daemon for Linux desktops, inspired by [timekpr-next](https://mjasnik.gitlab.io/timekpr-next/). Monitors active screen usage and enforces configurable daily time limits per weekday, logging out users when their allowed time is exceeded.

## Motivation

I used [timekpr-next](https://mjasnik.gitlab.io/timekpr-next/) to limit my 13-year-old's screen time. He's really into Minecraft and recently heard that Bazzite Linux is _the_ best distro for gaming. Being the supportive dad I am, I encouraged him to try it out, and we installed it on his PC. Father of the year, right?

Plot twist: Bazzite is based on ostree, and there's no easy way to install timekpr-next. So in a classic case of "I'll just write my own," I spent some hours building a stripped-down version of timekpr-next in Go. It runs entirely out of the user's home directory and keeps all its state there. No root required and works nicely with ostree's read-only root fs. Peak parental engineering.

Now, if he figures out that he can:

- stop the systemd user service himself
- tweak the limits via the CLI or go full hacker mode with `sqlite3`

then honestly, it's fine and I'll be proud how smart he is. But until that day comes, the screen time throne is mine again.

## Features

- Per-weekday screen time limits with per-date overrides
- Allowed hours per weekday, such as 5 PM to 9 PM, with warnings before they end
- Automatic screen lock detection (pauses tracking while locked)
- Desktop notifications when approaching the time limit
- Automatic logout when the limit is exceeded or outside the allowed hours
- Supports GNOME and KDE desktop environments
- Runs as a systemd user service

## Requirements

- Linux with a GNOME or KDE desktop environment
- Go 1.26.12+ (to build from source)
- D-Bus session bus

## Build

```sh
./build.sh
```

Or manually:

```sh
CGO_ENABLED=0 go build -o gotimekpr ./cmd/gotimekpr
```

No CGO required, we use the [modernc.org/sqlite](https://modernc.org/sqlite) driver.

## Install

Use the built-in install command:

```sh
./gotimekpr install
```

This copies the binary to `~/.local/bin/`, installs the systemd user service, and enables it.

## Usage

```sh
# Run the daemon
gotimekpr daemon

# Run without automatic logout (for testing)
gotimekpr daemon --no-logout

# Show today's usage and limit
gotimekpr usage

# Show today's limit
gotimekpr limits today

# Set today's limit to 2 hours
gotimekpr limits today set 2h

# Removes today's limit
gotimekpr limits today set unlimited

# Add 30 minutes on top of today's limit
gotimekpr limits today add 30m

# Show limits for all weekdays
gotimekpr limits week

# Set weekday limits (examples)
gotimekpr limits week set 2h all           # 2 hours for all days
gotimekpr limits week set 3h weekend       # 3 hours on weekends
gotimekpr limits week set 1h workdays      # 1 hour on workdays
gotimekpr limits week set unlimited mon    # unlimited on Monday
gotimekpr limits week set 2h mon tue wed   # 2 hours Mon-Wed

# Open the graphical interface
gotimekpr gui

# Show the hours of the day when screen time is allowed
gotimekpr hours

# Set allowed hours in 24-hour time (examples)
gotimekpr hours set 17:00-21:00 workdays   # 5 PM to 9 PM on workdays
gotimekpr hours set 09:00-21:00 weekend    # 9 AM to 9 PM on weekends
gotimekpr hours set any all                # any time, every day

# Print version info
gotimekpr version

# Enable debug logging
gotimekpr --debug daemon
```

The `--no-logout` flag and `--debug` flag can also be set via the `GOTIMEKPR_NO_LOGOUT` and `GOTIMEKPR_DEBUG` environment variables.

## Graphical interface

`gotimekpr gui` opens the settings in your default browser. The page is part of the binary and needs no extra packages. It covers:

- today's usage and limit, including setting a limit and adding time
- limits per weekday
- allowed hours per weekday
- installing, starting and stopping the daemon
- the `--no-logout` and `--debug` daemon options
- the daemon logs

It only listens on `127.0.0.1` and only accepts the browser opened with the address it prints. Use `--no-open` to print the address without opening a browser, and `--port` to pick a fixed port. Close it with the Quit button or Ctrl+C. The daemon keeps running.

The daemon options are stored in `~/.config/systemd/user/gotimekpr.service.d/gui.conf`.

## Configuration

The database is stored in `~/.local/state/gotimekpr/gotimekpr.db`. The directory is created automatically on first run.

Screen time limits are configured per weekday in the `weekday_limits` table. Set `limit_minutes` to the allowed minutes per day, or `-1` for no limit. All weekdays default to `-1` (unlimited).

Per-date overrides can be set in the `date_limits` table, which take priority over weekday limits. The `limits set` and `limits add` commands operate on today's date limit.

| Weekday  | Value |
| -------- | ----- |
| Sunday   | 0     |
| Monday   | 1     |
| Tuesday  | 2     |
| ...      | ...   |
| Saturday | 6     |

## Development

Install [modd](https://github.com/cortesi/modd) for live-reload during development:

```sh
modd
```

This watches for file changes, regenerates SQL code with [sqlc](https://sqlc.dev), and restarts the daemon with `--no-logout`.

## How It Works

1. The daemon polls every 3 seconds
2. Checks if the screen is locked via D-Bus and skips tracking if locked
3. Records active screen time in a local SQLite database. Time while the computer sleeps is not counted, and a session running past midnight counts toward the new day from midnight on.
4. Compares daily totals against the configured limit for the current weekday (or date override)
5. Warns 15 and 5 minutes before screen time ends, from the daily limit or the allowed hours, and every 3 seconds in the last minute
6. Logs out the user when the limit is exceeded or outside the allowed hours, asking again every 30 seconds if they are still logged in. If the desktop refuses to log out, the screen is locked instead.

## License

[MIT](LICENSE)
