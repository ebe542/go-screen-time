package policy

// StoredAppRule is an app rule added to a child profile through the parent interface.
type StoredAppRule struct {
	ChildID    string
	AppID      string
	Definition string
}
