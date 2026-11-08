//go:build demotime

package main

// SecondsPerDay for the demo build only: 1 day = 5 s. Never the default; build with -tags demotime.
const SecondsPerDay = int64(5)
