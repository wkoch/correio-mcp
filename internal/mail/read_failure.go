package mail

// ReadFailure carries a fixed, content-free category across adapters.
type ReadFailure struct {
	Code      string
	Message   string
	Retryable bool
}

func (e *ReadFailure) Error() string { return e.Message }
