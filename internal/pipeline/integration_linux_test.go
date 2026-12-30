//go:build linux

package pipeline

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// audioDeviceMu serializes tests that open the default ALSA capture device.
var audioDeviceMu sync.Mutex

const (
	testSampleRate    = 48000
	testChannels      = 2
	testBitsPerSample = 24
)

func requireCommand(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s is not installed: %v", name, err)
	}
}

// requireAudioDevice checks that the configured ALSA capture device can be
// opened and supports the format used by the recorder. It never writes outside
// the process and skips with guidance when no usable device is present.
func requireAudioDevice(t *testing.T) string {
	t.Helper()
	requireCommand(t, "arecord")
	device := os.Getenv("QU16_TEST_AUDIO_DEVICE")
	if device == "" {
		device = "default"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "arecord", "-q", "-D", device,
		"-f", "S24_3LE", "-r", strconv.Itoa(testSampleRate),
		"-c", strconv.Itoa(testChannels), "--dump-hw-params", "-d", "1")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		t.Skipf("ALSA capture device %q is not usable (set QU16_TEST_AUDIO_DEVICE): %v", device, err)
	}
	return device
}

func requireFFmpegLame(t *testing.T) {
	t.Helper()
	requireCommand(t, "ffmpeg")
	out, err := exec.Command("ffmpeg", "-hide_banner", "-encoders").CombinedOutput()
	if err != nil {
		t.Skipf("ffmpeg -encoders failed: %v", err)
	}
	if !strings.Contains(string(out), "libmp3lame") {
		t.Skip("ffmpeg was built without libmp3lame")
	}
}

// validateWAV checks the RIFF/WAVE chunks written by arecord.
func validateWAV(t *testing.T, path string, wantChannels, wantRate, wantBits int) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read WAV: %v", err)
	}
	if len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		t.Fatalf("%s is not a valid RIFF/WAVE file", path)
	}
	var (
		gotChannels, gotRate, gotBits, dataSize int
		gotFormat                               uint16
	)
	for offset := 12; offset+8 <= len(data); {
		id := string(data[offset : offset+4])
		size := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		body := offset + 8
		if body+size > len(data) {
			t.Fatalf("chunk %q in %s is truncated", id, path)
		}
		switch id {
		case "fmt ":
			if size < 16 {
				t.Fatalf("fmt chunk in %s is too short: %d", path, size)
			}
			gotFormat = binary.LittleEndian.Uint16(data[body : body+2])
			gotChannels = int(binary.LittleEndian.Uint16(data[body+2 : body+4]))
			gotRate = int(binary.LittleEndian.Uint32(data[body+4 : body+8]))
			gotBits = int(binary.LittleEndian.Uint16(data[body+14 : body+16]))
		case "data":
			dataSize = size
		}
		offset = body + size + size%2
	}
	if gotFormat != 1 || gotChannels != wantChannels || gotRate != wantRate || gotBits != wantBits {
		t.Fatalf("WAV format = (format %d, channels %d, rate %d, bits %d), want (1, %d, %d, %d)",
			gotFormat, gotChannels, gotRate, gotBits, wantChannels, wantRate, wantBits)
	}
	if dataSize == 0 {
		t.Fatalf("WAV %s contains no audio data", path)
	}
}

func validateMP3(t *testing.T, path string) {
	t.Helper()
	requireCommand(t, "ffmpeg")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat MP3: %v", err)
	}
	if info.Size() == 0 {
		t.Fatalf("MP3 %s is empty", path)
	}
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error",
		"-nostdin", "-i", path, "-f", "null", "-")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("decode MP3 %s failed: %v: %s", path, err, strings.TrimSpace(string(out)))
	}
}

// writeSilentPCM24WAV writes a small valid S24_3LE WAV so the FFmpeg tests do
// not depend on ALSA hardware.
func writeSilentPCM24WAV(t *testing.T, path string, sampleRate, channels, frames int) {
	t.Helper()
	blockAlign := channels * 3
	dataSize := frames * blockAlign
	var header bytes.Buffer
	header.WriteString("RIFF")
	_ = binary.Write(&header, binary.LittleEndian, uint32(36+dataSize))
	header.WriteString("WAVEfmt ")
	_ = binary.Write(&header, binary.LittleEndian, uint32(16))
	_ = binary.Write(&header, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&header, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&header, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&header, binary.LittleEndian, uint32(sampleRate*blockAlign))
	_ = binary.Write(&header, binary.LittleEndian, uint16(blockAlign))
	_ = binary.Write(&header, binary.LittleEndian, uint16(24))
	header.WriteString("data")
	_ = binary.Write(&header, binary.LittleEndian, uint32(dataSize))
	content := append(header.Bytes(), make([]byte, dataSize)...)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatalf("write WAV: %v", err)
	}
}

func TestRealArecordProducesValidWAV(t *testing.T) {
	audioDeviceMu.Lock()
	defer audioDeviceMu.Unlock()

	device := requireAudioDevice(t)
	workDir := t.TempDir()
	wavPath := filepath.Join(workDir, "capture.wav")
	args := []string{
		"-D", device,
		"-f", "S24_3LE",
		"-r", strconv.Itoa(testSampleRate),
		"-c", strconv.Itoa(testChannels),
		"-t", "wav",
		wavPath,
	}
	process := ExecProcessFactory{}.New("arecord", args...)
	if err := process.Start(); err != nil {
		t.Fatalf("start real arecord: %v", err)
	}
	time.Sleep(400 * time.Millisecond)
	if err := process.Signal(os.Interrupt); err != nil {
		_ = process.Kill()
		t.Fatalf("interrupt real arecord: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- process.Wait() }()
	var waitErr error
	select {
	case waitErr = <-waitCh:
	case <-time.After(5 * time.Second):
		_ = process.Kill()
		t.Fatal("real arecord did not exit after SIGINT")
	}
	// alsa-utils arecord exits with status 1 after handling SIGINT even when
	// it finalized the WAV successfully.
	if waitErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(waitErr, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("real arecord exited with error: %v", waitErr)
		}
	}
	validateWAV(t, wavPath, testChannels, testSampleRate, testBitsPerSample)
}

func TestRealFFmpegConversionAndNoopRetention(t *testing.T) {
	requireFFmpegLame(t)
	workDir := t.TempDir()
	recordingsDir := t.TempDir()
	wavPath := filepath.Join(workDir, "real_conversion.wav")
	writeSilentPCM24WAV(t, wavPath, testSampleRate, testChannels, 2400)

	var logs bytes.Buffer
	processor := NewProcessor(Options{
		Factory:       ExecProcessFactory{},
		Uploader:      NewNoopUploader(log.New(&logs, "", 0)),
		RecordingsDir: recordingsDir,
		Logger:        log.New(io.Discard, "", 0),
	})
	if err := processor.Enqueue(wavPath); err != nil {
		t.Fatal(err)
	}
	if err := processor.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wavPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("WAV still exists or stat failed unexpectedly: %v", err)
	}
	mp3Path := filepath.Join(recordingsDir, "real_conversion.mp3")
	validateMP3(t, mp3Path)
	if !strings.Contains(logs.String(), "noop") || !strings.Contains(logs.String(), mp3Path) {
		t.Fatalf("noop uploader did not log retained MP3: %q", logs.String())
	}
}

func TestRealFFmpegFailureKeepsWAV(t *testing.T) {
	requireFFmpegLame(t)
	workDir := t.TempDir()
	recordingsDir := t.TempDir()
	wavPath := filepath.Join(workDir, "corrupt.wav")
	if err := os.WriteFile(wavPath, []byte("not a WAV file"), 0o644); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	processor := NewProcessor(Options{
		Factory:       ExecProcessFactory{},
		Uploader:      NewNoopUploader(log.New(&logs, "", 0)),
		RecordingsDir: recordingsDir,
		Logger:        log.New(&logs, "", 0),
	})
	if err := processor.Enqueue(wavPath); err != nil {
		t.Fatal(err)
	}
	if err := processor.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wavPath); err != nil {
		t.Fatalf("WAV was removed after failed real FFmpeg conversion: %v", err)
	}
	if _, err := os.Stat(filepath.Join(recordingsDir, "corrupt.mp3")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("MP3 was left behind after failed conversion: %v", err)
	}
	if !strings.Contains(logs.String(), "Erreur de traitement") {
		t.Fatalf("conversion error was not logged: %q", logs.String())
	}
}
