package form

// DoneInbox takes records out of the inbox of the user.
type DoneInbox struct {
	// TableUID identifies the table containing the record.
	TableUID string `json:"tableUID,omitempty"`
	// RecordUID selects the record to dismiss. Omitting both UIDs dismisses all informational notifications.
	RecordUID string `json:"recordUID,omitempty"`
	// Read keeps the record in the inbox if it needs an action, for opening the record.
	Read bool `json:"read,omitempty"`
} // @name DoneInbox
