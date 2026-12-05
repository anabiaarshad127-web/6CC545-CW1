package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"example.edu/6cc545/cw1/internal/storage"
)

var ErrNotImplemented = errors.New("TODO W10: verified transfer not implemented")

// ErrRejected reports a request refused before any network contact.
var ErrRejected = errors.New("transfer request rejected")

// DefaultTimeout bounds a transfer when the caller's context has a longer
// or no deadline.
const DefaultTimeout = 30 * time.Second

type Request struct {
	URL, AllowedHost, Name string
	Size                   int64
	SHA256                 string
}

// Fetch receives a client whose Transport has verified mTLS configuration.
// AllowedHost is host:port resolved from an authenticated active membership entry.
//
// The destination is checked before any contact: https only, no user
// information or fragment, and the host must equal AllowedHost exactly. The
// client is copied so that its redirect policy can be set without changing a
// shared value; a redirect is never followed. The response must be 200, its
// declared length (if any) must equal the expected size, and the bytes go
// through Store.Put with the trusted size and digest, so a short body, extra
// bytes or a wrong digest leave the previous committed file untouched.
func Fetch(ctx context.Context, client *http.Client, store *storage.Store, r Request) (storage.Metadata, error) {
	if ctx == nil || client == nil || store == nil {
		return storage.Metadata{}, fmt.Errorf("%w: missing context, client or store", ErrRejected)
	}
	if err := storage.ValidateName(r.Name); err != nil {
		return storage.Metadata{}, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	if r.Size < 0 || r.Size > store.MaxBytes() || !storage.ValidSHA256(r.SHA256) {
		return storage.Metadata{}, fmt.Errorf("%w: expected size or digest", ErrRejected)
	}
	u, err := url.Parse(r.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return storage.Metadata{}, fmt.Errorf("%w: only plain https URLs are fetched", ErrRejected)
	}
	if r.AllowedHost == "" || u.Host != r.AllowedHost {
		return storage.Metadata{}, fmt.Errorf("%w: host %q is not the authenticated peer %q", ErrRejected, u.Host, r.AllowedHost)
	}

	ctx, cancel := context.WithTimeout(ctx, DefaultTimeout)
	defer cancel()
	c := *client // never mutate the caller's client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return storage.Metadata{}, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return storage.Metadata{}, fmt.Errorf("transfer %s: %w", r.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return storage.Metadata{}, fmt.Errorf("transfer %s: status %d", r.Name, resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != r.Size {
		return storage.Metadata{}, fmt.Errorf("%w: declared length %d, expected %d", storage.ErrIntegrity, resp.ContentLength, r.Size)
	}
	// Put reads at most Size+1 bytes, so a missing or false Content-Length
	// cannot make it read without bound.
	m, err := store.Put(ctx, r.Name, resp.Body, r.Size, r.SHA256)
	if err != nil {
		return storage.Metadata{}, fmt.Errorf("transfer %s: %w", r.Name, err)
	}
	return m, nil
}
