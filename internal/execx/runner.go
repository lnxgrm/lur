package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// CmdSpec describes a command invocation.
type CmdSpec struct {
	Name   string
	Args   []string
	Dir    string
	Env    []string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Sudo   bool
}

// CmdResult holds captured output and exit metadata from a command execution.
type CmdResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner abstracts command execution for testability.
type Runner interface {
	Run(ctx context.Context, spec CmdSpec) (CmdResult, error)
	LookPath(file string) (string, error)
}

// OSRunner executes commands against the host operating system.
type OSRunner struct{}

// NewOSRunner returns an OS-backed Runner.
func NewOSRunner() *OSRunner {
	return &OSRunner{}
}

// LookPath finds an executable in PATH.
func (r *OSRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

// Run executes the requested command, enforcing LC_ALL=C and LANG=C.
func (r *OSRunner) Run(ctx context.Context, spec CmdSpec) (CmdResult, error) {
	name := spec.Name
	args := append([]string(nil), spec.Args...)
	if spec.Sudo && os.Geteuid() != 0 {
		args = append([]string{name}, args...)
		name = "sudo"
	}

	cmd := exec.CommandContext(ctx, name, args...)
	if spec.Dir != "" {
		cmd.Dir = spec.Dir
	}
	cmd.Env = mergeLocaleAndEnv(os.Environ(), spec.Env)

	if spec.Stdin != nil {
		cmd.Stdin = spec.Stdin
	} else if spec.Sudo && os.Geteuid() != 0 {
		// Allow sudo password prompt on TTY when no custom stdin is supplied.
		cmd.Stdin = os.Stdin
	}

	var stdoutBuf, stderrBuf bytes.Buffer
	if spec.Stdout != nil {
		cmd.Stdout = io.MultiWriter(&stdoutBuf, spec.Stdout)
	} else {
		cmd.Stdout = &stdoutBuf
	}
	if spec.Stderr != nil {
		cmd.Stderr = io.MultiWriter(&stderrBuf, spec.Stderr)
	} else {
		cmd.Stderr = &stderrBuf
	}

	err := cmd.Run()
	res := CmdResult{
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		ExitCode: 0,
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
		return res, fmt.Errorf("%s %s: %w (stderr: %s)", name, strings.Join(args, " "), err, strings.TrimSpace(res.Stderr))
	}
	return res, nil
}

func mergeLocaleAndEnv(base []string, extra []string) []string {
	merged := make([]string, 0, len(base)+len(extra)+2)
	skip := map[string]bool{"LC_ALL": true, "LANG": true}
	overrides := make(map[string]string)

	for _, kv := range extra {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			overrides[k] = kv
		}
	}

	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if skip[k] {
			continue
		}
		if _, hasOverride := overrides[k]; hasOverride {
			continue
		}
		merged = append(merged, kv)
	}

	merged = append(merged, "LC_ALL=C", "LANG=C")
	for _, kv := range extra {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || skip[k] {
			continue
		}
		merged = append(merged, kv)
	}
	return merged
}

// SanitizeEnv returns a copy of env with secret values redacted for safe logging.
func SanitizeEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if strings.Contains(upper, "PASS") ||
			strings.Contains(upper, "SECRET") ||
			strings.Contains(upper, "TOKEN") ||
			strings.Contains(upper, "KEY") {
			out = append(out, k+"=***")
			continue
		}
		out = append(out, kv)
	}
	return out
}
