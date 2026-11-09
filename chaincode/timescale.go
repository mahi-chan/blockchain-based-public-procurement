//go:build !demotime && !showcasetime

package main

// SecondsPerDay is the length of one rule "day" in seconds. Production value: a real day.
const SecondsPerDay = int64(86400)

// SkewGrace: state-advancing calls wait this long past a deadline so client clock skew cannot decide the outcome.
const SkewGrace = int64(15 * 60)

// RevealWindow: after OpeningAt, bids may be revealed; afterwards unrevealed bids are invalidated.
const RevealWindow = 3 * SecondsPerDay

// demoBuild is true only in the demotime build, which main refuses to start without PCBD_ALLOW_DEMOTIME=1.
const demoBuild = false

// showcaseBuild is true only in the showcasetime build, which main refuses to start without PCBD_ALLOW_SHOWCASETIME=1.
const showcaseBuild = false
