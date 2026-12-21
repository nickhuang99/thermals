# thermals

A standalone READ-ONLY thermal status tool for a Linux machine: CPU/board
temperatures, GPU temperature (via optional nvidia-smi), thermal-throttle
counters, cpufreq state, powercap limits, cooling devices — and an honest
statement about fan RPM/PWM (it never fabricates a 0 RPM; it says what hwmon
does not expose and why).

Extracted from gopi (the gopi tool thermals verb) into its own small project on
2026-12-21 at the operator's request: gopi should not carry so many independent
tools.

## Build

    go build -o thermals .

Go >= 1.24, zero external dependencies (sysfs + procfs only; nvidia-smi is
optional and reported as absent when missing).

## Use

    ./thermals            # human-readable one-line-per-fact report
    ./thermals --json     # the same report as one JSON document
    ./thermals -h         # the page

## What it does NOT do

- no ec_sys loading, no EC register reads/writes (that needs root);
- no fan control;
- no daemon, no config file, no state.

## Test

    go test ./...

Five tests: fixture-tree reader contract, "no fan exposed" note, coretemp
collapse in the human render, self-contained usage page, and a bad glob pattern
recorded as a note instead of being dropped.
