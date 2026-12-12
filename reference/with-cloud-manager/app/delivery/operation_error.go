package delivery

type OperationPhaseError struct {
	Phase string
	Err   error
}

func (e *OperationPhaseError) Error() string { return e.Phase + ": " + e.Err.Error() }
func (e *OperationPhaseError) Unwrap() error { return e.Err }

func restorePhase(phase string, err error) error {
	if err == nil {
		return nil
	}
	return &OperationPhaseError{Phase: phase, Err: err}
}
