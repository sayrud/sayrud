package form

// UpdateMailSettings saves the SMTP server sending the emails of the system.
type UpdateMailSettings struct {
	// Enabled reports whether the emails are sent, the server and the sender are required then.
	Enabled bool   `json:"enabled"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	// Security is tls (usually port 465), starttls (usually port 587) or none.
	Security string `json:"security" enums:"tls,starttls,none"`
	Username string `json:"username"`
	// Password replaces the saved one, empty keeps the saved one.
	Password string `json:"password,omitempty"`
	// ClearPassword removes the saved password, it is ignored if Password is given.
	ClearPassword bool   `json:"clearPassword,omitempty"`
	FromAddress   string `json:"fromAddress"`
	FromName      string `json:"fromName"`
} // @name UpdateMailSettings
