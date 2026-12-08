//go:build !windows

package plugin

import "os/exec"

func prepareHiddenCommand(_ *exec.Cmd) {}

type processTree struct{}

func attachProcessTree(_ int) *processTree       { return nil }
func (t *processTree) SetEfficiencyMode(_ bool)  {}
func (t *processTree) Kill()                     {}
func (t *processTree) Close()                    {}
