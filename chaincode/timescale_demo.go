//go:build demotime

package main

// SecondsPerDay for the demo build only: 1 day = 5 s. Never the default; build with -tags demotime.
const SecondsPerDay = int64(5)

// Demo-scale clock skew grace and reveal window (a demo run takes minutes between opening and evaluation).
const (
	SkewGrace    = int64(2)
	RevealWindow = int64(180)
)

const demoBuild = true

const showcaseBuild = false
