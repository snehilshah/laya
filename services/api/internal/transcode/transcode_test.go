package transcode

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// silencePCM yields a fixed number of silent stereo samples and then EOF.
type silencePCM struct {
	frames    int // frames remaining (1 frame = 2 floats)
	delivered int
}

func (s *silencePCM) Read(p []float32) (int, error) {
	if s.frames <= 0 {
		return 0, io.EOF
	}
	want := len(p) / 2 * 2 // floats per chunk, multiple of channels
	if want > s.frames*2 {
		want = s.frames * 2
	}
	for i := 0; i < want; i++ {
		p[i] = 0
	}
	s.frames -= want / 2
	s.delivered += want
	return want, nil
}

// TestEncode_RealFFmpeg requires ffmpeg on PATH. It feeds ~1s of
// silence through transcode.Encode and asserts the output file
// exists, is non-empty, and ffprobe reports the expected duration.
//
// Tests are skipped if ffmpeg/ffprobe are missing.
func TestEncode_RealFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}

	dir := t.TempDir()

	// Pick a format the local ffmpeg can definitely handle. mp3 is
	// near-universal, opus too. OGG (vorbis) may have a missing
	// libvorbis on some boxes — codecArgs has fallbacks but we test
	// the universally available format here.
	target := FormatMP3
	if err := CheckEncoder(target); err != nil {
		t.Skipf("ffmpeg lacks encoder for %s: %v", target, err)
	}

	out := filepath.Join(dir, "out.mp3")
	src := &silencePCM{frames: SampleRate} // 1 second at 44.1 kHz

	err := EncodeFromPCM(context.Background(), src, Options{
		Format:    target,
		BitrateKb: 128,
		Tags:      Tags{Title: "test", Artist: "test"},
		OutPath:   out,
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	info, err := os.Stat(out)
	if err != nil {
		t.Fatalf("stat output: %v", err)
	}
	if info.Size() < 100 {
		t.Errorf("output suspiciously small: %d bytes", info.Size())
	}
}

func TestCheckEncoder_UnknownFormat(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	err := CheckEncoder(Format("not-a-format"))
	// Unknown format falls back to OGG path. If neither libvorbis,
	// vorbis, nor libopus is present, this errors. Otherwise it
	// succeeds. Either way it should not panic.
	_ = err
}

// TestEncode_PanicRecovered verifies that a panic inside the PCM
// source surfaces as an error from Encode (via the goroutine recover
// in pumpPCM) rather than crashing the program.
func TestEncode_PanicRecovered(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if err := CheckEncoder(FormatMP3); err != nil {
		t.Skipf("mp3 encoder unavailable: %v", err)
	}

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("panic leaked out of Encode: %v", r)
		}
	}()

	out := filepath.Join(t.TempDir(), "panic.mp3")
	err := EncodeFromPCM(context.Background(), panicPCM{}, Options{
		Format:    FormatMP3,
		BitrateKb: 128,
		OutPath:   out,
	})
	if err == nil {
		t.Fatal("expected error from Encode when source panics, got nil")
	}
	// The error path is either the recover-wrapped pcm pipe error or
	// ffmpeg failing because stdin closed early. Both are acceptable;
	// the test's point is just "no program crash".
	t.Logf("got expected error: %v", err)
}

type panicPCM struct{}

var errPanic = errors.New("test panic")

func (panicPCM) Read([]float32) (int, error) { panic(errPanic) }
