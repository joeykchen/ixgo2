package engine

import (
	"errors"
	"fmt"
)

// Execution pairs reusable code with the configuration for each fresh run.
type Execution struct {
	Code   *Program
	Config InstanceConfig
	// Setup installs the host defaults after Config and before any per-run
	// hooks or package initializers. It runs on every new instance.
	Setup func(*Instance)
}

// RunMain leaves callbacks live after main returns.
func (e Execution) RunMain(setup ...func(*Instance)) (int, error) {
	return e.run(false, setup)
}

// RunSession stops callbacks when main returns or unwinds.
func (e Execution) RunSession(setup ...func(*Instance)) (int, error) {
	return e.run(true, setup)
}

func (e *Execution) run(session bool, setup []func(*Instance)) (int, error) {
	status, err := Execute(e, "", session, (*Instance).RunMain, setup)
	if err != nil {
		return 2, err
	}
	return status, nil
}

// Execute runs main or a typed constructor under the application exit rules.
// Only constructors require a named entry before any initialization effects.
func Execute[T any](e *Execution, factory string, session bool, call func(*Instance) (T, error), setup []func(*Instance)) (T, error) {
	var zero T
	if e.Code == nil {
		return zero, errors.New("ixgo2: missing program")
	}
	if factory != "" && !e.Code.HasFunction(factory) {
		return zero, fmt.Errorf("ixgo2: missing entry %q", factory)
	}
	i, err := e.Code.Instantiate(e.Config)
	if err != nil {
		return zero, err
	}
	// Hooks, initializers and constructors may export callbacks before
	// failing or unwinding. Only a successful, persistent run retains them.
	keep := false
	defer func() {
		if !keep {
			i.Abort()
		}
	}()
	if e.Setup != nil {
		e.Setup(i)
	}
	for _, configure := range setup {
		if configure != nil {
			configure(i)
		}
	}
	if err := i.RunInit(); err != nil {
		return zero, err
	}
	if factory != "" && i.Exited() {
		return zero, &ExitError{Code: i.ExitCode()}
	}
	result, err := call(i)
	if err != nil {
		return zero, err
	}
	keep = !session
	return result, nil
}
