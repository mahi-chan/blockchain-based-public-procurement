//go:build demotime

package main

import "testing"

func TestDemoDayIs5Seconds(t *testing.T) {
	if SecondsPerDay != 5 {
		t.Fatalf("SecondsPerDay = %d", SecondsPerDay)
	}
	if MinTenderPeriod["OTM"] != 28*5 {
		t.Fatal("OTM period not scaled")
	}
}
