// Package transcode pipes raw PCM samples through ffmpeg, producing
// a tagged audio file in one pass.
//
// go-librespot decodes Vorbis/FLAC into float32 PCM at 44.1 kHz
// stereo. ffmpeg reads that PCM on stdin (-f f32le) and re-encodes
// to the desired format with metadata + cover art applied.
package transcode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

const (
	SampleRate = 44100
	Channels   = 2
)

type Format string

const (
	FormatOGG  Format = "ogg"
	FormatMP3  Format = "mp3"
	FormatM4A  Format = "m4a"
	FormatOpus Format = "opus"
	FormatFLAC Format = "flac"
)

// supportsAttachedPic reports whether the given container can carry
// an embedded cover image as an attached_pic video stream. MP3/M4A
// support it natively; FLAC supports it too. OGG/Opus require a
// different mechanism we don't implement.
func supportsAttachedPic(f Format) bool {
	switch f {
	case FormatMP3, FormatM4A, FormatFLAC:
		return true
	default:
		return false
	}
}

func (f Format) Ext() string {
	switch f {
	case FormatM4A:
		return "m4a"
	case FormatOpus:
		return "opus"
	default:
		return string(f)
	}
}

type Tags struct {
	Title       string
	Artist      string
	AlbumArtist string
	Album       string
	Year        string
	Track       int
	Disc        int
	Genre       string
	CoverPath   string // optional path to JPEG/PNG to embed
}

type Options struct {
	Format    Format
	BitrateKb int // e.g. 320; ignored for flac
	Tags      Tags
	OutPath   string
	// StderrSink, if set, receives ffmpeg stderr. Defaults to os.Stderr.
	// In TUI mode this should be a log file — writing to the real
	// stderr would scramble Bubble Tea's alternate screen.
	StderrSink io.Writer
}

// PCMReader reads float32 samples (interleaved L/R) from a go-librespot AudioSource.
type PCMReader interface {
	Read(p []float32) (int, error)
}

// EncodeFromPCM runs ffmpeg, streams PCM samples from src into its
// stdin, and writes the encoded+tagged file to opts.OutPath. Used for
// the Spotify pipeline (float32 PCM from librespot decoders).
func EncodeFromPCM(ctx context.Context, src PCMReader, opts Options) error {
	args := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "f32le",
		"-ar", strconv.Itoa(SampleRate),
		"-ac", strconv.Itoa(Channels),
		"-i", "pipe:0",
	}

	// Embed cover only for containers that support it cleanly via
	// `attached_pic`. OGG and Opus need METADATA_BLOCK_PICTURE in
	// Vorbis comments — ffmpeg can't synthesise that without a video
	// codec (it defaults to theora and fails when theora is absent).
	// For now, skip the cover for those formats; metadata still
	// goes through.
	embedCover := opts.Tags.CoverPath != "" && supportsAttachedPic(opts.Format)
	if embedCover {
		args = append(args, "-i", opts.Tags.CoverPath, "-map", "0:a", "-map", "1:v", "-c:v", "copy", "-disposition:v", "attached_pic")
	}

	codec, extra := codecArgs(opts.Format, opts.BitrateKb)
	args = append(args, codec...)
	args = append(args, extra...)
	args = append(args, tagArgs(opts.Tags)...)
	args = append(args, opts.OutPath)

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}

	// Always tee ffmpeg's stderr into a small in-memory buffer so we
	// can attach it to error messages. If StderrSink is provided
	// (typically a log file in TUI mode) the same bytes also stream
	// there. Otherwise they go to os.Stderr.
	var stderrBuf bytes.Buffer
	sink := opts.StderrSink
	if sink == nil {
		sink = os.Stderr
	}
	cmd.Stderr = io.MultiWriter(&stderrBuf, sink)

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}

	pipeErr := make(chan error, 1)
	go func() {
		// Always close stdin so ffmpeg sees EOF and exits — even if
		// pumpPCM panics. Without this a panicking source would leave
		// ffmpeg blocked on read and cmd.Wait() would hang forever.
		defer func() {
			_ = stdin.Close()
			if r := recover(); r != nil {
				select {
				case pipeErr <- fmt.Errorf("pcm pump panic: %v", r):
				default:
				}
			}
		}()
		pipeErr <- pumpPCM(src, stdin)
	}()

	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("ffmpeg: %w\n--- ffmpeg stderr ---\n%s", err, stderrBuf.String())
	}
	if err := <-pipeErr; err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("pcm pipe: %w", err)
	}
	return nil
}

// SourceFormat identifies the input encoding when piping already-
// encoded bytes (Deezer path). Unknown lets ffmpeg autodetect.
type SourceFormat string

const (
	SourceUnknown SourceFormat = ""
	SourceMP3     SourceFormat = "mp3"
	SourceFLAC    SourceFormat = "flac"
)

// EncodeFromEncoded streams already-encoded audio bytes (e.g. Deezer's
// decrypted MP3/FLAC) through ffmpeg and writes the tagged result to
// opts.OutPath. If the source codec matches the target Format it uses
// `-c:a copy` to remux and add tags without re-encoding (no quality
// loss). Otherwise it re-encodes via codecArgs.
func EncodeFromEncoded(ctx context.Context, src io.Reader, srcFmt SourceFormat, opts Options) error {
	args := []string{
		"-hide_banner", "-loglevel", "error", "-y",
	}
	if srcFmt != SourceUnknown {
		args = append(args, "-f", string(srcFmt))
	}
	args = append(args, "-i", "pipe:0")

	embedCover := opts.Tags.CoverPath != "" && supportsAttachedPic(opts.Format)
	if embedCover {
		args = append(args, "-i", opts.Tags.CoverPath, "-map", "0:a", "-map", "1:v", "-c:v", "copy", "-disposition:v", "attached_pic")
	}

	if codecMatchesSource(opts.Format, srcFmt) {
		args = append(args, "-c:a", "copy")
	} else {
		codec, extra := codecArgs(opts.Format, opts.BitrateKb)
		args = append(args, codec...)
		args = append(args, extra...)
	}
	args = append(args, tagArgs(opts.Tags)...)
	args = append(args, opts.OutPath)

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}

	var stderrBuf bytes.Buffer
	sink := opts.StderrSink
	if sink == nil {
		sink = os.Stderr
	}
	cmd.Stderr = io.MultiWriter(&stderrBuf, sink)

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}

	pipeErr := make(chan error, 1)
	go func() {
		defer func() {
			_ = stdin.Close()
			if r := recover(); r != nil {
				select {
				case pipeErr <- fmt.Errorf("byte pump panic: %v", r):
				default:
				}
			}
		}()
		_, copyErr := io.Copy(stdin, src)
		pipeErr <- copyErr
	}()

	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("ffmpeg: %w\n--- ffmpeg stderr ---\n%s", err, stderrBuf.String())
	}
	if err := <-pipeErr; err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("byte pipe: %w", err)
	}
	return nil
}

func codecMatchesSource(target Format, src SourceFormat) bool {
	switch src {
	case SourceMP3:
		return target == FormatMP3
	case SourceFLAC:
		return target == FormatFLAC
	}
	return false
}

// codecArgs returns ffmpeg encoder + quality flags for the requested
// format, picking the best available encoder in the local ffmpeg
// binary. Falls back to the built-in `vorbis` encoder with `-strict
// experimental` when `libvorbis` is missing.
func codecArgs(f Format, bitrateKb int) ([]string, []string) {
	enc := encoders()
	switch f {
	case FormatOGG:
		if enc.has("libvorbis") {
			return []string{"-c:a", "libvorbis"}, []string{"-q:a", "8"}
		}
		if enc.has("vorbis") {
			// Built-in encoder; ffmpeg marks it experimental.
			return []string{"-c:a", "vorbis", "-strict", "-2"}, []string{"-b:a", brOrDefault(bitrateKb, 320)}
		}
		// No vorbis encoder at all: degrade to opus inside the .ogg
		// container; better than failing the download.
		if enc.has("libopus") {
			return []string{"-c:a", "libopus"}, []string{"-b:a", brOrDefault(bitrateKb, 160)}
		}
		return nil, nil
	case FormatOpus:
		if enc.has("libopus") {
			return []string{"-c:a", "libopus"}, []string{"-b:a", brOrDefault(bitrateKb, 160)}
		}
		return nil, nil
	case FormatMP3:
		if enc.has("libmp3lame") {
			return []string{"-c:a", "libmp3lame"}, []string{"-b:a", brOrDefault(bitrateKb, 320)}
		}
		return nil, nil
	case FormatM4A:
		if enc.has("aac") {
			return []string{"-c:a", "aac"}, []string{"-b:a", brOrDefault(bitrateKb, 256)}
		}
		if enc.has("libfdk_aac") {
			return []string{"-c:a", "libfdk_aac"}, []string{"-b:a", brOrDefault(bitrateKb, 256)}
		}
		return nil, nil
	case FormatFLAC:
		if enc.has("flac") {
			return []string{"-c:a", "flac"}, []string{"-compression_level", "8"}
		}
		return nil, nil
	default:
		return codecArgs(FormatOGG, bitrateKb)
	}
}

// CheckEncoder returns nil if the local ffmpeg can encode to the
// given format, otherwise a clear error listing what's missing and
// what the user can do (install a fuller ffmpeg, or switch format).
func CheckEncoder(f Format) error {
	enc := encoders()
	if enc.err != nil {
		return enc.err
	}
	codec, _ := codecArgs(f, 0)
	if codec == nil {
		return fmt.Errorf("ffmpeg has no encoder for %q. Available encoders: %s. "+
			"Try -format mp3 / m4a / opus / flac, or install a fuller ffmpeg build.",
			f, strings.Join(enc.list(), ", "))
	}
	return nil
}

// ---- encoder probe ------------------------------------------------

type encoderSet struct {
	names map[string]struct{}
	err   error
}

func (e encoderSet) has(name string) bool {
	_, ok := e.names[name]
	return ok
}

func (e encoderSet) list() []string {
	out := make([]string, 0, len(e.names))
	for n := range e.names {
		out = append(out, n)
	}
	return out
}

var (
	encOnce sync.Once
	encSet  encoderSet
)

// encoders runs `ffmpeg -encoders` once and caches the result. The
// "names" set contains every available audio encoder name.
func encoders() encoderSet {
	encOnce.Do(func() {
		out, err := exec.Command("ffmpeg", "-hide_banner", "-encoders").Output()
		if err != nil {
			encSet = encoderSet{err: fmt.Errorf("ffmpeg -encoders: %w", err)}
			return
		}
		set := map[string]struct{}{}
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			// Audio encoders are marked with "A" in column 1 of the flags.
			if len(line) < 7 || line[0] != 'A' {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			set[fields[1]] = struct{}{}
		}
		encSet = encoderSet{names: set}
	})
	return encSet
}

func brOrDefault(kb, def int) string {
	if kb <= 0 {
		kb = def
	}
	return strconv.Itoa(kb) + "k"
}

func tagArgs(t Tags) []string {
	var args []string
	add := func(k, v string) {
		if v != "" {
			args = append(args, "-metadata", k+"="+v)
		}
	}
	add("title", t.Title)
	add("artist", t.Artist)
	add("album_artist", t.AlbumArtist)
	add("album", t.Album)
	add("date", t.Year)
	add("genre", t.Genre)
	if t.Track > 0 {
		add("track", strconv.Itoa(t.Track))
	}
	if t.Disc > 0 {
		add("disc", strconv.Itoa(t.Disc))
	}
	return args
}

// pumpPCM converts float32 samples to little-endian byte stream.
func pumpPCM(src PCMReader, dst io.Writer) error {
	bw := bufio.NewWriterSize(dst, 1<<16)
	defer bw.Flush()

	buf := make([]float32, 4096)
	bytes := make([]byte, len(buf)*4)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			for i := 0; i < n; i++ {
				binary.LittleEndian.PutUint32(bytes[i*4:], math.Float32bits(buf[i]))
			}
			if _, werr := bw.Write(bytes[:n*4]); werr != nil {
				return werr
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}
