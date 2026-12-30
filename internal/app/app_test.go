package app

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"predication-recorder/internal/midi"
	"predication-recorder/internal/pipeline"
)

type fakeProcess struct {
	startErr    error
	waitErr     error
	onStart     func()
	started     chan struct{}
	waitStarted chan struct{}
	releaseWait chan struct{}
	signals     chan os.Signal
	startOnce   sync.Once
	waitOnce    sync.Once
}

func (p *fakeProcess) Start() error {
	if p.started != nil {
		p.startOnce.Do(func() { close(p.started) })
	}
	if p.onStart != nil {
		p.onStart()
	}
	return p.startErr
}

func (p *fakeProcess) Wait() error {
	if p.waitStarted != nil {
		p.waitOnce.Do(func() { close(p.waitStarted) })
	}
	if p.releaseWait != nil {
		<-p.releaseWait
	}
	return p.waitErr
}

func (p *fakeProcess) Signal(signal os.Signal) error {
	if p.signals != nil {
		p.signals <- signal
	}
	return nil
}

func (p *fakeProcess) Kill() error { return nil }

func (p *fakeProcess) StdoutPipe() (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

type fakeFactory struct {
	mu      sync.Mutex
	names   []string
	newFunc func(name string, args ...string) pipeline.Process
}

func (f *fakeFactory) New(name string, args ...string) pipeline.Process {
	f.mu.Lock()
	f.names = append(f.names, name)
	f.mu.Unlock()
	if f.newFunc != nil {
		return f.newFunc(name, args...)
	}
	return &fakeProcess{}
}

type fakePostProcessor struct {
	enqueued chan string
	closed   bool
	mu       sync.Mutex
}

func (p *fakePostProcessor) Enqueue(path string) error {
	p.enqueued <- path
	return nil
}

func (p *fakePostProcessor) Close() error {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	return nil
}

func testConfig(t *testing.T) Config {
	t.Helper()
	cfg := defaultConfig
	cfg.Storage.WorkDir = t.TempDir()
	cfg.Storage.RecordingsDir = t.TempDir()
	cfg.Processing.StopTimeout = 1
	return cfg
}

func waitForSignal(t *testing.T, ch <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", description)
	}
}

func TestMuteFinalizesAsynchronously(t *testing.T) {
	cfg := testConfig(t)
	process := &fakeProcess{
		waitStarted: make(chan struct{}),
		releaseWait: make(chan struct{}),
		signals:     make(chan os.Signal, 1),
	}
	factory := &fakeFactory{newFunc: func(name string, args ...string) pipeline.Process {
		if name == "arecord" {
			return process
		}
		return &fakeProcess{}
	}}
	postProcessor := &fakePostProcessor{enqueued: make(chan string, 1)}
	application, err := New(cfg, factory, postProcessor)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.HandleEvent(midi.Event{Type: midi.EventUnmute, Channel: 1}); err != nil {
		t.Fatal(err)
	}
	if application.State() != StateRecording {
		t.Fatalf("state after Unmute = %v, want recording", application.State())
	}
	if err := application.HandleEvent(midi.Event{Type: midi.EventMute, Channel: 1}); err != nil {
		t.Fatal(err)
	}
	if application.State() != StateStopping {
		t.Fatalf("state after Mute = %v, want stopping", application.State())
	}
	waitForSignal(t, process.waitStarted, "arecord Wait")
	select {
	case signal := <-process.signals:
		if signal != os.Interrupt {
			t.Fatalf("signal = %v, want os.Interrupt", signal)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("arecord did not receive interrupt")
	}
	close(process.releaseWait)
	select {
	case path := <-postProcessor.enqueued:
		if path == "" {
			t.Fatal("empty WAV path enqueued")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WAV was not enqueued")
	}
	waitForSignal(t, func() <-chan struct{} {
		ch := make(chan struct{})
		go func() {
			for application.State() != StateIdle {
				time.Sleep(time.Millisecond)
			}
			close(ch)
		}()
		return ch
	}(), "idle state")
	if err := application.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestNewUnmuteCanStartWhilePreviousRecordingStops(t *testing.T) {
	cfg := testConfig(t)
	first := &fakeProcess{
		waitStarted: make(chan struct{}),
		releaseWait: make(chan struct{}),
	}
	second := &fakeProcess{}
	var mu sync.Mutex
	arecordCount := 0
	factory := &fakeFactory{newFunc: func(name string, args ...string) pipeline.Process {
		if name != "arecord" {
			return &fakeProcess{}
		}
		mu.Lock()
		defer mu.Unlock()
		arecordCount++
		if arecordCount == 1 {
			return first
		}
		return second
	}}
	postProcessor := &fakePostProcessor{enqueued: make(chan string, 2)}
	application, err := New(cfg, factory, postProcessor)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.HandleEvent(midi.Event{Type: midi.EventUnmute, Channel: 1}); err != nil {
		t.Fatal(err)
	}
	if err := application.HandleEvent(midi.Event{Type: midi.EventMute, Channel: 1}); err != nil {
		t.Fatal(err)
	}
	waitForSignal(t, first.waitStarted, "first arecord Wait")
	if err := application.HandleEvent(midi.Event{Type: midi.EventUnmute, Channel: 1}); err != nil {
		t.Fatal(err)
	}
	if application.State() != StateRecording {
		t.Fatalf("state after rapid Unmute = %v, want recording", application.State())
	}
	close(first.releaseWait)
	select {
	case <-postProcessor.enqueued:
	case <-time.After(2 * time.Second):
		t.Fatal("first WAV was not enqueued")
	}
	if application.State() != StateRecording {
		t.Fatalf("old finalizer changed new recording state to %v", application.State())
	}
	if err := application.HandleEvent(midi.Event{Type: midi.EventMute, Channel: 1}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-postProcessor.enqueued:
	case <-time.After(2 * time.Second):
		t.Fatal("second WAV was not enqueued")
	}
	if err := application.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestChannelFilterIgnoresOtherChannels(t *testing.T) {
	cfg := testConfig(t)
	factory := &fakeFactory{}
	postProcessor := &fakePostProcessor{enqueued: make(chan string, 1)}
	application, err := New(cfg, factory, postProcessor)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.HandleEvent(midi.Event{Type: midi.EventUnmute, Channel: 2}); err != nil {
		t.Fatal(err)
	}
	if application.State() != StateIdle {
		t.Fatalf("other channel started recording: %v", application.State())
	}
	if len(factory.names) != 0 {
		t.Fatalf("unexpected subprocesses: %#v", factory.names)
	}
	if err := application.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDecoderUsesConfiguredCH(t *testing.T) {
	cfg := testConfig(t)
	cfg.MIDI.CH = 0x21
	factory := &fakeFactory{newFunc: func(name string, args ...string) pipeline.Process {
		return &fakeProcess{}
	}}
	postProcessor := &fakePostProcessor{enqueued: make(chan string, 1)}
	application, err := New(cfg, factory, postProcessor)
	if err != nil {
		t.Fatal(err)
	}

	for _, event := range application.decoder.Push([]byte{0x90, 0x20, 0x3f}) {
		if err := application.HandleEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	if application.State() != StateIdle {
		t.Fatalf("wrong CH started recording: %v", application.State())
	}

	for _, event := range application.decoder.Push([]byte{0x90, 0x21, 0x3f}) {
		if err := application.HandleEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	if application.State() != StateRecording {
		t.Fatalf("configured CH did not start recording: %v", application.State())
	}
	if err := application.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestFinalizeEnqueuesWAVWhenInterruptedArecordExitsNonZero(t *testing.T) {
	cfg := testConfig(t)
	signals := make(chan os.Signal, 1)
	var wavPath string
	process := &fakeProcess{
		waitErr: errors.New("exit status 1"),
		signals: signals,
	}
	factory := &fakeFactory{newFunc: func(name string, args ...string) pipeline.Process {
		if name == "arecord" {
			wavPath = args[len(args)-1]
			process.onStart = func() {
				content := make([]byte, 60)
				copy(content[0:4], "RIFF")
				binary.LittleEndian.PutUint32(content[4:8], 52)
				copy(content[8:12], "WAVE")
				copy(content[36:40], "data")
				binary.LittleEndian.PutUint32(content[40:44], 16)
				if err := os.WriteFile(wavPath, content, 0o644); err != nil {
					t.Errorf("write fake WAV: %v", err)
				}
			}
			return process
		}
		return &fakeProcess{}
	}}
	postProcessor := &fakePostProcessor{enqueued: make(chan string, 1)}
	application, err := New(cfg, factory, postProcessor)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.HandleEvent(midi.Event{Type: midi.EventUnmute, Channel: 1}); err != nil {
		t.Fatal(err)
	}
	if err := application.HandleEvent(midi.Event{Type: midi.EventMute, Channel: 1}); err != nil {
		t.Fatal(err)
	}
	select {
	case signal := <-signals:
		if signal != os.Interrupt {
			t.Fatalf("signal = %v, want os.Interrupt", signal)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("arecord did not receive interrupt")
	}
	select {
	case enqueued := <-postProcessor.enqueued:
		if enqueued != wavPath {
			t.Fatalf("enqueued %q, want %q", enqueued, wavPath)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("finalized WAV was not enqueued")
	}
	if err := application.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestIsFinalizedWAV(t *testing.T) {
	t.Parallel()
	makeWAV := func(dataSize uint32) []byte {
		buf := make([]byte, 44+dataSize)
		copy(buf[0:4], "RIFF")
		binary.LittleEndian.PutUint32(buf[4:8], 36+dataSize)
		copy(buf[8:12], "WAVE")
		copy(buf[12:16], "fmt ")
		binary.LittleEndian.PutUint32(buf[16:20], 16)
		copy(buf[36:40], "data")
		binary.LittleEndian.PutUint32(buf[40:44], dataSize)
		return buf
	}
	cases := []struct {
		name  string
		data  []byte
		write bool
		want  bool
	}{
		{name: "finalized WAV", data: makeWAV(16), write: true, want: true},
		{name: "empty data chunk", data: makeWAV(0), write: true, want: false},
		{name: "truncated WAV", data: makeWAV(16)[:40], write: true, want: false},
		{name: "not a WAV", data: []byte("garbage"), write: true, want: false},
		{name: "missing file", write: false, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rec.wav")
			if tc.write {
				if err := os.WriteFile(path, tc.data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := isFinalizedWAV(path); got != tc.want {
				t.Fatalf("isFinalizedWAV = %v, want %v", got, tc.want)
			}
		})
	}
}
