//go:build unix

package mcp

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
)

// proc is the subset of a subprocess a stdio server needs: its pipes and a
// group-signal shutdown. The interface keeps transport tests free of exec.
type proc interface {
	// Stdin returns the server's stdin pipe.
	Stdin() io.WriteCloser
	// Stdout returns the server's stdout pipe.
	Stdout() io.Reader
	// terminate sends SIGTERM to the process group.
	terminate() error
	// kill sends SIGKILL to the process group.
	kill() error
	// wait blocks until the process exits. Exactly one caller may wait.
	wait() error
}

// osProc runs a real subprocess in its own process group.
type osProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.Reader
}

func startProc(e Entry) (proc, error) {
	cmd := exec.Command(e.Command, e.Args...) //nolint:gosec // server command comes from user config
	cmd.Env = append(os.Environ(), envPairs(e.Env)...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp start %s: stdin: %w", e.Command, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp start %s: stdout: %w", e.Command, err)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("mcp start %s: %w", e.Command, err)
	}
	return &osProc{cmd: cmd, stdin: stdin, stdout: stdout}, nil
}

// Stdin returns the server's stdin pipe.
func (p *osProc) Stdin() io.WriteCloser { return p.stdin }

// Stdout returns the server's stdout pipe.
func (p *osProc) Stdout() io.Reader { return p.stdout }

func (p *osProc) terminate() error {
	if p.cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
}

func (p *osProc) kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
}

func (p *osProc) wait() error { return p.cmd.Wait() }

func envPairs(env map[string]string) []string {
	pairs := make([]string, 0, len(env))
	for k, v := range env {
		pairs = append(pairs, k+"="+v)
	}
	return pairs
}
