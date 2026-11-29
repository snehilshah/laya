package webapi

import (
	"encoding/json"
	"testing"
	"time"
)

func TestParseRetryAfter(t *testing.T) {
	cases := map[string]time.Duration{
		"":     10 * time.Second,
		"abc":  10 * time.Second,
		"0":    1 * time.Second,
		"5":    5 * time.Second,
		"60":   60 * time.Second,
		"3600": 60 * time.Second, // capped
	}
	for in, want := range cases {
		if got := parseRetryAfter(in); got != want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestTrackJSON_Decode(t *testing.T) {
	body := []byte(`{
		"id": "abc",
		"name": "Test Song",
		"duration_ms": 180000,
		"track_number": 3,
		"disc_number": 1,
		"explicit": false,
		"is_playable": true,
		"type": "track",
		"artists": [{"id":"a1","name":"Artist One"}],
		"album": {
			"id": "alb",
			"name": "Album One",
			"release_date": "2024-05-01",
			"images": [
				{"url":"https://x/640.jpg","width":640,"height":640},
				{"url":"https://x/300.jpg","width":300,"height":300}
			],
			"artists": [{"id":"a1","name":"Artist One"}]
		}
	}`)
	var tr Track
	if err := json.Unmarshal(body, &tr); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if tr.Name != "Test Song" || tr.Album.Name != "Album One" || len(tr.Album.Images) != 2 {
		t.Errorf("unexpected: %+v", tr)
	}
	if tr.Album.Images[0].Width != 640 {
		t.Errorf("first image width: %d", tr.Album.Images[0].Width)
	}
}
