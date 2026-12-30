package pipeline

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ErrClosed is returned when work is submitted after processor shutdown.
var ErrClosed = errors.New("processor is closed")

// Uploader transfers a finalized MP3. Implementations may be remote or local.
type Uploader interface {
	Upload(path string) error
}

// NoopUploader deliberately performs no network operation and keeps the MP3.
type NoopUploader struct {
	logger *log.Logger
}

// NewNoopUploader creates an uploader that only logs the retained file.
func NewNoopUploader(logger *log.Logger) *NoopUploader {
	if logger == nil {
		logger = log.Default()
	}
	return &NoopUploader{logger: logger}
}

// Upload implements Uploader.
func (u *NoopUploader) Upload(path string) error {
	u.logger.Printf("Transfert désactivé (noop) ; fichier MP3 conservé : %s", path)
	return nil
}

// Options configures a Processor.
type Options struct {
	Factory       ProcessFactory
	Uploader      Uploader
	RecordingsDir string
	QueueSize     int
	Logger        *log.Logger
}

// Processor converts WAV files asynchronously through a bounded queue.
type Processor struct {
	factory       ProcessFactory
	uploader      Uploader
	recordingsDir string
	logger        *log.Logger
	queue         chan string

	mu        sync.RWMutex
	closed    bool
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// NewProcessor creates and starts a processor with a bounded work queue.
func NewProcessor(options Options) *Processor {
	if options.Factory == nil {
		options.Factory = ExecProcessFactory{}
	}
	if options.Uploader == nil {
		options.Uploader = NewNoopUploader(options.Logger)
	}
	if options.Logger == nil {
		options.Logger = log.Default()
	}
	if options.QueueSize <= 0 {
		options.QueueSize = 4
	}
	p := &Processor{
		factory:       options.Factory,
		uploader:      options.Uploader,
		recordingsDir: options.RecordingsDir,
		logger:        options.Logger,
		queue:         make(chan string, options.QueueSize),
	}

	// processorWorkerCount is fixed because a single worker is sufficient for the
	// initial recorder and keeps resource use bounded on the Raspberry Pi.
	p.wg.Add(1)
	go p.worker()

	return p
}

// Enqueue submits a finalized WAV file for conversion and upload.
func (p *Processor) Enqueue(wavPath string) error {
	if wavPath == "" {
		return fmt.Errorf("WAV path cannot be empty")
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return ErrClosed
	}
	p.queue <- wavPath
	return nil
}

// Close stops accepting work, drains queued files, and waits for the worker.
func (p *Processor) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		close(p.queue)
		p.mu.Unlock()
		p.wg.Wait()
	})
	return nil
}

// processFile converts one WAV file to MP3, removes the WAV after successful
// conversion, and passes the final MP3 to the configured uploader.
func (p *Processor) processFile(wavPath string) error {
	if wavPath == "" {
		return fmt.Errorf("WAV path cannot be empty")
	}
	mp3Path, err := p.mp3Path(wavPath)
	if err != nil {
		return err
	}
	args := []string{
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
		"-y",
		"-i", wavPath,
		"-codec:a", "libmp3lame",
		"-b:a", "192k",
		mp3Path,
	}
	process := p.factory.New("ffmpeg", args...)
	if err := process.Start(); err != nil {
		return fmt.Errorf("start FFmpeg: %w", err)
	}
	if err := process.Wait(); err != nil {
		_ = os.Remove(mp3Path)
		return fmt.Errorf("convert %s to MP3: %w", wavPath, err)
	}
	if err := os.Remove(wavPath); err != nil {
		return fmt.Errorf("remove temporary WAV %s: %w", wavPath, err)
	}
	p.logger.Printf("Conversion MP3 terminée : %s -> %s (WAV supprimé)", wavPath, mp3Path)
	if err := p.uploader.Upload(mp3Path); err != nil {
		return fmt.Errorf("upload %s: %w", mp3Path, err)
	}
	return nil
}

func (p *Processor) mp3Path(wavPath string) (string, error) {
	extension := filepath.Ext(wavPath)
	base := strings.TrimSuffix(filepath.Base(wavPath), extension) + ".mp3"
	if p.recordingsDir == "" {
		return strings.TrimSuffix(wavPath, extension) + ".mp3", nil
	}
	if err := os.MkdirAll(p.recordingsDir, 0o755); err != nil {
		return "", fmt.Errorf("create recordings directory: %w", err)
	}
	return filepath.Join(p.recordingsDir, base), nil
}

func (p *Processor) worker() {
	defer p.wg.Done()
	for wavPath := range p.queue {
		if err := p.processFile(wavPath); err != nil {
			p.logger.Printf("Erreur de traitement de %s : %v", wavPath, err)
		}
	}
}
