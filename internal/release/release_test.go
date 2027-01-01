// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package release

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2027, time.January, 2, 12, 0, 0, 0, time.UTC)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.4.0", "0.3.0", true}, {"0.10.0", "0.9.9", true}, {"1.0.0", "0.99.99", true}, {"0.3.1", "0.3.0", true},
		{"0.3.0", "0.3.0", false}, {"0.3.0", "0.4.0", false}, {"0.9.9", "0.10.0", false},
		{"0.4.0", "dev", false}, {"", "0.3.0", false}, {"0.4.0-rc1", "0.3.0", false}, {"v0.4.0", "0.3.0", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func serve(t *testing.T, status int, body string) (string, *http.Request) {
	t.Helper()
	var got http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = *r
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &got
}

func TestCheck(t *testing.T) {
	dir := t.TempDir()
	if Waiting(dir, "0.3.0") != "" || !Load(dir).Due(now) {
		t.Error("before any check")
	}
	url, req := serve(t, http.StatusOK, `{"tag_name":"outis-v0.4.0","html_url":"https://evil.example","body":"notes"}`)
	if err := Check(t.Context(), url, dir, now); err != nil {
		t.Fatal(err)
	}
	if Waiting(dir, "0.3.0") != "0.4.0" || Waiting(dir, "0.4.0") != "" || Waiting(dir, "dev") != "" {
		t.Errorf("found %+v", Load(dir))
	}
	if agent := req.Header.Get("User-Agent"); agent != "outis-release-check" || req.URL.RawQuery != "" || req.Header.Get("Cookie") != "" {
		t.Errorf("sent %v %v", req.URL, req.Header)
	}
	st := Load(dir)
	if st.Due(now.Add(Interval-time.Second)) || !st.Due(now.Add(Interval)) || !st.Due(now.Add(-time.Hour)) {
		t.Error("once a day, and again after a wrong clock")
	}
}

// A failed check is not repeated until tomorrow and forgets nothing.
func TestFailedCheckKeepsWhatWasFound(t *testing.T) {
	dir := t.TempDir()
	good, _ := serve(t, http.StatusOK, `{"tag_name":"outis-v0.4.0"}`)
	if err := Check(t.Context(), good, dir, now); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		status int
		body   string
	}{
		"refused": {http.StatusForbidden, "{}"}, "not JSON": {http.StatusOK, "<html>"}, "no tag": {http.StatusOK, "{}"},
		"Delistd's tag": {http.StatusOK, `{"tag_name":"v9.0.0"}`}, "not a number": {http.StatusOK, `{"tag_name":"outis-v0.5.0\"><script>"}`},
	} {
		t.Run(name, func(t *testing.T) {
			url, _ := serve(t, c.status, c.body)
			later := now.Add(Interval)
			if Check(t.Context(), url, dir, later) == nil {
				t.Error("no error")
			}
			if st := Load(dir); st.Version != "0.4.0" || !st.CheckedAt.Equal(later) {
				t.Errorf("%+v", st)
			}
		})
	}
}

func TestOnlyHTTPS(t *testing.T) {
	leads, _ := serve(t, http.StatusOK, "")
	to := httptest.NewServer(http.RedirectHandler("http://example.com/", http.StatusFound))
	t.Cleanup(to.Close)
	for _, url := range []string{"http://example.com/latest", to.URL, "://", leads} {
		if err := Check(t.Context(), url, t.TempDir(), now); err == nil || strings.HasPrefix(url, "http://example") && !strings.Contains(err.Error(), "https") {
			t.Errorf("%s: %v", url, err)
		}
	}
}

func TestLoadIgnoresADamagedFile(t *testing.T) {
	dir := t.TempDir()
	for _, s := range []string{"", "{", `{"version":"<b>9</b>"}`} {
		if err := os.WriteFile(filepath.Join(dir, stateFile), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if st := Load(dir); st != (State{}) {
			t.Errorf("%q: %+v", s, st)
		}
	}
}

func TestCheckSaysWhenItCannotSave(t *testing.T) {
	url, _ := serve(t, http.StatusOK, `{"tag_name":"outis-v0.4.0"}`)
	if Check(t.Context(), url, filepath.Join(t.TempDir(), "gone"), now) == nil {
		t.Error("no error")
	}
}
