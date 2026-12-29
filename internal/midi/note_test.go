package midi

import (
	"bytes"
	"fmt"
	"testing"
)

// noteOnOffSequence builds the canonical Note On followed by Note Off sequence
// used by Qu Mute control. Channel is one-based; CH is the mixer channel byte.
func noteOnOffSequence(channel, ch, velocity int) ([6]byte, error) {
	if err := ValidateNoteTarget(channel, ch); err != nil {
		return [6]byte{}, err
	}
	if velocity < 0 || velocity > 0x7f {
		return [6]byte{}, fmt.Errorf("velocity must be between 0 and 127")
	}
	status := byte(0x90 | (channel - 1))
	return [6]byte{status, byte(ch), byte(velocity), status, byte(ch), 0}, nil
}

// muteSequences returns the canonical Unmute and Mute sequences for a target.
func muteSequences(channel, ch int) ([6]byte, [6]byte, error) {
	unmute, err := noteOnOffSequence(channel, ch, MuteOffVelocity)
	if err != nil {
		return [6]byte{}, [6]byte{}, fmt.Errorf("build Unmute sequence: %w", err)
	}
	mute, err := noteOnOffSequence(channel, ch, MuteOnVelocity)
	if err != nil {
		return [6]byte{}, [6]byte{}, fmt.Errorf("build Mute sequence: %w", err)
	}
	return unmute, mute, nil
}

func TestMuteSequencesFromTarget(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		channel    int
		ch         int
		wantUnmute string
		wantMute   string
	}{
		{name: "MIDI 1 Input 1", channel: 1, ch: 0x20, wantUnmute: "90 20 3F 90 20 00", wantMute: "90 20 7F 90 20 00"},
		{name: "MIDI 1 Input 2", channel: 1, ch: 0x21, wantUnmute: "90 21 3F 90 21 00", wantMute: "90 21 7F 90 21 00"},
		{name: "MIDI 2 Input 1", channel: 2, ch: 0x20, wantUnmute: "91 20 3F 91 20 00", wantMute: "91 20 7F 91 20 00"},
		{name: "MIDI 1 Mix 1", channel: 1, ch: 0x60, wantUnmute: "90 60 3F 90 60 00", wantMute: "90 60 7F 90 60 00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			unmute, mute, err := muteSequences(tt.channel, tt.ch)
			if err != nil {
				t.Fatalf("MuteSequences returned error: %v", err)
			}
			wantUnmute, _ := ParseHex(tt.wantUnmute)
			wantMute, _ := ParseHex(tt.wantMute)
			if !bytes.Equal(unmute[:], wantUnmute) || !bytes.Equal(mute[:], wantMute) {
				t.Fatalf("got Unmute % X and Mute % X, want % X and % X", unmute, mute, wantUnmute, wantMute)
			}
		})
	}
}

func TestNoteOnOffSequenceValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		channel  int
		ch       int
		velocity int
	}{
		{name: "channel zero", channel: 0, ch: 0x20, velocity: 0x3f},
		{name: "channel too high", channel: 17, ch: 0x20, velocity: 0x3f},
		{name: "CH negative", channel: 1, ch: -1, velocity: 0x3f},
		{name: "CH too high", channel: 1, ch: 0x80, velocity: 0x3f},
		{name: "velocity negative", channel: 1, ch: 0x20, velocity: -1},
		{name: "velocity too high", channel: 1, ch: 0x20, velocity: 0x80},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := noteOnOffSequence(tt.channel, tt.ch, tt.velocity); err == nil {
				t.Fatal("NoteOnOffSequence accepted invalid input")
			}
		})
	}
}

func TestNoteDecoderVelocityRanges(t *testing.T) {
	t.Parallel()
	tests := []struct {
		velocity byte
		wantType EventType
		wantLen  int
	}{
		{velocity: 0x00, wantLen: 0},
		{velocity: 0x01, wantType: EventUnmute, wantLen: 1},
		{velocity: 0x3f, wantType: EventUnmute, wantLen: 1},
		{velocity: 0x40, wantType: EventMute, wantLen: 1},
		{velocity: 0x7f, wantType: EventMute, wantLen: 1},
	}
	for _, tt := range tests {
		decoder, err := NewNoteDecoder(1, 0x20)
		if err != nil {
			t.Fatal(err)
		}
		events := decoder.Push([]byte{0x90, 0x20, tt.velocity})
		if len(events) != tt.wantLen {
			t.Fatalf("velocity %02X produced %d events, want %d", tt.velocity, len(events), tt.wantLen)
		}
		if tt.wantLen == 1 && events[0].Type != tt.wantType {
			t.Fatalf("velocity %02X produced type %v, want %v", tt.velocity, events[0].Type, tt.wantType)
		}
	}
}

func TestNoteDecoderIgnoresNoteOffAndFiltersTarget(t *testing.T) {
	t.Parallel()
	decoder, err := NewNoteDecoder(1, 0x20)
	if err != nil {
		t.Fatal(err)
	}
	events := decoder.Push([]byte{
		0x80, 0x20, 0x7f, // Note Off: ignored.
		0x90, 0x20, 0x00, // Note On velocity zero: ignored.
		0x91, 0x20, 0x40, // Wrong MIDI channel.
		0x90, 0x21, 0x40, // Wrong mixer CH.
		0x90, 0x20, 0x40, // Valid Mute.
	})
	if len(events) != 1 || events[0].Type != EventMute || events[0].Channel != 1 {
		t.Fatalf("unexpected events: %#v", events)
	}
}

func TestNoteDecoderHandlesFragmentedAndCoalescedInput(t *testing.T) {
	t.Parallel()
	decoder, err := NewNoteDecoder(1, 0x20)
	if err != nil {
		t.Fatal(err)
	}
	stream := []byte{
		0x90, 0x20, 0x3f, 0x90, 0x20, 0x00,
		0x90, 0x20, 0x40, 0x90, 0x20, 0x00,
	}
	var events []Event
	for _, b := range stream {
		events = append(events, decoder.Push([]byte{b})...)
	}
	if len(events) != 2 || events[0].Type != EventUnmute || events[1].Type != EventMute {
		t.Fatalf("unexpected events: %#v", events)
	}
}

func TestNoteDecoderSupportsRunningStatusAndRealTimeBytes(t *testing.T) {
	t.Parallel()
	decoder, err := NewNoteDecoder(1, 0x20)
	if err != nil {
		t.Fatal(err)
	}
	events := decoder.Push([]byte{0x90, 0xf8, 0x20, 0x01, 0x20, 0x40})
	if len(events) != 2 || events[0].Type != EventUnmute || events[1].Type != EventMute {
		t.Fatalf("unexpected events: %#v", events)
	}
}
