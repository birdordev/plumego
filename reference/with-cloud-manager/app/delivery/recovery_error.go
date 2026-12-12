package delivery

type RestorePhaseError struct {
	Phase string
	Err   error
}

func (e *RestorePhaseError) Error() string { return e.Phase + ": " + e.Err.Error() }
func (e *RestorePhaseError) Unwrap() error { return e.Err }

func restorePhase(phase string, err error) error {
	if err == nil {
		return nil
	}
	return &RestorePhaseError{Phase: phase, Err: err}
}
