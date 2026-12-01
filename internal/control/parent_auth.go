package control

// ParentAuthenticator checks the Windows account and password for parent access.
type ParentAuthenticator struct {
	allowedSIDs    map[string]struct{}
	verifyPassword func(string) bool
}

// NewParentAuthenticator configures the parent accounts and password verifier.
func NewParentAuthenticator(allowedSIDs []string, verifyPassword func(string) bool) ParentAuthenticator {
	allowed := make(map[string]struct{}, len(allowedSIDs))
	for _, sid := range allowedSIDs {
		if sid != "" {
			allowed[sid] = struct{}{}
		}
	}
	return ParentAuthenticator{
		allowedSIDs:    allowed,
		verifyPassword: verifyPassword,
	}
}

// Authenticate grants access only to an allowed SID with a valid password.
func (a ParentAuthenticator) Authenticate(sid, password string) bool {
	if a.verifyPassword == nil {
		return false
	}
	if _, allowed := a.allowedSIDs[sid]; !allowed {
		return false
	}
	return a.verifyPassword(password)
}
