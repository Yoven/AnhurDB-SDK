package client

// session_state.go — one domain (F04, 2026-12-13): the Memory's current
// session (id + "registered on the server" flag) and the lock that guards it.
//
// Junior Tip [why a lock and not "document it as unsafe"]: the Memory doc has
// always said "safe for concurrent use", and the Claude/Hermes plugins share ONE
// Memory across goroutines. NewSession/CreateSession wrote these two fields with
// no lock while Add/SearchSession/SessionID read them, which `go test -race`
// reports as a data race. A torn read could pair a fresh, unregistered id with
// the old "registered" flag and send a write into a session the server never
// saw. Every access now goes through the two helpers below.

// currentSession returns the session id and whether it is registered, read
// together under one read lock.
func (m *Memory) currentSession() (string, bool) {
	m.sessionMutex.RLock()
	defer m.sessionMutex.RUnlock()
	return m.sessionUUID, m.sessionRegistered
}

// setSession replaces the session id and its registered flag atomically.
func (m *Memory) setSession(sessionUUID string, registered bool) {
	m.sessionMutex.Lock()
	defer m.sessionMutex.Unlock()
	m.sessionUUID = sessionUUID
	m.sessionRegistered = registered
}
