package app

import (
	"fmt"
	"strings"
)

const (
	// DefaultCH is Input 1 (CH=20) from Qu MIDI Protocol V1.9, section
	// "Mute control". Source: https://www.allen-heath.com/content/uploads/2023/06/Qu_MIDI_Protocol_V1.9.pdf
	DefaultCH = 0x20
)

// Config is the recorder configuration.
type Config struct {
	MIDI       MIDIConfig
	Audio      AudioConfig
	Storage    StorageConfig
	Upload     UploadConfig
	Processing ProcessingConfig
}

// MIDIConfig identifies the amidi port and the mixer target to listen to.
type MIDIConfig struct {
	// Device is the ALSA MIDI input port passed to amidi:
	// amidi -p <MIDI.Device> -d
	Device string
	// Channel is the one-based Qu MIDI channel, from 1 to 16.
	Channel int
	// CH is the mixer channel/input byte, from 0 to 127.
	CH int
}

// AudioConfig configures the ALSA arecord capture.
type AudioConfig struct {
	// Device is passed to arecord -D.
	Device string
	// Channels maps to arecord -c/--channels: 1 for mono, 2 for stereo.
	Channels int
	// SampleRate maps to arecord -r/--rate in Hz. Common values are 8000
	// (telephony), 16000 (voice), 44100 (CD), and 48000 (video/DAT).
	SampleRate int
	// SampleFormat maps to arecord -f/--format. Common values are cd, dat,
	// S16_LE, and U8; this project currently uses S24_3LE (24-bit little-endian).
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

// ProcessingConfig configures queue capacity and recording stop timeout.
type ProcessingConfig struct {
	// QueueSize is the maximum number of WAV paths waiting in the bounded
	// processing queue. It must be positive; the initial configuration uses 4.
	QueueSize int
	// StopTimeout is the maximum number of seconds to wait for arecord after
	// SIGINT before killing it. It must be positive; the initial value is 5.
	StopTimeout int
}

// Validate checks all values needed before starting system subprocesses.
func (c Config) Validate() error {
	if strings.TrimSpace(c.MIDI.Device) == "" {
		return fmt.Errorf("midi.device is required")
	}
	if c.MIDI.Channel < 1 || c.MIDI.Channel > 16 {
		return fmt.Errorf("midi.channel must be between 1 and 16")
	}
	if c.MIDI.CH < 0 || c.MIDI.CH > 0x7f {
		return fmt.Errorf("midi.CH must be between 0 and 127")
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
	if c.Processing.QueueSize <= 0 {
		return fmt.Errorf("processing.queue_size must be positive")
	}
	if c.Processing.StopTimeout <= 0 {
		return fmt.Errorf("processing.stop_timeout must be positive")
	}
	return nil
}
