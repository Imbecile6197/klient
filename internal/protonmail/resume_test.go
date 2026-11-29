package protonmail

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/ProtonMail/go-proton-api"
	"github.com/go-resty/resty/v2"
	"github.com/zalando/go-keyring"

	"github.com/Imbecile6197/klient/internal/cache"
	"github.com/Imbecile6197/klient/internal/secrets"
)

// refreshErr is what go-proton-api returns when the refresh request gets an
// HTTP error: the response in a *resty.ResponseError.
func refreshErr(status int) error {
	return &resty.ResponseError{
		Response: &resty.Response{RawResponse: &http.Response{StatusCode: status}},
		Err:      errors.New("refresh failed"),
	}
}

func TestClassifyResume(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want ResumeKind
	}{
		{"no network", &proton.NetError{Cause: errors.New("dial tcp: no route")}, ResumeUnreachable},
		{"timeout", fmt.Errorf("resume: %w", context.DeadlineExceeded), ResumeUnreachable},
		{"cancelled", context.Canceled, ResumeUnreachable},
		// Klient started before the network was up: the refresh at startup
		// returns the transport error itself, not a *proton.NetError.
		{"network unreachable at startup", &url.Error{Op: "Post", URL: "https://mail.proton.me/api/auth/v4/refresh",
			Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: network is unreachable")}}, ResumeUnreachable},
		{"dns failure at startup", &url.Error{Op: "Post", URL: "https://mail.proton.me/api/auth/v4/refresh",
			Err: &net.DNSError{Err: "no such host", Name: "mail.proton.me"}}, ResumeUnreachable},

		// The refresh request, as Manager.authRefresh returns it.
		{"refresh 400", refreshErr(http.StatusBadRequest), ResumeSessionEnded},
		{"refresh 422", refreshErr(http.StatusUnprocessableEntity), ResumeSessionEnded},
		{"refresh 400 wrapped", fmt.Errorf("failed to refresh auth, de-auth: %w", refreshErr(400)), ResumeSessionEnded},
		{"refresh 409", refreshErr(http.StatusConflict), ResumeUnreachable},
		{"refresh 429", refreshErr(http.StatusTooManyRequests), ResumeUnreachable},
		{"refresh 500", refreshErr(http.StatusInternalServerError), ResumeUnreachable},
		{"refresh 502", refreshErr(http.StatusBadGateway), ResumeUnreachable},
		{"refresh 503", refreshErr(http.StatusServiceUnavailable), ResumeUnreachable},
		// Not decided by the client: neither "log in" nor "wait".
		{"refresh 401", refreshErr(http.StatusUnauthorized), ResumeOther},
		{"refresh 403", refreshErr(http.StatusForbidden), ResumeOther},

		// Other requests.
		{"api 429", &proton.APIError{Status: 429}, ResumeUnreachable},
		{"api 503", fmt.Errorf("503 GET /users: %w", &proton.APIError{Status: 503}), ResumeUnreachable},
		{"api 422 is not a dead session", &proton.APIError{Status: 422}, ResumeOther},
		{"api 404", &proton.APIError{Status: 404}, ResumeOther},

		{"keys", fmt.Errorf("resume: %w", &keysError{errors.New("could not unlock the keys")}), ResumeKeysLocked},
		{"unknown", errors.New("something odd"), ResumeOther},
		{"nil response", &resty.ResponseError{Err: errors.New("x")}, ResumeOther},
	}
	for _, tt := range tests {
		if got := ClassifyResume(tt.err); got != tt.want {
			t.Errorf("%s: ClassifyResume = %d, want %d", tt.name, got, tt.want)
		}
	}
}

func TestForgetLocal(t *testing.T) {
	secrets.UseMemory()
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	setup := func() {
		if err := secrets.SaveProtonSession(secrets.ProtonSession{Username: "alice", UserID: "u1", UID: "uid", RefreshToken: "r"}); err != nil {
			t.Fatal(err)
		}
		key, created, err := secrets.NewCacheKey("u1")
		if err != nil || !created {
			t.Fatalf("cache key: created %v, err %v", created, err)
		}
		c, err := cache.OpenOrReset(cachePath("u1"), key, created)
		if err != nil {
			t.Fatal(err)
		}
		c.Set("user", "alice")
		c.Close()
	}

	// With the user ID: the session, the cache and its key go.
	setup()
	if err := ForgetLocal("alice", "u1"); err != nil {
		t.Fatal(err)
	}
	if s, _ := secrets.LoadProtonSession("alice"); s != nil {
		t.Error("the session is still in the keyring")
	}
	if _, err := os.Stat(cachePath("u1")); err == nil {
		t.Error("the cache file is still there")
	}
	if _, created, _ := secrets.NewCacheKey("u1"); !created {
		t.Error("the cache key is still in the keyring")
	}
	secrets.DeleteCacheKey("u1")

	// Without it only the session can be removed; the cache stays (it cannot
	// be found by name).
	setup()
	if err := ForgetLocal("alice", ""); err != nil {
		t.Fatal(err)
	}
	if s, _ := secrets.LoadProtonSession("alice"); s != nil {
		t.Error("the session is still in the keyring")
	}
	if _, err := os.Stat(cachePath("u1")); err != nil {
		t.Error("a cache that was not named was deleted")
	}

	// Nothing left to remove is fine.
	if err := ForgetLocal("nobody", "u9"); err != nil {
		t.Errorf("removing what is not there: %v", err)
	}
}

// A refresh token is used once. If the keyring refuses it, the error must not
// vanish: the account works now but cannot be resumed after a restart.
func TestSessionSaveError(t *testing.T) {
	secrets.UseMemory()
	acc := &Account{username: "alice", userID: "u1", keyPass: []byte("k")}

	acc.persist("uid", "r1")
	if err := acc.SaveError(); err != nil {
		t.Fatalf("saved without error expected: %v", err)
	}
	if s, _ := secrets.LoadProtonSession("alice"); s == nil || s.RefreshToken != "r1" {
		t.Fatalf("session not saved: %+v", s)
	}

	// The keyring is locked while the token rotates.
	keyring.MockInitWithError(errors.New("the keyring is locked"))
	acc.persist("uid", "r2")
	if acc.SaveError() == nil {
		t.Fatal("a failed save was not reported")
	}
	if acc.RefreshToken() != "r2" {
		t.Errorf("the newest token must be kept in memory, have %q", acc.RefreshToken())
	}
	if err := acc.RetrySave(); err == nil {
		t.Error("retrying against a locked keyring succeeded")
	}

	// The user unlocks it: the retry writes the newest token, not the first.
	keyring.MockInit()
	if err := acc.RetrySave(); err != nil {
		t.Fatalf("retry after unlocking: %v", err)
	}
	if acc.SaveError() != nil {
		t.Error("the error is still reported after a successful retry")
	}
	if s, _ := secrets.LoadProtonSession("alice"); s == nil || s.RefreshToken != "r2" || s.UID != "uid" {
		t.Errorf("the retry saved %+v", s)
	}
}

// revokeServer answers the two requests of RevokeSession and records them.
type revokeServer struct {
	refreshStatus int
	deleteStatus  int
	calls         []string
	deleteAuth    string // Authorization header of the DELETE
	deleteUID     string // x-pm-uid header of the DELETE
}

func (f *revokeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/auth/v4/refresh":
		w.WriteHeader(f.refreshStatus)
		if f.refreshStatus == http.StatusOK {
			fmt.Fprint(w, `{"Code":1000,"UID":"uid","AccessToken":"access-2","RefreshToken":"refresh-2"}`)
		} else {
			fmt.Fprint(w, `{"Code":10013,"Error":"Invalid refresh token"}`)
		}
	case r.Method == http.MethodDelete && r.URL.Path == "/auth/v4":
		f.deleteAuth, f.deleteUID = r.Header.Get("Authorization"), r.Header.Get("x-pm-uid")
		w.WriteHeader(f.deleteStatus)
		fmt.Fprint(w, `{"Code":1000}`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestRevokeSession(t *testing.T) {
	session := secrets.ProtonSession{Username: "alice", UID: "uid", RefreshToken: "refresh-1"}
	run := func(f *revokeServer) error {
		srv := httptest.NewServer(f)
		defer srv.Close()
		mgr := proton.New(proton.WithHostURL(srv.URL), proton.WithAppVersion("Other"))
		defer mgr.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return RevokeSession(ctx, mgr, session)
	}

	t.Run("ends the session on the server", func(t *testing.T) {
		f := &revokeServer{refreshStatus: 200, deleteStatus: 200}
		if err := run(f); err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(f.calls); got != "[POST /auth/v4/refresh DELETE /auth/v4]" {
			t.Errorf("requests: %v", f.calls)
		}
		// The DELETE uses the token the refresh returned, for the same session.
		if f.deleteAuth != "Bearer access-2" || f.deleteUID != "uid" {
			t.Errorf("DELETE sent Authorization %q, x-pm-uid %q", f.deleteAuth, f.deleteUID)
		}
	})

	t.Run("a session that already ended is done", func(t *testing.T) {
		f := &revokeServer{refreshStatus: 422}
		if err := run(f); err != nil {
			t.Fatalf("an ended session is not an error: %v", err)
		}
		if len(f.calls) != 1 {
			t.Errorf("nothing to delete, but requests were %v", f.calls)
		}
	})

	t.Run("a server error is reported", func(t *testing.T) {
		f := &revokeServer{refreshStatus: 500}
		err := run(f)
		if err == nil {
			t.Fatal("a failed refresh must be reported so the user is told")
		}
		if ClassifyResume(err) != ResumeUnreachable {
			t.Errorf("a 500 is classified %d", ClassifyResume(err))
		}
	})

	t.Run("the delete failing is reported", func(t *testing.T) {
		f := &revokeServer{refreshStatus: 200, deleteStatus: 500}
		if err := run(f); err == nil {
			t.Error("a failed delete was not reported")
		}
	})
}

// No network and no cache to start from: the session is fine, so the failure
// must read as "unreachable", not as "log in again".
func TestResumeWithoutNetworkIsUnreachable(t *testing.T) {
	secrets.UseMemory()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	mgr := proton.New(proton.WithHostURL("http://127.0.0.1:1"), proton.WithAppVersion("Other"))
	defer mgr.Close()

	for _, userID := range []string{"", "u1"} { // u1: has an ID, but no cache exists
		s := &secrets.ProtonSession{Username: "alice", UserID: userID, UID: "uid", RefreshToken: "r", KeyPass: secrets.EncodeKeyPass([]byte("k"))}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		start := time.Now()
		_, err := Resume(ctx, mgr, s)
		cancel()
		if err == nil {
			t.Fatalf("user ID %q: resumed without a server", userID)
		}
		if got := ClassifyResume(err); got != ResumeUnreachable {
			t.Errorf("user ID %q: classified %d, want unreachable: %v", userID, got, err)
		}
		t.Logf("user ID %q: %v (after %v)", userID, err, time.Since(start).Round(time.Millisecond))
	}
}
