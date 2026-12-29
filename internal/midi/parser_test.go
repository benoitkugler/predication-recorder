package midi

import (
	"bytes"
	"testing"
)

const (
	testUnmute = "B0 63 00 B0 62 00 B0 06 00"
	testMute   = "B0 63 00 B0 62 00 B0 06 01"
)

func TestParseHexForms(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		"B0 63 00 B0 62 00 B0 06 00",
		"B0,63,00,B0,62,00,B0,06,00",
		"B0630000B0620000B0060000",
		"0xB0 0x63 0x00",
	} {
		got, err := ParseHex(input)
		if err != nil {
			t.Fatalf("ParseHex(%q) returned error: %v", input, err)
		}
		if len(got) == 0 {
			t.Fatalf("ParseHex(%q) returned no bytes", input)
		}
	}
	if _, err := ParseHex("B0 6"); err == nil {
		t.Fatal("ParseHex accepted an odd-length byte")
	}
	if _, err := ParseHex("not hex"); err == nil {
		t.Fatal("ParseHex accepted invalid input")
	}
}

func TestParseAmidiLineWithTimestamp(t *testing.T) {
	t.Parallel()
	got, err := ParseAmidiLine("00:00:00.000 B0 63 00 B0 62 00 B0 06 00")
	if err != nil {
		t.Fatalf("ParseAmidiLine returned error: %v", err)
	}
	want, _ := ParseHex(testUnmute)
	if !bytes.Equal(got, want) {
		t.Fatalf("got % X, want % X", got, want)
	}
}

func TestMatcherHandlesEveryByteBoundary(t *testing.T) {
	t.Parallel()
	matcher, err := NewMatcher(testUnmute, testMute)
	if err != nil {
		t.Fatal(err)
	}
	unmute, _ := ParseHex(testUnmute)
	mute, _ := ParseHex(testMute)
	stream := append(append([]byte{}, unmute...), mute...)

	var events []Event
	for _, b := range stream {
		events = append(events, matcher.Push([]byte{b})...)
	}
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2: %#v", len(events), events)
	}
	if events[0].Type != EventUnmute || events[1].Type != EventMute {
		t.Fatalf("unexpected events: %#v", events)
	}
	if events[0].Channel != 1 || events[1].Channel != 1 {
		t.Fatalf("unexpected channels: %#v", events)
	}
}

func TestMatcherHandlesNoiseAndCoalescedEvents(t *testing.T) {
	t.Parallel()
	matcher, err := NewMatcher(testUnmute, testMute)
	if err != nil {
		t.Fatal(err)
	}
	unmute, _ := ParseHex(testUnmute)
	mute, _ := ParseHex(testMute)
	stream := []byte{0x90, 0x40, 0x7f, 0x00}
	stream = append(stream, unmute...)
	stream = append(stream, mute...)
	stream = append(stream, unmute...)

	events := matcher.Push(stream)
	if len(events) != 3 {
		t.Fatalf("got %d events, want 3: %#v", len(events), events)
	}
	if events[0].Type != EventUnmute || events[1].Type != EventMute || events[2].Type != EventUnmute {
		t.Fatalf("unexpected event order: %#v", events)
	}
}

func TestMatcherDiscardsLargeNoiseBuffer(t *testing.T) {
	t.Parallel()
	matcher, err := NewMatcher(testUnmute, testMute)
	if err != nil {
		t.Fatal(err)
	}
	if events := matcher.Push(bytes.Repeat([]byte{0x7f}, 4096)); len(events) != 0 {
		t.Fatalf("unexpected events for noise: %#v", events)
	}
	unmute, _ := ParseHex(testUnmute)
	events := matcher.Push(unmute)
	if len(events) != 1 || events[0].Type != EventUnmute {
		t.Fatalf("sequence after noise was not recognized: %#v", events)
	}
}

func TestMatcherReportsChannel(t *testing.T) {
	t.Parallel()
	matcher, err := NewMatcher("B1 63 00 B1 62 00 B1 06 00", testMute)
	if err != nil {
		t.Fatal(err)
	}
	sequence, _ := ParseHex("B1 63 00 B1 62 00 B1 06 00")
	events := matcher.Push(sequence)
	if len(events) != 1 || events[0].Channel != 2 {
		t.Fatalf("unexpected events: %#v", events)
	}
}
