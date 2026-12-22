package execx

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

// RecordedCall stores details of an invocation against MockRunner.
type RecordedCall struct {
	Spec  CmdSpec
	Stdin string
}

// MockHandler handles a matched command invocation.
type MockHandler func(ctx context.Context, spec CmdSpec) (CmdResult, error)

// MockRunner is an in-memory Runner for unit tests.
type MockRunner struct {
	mu      sync.Mutex
	Paths   map[string]string
	Calls   []RecordedCall
	Handler MockHandler
}

// NewMockRunner creates a MockRunner with initialized maps.
func NewMockRunner() *MockRunner {
	return &MockRunner{
		Paths: make(map[string]string),
	}
}

// LookPath looks up a command in Paths.
func (m *MockRunner) LookPath(file string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.Paths[file]; ok {
		return p, nil
	}
	return "", fmt.Errorf("executable %q not found in mock PATH", file)
}

// Run records the call and invokes Handler if configured.
func (m *MockRunner) Run(ctx context.Context, spec CmdSpec) (CmdResult, error) {
	var stdinStr string
	if spec.Stdin != nil {
		b, err := io.ReadAll(spec.Stdin)
		if err == nil {
			stdinStr = string(b)
		}
		spec.Stdin = strings.NewReader(stdinStr)
	}

	m.mu.Lock()
	m.Calls = append(m.Calls, RecordedCall{Spec: spec, Stdin: stdinStr})
	handler := m.Handler
	m.mu.Unlock()

	if handler != nil {
		res, err := handler(ctx, spec)
		if spec.Stdout != nil && res.Stdout != "" {
			_, _ = io.WriteString(spec.Stdout, res.Stdout)
		}
		if spec.Stderr != nil && res.Stderr != "" {
			_, _ = io.WriteString(spec.Stderr, res.Stderr)
		}
		return res, err
	}
	return CmdResult{}, nil
}
