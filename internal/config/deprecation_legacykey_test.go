// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package config

import (
	"encoding/base64"
	"os"
	"runtime"
	"testing"

	"gopkg.in/yaml.v3"
)

func legacySealed(plain string) string {
	gcm := legacyMachineKey()
	nonce := randomBytes(gcm.NonceSize())
	return secretPrefix + base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil))
}

func TestLoadReencryptsLegacyKeyPassword(t *testing.T) {
	p := writeCfg(t, depProfile+"email:\n  smtp:\n    password: "+legacySealed("hunter2")+"\n")
	var cfg *Config
	out := stderrOf(t, func() {
		var err error
		if cfg, err = Load(p); err != nil {
			t.Fatal(err)
		}
	})
	if cfg.Email.SMTP.Password != "hunter2" {
		t.Fatalf("password = %q", cfg.Email.SMTP.Password)
	}
	if out != "" {
		t.Errorf("nothing to warn about:\n%s", out)
	}
	saved, _ := os.ReadFile(p)
	var stored struct {
		Email struct{ SMTP struct{ Password string } }
	}
	_ = yaml.Unmarshal(saved, &stored)
	if _, legacy, err := decryptSecretFlag(stored.Email.SMTP.Password); err != nil || legacy {
		t.Errorf("saved value should open with the current key (legacy=%v err=%v)", legacy, err)
	}
	if _, err := os.Stat(p + ".1x.bak"); err == nil {
		t.Error("a key re-seal is not a 1.x migration; no backup expected")
	}
	// next load: nothing legacy left
	if out := stderrOf(t, func() { _, _ = Load(p) }); out != "" {
		t.Errorf("second load printed:\n%s", out)
	}
}

func TestLegacyKeyPasswordWorksInAReadOnlyConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes")
	}
	p := writeCfg(t, depProfile+"email:\n  smtp:\n    password: "+legacySealed("hunter2")+"\n")
	before, _ := os.ReadFile(p)
	if err := os.Chmod(p, 0o400); err != nil {
		t.Fatal(err)
	}
	var cfg *Config
	out := stderrOf(t, func() { cfg, _ = Load(p) })
	if cfg == nil || cfg.Email.SMTP.Password != "hunter2" {
		t.Fatal("password must still decrypt")
	}
	if out != "" {
		t.Errorf("the password still works, so nothing to warn about:\n%s", out)
	}
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Error("read-only config must be untouched")
	}
}

// A password sealed before the program was renamed to Outis must open for good:
// this value was made with the key name that version used.
func TestPasswordsFromBeforeTheRenameStillOpen(t *testing.T) {
	gcm := machineKeyFor("delistd/config-secret/v1")
	nonce := randomBytes(gcm.NonceSize())
	stored := secretPrefix + base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte("hunter2"), nil))
	if got, err := decryptSecret(stored); err != nil || got != "hunter2" {
		t.Errorf("decryptSecret = %q, %v", got, err)
	}
}

func TestLoadCurrentKeyPasswordDoesNotWarn(t *testing.T) {
	p := writeCfg(t, depProfile+"email:\n  smtp:\n    password: "+encryptSecret("hunter2")+"\n")
	if out := stderrOf(t, func() { _, _ = Load(p) }); out != "" {
		t.Errorf("current setup must be silent:\n%s", out)
	}
}
