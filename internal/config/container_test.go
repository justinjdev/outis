// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import "testing"

func TestInContainer(t *testing.T) {
	t.Setenv(ContainerEnv, "1")
	if !InContainer() {
		t.Errorf("InContainer() with %s=1 = false", ContainerEnv)
	}
	t.Setenv(ContainerEnv, "")
	t.Setenv("DELISTD_CONTAINER", "")
	if InContainer() {
		t.Errorf("InContainer() with %s unset = true", ContainerEnv)
	}
}

func TestVariablesFromBeforeTheRenameStillCount(t *testing.T) {
	t.Setenv("DELISTD_CONTAINER", "1")
	t.Setenv("DELISTD_CHROME_URL", "http://chrome:9222")
	t.Setenv("DELISTD_ALLOWED_HOSTS", "box.lan")
	if !InContainer() || ChromeURL() != "http://chrome:9222" || AllowedHosts() != "box.lan" {
		t.Errorf("InContainer=%v ChromeURL=%q AllowedHosts=%q", InContainer(), ChromeURL(), AllowedHosts())
	}
}
