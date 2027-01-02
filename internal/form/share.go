package form

type UpdateLinkShare struct {
	// Enabled controls whether visitors can access the table through its share link.
	Enabled bool `json:"enabled"`
	// IncludeChildren extends the link to all tables in the project when enabled.
	IncludeChildren bool `json:"includeChildren"`
	// Nil preserves the password, an empty string disables it.
	Password *string `json:"password,omitempty"`
} // @name UpdateLinkShare

type UnlockLinkShare struct {
	Password string `json:"password"`
} // @name UnlockLinkShare
