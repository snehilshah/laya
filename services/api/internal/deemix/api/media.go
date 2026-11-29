package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	dcrypto "github.com/snehilshah/laya/services/api/internal/deemix/crypto"
)

// MediaService talks to media.deezer.com/v1/get_url, the modern way
// to get a CDN URL from a track_token + license_token. Falls back to
// the legacy crypted-URL formula when this service refuses (older
// accounts or 403 cipher).
type MediaService struct {
	HTTP      *http.Client
	UserAgent string
}

func NewMediaService() *MediaService {
	return &MediaService{
		HTTP:      &http.Client{Timeout: 30 * time.Second},
		UserAgent: defaultUA,
	}
}

const mediaURL = "https://media.deezer.com/v1/get_url"

// ResolveStreamURL returns a CDN URL for the requested (track, format).
// The returned URL points to a BF_CBC_STRIPE-encrypted stream — the
// caller decrypts via the crypto.StreamReader. errFormatUnavailable
// is returned when the user's license doesn't permit that format.
func (m *MediaService) ResolveStreamURL(
	ctx context.Context,
	licenseToken, trackToken string,
	format Format,
) (string, error) {
	body, err := json.Marshal(map[string]any{
		"license_token": licenseToken,
		"media": []map[string]any{
			{
				"type": "FULL",
				"formats": []map[string]string{
					{"cipher": "BF_CBC_STRIPE", "format": string(format)},
				},
			},
		},
		"track_tokens": []string{trackToken},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", mediaURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", m.UserAgent)
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("media: status %d: %s", resp.StatusCode, truncate(string(b), 200))
	}
	var raw struct {
		Data []struct {
			Media []struct {
				Sources []struct {
					URL string `json:"url"`
				} `json:"sources"`
			} `json:"media"`
			Errors []struct {
				Code    json.Number `json:"code"`
				Message string      `json:"message"`
			} `json:"errors"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return "", err
	}
	if len(raw.Data) == 0 {
		return "", ErrFormatUnavailable
	}
	if errs := raw.Data[0].Errors; len(errs) > 0 {
		return "", fmt.Errorf("media: deezer error: %s", errs[0].Message)
	}
	if len(raw.Data[0].Media) == 0 || len(raw.Data[0].Media[0].Sources) == 0 {
		return "", ErrFormatUnavailable
	}
	return raw.Data[0].Media[0].Sources[0].URL, nil
}

// ErrFormatUnavailable means the requested format is not licensed for
// the user (typical for FLAC/MP3_320 on a Free account) or not
// available for the track in this region.
var ErrFormatUnavailable = errors.New("deemix/api: format unavailable for this track/license")

// LegacyCryptedURL builds the old "feeling lucky" URL by encrypting
// the path with AES-128-ECB. Returned URL is BF_CBC_STRIPE-encrypted
// just like the modern media service URL.
func LegacyCryptedURL(track *Track, format Format) (string, error) {
	if track.MD5Origin == "" {
		return "", errors.New("deemix: missing MD5_ORIGIN; legacy URL unavailable")
	}
	encPath, err := dcrypto.EncryptStreamPath(track.ID, track.MD5Origin, track.MediaVersion, string(format))
	if err != nil {
		return "", err
	}
	return "https://e-cdns-proxy-" + string(track.MD5Origin[0]) + ".dzcdn.net/mobile/1/" + encPath, nil
}
