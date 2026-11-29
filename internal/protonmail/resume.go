package protonmail

import (
	"context"
	"errors"
	"net/http"

	"github.com/ProtonMail/go-proton-api"
	"github.com/go-resty/resty/v2"

	"github.com/Imbecile6197/klient/internal/cache"
	"github.com/Imbecile6197/klient/internal/secrets"
)

// ResumeKind says why a saved session could not be resumed.
type ResumeKind int

const (
	// ResumeOther is an error that is not recognised. The caller tries once
	// more and always logs it in full.
	ResumeOther ResumeKind = iota
	// ResumeUnreachable: no network, a timeout, or a server that is busy or
	// failing (409, 429, 5xx). The session itself is probably fine; the caller
	// tries again later and must not call the session expired.
	ResumeUnreachable
	// ResumeSessionEnded: the server rejected the refresh token (400, 422). The
	// session is over, only a new login helps.
	ResumeSessionEnded
	// ResumeKeysLocked: the session works, but the mailbox keys cannot be
	// unlocked with the saved key passphrase.
	ResumeKeysLocked
)

// keysError marks a failure to unlock the mailbox keys.
type keysError struct{ err error }

func (e *keysError) Error() string { return e.err.Error() }
func (e *keysError) Unwrap() error { return e.err }

// ClassifyResume sorts an error of Resume (or of a later refresh) into what
// should happen next. The refresh request fails with a *resty.ResponseError
// (go-proton-api returns it as it is), other requests with a *proton.APIError;
// the client itself takes 400 and 422 of a refresh for a revoked session and
// 409, 429, 500 and 503 for trouble on the server's side.
func ClassifyResume(err error) ResumeKind {
	var ke *keysError
	if errors.As(err, &ke) {
		return ResumeKeysLocked
	}
	if IsOffline(err) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return ResumeUnreachable
	}
	var re *resty.ResponseError
	if errors.As(err, &re) && re.Response != nil {
		switch st := re.Response.StatusCode(); {
		case st == http.StatusBadRequest || st == http.StatusUnprocessableEntity:
			return ResumeSessionEnded
		case serverTrouble(st):
			return ResumeUnreachable
		}
		return ResumeOther
	}
	var ae *proton.APIError
	if errors.As(err, &ae) && serverTrouble(ae.Status) {
		return ResumeUnreachable
	}
	return ResumeOther
}

// serverTrouble: the request may work later without any action of the user.
func serverTrouble(status int) bool {
	return status == http.StatusConflict || status == http.StatusTooManyRequests || status >= 500
}

// ForgetLocal removes what Klient keeps on this computer for a Proton account
// that is not open: the saved session, and, when the user ID is known, the
// offline cache with its key. It does not contact the server (RevokeSession
// does). A missing item is not an error; the result is the error of the keyring.
func ForgetLocal(username, userID string) error {
	err := secrets.DeleteProtonSession(username)
	if userID != "" {
		cache.Remove(cachePath(userID))
		secrets.DeleteCacheKey(userID)
	}
	return err
}

// RevokeSession ends a saved session on the server, for an account that is
// being removed without being opened. It exchanges the refresh token for a
// new one and deletes that session. A session the server has already ended
// counts as done. The caller bounds ctx and treats an error as "could not
// confirm": the local data is removed anyway.
func RevokeSession(ctx context.Context, mgr *proton.Manager, s secrets.ProtonSession) error {
	c, _, err := mgr.NewClientWithRefresh(ctx, s.UID, s.RefreshToken)
	if err != nil {
		if ClassifyResume(err) == ResumeSessionEnded {
			return nil
		}
		return err
	}
	defer c.Close()
	return c.AuthDelete(ctx)
}
