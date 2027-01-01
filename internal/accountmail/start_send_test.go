// Copyright the Delistd contributors.
// SPDX-License-Identifier: MIT

package accountmail

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/justinjdev/outis/internal/email"
	"github.com/justinjdev/outis/internal/history"
)

// killedSender delivers, then Outis is gone before the row is stored.
type killedSender struct{}

func (killedSender) Send(context.Context, email.Message) email.Result { panic("killed") }

func openStore(t *testing.T, dir string) *history.Store {
	t.Helper()
	s, err := history.NewStore(filepath.Join(dir, "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	_ = s.SetAccountMark("default", "kick", history.AccountHave)
	return s
}

// Closing Outis between the mail server's yes and the row must not let the
// email go out again.
func TestStoppedBeforeTheRowIsNotSentAgain(t *testing.T) {
	cfg, _, np := setup(t)
	dir := t.TempDir()
	store := openStore(t, dir)
	p, err := Check(cfg, store, np, "kick")
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() { _ = recover() }()
		_, _ = Send(context.Background(), cfg, store, killedSender{}, np, p, "S", "B")
	}()
	_ = store.Close()

	store = openStore(t, dir)
	fs := &fakeSender{}
	if _, err := Send(context.Background(), cfg, store, fs, np, p, "S", "B"); err == nil || len(fs.got) != 0 {
		t.Errorf("sent again after a restart: %v, %d emails", err, len(fs.got))
	}
	if n, _ := store.CountSentSinceProfiles([]string{"default"}, time.Now().Add(-time.Hour)); n != 1 {
		t.Errorf("counted %d toward the daily limit, want 1", n)
	}
}

func TestRefusedEmailCanBeTriedAgain(t *testing.T) {
	cfg, store, np := setup(t)
	_ = store.SetAccountMark(np.ID, "kick", history.AccountHave)
	p, _ := Check(cfg, store, np, "kick")
	fs := &fakeSender{err: errors.New("550 rejected")}
	if _, err := Send(context.Background(), cfg, store, fs, np, p, "S", "B"); err == nil {
		t.Fatal("refusal reported as sent")
	}
	if _, ok := store.UnrecordedSendSince("account", np.ID, "kick"); ok {
		t.Error("a refused email still counts as possibly sent")
	}
	fs.err = nil
	if _, err := Send(context.Background(), cfg, store, fs, np, p, "S", "B"); err != nil || len(fs.got) != 2 {
		t.Errorf("retry: %v, %d attempts", err, len(fs.got))
	}
	if _, ok := store.UnrecordedSendSince("account", np.ID, "kick"); ok {
		t.Error("the stored email did not end its start")
	}
}

func TestYoungStartBlocksARepeat(t *testing.T) {
	cfg, store, np := setup(t)
	_ = store.SetAccountMark(np.ID, "kick", history.AccountHave)
	p, _ := Check(cfg, store, np, "kick")
	if err := store.StartAccountSend(&history.AccountRequest{ProfileID: np.ID, PlatformID: "kick", SentAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	fs := &fakeSender{}
	if _, err := Send(context.Background(), cfg, store, fs, np, p, "S", "B"); err == nil || len(fs.got) != 0 {
		t.Errorf("sent next to a running send: %v, %d emails", err, len(fs.got))
	}
}

func TestNothingIsSentWhenTheStartCannotBeNoted(t *testing.T) {
	cfg, _, np := setup(t)
	dir := t.TempDir()
	store := openStore(t, dir)
	p, _ := Check(cfg, store, np, "kick")
	if err := os.Mkdir(filepath.Join(dir, "unrecorded-sends.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	fs := &fakeSender{}
	_, err := Send(context.Background(), cfg, store, fs, np, p, "S", "B")
	if !errors.Is(err, email.ErrNotStarted) || !strings.Contains(err.Error(), "could not note") || len(fs.got) != 0 {
		t.Errorf("err = %v, %d emails", err, len(fs.got))
	}
}

func TestCheckSaysWhatIsKnownOfTheLastEmail(t *testing.T) {
	for status, want := range map[string]string{"sent": "Kick was emailed on ", "unconfirmed": "Kick may have been emailed on "} {
		cfg, store, np := setup(t)
		_ = store.SetAccountMark(np.ID, "kick", history.AccountHave)
		at := time.Now()
		if err := store.AddAccountRequest(&history.AccountRequest{ProfileID: np.ID, PlatformID: "kick", Method: history.AccountMailSMTP, Status: status, SentAt: at}); err != nil {
			t.Fatal(err)
		}
		if _, err := Check(cfg, store, np, "kick"); err == nil || !strings.Contains(err.Error(), want+at.Local().Format("2006-01-02")) {
			t.Errorf("%s: %v", status, err)
		}
	}
}
