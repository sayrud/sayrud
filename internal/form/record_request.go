package form

// RequestRecord asks the writer of a field for an action or another value.
type RequestRecord struct {
	// FieldUID is the field, e.g. the stage of a task.
	FieldUID string `json:"fieldUID"`
	// ActionUID is one of the actions in the metadata of the field, offered with the current value.
	ActionUID string `json:"actionUID,omitempty"`
	// Value is the value asked for instead of an action, in the same format as the record data.
	Value interface{} `json:"value,omitempty"`
} // @name RequestRecord

// ResolveReferences are the links referring to records.
type ResolveReferences struct {
	// Links are the links from getRecordReference, at most 100.
	Links []string `json:"links"`
} // @name ResolveReferences
