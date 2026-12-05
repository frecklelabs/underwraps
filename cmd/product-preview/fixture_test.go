package main

import "testing"

func TestPreviewFixtureRequiresStagingMarker(t *testing.T) {
	for _, settings := range []struct{ mode, environment string }{
		{"1", ""}, {"1", "production"}, {"true", "staging"}, {"1", "Staging"},
	} {
		if enabled, err := fixtureMode(settings.mode, settings.environment); err == nil || enabled {
			t.Fatal("fixture backend accepted invalid settings")
		}
	}
	for _, environment := range []string{"", "staging"} {
		if enabled, err := fixtureMode("", environment); err != nil || enabled {
			t.Fatal("fixture mode did not default to disabled")
		}
	}
	if enabled, err := fixtureMode("1", "staging"); err != nil || !enabled {
		t.Fatalf("explicit staging fixture mode failed: %v", err)
	}
}
