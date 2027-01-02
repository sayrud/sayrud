package dto

// AdminMailSettings is the SMTP server sending the emails of the system, the password is not returned.
type AdminMailSettings struct {
	// Enabled reports whether the emails are sent.
	Enabled bool `json:"enabled"`
	// Host is the hostname or IP address of the SMTP server.
	Host string `json:"host"`
	// Port is the TCP port of the SMTP server.
	Port int `json:"port"`
	// Security is tls (usually port 465), starttls (usually port 587) or none.
	Security string `json:"security" enums:"tls,starttls,none"`
	// Username is the account used for SMTP authentication.
	Username string `json:"username"`
	// FromAddress is the sender address on outgoing messages.
	FromAddress string `json:"fromAddress"`
	// FromName is the display name shown alongside the sender address.
	FromName string `json:"fromName"`
	// PasswordSet reports whether a password is saved and readable.
	PasswordSet bool `json:"passwordSet"`
	// SecretsReady is false if auth.secret_key is not configured, the password can not be saved.
	SecretsReady bool `json:"secretsReady"`
	// ExternalURLSet is false if the external URL of the site is not set, no notification is emailed as it would link to nothing.
	ExternalURLSet bool `json:"externalURLSet"`
} // @name AdminMailSettings
