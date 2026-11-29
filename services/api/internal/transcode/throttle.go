package transcode

import (
	"io"
	"time"
)

// RealtimeReader wraps a PCMReader and paces reads so that the
// elapsed wall-clock time tracks playback time. This makes Laya
// appear to Spotify like a normal streaming client instead of a
// bulk downloader, reducing the chance of rate-limiting or bans.
//
// The pacing is sample-accurate: after reading N samples, the
// expected time is N / (SampleRate * Channels) seconds. If we are
// ahead, we sleep the difference.
type RealtimeReader struct {
	src     PCMReader
	start   time.Time
	samples int64
}

func NewRealtimeReader(src PCMReader) *RealtimeReader {
	return &RealtimeReader{src: src, start: time.Now()}
}

func (r *RealtimeReader) Read(p []float32) (int, error) {
	n, err := r.src.Read(p)
	if n > 0 {
		r.samples += int64(n)
		// floats per second of audio = SampleRate * Channels
		// (each "sample" here is one float = one channel of one frame)
		expected := time.Duration(r.samples) * time.Second /
			time.Duration(SampleRate*Channels)
		elapsed := time.Since(r.start)
		if expected > elapsed {
			time.Sleep(expected - elapsed)
		}
	}
	return n, err
}

// RealtimeByteReader paces an already-encoded byte stream to a target
// average bitrate. Used by the Deezer pipeline when real-time mode is
// on — Deezer doesn't sit behind a streaming-token gate the way
// librespot does, but throttling still looks more like a real client
// to their backend.
type RealtimeByteReader struct {
	src         io.Reader
	bytesPerSec int64
	start       time.Time
	read        int64
}

// NewRealtimeByteReader wraps src. bitrateKbps is the average target
// playback bitrate of the source (e.g. 320 for MP3_320, ~1000 for 16-
// bit/44.1 stereo FLAC). If bitrateKbps <= 0 the reader degrades to
// pass-through.
func NewRealtimeByteReader(src io.Reader, bitrateKbps int) *RealtimeByteReader {
	bps := int64(bitrateKbps) * 1000 / 8
	return &RealtimeByteReader{src: src, bytesPerSec: bps, start: time.Now()}
}

func (r *RealtimeByteReader) Read(p []byte) (int, error) {
	n, err := r.src.Read(p)
	if n > 0 && r.bytesPerSec > 0 {
		r.read += int64(n)
		expected := time.Duration(r.read) * time.Second / time.Duration(r.bytesPerSec)
		elapsed := time.Since(r.start)
		if expected > elapsed {
			time.Sleep(expected - elapsed)
		}
	}
	return n, err
}
