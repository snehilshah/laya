package spotifyurl

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		in       string
		wantKind Kind
		wantID   string
		wantErr  bool
	}{
		{"spotify:track:4cOdK2wGLETKBW3PvgPWqT", KindTrack, "4cOdK2wGLETKBW3PvgPWqT", false},
		{"spotify:album:1DFixLWuPkv3KT3TnV35m3", KindAlbum, "1DFixLWuPkv3KT3TnV35m3", false},
		{"spotify:playlist:37i9dQZF1DXcBWIGoYBM5M", KindPlaylist, "37i9dQZF1DXcBWIGoYBM5M", false},
		{"spotify:artist:4Z8W4fKeB5YxbusRsdQVPb", KindArtist, "4Z8W4fKeB5YxbusRsdQVPb", false},
		{"spotify:episode:0Q86acNRm6V9GYx55SXKwf", KindEpisode, "0Q86acNRm6V9GYx55SXKwf", false},

		{"https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT", KindTrack, "4cOdK2wGLETKBW3PvgPWqT", false},
		{"https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT?si=abc123", KindTrack, "4cOdK2wGLETKBW3PvgPWqT", false},
		{"http://open.spotify.com/album/1DFixLWuPkv3KT3TnV35m3", KindAlbum, "1DFixLWuPkv3KT3TnV35m3", false},
		{"https://open.spotify.com/intl-fr/album/1DFixLWuPkv3KT3TnV35m3", KindAlbum, "1DFixLWuPkv3KT3TnV35m3", false},

		{"not a url", "", "", true},
		{"https://soundcloud.com/foo", "", "", true},
		{"spotify:track:tooshort", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			r, err := Parse(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", r)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if r.Kind != tc.wantKind {
				t.Errorf("kind: got %q want %q", r.Kind, tc.wantKind)
			}
			if r.ID != tc.wantID {
				t.Errorf("id: got %q want %q", r.ID, tc.wantID)
			}
		})
	}
}
