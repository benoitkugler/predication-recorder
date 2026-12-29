package midi

import "fmt"

const (
	// MuteOffVelocity is the canonical Note On velocity for Mute off/Unmute.
	MuteOffVelocity = 0x3f
	// MuteOnVelocity is the canonical Note On velocity for Mute on/Mute.
	MuteOnVelocity = 0x7f
)

// ValidateNoteTarget checks the MIDI channel and mixer channel/input byte.
func ValidateNoteTarget(channel, ch int) error {
	if channel < 1 || channel > 16 {
		return fmt.Errorf("MIDI channel must be between 1 and 16")
	}
	if ch < 0 || ch > 0x7f {
		return fmt.Errorf("mixer CH must be between 0 and 127")
	}
	return nil
}

// NoteDecoder incrementally decodes Qu Mute Note On messages. It supports
// running status and ignores Note Off, velocity zero, and other MIDI messages.
type NoteDecoder struct {
	channel       int
	ch            int
	runningStatus byte
	data          []byte
}

// NewNoteDecoder creates a decoder for one MIDI channel and mixer CH target.
func NewNoteDecoder(channel, ch int) (*NoteDecoder, error) {
	if err := ValidateNoteTarget(channel, ch); err != nil {
		return nil, err
	}
	return &NoteDecoder{channel: channel, ch: ch}, nil
}

// Push consumes a chunk of raw MIDI bytes and returns recognized events.
func (d *NoteDecoder) Push(data []byte) []Event {
	var events []Event
	for _, b := range data {
		if b&0x80 != 0 {
			switch {
			case b >= 0xf8:
				// Real-time messages may appear between any other bytes and
				// do not cancel running status or a partial message.
				continue
			case b <= 0xef:
				d.runningStatus = b
				d.data = d.data[:0]
			default:
				// System common messages cancel running status. Their data
				// bytes are ignored until another status arrives.
				d.runningStatus = 0
				d.data = d.data[:0]
			}
			continue
		}

		if d.runningStatus == 0 {
			continue
		}
		d.data = append(d.data, b)
		if len(d.data) < midiDataLength(d.runningStatus) {
			continue
		}
		status := d.runningStatus
		message := append([]byte(nil), d.data...)
		d.data = d.data[:0]
		d.handleMessage(status, message, &events)
	}
	return events
}

func (d *NoteDecoder) handleMessage(status byte, data []byte, events *[]Event) {
	if len(data) != 2 || status&0xf0 != 0x90 {
		return // Note Off and all non-Note-On messages are ignored.
	}
	if int(status&0x0f)+1 != d.channel || int(data[0]) != d.ch {
		return
	}
	velocity := data[1]
	if velocity == 0 {
		return
	}
	eventType := EventUnmute
	if velocity >= 0x40 {
		eventType = EventMute
	}
	*events = append(*events, Event{Type: eventType, Channel: d.channel})
}

func midiDataLength(status byte) int {
	switch status & 0xf0 {
	case 0x80, 0x90, 0xa0, 0xb0, 0xe0:
		return 2
	case 0xc0, 0xd0:
		return 1
	default:
		return 0
	}
}
