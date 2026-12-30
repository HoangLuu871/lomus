package sshx

// LocalSupported says whether sessions can run on this computer itself. The
// session helper needs Unix terminals, so not on Windows.
const LocalSupported = false

// NewLocal is never called on Windows.
func NewLocal() Link { panic("no local sessions on Windows") }
