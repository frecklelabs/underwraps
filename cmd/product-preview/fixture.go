package main

import "errors"

const previewFixtureEnv = "UW_PREVIEW_FIXTURE_MODE"
const previewEnvironmentEnv = "UW_PREVIEW_ENVIRONMENT"

func fixtureMode(mode, environment string) (bool, error) {
	if mode == "" {
		return false, nil
	}
	if mode != "1" || environment != "staging" {
		return false, errors.New("preview fixture configuration invalid")
	}
	return true, nil
}
