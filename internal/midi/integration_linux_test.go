//go:build linux

package midi

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"predication-recorder/internal/pipeline"
)

func requireAmidi(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("amidi"); err != nil {
		t.Skipf("amidi is not installed: %v", err)
	}
}

type midiPort struct {
	device string
	flags  string
	name   string
}

func (p midiPort) isVirtual() bool {
	lower := strings.ToLower(p.name)
	return strings.Contains(lower, "virmidi") || strings.Contains(lower, "virtual raw midi")
}

func (p midiPort) isBidirectional() bool {
	return strings.Contains(p.flags, "I") && strings.Contains(p.flags, "O")
}

// listedDevices returns the ALSA MIDI ports reported by amidi -l.
func listedDevices(t *testing.T) []midiPort {
	t.Helper()
	out, err := exec.Command("amidi", "-l").CombinedOutput()
	if err != nil {
		t.Skipf("amidi -l failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	var devices []midiPort
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || strings.HasPrefix(fields[0], "Dir") {
			continue
		}
		devices = append(devices, midiPort{
			device: fields[1],
			flags:  fields[0],
			name:   strings.Join(fields[2:], " "),
		})
	}
	if len(devices) == 0 {
		t.Skip("amidi -l reported no ALSA MIDI ports")
	}
	return devices
}

func cardAndDevice(device string) (string, string, bool) {
	raw := strings.TrimPrefix(device, "hw:")
	parts := strings.Split(raw, ",")
	if len(parts) < 2 {
		return "", "", false
	}
	card := strings.TrimPrefix(parts[0], "CARD=")
	dev := strings.TrimPrefix(parts[1], "DEV=")
	return card, dev, true
}

var aconnectClientRE = regexp.MustCompile(`^client\s+(\d+):\s+'([^']+)'`)

// connectVirmidiLoopback connects the ALSA sequencer client of sender to the
// one of receiver, because snd-virmidi does not route ports by default.
func connectVirmidiLoopback(t *testing.T, ports []midiPort, sender, receiver string) {
	t.Helper()
	byDevice := make(map[string]midiPort, len(ports))
	for _, port := range ports {
		byDevice[port.device] = port
	}
	if !byDevice[sender].isVirtual() || !byDevice[receiver].isVirtual() {
		return // Real hardware (for example a Qu-16): do not touch routing.
	}
	if _, err := exec.LookPath("aconnect"); err != nil {
		t.Skipf("aconnect is required for the snd-virmidi loopback: %v", err)
	}
	senderCard, senderDev, ok := cardAndDevice(sender)
	if !ok {
		t.Skipf("cannot parse virtual MIDI device %q", sender)
	}
	receiverCard, receiverDev, ok := cardAndDevice(receiver)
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
			matches := aconnectClientRE.FindStringSubmatch(line)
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

// requireVirmidiPorts picks a receive and a send port for a virtual MIDI
// loopback pair and configures the ALSA sequencer connection between them.
// QU16_TEST_MIDI_INPUT and QU16_TEST_MIDI_OUTPUT override automatic detection
// (for example with real Qu-16 hardware).
func requireVirmidiPorts(t *testing.T) (input, output string) {
	t.Helper()
	requireAmidi(t)
	ports := listedDevices(t)
	envInput := os.Getenv("QU16_TEST_MIDI_INPUT")
	envOutput := os.Getenv("QU16_TEST_MIDI_OUTPUT")
	if envInput != "" && envOutput != "" {
		for _, dev := range []string{envInput, envOutput} {
			if !slices.ContainsFunc(ports, func(p midiPort) bool { return p.device == dev }) {
				t.Skipf("configured MIDI port %q is not listed by amidi -l: %v", dev, ports)
			}
		}
		connectVirmidiLoopback(t, ports, envOutput, envInput)
		return envInput, envOutput
	}

	// snd-virmidi creates several ports on one card; aconnect links one port's
	// output to another port's input. Prefer virtual ports, then any IO pair.
	byCard := make(map[string][]midiPort)
	var cardOrder []string
	addPort := func(port midiPort) {
		card, _, ok := cardAndDevice(port.device)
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
			connectVirmidiLoopback(t, ports, output, input)
			return input, output
		}
	}
	t.Skip("no bidirectional virtual MIDI port pair found; load it with 'sudo modprobe snd-virmidi' or set QU16_TEST_MIDI_INPUT and QU16_TEST_MIDI_OUTPUT")
	return "", ""
}

func sendAmidiHex(t *testing.T, port, hexBytes string) {
	t.Helper()
	cmd := exec.Command("amidi", "-p", port, "-S", hexBytes)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("amidi -S %q on %s failed: %v: %s", hexBytes, port, err, strings.TrimSpace(string(out)))
	}
}

func TestRealAmidiDecodesInjectedMuteSequences(t *testing.T) {
	input, output := requireVirmidiPorts(t)

	amidi := pipeline.ExecProcessFactory{}.New("amidi", "-p", input, "-d")
	stdout, err := amidi.StdoutPipe()
	if err != nil {
		t.Fatalf("open amidi stdout: %v", err)
	}
	if err := amidi.Start(); err != nil {
		t.Fatalf("start real amidi: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- amidi.Wait() }()
	stopped := false
	defer func() {
		if stopped {
			return
		}
		_ = amidi.Signal(os.Interrupt)
		select {
		case <-waitCh:
		case <-time.After(3 * time.Second):
			_ = amidi.Kill()
			<-waitCh
		}
	}()

	decoder, err := NewNoteDecoder(1, 0x20) // Input 1
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan Event, 8)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			data, err := ParseAmidiLine(scanner.Text())
			if err != nil || len(data) == 0 {
				continue
			}
			for _, event := range decoder.Push(data) {
				events <- event
			}
		}
	}()

	// Allow amidi to attach to the port before injecting the first message.
	time.Sleep(200 * time.Millisecond)
	sendAmidiHex(t, output, "90 20 3F 90 20 00")
	select {
	case event := <-events:
		if event.Type != EventUnmute || event.Channel != 1 {
			t.Fatalf("got %#v, want Unmute on channel 1", event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("real amidi did not deliver the Unmute sequence")
	}

	sendAmidiHex(t, output, "90 20 7F 90 20 00")
	select {
	case event := <-events:
		if event.Type != EventMute || event.Channel != 1 {
			t.Fatalf("got %#v, want Mute on channel 1", event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("real amidi did not deliver the Mute sequence")
	}

	// Verify that real amidi can be stopped cleanly, as app.Run expects.
	if err := amidi.Signal(os.Interrupt); err != nil {
		t.Fatalf("interrupt real amidi: %v", err)
	}
	select {
	case <-waitCh:
		stopped = true
	case <-time.After(3 * time.Second):
		t.Fatal("real amidi did not exit after SIGINT")
	}
}
