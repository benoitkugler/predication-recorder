package pipeline

import (
	"fmt"
	"io"
	"os"
	"os/exec"
)

// Process abstracts a operating system subprocess so portable tests can use
// fakes instead of ALSA, FFmpeg, or other system tools.
type Process interface {
	Start() error
	Wait() error
	Signal(os.Signal) error
	Kill() error
	StdoutPipe() (io.ReadCloser, error)
}

// ProcessFactory creates subprocesses by executable name and arguments.
type ProcessFactory interface {
	New(name string, args ...string) Process
}

// ExecProcessFactory creates real operating system processes.
type ExecProcessFactory struct{}

// New implements ProcessFactory.
func (ExecProcessFactory) New(name string, args ...string) Process {
	return &execProcess{cmd: exec.Command(name, args...)}
}

type execProcess struct {
	cmd *exec.Cmd
}

func (p *execProcess) Start() error {
	return p.cmd.Start()
}

func (p *execProcess) Wait() error {
	return p.cmd.Wait()
}

func (p *execProcess) Signal(signal os.Signal) error {
	if p.cmd.Process == nil {
		return fmt.Errorf("process has not started")
	}
	return p.cmd.Process.Signal(signal)
}

func (p *execProcess) Kill() error {
	if p.cmd.Process == nil {
		return fmt.Errorf("process has not started")
	}
	return p.cmd.Process.Kill()
}

func (p *execProcess) StdoutPipe() (io.ReadCloser, error) {
	return p.cmd.StdoutPipe()
}
