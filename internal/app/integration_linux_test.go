//go:build linux

package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"predication-recorder/internal/pipeline"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func requireLinuxCommand(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s is not installed: %v", name, err)
	}
}

func requireLinuxAudioDevice(t *testing.T) string {
	t.Helper()
	requireLinuxCommand(t, "arecord")
	device := os.Getenv("QU16_TEST_AUDIO_DEVICE")
	if device == "" {
		device = "default"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "arecord", "-q", "-D", device,
		"-f", "S24_3LE", "-r", "48000", "-c", "2", "--dump-hw-params", "-d", "1")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		t.Skipf("ALSA capture device %q is not usable (set QU16_TEST_AUDIO_DEVICE): %v", device, err)
	}
	return device
}

type linuxMIDIPort struct {
	device string
	flags  string
	name   string
}

func (p linuxMIDIPort) isVirtual() bool {
	lower := strings.ToLower(p.name)
	return strings.Contains(lower, "virmidi") || strings.Contains(lower, "virtual raw midi")
}

func (p linuxMIDIPort) isBidirectional() bool {
	return strings.Contains(p.flags, "I") && strings.Contains(p.flags, "O")
}

func linuxCardAndDevice(device string) (string, string, bool) {
	parts := strings.Split(strings.TrimPrefix(device, "hw:"), ",")
	if len(parts) < 2 {
		return "", "", false
	}
	return strings.TrimPrefix(parts[0], "CARD="), strings.TrimPrefix(parts[1], "DEV="), true
}

var linuxAconnectClientRE = regexp.MustCompile(`^client\s+(\d+):\s+'([^']+)'`)

func connectLinuxVirmidiLoopback(t *testing.T, ports []linuxMIDIPort, sender, receiver string) {
	t.Helper()
	byDevice := make(map[string]linuxMIDIPort, len(ports))
	for _, port := range ports {
		byDevice[port.device] = port
	}
	if !byDevice[sender].isVirtual() || !byDevice[receiver].isVirtual() {
		return // Real hardware (for example a Qu-16): do not touch routing.
	}
	requireLinuxCommand(t, "aconnect")
	senderCard, senderDev, ok := linuxCardAndDevice(sender)
	if !ok {
		t.Skipf("cannot parse virtual MIDI device %q", sender)
	}
	receiverCard, receiverDev, ok := linuxCardAndDevice(receiver)
	if !ok {
		t.Skipf("cannot parse virtual MIDI device %q", receiver)
	}
	out, err := exec.Command("aconnect", "-l").CombinedOutput()
	if err != nil {
		t.Skipf("aconnect -l failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	clientOf := func(card, dev string) (string, bool) {
		suffix := fmt.Sprintf("%s-%s", card, dev)
		for _, line := range strings.Split(string(out), "\n") {
			matches := linuxAconnectClientRE.FindStringSubmatch(line)
			if len(matches) != 3 {
				continue
			}
			name := strings.ToLower(matches[2])
			if !strings.Contains(name, "virmidi") && !strings.Contains(name, "virtual raw midi") {
				continue
			}
			if strings.HasSuffix(name, suffix) {
				return matches[1] + ":0", true
			}
		}
		return "", false
	}
	from, ok := clientOf(senderCard, senderDev)
	if !ok {
		t.Skipf("no ALSA sequencer client found for %q (card %s, device %s)", sender, senderCard, senderDev)
	}
	to, ok := clientOf(receiverCard, receiverDev)
	if !ok {
		t.Skipf("no ALSA sequencer client found for %q (card %s, device %s)", receiver, receiverCard, receiverDev)
	}
	if out, err := exec.Command("aconnect", from, to).CombinedOutput(); err != nil {
		t.Skipf("aconnect %s %s failed: %v: %s", from, to, err, strings.TrimSpace(string(out)))
	}
	t.Cleanup(func() { _ = exec.Command("aconnect", "-d", from, to).Run() })
}

func requireLinuxVirmidiPorts(t *testing.T) (input, output string) {
	t.Helper()
	requireLinuxCommand(t, "amidi")
	out, err := exec.Command("amidi", "-l").CombinedOutput()
	if err != nil {
		t.Skipf("amidi -l failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	var ports []linuxMIDIPort
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && !strings.HasPrefix(fields[0], "Dir") {
			ports = append(ports, linuxMIDIPort{
				device: fields[1],
				flags:  fields[0],
				name:   strings.Join(fields[2:], " "),
			})
		}
	}
	envInput := os.Getenv("QU16_TEST_MIDI_INPUT")
	envOutput := os.Getenv("QU16_TEST_MIDI_OUTPUT")
	if envInput != "" && envOutput != "" {
		for _, dev := range []string{envInput, envOutput} {
			if !slices.ContainsFunc(ports, func(p linuxMIDIPort) bool { return p.device == dev }) {
				t.Skipf("configured MIDI port %q is not listed by amidi -l: %v", dev, ports)
			}
		}
		connectLinuxVirmidiLoopback(t, ports, envOutput, envInput)
		return envInput, envOutput
	}

	byCard := make(map[string][]linuxMIDIPort)
	var cardOrder []string
	addPort := func(port linuxMIDIPort) {
		card, _, ok := linuxCardAndDevice(port.device)
		if !ok {
			return
		}
		if _, exists := byCard[card]; !exists {
			cardOrder = append(cardOrder, card)
		}
		byCard[card] = append(byCard[card], port)
	}
	for _, port := range ports {
		if port.isVirtual() && port.isBidirectional() {
			addPort(port)
		}
	}
	if len(cardOrder) == 0 {
		for _, port := range ports {
			if port.isBidirectional() {
				addPort(port)
			}
		}
	}
	for _, card := range cardOrder {
		candidates := byCard[card]
		if len(candidates) >= 2 {
			output := candidates[0].device
			input := candidates[1].device
			if envInput != "" {
				input = envInput
			}
			if envOutput != "" {
				output = envOutput
			}
			connectLinuxVirmidiLoopback(t, ports, output, input)
			return input, output
		}
	}
	t.Skip("no bidirectional virtual MIDI port pair found; load it with 'sudo modprobe snd-virmidi' or set QU16_TEST_MIDI_INPUT and QU16_TEST_MIDI_OUTPUT")
	return "", ""
}

func sendLinuxAmidiHex(t *testing.T, port, hexBytes string) {
	t.Helper()
	cmd := exec.Command("amidi", "-p", port, "-S", hexBytes)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("amidi -S %q on %s failed: %v: %s", hexBytes, port, err, strings.TrimSpace(string(out)))
	}
}

func waitForState(t *testing.T, application *App, want State, runErr <-chan error, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if application.State() == want {
			return
		}
		select {
		case err := <-runErr:
			t.Fatalf("Run exited before reaching state %v: %v", want, err)
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("state = %v, want %v", application.State(), want)
}

func TestEndToEndRealCommands(t *testing.T) {
	audioDevice := requireLinuxAudioDevice(t)
	midiInput, midiOutput := requireLinuxVirmidiPorts(t)
	requireLinuxCommand(t, "ffmpeg")

	cfg := defaultConfig
	cfg.MIDI.Device = midiInput
	cfg.MIDI.Channel = 1
	cfg.MIDI.CH = 0x20
	cfg.Audio.Device = audioDevice
	cfg.Audio.SampleRate = 48000
	cfg.Audio.Channels = 2
	cfg.Audio.SampleFormat = "S24_3LE"
	cfg.Storage.WorkDir = t.TempDir()
	cfg.Storage.RecordingsDir = t.TempDir()
	cfg.Processing.StopTimeout = 5

	uploadLogs := &syncBuffer{}
	factory := pipeline.ExecProcessFactory{}
	processor := pipeline.NewProcessor(pipeline.Options{
		Factory:       factory,
		Uploader:      pipeline.NewNoopUploader(log.New(uploadLogs, "", 0)),
		RecordingsDir: cfg.Storage.RecordingsDir,
		Logger:        log.New(io.Discard, "", 0),
	})
	application, err := New(cfg, factory, processor)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- application.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-runErr:
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not return after context cancellation")
		}
		if err := application.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}()

	// Give real amidi time to attach to the port before injecting MIDI.
	time.Sleep(200 * time.Millisecond)
	sendLinuxAmidiHex(t, midiOutput, "90 20 3F 90 20 00")
	waitForState(t, application, StateRecording, runErr, 3*time.Second)

	time.Sleep(400 * time.Millisecond)
	sendLinuxAmidiHex(t, midiOutput, "90 20 7F 90 20 00")

	var mp3Path string
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		// FFmpeg creates the MP3 before finishing; wait until the temporary
		// WAV has been removed, which only happens after a successful encode.
		entries, err := os.ReadDir(cfg.Storage.WorkDir)
		if err != nil {
			t.Fatal(err)
		}
		matches, err := filepath.Glob(filepath.Join(cfg.Storage.RecordingsDir, "*.mp3"))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 0 && len(matches) == 1 {
			mp3Path = matches[0]
			break
		}
		select {
		case err := <-runErr:
			t.Fatalf("Run exited before MP3 was produced: %v", err)
		default:
		}
		time.Sleep(50 * time.Millisecond)
	}
	if mp3Path == "" {
		t.Fatal("real arecord/ffmpeg chain did not produce and clean up an MP3")
	}
	info, err := os.Stat(mp3Path)
	if err != nil || info.Size() == 0 {
		t.Fatalf("MP3 is missing or empty: %v", err)
	}
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error",
		"-nostdin", "-i", mp3Path, "-f", "null", "-")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("decode produced MP3 failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(uploadLogs.String(), "noop") || !strings.Contains(uploadLogs.String(), mp3Path) {
		t.Fatalf("noop uploader did not log retained MP3: %q", uploadLogs.String())
	}
}
