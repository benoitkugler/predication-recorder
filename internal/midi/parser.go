// Package midi decodes the textual output of amidi and recognizes configured
// MIDI sequences without depending on line boundaries.
package midi

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"
)

// EventType identifies a configured console event.
type EventType uint8

const (
	EventUnmute EventType = iota
	EventMute
)

// Event is a recognized Unmute or Mute event. Channel is one-based for a MIDI
// channel voice status; it is zero for other status bytes.
type Event struct {
	Type    EventType
	Channel int
}

// Matcher recognizes two byte sequences in a continuous stream. Its buffer is
// private to the caller and must not be used concurrently.
type Matcher struct {
	unmute []byte
	mute   []byte
	buffer []byte
}

// NewMatcher creates a stream matcher from hexadecimal MIDI sequences.
func NewMatcher(unmuteHex, muteHex string) (*Matcher, error) {
	unmute, err := ParseHex(unmuteHex)
	if err != nil {
		return nil, fmt.Errorf("invalid unmute sequence: %w", err)
	}
	mute, err := ParseHex(muteHex)
	if err != nil {
		return nil, fmt.Errorf("invalid mute sequence: %w", err)
	}
	if len(unmute) == 0 || len(mute) == 0 {
		return nil, fmt.Errorf("MIDI sequences cannot be empty")
	}
	if bytes.Equal(unmute, mute) {
		return nil, fmt.Errorf("unmute and mute sequences must differ")
	}
	return &Matcher{unmute: unmute, mute: mute}, nil
}

// ParseHex parses spaced, comma-separated, or continuous hexadecimal bytes.
// Both "B0 63 00" and "B0630000" forms are accepted, as are 0x-prefixed bytes.
func ParseHex(input string) ([]byte, error) {
	input = strings.ReplaceAll(input, ",", " ")
	fields := strings.FieldsFunc(input, func(r rune) bool {
		return unicode.IsSpace(r)
	})
	if len(fields) == 0 {
		return nil, fmt.Errorf("no hexadecimal bytes")
	}

	var result []byte
	for _, field := range fields {
		field = strings.Trim(field, "[]()")
		field = strings.TrimPrefix(field, "0x")
		field = strings.TrimPrefix(field, "0X")
		if len(field) == 0 {
			return nil, fmt.Errorf("empty hexadecimal byte")
		}
		if len(field)%2 != 0 {
			return nil, fmt.Errorf("invalid hexadecimal byte %q", field)
		}
		decoded, err := hex.DecodeString(field)
		if err != nil {
			return nil, fmt.Errorf("invalid hexadecimal byte %q: %w", field, err)
		}
		result = append(result, decoded...)
	}
	return result, nil
}

// ParseAmidiLine extracts MIDI bytes from one line of amidi -d output. Common
// timestamp fields are ignored; malformed non-timestamp fields are reported.
func ParseAmidiLine(line string) ([]byte, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, nil
	}
	line = strings.ReplaceAll(line, ",", " ")
	fields := strings.Fields(line)
	hexFields := make([]string, 0, len(fields))
	for _, field := range fields {
		// amidi versions may prefix dumps with a timestamp such as
		// 00:00:00.000 or [00:00:00].
		if strings.Contains(field, ":") {
			continue
		}
		hexFields = append(hexFields, field)
	}
	if len(hexFields) == 0 {
		return nil, nil
	}
	return ParseHex(strings.Join(hexFields, " "))
}

// Push adds bytes to the stream and returns all complete events recognized.
// Incomplete trailing sequences are retained for the next call.
func (m *Matcher) Push(data []byte) []Event {
	if len(data) == 0 {
		return nil
	}
	m.buffer = append(m.buffer, data...)
	var events []Event

	for len(m.buffer) > 0 {
		unmuteIndex := bytes.Index(m.buffer, m.unmute)
		muteIndex := bytes.Index(m.buffer, m.mute)
		eventType := EventUnmute
		sequence := m.unmute

		var index int
		switch {
		case unmuteIndex < 0 && muteIndex < 0:
			m.retainPrefix()
			return events
		case muteIndex >= 0 && (unmuteIndex < 0 || muteIndex < unmuteIndex):
			index = muteIndex
			eventType = EventMute
			sequence = m.mute
		case unmuteIndex >= 0:
			index = unmuteIndex
		default:
			index = muteIndex
			eventType = EventMute
			sequence = m.mute
		}

		if index > 0 {
			m.buffer = m.buffer[index:]
		}
		events = append(events, Event{
			Type:    eventType,
			Channel: channelFromStatus(sequence[0]),
		})
		m.buffer = m.buffer[len(sequence):]
	}
	return events
}

// retainPrefix keeps only a suffix that can still become a configured sequence.
func (m *Matcher) retainPrefix() {
	maxLength := min(len(m.buffer), max(len(m.mute), len(m.unmute)))
	for length := maxLength; length > 0; length-- {
		suffix := m.buffer[len(m.buffer)-length:]
		if bytes.HasPrefix(m.unmute, suffix) || bytes.HasPrefix(m.mute, suffix) {
			copy(m.buffer, suffix)
			m.buffer = m.buffer[:length]
			return
		}
	}
	m.buffer = nil
}

func channelFromStatus(status byte) int {
	switch status & 0xf0 {
	case 0x80, 0x90, 0xa0, 0xb0, 0xc0, 0xd0, 0xe0:
		return int(status&0x0f) + 1
	default:
		return 0
	}
}
