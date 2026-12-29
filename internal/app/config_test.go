package app

import "testing"

// defaultConfig is a test fixture, not part of the production API.
var defaultConfig = Config{
	MIDI: MIDIConfig{
		Device:  "hw:CARD=Qu16,DEV=0",
		Channel: 1,
		Unmute:  DefaultUnmute,
		Mute:    DefaultMute,
	},
	Audio: AudioConfig{
		Device:       "hw:CARD=Qu16,DEV=0",
		Channels:     2,
		SampleRate:   48000,
		SampleFormat: "S24_3LE",
	},
	Storage: StorageConfig{
		RecordingsDir: "recordings",
		WorkDir:       "work",
	},
	Upload: UploadConfig{Backend: "noop"},
	Processing: ProcessingConfig{
		Workers:     1,
		QueueSize:   4,
		StopTimeout: 5,
	},
}

func TestDefaultFixtureIsValid(t *testing.T) {
	t.Parallel()
	if err := defaultConfig.Validate(); err != nil {
		t.Fatalf("default configuration fixture is invalid: %v", err)
	}
}

func TestConfigValidateRejectsIncompleteConfiguration(t *testing.T) {
	t.Parallel()
	if err := (Config{}).Validate(); err == nil {
		t.Fatal("Validate accepted an incomplete configuration")
	}
}

func TestConfigValidateRejectsUnsupportedBackend(t *testing.T) {
	t.Parallel()
	cfg := defaultConfig
	cfg.Upload.Backend = "sftp"
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate accepted an unsupported backend")
	}
}
