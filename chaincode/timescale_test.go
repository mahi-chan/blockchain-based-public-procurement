//go:build !demotime

package main

import "testing"

func TestProductionDayIs86400(t *testing.T) {
	if SecondsPerDay != 86400 {
		t.Fatalf("SecondsPerDay = %d", SecondsPerDay)
	}
	if MinTenderPeriod["OTM"] != 28*86400 {
		t.Fatal("OTM period changed")
	}
}
