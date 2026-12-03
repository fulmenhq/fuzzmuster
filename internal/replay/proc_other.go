//go:build !linux && !darwin

package replay

import "os/exec"

// There is no process-group kill on this host (Windows needs a job object,
// which is not a dependency yet), so replay is not supported here.
const groupKillSupported = false

func waitExitedNoReap(int) error { return ErrUnsupported }
func killGroup(int)              {}
func setGroupAttrs(*exec.Cmd)    {}
