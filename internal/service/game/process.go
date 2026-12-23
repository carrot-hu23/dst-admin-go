package game

import (
	"dst-admin-go/internal/service/levelConfig"
	"errors"
)

// StartAllError reports the worlds whose launch command succeeded even if
// another launch failed. A detached process may not be visible to Status yet.
type StartAllError struct {
	Started []string
	Err     error
}

func (e *StartAllError) Error() string { return e.Err.Error() }
func (e *StartAllError) Unwrap() error { return e.Err }

func startAllResult(levels []levelConfig.Item, failures []error) error {
	err := errors.Join(failures...)
	if err == nil {
		return nil
	}
	result := &StartAllError{Err: err}
	for i, level := range levels {
		if failures[i] == nil {
			result.Started = append(result.Started, level.File)
		}
	}
	return result
}

type DstPsAux struct {
	pid     int
	CpuUage string `json:"cpuUage"`
	MemUage string `json:"memUage"`
	VSZ     string `json:"VSZ"`
	RSS     string `json:"RSS"`
}

type Process interface {
	SessionName(clusterName, levelName string) string

	Start(clusterName, levelName string) error
	Stop(clusterName, levelName string) error
	StartAll(clusterName string) error
	StopAll(clusterName string) error

	Status(clusterName, levelName string) (bool, error)

	Command(clusterName, levelName, command string) error

	PsAuxSpecified(clusterName, levelName string) DstPsAux
}
