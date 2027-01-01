// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

// Package release finds out whether a newer Outis was published. It only looks:
// nothing is downloaded or installed.
package release

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/justinjdev/outis/internal/fsutil"
)

const (
	// LatestURL answers with the newest published release, never a draft.
	LatestURL = "https://api.github.com/repos/justinjdev/outis/releases/latest"
	// ProxmoxLine installs Outis on Proxmox, and later updates it.
	ProxmoxLine = `bash -c "$(curl -fsSL https://github.com/justinjdev/outis/releases/latest/download/proxmox.sh)"`
	// Interval is how often to ask, whatever came of the last time.
	Interval = 24 * time.Hour

	tagPrefix = "outis-v"
	stateFile = "release-check.json"
)

var number = regexp.MustCompile(`^(\d{1,6})\.(\d{1,6})\.(\d{1,6})$`)

// IsRelease reports whether version is a published one, not a development build.
func IsRelease(version string) bool { return number.MatchString(version) }

// Newer reports whether version a comes after b. Anything but two releases is no.
func Newer(a, b string) bool {
	x, y := number.FindStringSubmatch(a), number.FindStringSubmatch(b)
	if x == nil || y == nil {
		return false
	}
	for i := 1; i < len(x); i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	return false
}

// Page is where a release says what changed.
func Page(version string) string {
	return "https://github.com/justinjdev/outis/releases/tag/" + tagPrefix + version
}

// State is what the last check found.
type State struct {
	Version   string    `json:"version,omitempty"` // the newest release; empty when no check worked yet
	CheckedAt time.Time `json:"checked_at"`
}

// Load reads the last check in dataDir. A missing or damaged file is no check.
func Load(dataDir string) State {
	var st State
	data, err := os.ReadFile(filepath.Join(dataDir, stateFile))
	if err != nil || json.Unmarshal(data, &st) != nil || st.Version != "" && !IsRelease(st.Version) {
		return State{}
	}
	return st
}

// Waiting is the release newer than current that the last check found, or "".
func Waiting(dataDir, current string) string {
	if v := Load(dataDir).Version; Newer(v, current) {
		return v
	}
	return ""
}

// Due reports whether it is time to ask again. A time in the future is a clock
// that was wrong then.
func (s State) Due(now time.Time) bool {
	return now.Sub(s.CheckedAt) >= Interval || s.CheckedAt.After(now)
}

// Check asks url and keeps the answer in dataDir. A check that fails counts for
// the day too, and keeps what the last one found.
func Check(ctx context.Context, url, dataDir string, now time.Time) error {
	st := Load(dataDir)
	version, err := latest(ctx, url)
	if err == nil {
		st.Version = version
	}
	st.CheckedAt = now
	data, _ := json.Marshal(st) // two plain fields
	if saveErr := fsutil.WriteFileAtomic(filepath.Join(dataDir, stateFile), data, 0o600); saveErr != nil && err == nil {
		err = saveErr
	}
	return err
}

// latest is the version number at url. Nothing else of the answer is used. The
// request says neither which version asks nor anything about the person.
func latest(ctx context.Context, from string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return "", fmt.Errorf("bad URL: %w", err)
	}
	if err := secure(req.URL); err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "outis-release-check") // GitHub refuses requests without one
	req.Header.Set("Accept", "application/vnd.github+json")
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		return secure(next.URL)
	}}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected response: %s", resp.Status)
	}
	var answer struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&answer); err != nil {
		return "", fmt.Errorf("could not read the answer: %w", err)
	}
	version, ok := strings.CutPrefix(answer.Tag, tagPrefix)
	if !ok || !IsRelease(version) {
		return "", fmt.Errorf("unexpected release name %q", answer.Tag)
	}
	return version, nil
}

// secure allows plain HTTP only to this computer, for tests.
func secure(u *url.URL) error {
	if ip := net.ParseIP(u.Hostname()); u.Scheme == "https" || u.Scheme == "http" && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("must use https: %s", u.Redacted())
}
