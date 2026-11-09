//go:build showcasetime && !demotime

package main

// SecondsPerDay for the showcase build only: 1 day = 20 s (a whole RFQ tender in about 2.5 minutes). Never the default.
const SecondsPerDay = int64(20)

// Showcase-scale clock skew grace and reveal window (a live walk-through needs minutes between opening and evaluation).
const (
	SkewGrace    = int64(5)
	RevealWindow = int64(600)
)

const demoBuild = false

const showcaseBuild = true
