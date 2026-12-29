package pipeline

import (
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type fakeProcess struct {
	startErr error
	waitErr  error
	onStart  func()
}

func (p *fakeProcess) Start() error {
	if p.onStart != nil {
		p.onStart()
	}
	return p.startErr
}
func (p *fakeProcess) Wait() error            { return p.waitErr }
func (p *fakeProcess) Signal(os.Signal) error { return nil }
func (p *fakeProcess) Kill() error            { return nil }
func (p *fakeProcess) StdoutPipe() (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

type fakeFactory struct {
	mu      sync.Mutex
	names   []string
	newFunc func(name string, args ...string) Process
}

func (f *fakeFactory) New(name string, args ...string) Process {
	f.mu.Lock()
	f.names = append(f.names, name)
	f.mu.Unlock()
	if f.newFunc != nil {
		return f.newFunc(name, args...)
	}
	return &fakeProcess{}
}

type recordingUploader struct {
	mu    sync.Mutex
	paths []string
}

func (u *recordingUploader) Upload(path string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.paths = append(u.paths, path)
	return nil
}

func TestProcessFileConvertsRemovesWAVAndUploads(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()
	recordingsDir := t.TempDir()
	wavPath := filepath.Join(workDir, "rec.wav")
	if err := os.WriteFile(wavPath, []byte("wav"), 0o644); err != nil {
		t.Fatal(err)
	}
	factory := &fakeFactory{newFunc: func(name string, args ...string) Process {
		if name != "ffmpeg" {
			t.Fatalf("unexpected executable %q", name)
		}
		output := args[len(args)-1]
		return &fakeProcess{onStart: func() {
			if err := os.WriteFile(output, []byte("mp3"), 0o644); err != nil {
				t.Errorf("create fake MP3: %v", err)
			}
		}}
	}}
	uploader := &recordingUploader{}
	processor := NewProcessor(Options{
		Factory:       factory,
		Uploader:      uploader,
		RecordingsDir: recordingsDir,
		Logger:        log.New(io.Discard, "", 0),
	})
	defer processor.Close()

	if err := processor.ProcessFile(wavPath); err != nil {
		t.Fatalf("ProcessFile returned error: %v", err)
	}
	if _, err := os.Stat(wavPath); !os.IsNotExist(err) {
		t.Fatalf("WAV still exists or stat failed unexpectedly: %v", err)
	}
	mp3Path := filepath.Join(recordingsDir, "rec.mp3")
	if _, err := os.Stat(mp3Path); err != nil {
		t.Fatalf("MP3 was not created: %v", err)
	}
	if len(uploader.paths) != 1 || uploader.paths[0] != mp3Path {
		t.Fatalf("unexpected uploads: %#v", uploader.paths)
	}
}

func TestProcessFileKeepsWAVWhenFFmpegFails(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()
	wavPath := filepath.Join(workDir, "rec.wav")
	if err := os.WriteFile(wavPath, []byte("wav"), 0o644); err != nil {
		t.Fatal(err)
	}
	factory := &fakeFactory{newFunc: func(name string, args ...string) Process {
		return &fakeProcess{waitErr: errors.New("ffmpeg failed")}
	}}
	processor := NewProcessor(Options{
		Factory:  factory,
		Uploader: &recordingUploader{},
		Logger:   log.New(io.Discard, "", 0),
	})
	defer processor.Close()

	if err := processor.ProcessFile(wavPath); err == nil {
		t.Fatal("ProcessFile succeeded despite FFmpeg failure")
	}
	if _, err := os.Stat(wavPath); err != nil {
		t.Fatalf("WAV was removed after failed conversion: %v", err)
	}
}

func TestProcessorDrainsQueueOnClose(t *testing.T) {
	t.Parallel()
	workDir := t.TempDir()
	recordingsDir := t.TempDir()
	wavPath := filepath.Join(workDir, "queued.wav")
	if err := os.WriteFile(wavPath, []byte("wav"), 0o644); err != nil {
		t.Fatal(err)
	}
	factory := &fakeFactory{newFunc: func(name string, args ...string) Process {
		output := args[len(args)-1]
		return &fakeProcess{onStart: func() {
			_ = os.WriteFile(output, []byte("mp3"), 0o644)
		}}
	}}
	processor := NewProcessor(Options{
		Factory:       factory,
		Uploader:      &recordingUploader{},
		RecordingsDir: recordingsDir,
		QueueSize:     1,
		Logger:        log.New(io.Discard, "", 0),
	})
	if err := processor.Enqueue(wavPath); err != nil {
		t.Fatal(err)
	}
	if err := processor.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(recordingsDir, "queued.mp3")); err != nil {
		t.Fatalf("queued file was not processed: %v", err)
	}
	if err := processor.Enqueue(wavPath); !errors.Is(err, ErrClosed) {
		t.Fatalf("Enqueue after Close returned %v, want ErrClosed", err)
	}
}
