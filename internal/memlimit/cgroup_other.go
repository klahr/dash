//go:build !linux

package memlimit

import (
	"errors"
	"os/exec"
)

// Task cgroups are Linux's: elsewhere tasks run without a memory limit.

type manager struct {
	tasks string
	limit uint64
}

type group struct{}

func setup(Spec) (*manager, error) {
	return nil, errors.New("only on Linux with systemd")
}

func (m *manager) newGroup(string) (*group, error) { return nil, errors.New("only on Linux") }
func (g *group) contain(*exec.Cmd)                 {}
func (g *group) oomKilled() bool                   { return false }
func (g *group) close()                            {}
