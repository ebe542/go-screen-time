package control

import "testing"

func TestParentAuthenticator(t *testing.T) {
	const parentSID = "S-1-5-21-100-200-300-1001"
	const childSID = "S-1-5-21-100-200-300-1002"
	const password = "test parent password"
	allowed := []string{parentSID}
	for _, tt := range []struct {
		name         string
		allowed      []string
		sid          string
		password     string
		configured   bool
		want         bool
		wantVerified bool
	}{
		{name: "parent with correct password", allowed: allowed, sid: parentSID, password: password, configured: true, want: true, wantVerified: true},
		{name: "parent with wrong password", allowed: allowed, sid: parentSID, password: "wrong", configured: true, wantVerified: true},
		{name: "child with correct password", allowed: allowed, sid: childSID, password: password, configured: true},
		{name: "missing account identity", allowed: allowed, password: password, configured: true},
		{name: "no parent accounts", sid: parentSID, password: password, configured: true},
		{name: "no password verifier", allowed: allowed, sid: parentSID, password: password},
	} {
		t.Run(tt.name, func(t *testing.T) {
			verified := false
			var verify func(string) bool
			if tt.configured {
				verify = func(candidate string) bool {
					verified = true
					return candidate == password
				}
			}
			auth := NewParentAuthenticator(tt.allowed, verify)
			if got := auth.Authenticate(tt.sid, tt.password); got != tt.want || verified != tt.wantVerified {
				t.Errorf("authenticated = %t, verifier called = %t, want %t and %t",
					got, verified, tt.want, tt.wantVerified)
			}
		})
	}
}
