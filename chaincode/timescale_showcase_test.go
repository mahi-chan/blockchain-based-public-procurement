//go:build showcasetime && !demotime

package main

import (
	"strings"
	"testing"
)

func envOf(k, v string) func(string) string {
	return func(g string) string {
		if g == k {
			return v
		}
		return ""
	}
}

func TestShowcaseDayIs20Seconds(t *testing.T) {
	if SecondsPerDay != 20 || SkewGrace != 5 || RevealWindow != 600 {
		t.Fatal(SecondsPerDay, SkewGrace, RevealWindow)
	}
	if MinTenderPeriod["RFQ"] != 7*20 {
		t.Fatal("RFQ period not scaled")
	}
}

func TestShowcaseBuildRefusesToStartWithoutOptIn(t *testing.T) {
	err := checkBuild(func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "PCBD_ALLOW_SHOWCASETIME=1") {
		t.Fatalf("err = %v", err)
	}
	if checkBuild(envOf("PCBD_ALLOW_DEMOTIME", "1")) == nil {
		t.Fatal("the demotime opt-in must not unlock a showcase build")
	}
	if err := checkBuild(envOf("PCBD_ALLOW_SHOWCASETIME", "1")); err != nil {
		t.Fatal(err)
	}
}
