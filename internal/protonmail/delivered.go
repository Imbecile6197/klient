package protonmail

// DeliveredError means that the message was sent to everyone and only
// something after that failed (such as filing the copy in Sent). It must
// not be sent again. It does not unwrap on purpose: a lost connection in
// Err is no reason to try the sending once more.
type DeliveredError struct{ Err error }

func (e *DeliveredError) Error() string { return e.Err.Error() }
