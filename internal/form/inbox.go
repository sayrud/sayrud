package form

// DoneInbox takes records out of the inbox of the user.
type DoneInbox struct {
	// TableUID and RecordUID identify the record. Without them it is all the records, of which only what needs no action is taken out.
	TableUID  string `json:"tableUID,omitempty"`
	RecordUID string `json:"recordUID,omitempty"`
	// Read keeps the record in the inbox if it needs an action, for opening the record.
	Read bool `json:"read,omitempty"`
} // @name DoneInbox
