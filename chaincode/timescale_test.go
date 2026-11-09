//go:build !demotime && !showcasetime

package main

import "testing"

func TestProductionBuildStartsWithoutDemoFlag(t *testing.T) {
	if err := checkBuild(func(string) string { return "" }); err != nil {
		t.Fatal(err)
	}
}

func TestProductionDayIs86400(t *testing.T) {
	if SecondsPerDay != 86400 {
		t.Fatalf("SecondsPerDay = %d", SecondsPerDay)
	}
	if MinTenderPeriod["OTM"] != 28*86400 {
		t.Fatal("OTM period changed")
	}
}
