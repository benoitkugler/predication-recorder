package app

import "testing"

// defaultConfig is a test fixture, not part of the production API.
var defaultConfig = Config{
	MIDI: MIDIConfig{
		Device:  "hw:CARD=Qu16,DEV=0",
		Channel: 1,
		CH:      DefaultCH,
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

func TestConfigValidateRejectsInvalidMidiTarget(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		channel int
		ch      int
	}{
		{name: "channel zero", channel: 0, ch: DefaultCH},
		{name: "channel too high", channel: 17, ch: DefaultCH},
		{name: "CH negative", channel: 1, ch: -1},
		{name: "CH too high", channel: 1, ch: 0x80},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := defaultConfig
			cfg.MIDI.Channel = tt.channel
			cfg.MIDI.CH = tt.ch
			if err := cfg.Validate(); err == nil {
				t.Fatal("Validate accepted an invalid MIDI target")
			}
		})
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
