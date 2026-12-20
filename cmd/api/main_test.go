package main

import "testing"

func TestBanner(t *testing.T) {
	if got := banner(); got == "" {
		t.Fatal("banner must not be empty")
	}
}
