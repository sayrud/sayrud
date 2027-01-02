package form

// UpdateMailSettings saves the SMTP server sending the emails of the system.
type UpdateMailSettings struct {
	// Enabled reports whether the emails are sent, the server and the sender are required then.
	Enabled bool `json:"enabled"`
	// Host is the hostname or IP address of the SMTP server.
	Host string `json:"host"`
	// Port is the TCP port of the SMTP server.
	Port int `json:"port"`
	// Security is tls (usually port 465), starttls (usually port 587) or none.
	Security string `json:"security" enums:"tls,starttls,none"`
	// Username is the account used for SMTP authentication.
	Username string `json:"username"`
	// Password replaces the saved one, empty keeps the saved one unless Host changes.
	Password string `json:"password,omitempty"`
	// ClearPassword removes the saved password, it is ignored if Password is given.
	ClearPassword bool `json:"clearPassword,omitempty"`
	// FromAddress is the sender address on outgoing messages.
	FromAddress string `json:"fromAddress"`
	// FromName is the display name shown alongside the sender address.
	FromName string `json:"fromName"`
} // @name UpdateMailSettings
