// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"testing"
	"time"
)

func TestSendAllRateLimited(t *testing.T) {
	s := smokeServer(t)
	s.rateLimiter = NewRateLimiter(0, time.Minute)
	if rec := post(t, s, "/api/send-all", nil); rec.Code != http.StatusTooManyRequests {
		t.Errorf("send-all: %d", rec.Code)
	}
}
