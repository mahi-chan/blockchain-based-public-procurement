package main

// timescale mirrors the chaincode's timescale*.go constants (seconds); change both together.
type timescale struct{ Day, Grace, RevealWindow int64 }

var timescales = map[string]timescale{
	"real":     {86400, 900, 259200},
	"demo":     {5, 2, 180},
	"showcase": {20, 5, 600},
}
