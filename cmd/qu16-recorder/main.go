package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"predication-recorder/internal/app"
	"predication-recorder/internal/pipeline"
)

func main() {
	// This struct literal is the initial configuration source. Its values are
	// compiled into the executable; no runtime configuration file is required.
	// A systemd unit can provide overrides later without restoring JSON loading.
	cfg := app.Config{
		MIDI: app.MIDIConfig{
			Device:  "hw:CARD=Qu16,DEV=0",
			Channel: 1,
			CH:      app.DefaultCH,
		},
		Audio: app.AudioConfig{
			Device:       "hw:CARD=Qu16,DEV=0",
			Channels:     2,
			SampleRate:   16000,
			SampleFormat: "S24_3LE",
		},
		Storage: app.StorageConfig{
			RecordingsDir: "recordings",
			WorkDir:       "work",
		},
		Upload: app.UploadConfig{Backend: "noop"},
		Processing: app.ProcessingConfig{
			QueueSize:   4,
			StopTimeout: 5,
		},
	}
	cfg, err := configFromEnv(cfg)
	if err != nil {
		log.Printf("Erreur fatale : %v", err)
		os.Exit(1)
	}
	if err := run(cfg); err != nil {
		log.Printf("Erreur fatale : %v", err)
		os.Exit(1)
	}
}

// configFromEnv applies optional overrides to the compiled configuration. This
// allows running the final binary against simulated ALSA devices without
// recompiling; all values remain subject to Config.Validate.
func configFromEnv(cfg app.Config) (app.Config, error) {
	if v := os.Getenv("QU16_MIDI_DEVICE"); v != "" {
		cfg.MIDI.Device = v
	}
	if v := os.Getenv("QU16_AUDIO_DEVICE"); v != "" {
		cfg.Audio.Device = v
	}
	if v := os.Getenv("QU16_RECORDINGS_DIR"); v != "" {
		cfg.Storage.RecordingsDir = v
	}
	if v := os.Getenv("QU16_WORK_DIR"); v != "" {
		cfg.Storage.WorkDir = v
	}
	if v := os.Getenv("QU16_SAMPLE_RATE"); v != "" {
		rate, err := strconv.Atoi(v)
		if err != nil {
			return cfg, fmt.Errorf("invalid QU16_SAMPLE_RATE %q: %w", v, err)
		}
		cfg.Audio.SampleRate = rate
	}
	return cfg, nil
}

func run(cfg app.Config) error {
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	factory := pipeline.ExecProcessFactory{}
	var uploader pipeline.Uploader
	switch cfg.Upload.Backend {
	case "noop":
		uploader = pipeline.NewNoopUploader(log.Default())
	default:
		return fmt.Errorf("upload backend %q is not implemented", cfg.Upload.Backend)
	}
	processor := pipeline.NewProcessor(pipeline.Options{
		Factory:       factory,
		Uploader:      uploader,
		RecordingsDir: cfg.Storage.RecordingsDir,
		QueueSize:     cfg.Processing.QueueSize,
		Logger:        log.Default(),
	})
	application, err := app.New(cfg, factory, processor)
	if err != nil {
		_ = processor.Close()
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runErr := application.Run(ctx)
	closeErr := application.Close()
	if runErr != nil {
		return runErr
	}
	return closeErr
}
