// Package api wraps the three Deezer endpoints we use:
//
//   - api.deezer.com — public, no-auth read endpoints for search and
//     basic metadata.
//   - www.deezer.com/ajax/gw-light.php — the legacy "gateway" RPC
//     surface. Requires an ARL cookie. Yields the track_token +
//     MD5_ORIGIN + media_version we need to resolve a stream URL.
//   - media.deezer.com/v1/get_url — the modern media service that
//     converts track_token + license_token to a real CDN URL.
//
// Only ARL auth is supported. Email+password → ARL is intentionally
// out of scope (see AGENTS.md).
package api

// Format identifies a Deezer media format. The numeric values match
// gateway response field names ("FILESIZE_<NAME>"). Order = quality:
// FLAC > MP3_320 > MP3_128 > MP3_64.
type Format string

const (
	FormatFLAC    Format = "FLAC"
	FormatMP3_320 Format = "MP3_320"
	FormatMP3_128 Format = "MP3_128"
	FormatMP3_64  Format = "MP3_64"
)

// FallbackOrder is the standard quality-down ladder.
var FallbackOrder = []Format{FormatFLAC, FormatMP3_320, FormatMP3_128, FormatMP3_64}

// Track is the minimal metadata needed to download a track. Populated
// from the gateway song.getListData / song.getData response.
type Track struct {
	ID           string
	Title        string
	Artist       string
	AllArtists   []string
	Album        string
	AlbumArtist  string
	AlbumCoverID string // 1000x1000 art at https://e-cdns-images.dzcdn.net/images/cover/<id>/1000x1000.jpg
	DurationSec  int
	TrackNumber  int
	DiscNumber   int
	ISRC         string
	ReleaseDate  string

	// Stream-resolution inputs.
	TrackToken   string
	MD5Origin    string
	MediaVersion string
	// Filesizes is keyed by Format value ("FLAC", "MP3_320", ...). A
	// size of 0 means the variant is not licensed/available.
	Filesizes map[Format]int64

	// FallbackID is the track to retry with if this one is geo/license
	// locked. 0 means no fallback. Populated by gateway responses that
	// nest an ALTERNATIVE struct.
	FallbackID string
}

// Album is the iteration unit returned by Album().
type Album struct {
	ID          string
	Title       string
	Artist      string
	CoverID     string
	ReleaseDate string
	UPC         string
	TotalTracks int
	Tracks      []*Track
}

// Playlist mirrors Album but with playlist semantics.
type Playlist struct {
	ID     string
	Title  string
	Owner  string
	Tracks []*Track
}

// User captures the bits of /deezer.getUserData we need.
type User struct {
	ID                int64
	Name              string
	Country           string
	LicenseToken      string
	CheckForm         string // CSRF token for subsequent gateway calls
	CanStreamHQ       bool
	CanStreamLossless bool
}

// CoverURL returns the largest-art URL for an album cover ID.
func CoverURL(id string) string {
	if id == "" {
		return ""
	}
	return "https://e-cdns-images.dzcdn.net/images/cover/" + id + "/1000x1000-000000-80-0-0.jpg"
}
