package app

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"predication-recorder/internal/midi"
	"predication-recorder/internal/pipeline"
)

// State describes the current recording state.
type State uint8

const (
	StateIdle State = iota
	StateRecording
	StateStopping
)

// PostProcessor is the asynchronous part of the recording pipeline.
type PostProcessor interface {
	Enqueue(wavPath string) error
	Close() error
}

type eventDecoder interface {
	Push(data []byte) []midi.Event
}

// App coordinates MIDI events, arecord, and post-processing.
type App struct {
	cfg       Config
	factory   pipeline.ProcessFactory
	processor PostProcessor
	decoder   eventDecoder
	logger    *log.Logger

	mu         sync.Mutex
	state      State
	current    pipeline.Process
	currentWAV string
	generation uint64
	sequence   uint64
	closed     bool
	wg         sync.WaitGroup

	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error
}

// New validates configuration and creates an application controller.
func New(cfg Config, factory pipeline.ProcessFactory, processor PostProcessor) (*App, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}
	if factory == nil {
		factory = pipeline.ExecProcessFactory{}
	}
	if processor == nil {
		return nil, fmt.Errorf("post-processor is required")
	}
	decoder, err := midi.NewNoteDecoder(cfg.MIDI.Channel, cfg.MIDI.CH)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.Storage.WorkDir, 0o755); err != nil {
		return nil, fmt.Errorf("create work directory: %w", err)
	}
	if err := os.MkdirAll(cfg.Storage.RecordingsDir, 0o755); err != nil {
		return nil, fmt.Errorf("create recordings directory: %w", err)
	}
	return &App{
		cfg:       cfg,
		factory:   factory,
		processor: processor,
		decoder:   decoder,
		logger:    log.Default(),
		closeDone: make(chan struct{}),
	}, nil
}

// State returns the current controller state.
func (a *App) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

// HandleEvent applies one recognized MIDI event. It never waits for arecord or
// post-processing, so the MIDI reader can continue receiving events.
func (a *App) HandleEvent(event midi.Event) error {
	if event.Channel != 0 && event.Channel != a.cfg.MIDI.Channel {
		return nil
	}
	switch event.Type {
	case midi.EventUnmute:
		return a.startRecording()
	case midi.EventMute:
		a.stopRecording()
		return nil
	default:
		return fmt.Errorf("unknown MIDI event type %d", event.Type)
	}
}

func (a *App) startRecording() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return fmt.Errorf("application is closed")
	}
	if a.state == StateRecording {
		a.logger.Printf("Unmute ignoré : un enregistrement est déjà actif")
		return nil
	}

	a.generation++
	generation := a.generation
	a.sequence++
	filename := fmt.Sprintf("rec_%s_%06d.wav",
		time.Now().UTC().Format("20060102_150405_000000000"), a.sequence)
	wavPath := filepath.Join(a.cfg.Storage.WorkDir, filename)
	args := []string{
		"-D", a.cfg.Audio.Device,
		"-f", a.cfg.Audio.SampleFormat,
		"-r", strconv.Itoa(a.cfg.Audio.SampleRate),
		"-c", strconv.Itoa(a.cfg.Audio.Channels),
		"-t", "wav",
		wavPath,
	}
	process := a.factory.New("arecord", args...)
	if err := process.Start(); err != nil {
		if a.generation == generation {
			a.state = StateIdle
		}
		return fmt.Errorf("start arecord: %w", err)
	}
	a.state = StateRecording
	a.current = process
	a.currentWAV = wavPath
	a.logger.Printf("Unmute détecté : enregistrement vers %s", wavPath)
	return nil
}

func (a *App) stopRecording() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopRecordingLocked()
}

// stopRecordingLocked starts finalization in a goroutine. The caller must hold
// a.mu. A newer Unmute increments generation, so an older finalizer cannot
// accidentally change the state of the new recording.
func (a *App) stopRecordingLocked() {
	if a.state != StateRecording || a.current == nil {
		return
	}
	process := a.current
	wavPath := a.currentWAV
	a.current = nil
	a.currentWAV = ""
	a.state = StateStopping
	a.generation++
	generation := a.generation
	a.wg.Add(1)
	go a.finalize(process, wavPath, generation)
	a.logger.Printf("Mute détecté : finalisation de %s", wavPath)
}

func (a *App) finalize(process pipeline.Process, wavPath string, generation uint64) {
	defer a.wg.Done()
	signalErr := process.Signal(os.Interrupt)
	if signalErr != nil {
		a.logger.Printf("Erreur du signal d'interruption pour %s : %v", wavPath, signalErr)
	}

	waitCh := make(chan error, 1)
	go func() { waitCh <- process.Wait() }()
	timer := time.NewTimer(time.Duration(a.cfg.Processing.StopTimeout) * time.Second)
	defer timer.Stop()
	var err error
	select {
	case err = <-waitCh:
	case <-timer.C:
		a.logger.Printf("Délai d'arrêt dépassé pour %s ; kill de arecord", wavPath)
		_ = process.Kill()
		err = <-waitCh
	}
	if err != nil {
		// alsa-utils arecord can exit with a non-zero status after handling
		// SIGINT even when the WAV header was finalized correctly. Only a
		// readable, finalized WAV is accepted in that case.
		if signalErr != nil || !isFinalizedWAV(wavPath) {
			a.logger.Printf("Erreur d'arrêt de arecord pour %s : %v", wavPath, err)
			a.finishGeneration(generation)
			return
		}
		a.logger.Printf("arecord interrompu pour %s (statut %v) ; WAV finalisé", wavPath, err)
	}
	if err := a.processor.Enqueue(wavPath); err != nil {
		a.logger.Printf("Erreur de mise en file de %s : %v", wavPath, err)
	}
	a.finishGeneration(generation)
}

// isFinalizedWAV reports whether arecord wrote a complete RIFF/WAVE header
// with a non-empty data chunk.
func isFinalizedWAV(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil || len(data) < 44 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return false
	}
	for offset := 12; offset+8 <= len(data); {
		id := string(data[offset : offset+4])
		size := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		body := offset + 8
		if body+size > len(data) {
			return false
		}
		if id == "data" && size > 0 {
			return true
		}
		offset = body + size + size%2
	}
	return false
}

func (a *App) finishGeneration(generation uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.generation == generation && a.state == StateStopping {
		a.state = StateIdle
	}
}

// Run listens to amidi until the process exits or the context is cancelled.
func (a *App) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	amidi := a.factory.New("amidi", "-p", a.cfg.MIDI.Device, "-d")
	stdout, err := amidi.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open amidi output: %w", err)
	}
	if err := amidi.Start(); err != nil {
		return fmt.Errorf("start amidi: %w", err)
	}

	amidiDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = amidi.Signal(os.Interrupt)
		case <-amidiDone:
		}
	}()
	defer close(amidiDone)

	a.logger.Printf("En attente des commandes Mute/Unmute de la Qu-16...")
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 1024), 64*1024)
	for scanner.Scan() {
		data, err := midi.ParseAmidiLine(scanner.Text())
		if err != nil {
			a.logger.Printf("Ligne MIDI ignorée : %v", err)
			continue
		}
		if len(data) == 0 {
			continue
		}
		for _, event := range a.decoder.Push(data) {
			if err := a.HandleEvent(event); err != nil {
				a.logger.Printf("Erreur de traitement de l'événement MIDI : %v", err)
			}
		}
	}
	scanErr := scanner.Err()
	if scanErr != nil || ctx.Err() != nil {
		_ = amidi.Signal(os.Interrupt)
	}
	waitErr := amidi.Wait()
	if scanErr != nil {
		return fmt.Errorf("read amidi output: %w", scanErr)
	}
	if ctx.Err() != nil {
		return nil
	}
	if waitErr != nil {
		return fmt.Errorf("amidi exited: %w", waitErr)
	}
	return nil
}

// Close stops an active capture, waits for finalizers, and drains the processor.
func (a *App) Close() error {
	a.closeOnce.Do(func() {
		a.mu.Lock()
		a.closed = true
		a.stopRecordingLocked()
		a.mu.Unlock()
		a.wg.Wait()
		a.closeErr = a.processor.Close()
		close(a.closeDone)
	})
	<-a.closeDone
	return a.closeErr
}
