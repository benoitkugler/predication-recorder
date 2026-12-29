package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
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
			Unmute:  app.DefaultUnmute,
			Mute:    app.DefaultMute,
		},
		Audio: app.AudioConfig{
			Device:       "hw:CARD=Qu16,DEV=0",
			Channels:     2,
			SampleRate:   48000,
			SampleFormat: "S24_3LE",
		},
		Storage: app.StorageConfig{
			RecordingsDir: "recordings",
			WorkDir:       "work",
		},
		Upload: app.UploadConfig{Backend: "noop"},
		Processing: app.ProcessingConfig{
			Workers:     1,
			QueueSize:   4,
			StopTimeout: 5,
		},
	}
	if err := run(cfg); err != nil {
		log.Printf("Erreur fatale : %v", err)
		os.Exit(1)
	}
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
		Workers:       cfg.Processing.Workers,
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
