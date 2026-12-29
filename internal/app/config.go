package app

import (
	"fmt"
	"strings"

	"predication-recorder/internal/midi"
)

const (
	// DefaultUnmute is copied from unmuteHex in the draft Go code supplied with
	// the product description. The draft labels it as an example for Input 1 (00)
	// on MIDI channel 1 (B0). It has not been validated against a physical Qu-16.
	DefaultUnmute = "B0 63 00 B0 62 00 B0 06 00"
	// DefaultMute is copied from muteHex in the same draft, with the same Input 1
	// and MIDI channel 1 example label and the same hardware-validation caveat.
	DefaultMute = "B0 63 00 B0 62 00 B0 06 01"
)

// Config is the recorder configuration.
type Config struct {
	MIDI       MIDIConfig
	Audio      AudioConfig
	Storage    StorageConfig
	Upload     UploadConfig
	Processing ProcessingConfig
}

// MIDIConfig identifies the amidi port and exact Unmute/Mute byte sequences.
type MIDIConfig struct {
	Device string
	// Channel is one-based. Zero disables channel filtering.
	Channel int
	Unmute  string
	Mute    string
}

// AudioConfig configures the ALSA arecord capture.
type AudioConfig struct {
	Device       string
	Channels     int
	SampleRate   int
	SampleFormat string
}

// StorageConfig separates temporary WAVs from retained MP3 files.
type StorageConfig struct {
	RecordingsDir string
	WorkDir       string
}

// UploadConfig selects the transfer backend. Only noop is implemented initially.
type UploadConfig struct {
	Backend string
}

// ProcessingConfig configures workers, queue capacity, and recording stop timeout.
type ProcessingConfig struct {
	Workers     int
	QueueSize   int
	StopTimeout int // seconds
}

// Validate checks all values needed before starting system subprocesses.
func (c Config) Validate() error {
	if strings.TrimSpace(c.MIDI.Device) == "" {
		return fmt.Errorf("midi.device is required")
	}
	if c.MIDI.Channel < 0 || c.MIDI.Channel > 16 {
		return fmt.Errorf("midi.channel must be between 0 and 16")
	}
	unmute, err := midi.ParseHex(c.MIDI.Unmute)
	if err != nil || len(unmute) == 0 {
		return fmt.Errorf("midi.unmute is invalid: %v", err)
	}
	mute, err := midi.ParseHex(c.MIDI.Mute)
	if err != nil || len(mute) == 0 {
		return fmt.Errorf("midi.mute is invalid: %v", err)
	}
	if string(unmute) == string(mute) {
		return fmt.Errorf("midi.unmute and midi.mute must differ")
	}
	if strings.TrimSpace(c.Audio.Device) == "" {
		return fmt.Errorf("audio.device is required")
	}
	if c.Audio.Channels <= 0 {
		return fmt.Errorf("audio.channels must be positive")
	}
	if c.Audio.SampleRate <= 0 {
		return fmt.Errorf("audio.sample_rate must be positive")
	}
	if strings.TrimSpace(c.Audio.SampleFormat) == "" {
		return fmt.Errorf("audio.sample_format is required")
	}
	if strings.TrimSpace(c.Storage.RecordingsDir) == "" {
		return fmt.Errorf("storage.recordings_dir is required")
	}
	if strings.TrimSpace(c.Storage.WorkDir) == "" {
		return fmt.Errorf("storage.work_dir is required")
	}
	if c.Upload.Backend != "noop" {
		return fmt.Errorf("upload.backend %q is not supported yet; use noop", c.Upload.Backend)
	}
	if c.Processing.Workers <= 0 {
		return fmt.Errorf("processing.workers must be positive")
	}
	if c.Processing.QueueSize <= 0 {
		return fmt.Errorf("processing.queue_size must be positive")
	}
	if c.Processing.StopTimeout <= 0 {
		return fmt.Errorf("processing.stop_timeout must be positive")
	}
	return nil
}
