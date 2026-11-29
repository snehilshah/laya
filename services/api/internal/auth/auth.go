// Package auth wraps go-librespot session creation. The auth flow
// prefers stored credentials and falls back to an interactive OAuth
// browser login. There is no password input — Spotify's username +
// password flow was removed by Spotify in 2024.
package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"

	librespot "github.com/devgianlu/go-librespot"
	devicespb "github.com/devgianlu/go-librespot/proto/spotify/connectstate/devices"
	"github.com/devgianlu/go-librespot/session"

	"github.com/snehilshah/laya/services/api/internal/creds"
)

type Options struct {
	Log          librespot.Logger
	CredsPath    string
	CallbackPort int
}

// Login returns a ready Session. On first call (no stored
// credentials), it opens the browser via OAuth2 + PKCE and waits for
// the redirect. On later calls it reuses the saved credential blob.
func Login(ctx context.Context, opts Options) (*session.Session, error) {
	stored, err := creds.Load(opts.CredsPath)
	if err != nil {
		return nil, err
	}

	deviceID, err := getOrMakeDeviceID(stored)
	if err != nil {
		return nil, err
	}

	sopts := &session.Options{
		Log:        opts.Log,
		DeviceType: devicespb.DeviceType_COMPUTER,
		DeviceId:   deviceID,
		AppState:   &librespot.AppState{DeviceId: deviceID},
	}

	if stored != nil {
		sopts.Credentials = session.StoredCredentials{
			Username: stored.Username,
			Data:     stored.Data,
		}
	} else {
		sopts.Credentials = session.InteractiveCredentials{
			CallbackPort: opts.CallbackPort,
		}
	}

	sess, err := session.NewSessionFromOptions(ctx, sopts)
	if err != nil {
		return nil, fmt.Errorf("session create: %w", err)
	}

	// Persist credentials so the next run is silent.
	updated := &creds.Stored{
		Username: sess.Username(),
		Data:     sess.StoredCredentials(),
		DeviceID: deviceID,
	}
	if err := creds.Save(opts.CredsPath, updated); err != nil {
		opts.Log.Warnf("could not save credentials: %v", err)
	}

	return sess, nil
}

// BlobLogin is a serve-mode entry point: builds a Spotify session
// from an in-memory credentials.json blob (no disk involvement). The
// web app receives the blob from the browser as a per-request header
// and never persists it server-side. deviceID must be the same value
// originally returned with the credentials — Spotify rejects sessions
// whose device_id has rotated.
type BlobLogin struct {
	Log      librespot.Logger
	Username string
	Data     []byte // raw librespot StoredCredentials blob
	DeviceID string // 40-char hex; same value used at OAuth time
}

// LoginFromBlob is the equivalent of Login but for serve mode. Does
// not read or write disk.
func LoginFromBlob(ctx context.Context, b BlobLogin) (*session.Session, error) {
	if b.Username == "" || len(b.Data) == 0 || b.DeviceID == "" {
		return nil, fmt.Errorf("auth: BlobLogin requires Username, Data, and DeviceID")
	}
	sopts := &session.Options{
		Log:        b.Log,
		DeviceType: devicespb.DeviceType_COMPUTER,
		DeviceId:   b.DeviceID,
		AppState:   &librespot.AppState{DeviceId: b.DeviceID},
		Credentials: session.StoredCredentials{
			Username: b.Username,
			Data:     b.Data,
		},
	}
	sess, err := session.NewSessionFromOptions(ctx, sopts)
	if err != nil {
		return nil, fmt.Errorf("session create: %w", err)
	}
	return sess, nil
}

// getOrMakeDeviceID returns the stored device ID or generates a fresh
// 40-char hex string. Spotify rejects sessions if the device ID
// changes between runs without re-auth, so we always persist it.
func getOrMakeDeviceID(stored *creds.Stored) (string, error) {
	if stored != nil && stored.DeviceID != "" {
		return stored.DeviceID, nil
	}
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
