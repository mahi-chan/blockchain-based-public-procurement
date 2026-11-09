//go:build demotime

package main

import (
	"strings"
	"testing"
)

func TestDemoDayIs5Seconds(t *testing.T) {
	if SecondsPerDay != 5 {
		t.Fatalf("SecondsPerDay = %d", SecondsPerDay)
	}
	if MinTenderPeriod["OTM"] != 28*5 {
		t.Fatal("OTM period not scaled")
	}
}

func TestDemoBuildRefusesToStartWithoutOptIn(t *testing.T) {
	err := checkBuild(func(string) string { return "" })
	if err == nil || !strings.Contains(err.Error(), "PCBD_ALLOW_DEMOTIME=1") {
		t.Fatalf("err = %v", err)
	}
	if err := run(func(string) string { return "" }); err == nil {
		t.Fatal("run must refuse a demotime build without the opt-in")
	}
	if err := checkBuild(func(k string) string {
		if k == "PCBD_ALLOW_DEMOTIME" {
			return "1"
		}
		return ""
	}); err != nil {
		t.Fatal(err)
	}
}
