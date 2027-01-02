package db

import (
	"context"
	"encoding/json"
	"net/mail"
	"strings"
	"unicode/utf8"

	"github.com/samber/lo"

	"github.com/wuhan005/sayrud/internal/i18n"
)

// MailSettings is the SMTP server sending the emails of the system, edited in the admin console.
type MailSettings struct {
	// Enabled reports whether the emails are sent.
	Enabled bool `json:"enabled"`
	// Host is the hostname or IP address of the SMTP server.
	Host string `json:"host"`
	// Port is the TCP port of the SMTP server.
	Port int `json:"port"`
	// Security is tls (usually port 465), starttls (usually port 587) or none, the same as the smtp credentials of the workflows.
	Security string `json:"security"`
	// Username is the account used for SMTP authentication.
	Username string `json:"username"`
	// SealedPassword is the password encrypted by auth.secret_key.
	SealedPassword string `json:"sealedPassword"`
	// FromAddress is the sender address on outgoing messages.
	FromAddress string `json:"fromAddress"`
	// FromName is the display name shown alongside the sender address.
	FromName string `json:"fromName"`
}

// mailSettingsRow stores the mail settings as a single row with the key "mail" in the system settings.
type mailSettingsRow struct {
	Mail MailSettings `json:"mail"`
}

const mailSettingMaxLength = 255

var mailSecurities = []string{"tls", "starttls", "none"}

// DefaultMailSettings returns the defaults before the mail settings are saved.
func DefaultMailSettings() MailSettings {
	return MailSettings{Port: 587, Security: "starttls"}
}

// Normalize trims the texts.
func (s MailSettings) Normalize() MailSettings {
	s.Host, s.Username = strings.TrimSpace(s.Host), strings.TrimSpace(s.Username)
	s.FromAddress, s.FromName = strings.TrimSpace(s.FromAddress), strings.Join(strings.Fields(s.FromName), " ")
	return s
}

// Validate returns the *i18n.Error to be translated. The server and the sender may be empty unless enabled.
func (s MailSettings) Validate() error {
	s = s.Normalize()
	for _, v := range []string{s.Host, s.Username, s.FromAddress, s.FromName} {
		if utf8.RuneCountInString(v) > mailSettingMaxLength {
			return i18n.Errorf("mail::too_long", mailSettingMaxLength)
		}
	}
	if s.Enabled && s.Host == "" {
		return i18n.Errorf("mail::host_required")
	}
	if s.Port < 1 || s.Port > 65535 {
		return i18n.Errorf("mail::invalid_port")
	}
	if !lo.Contains(mailSecurities, s.Security) {
		return i18n.Errorf("mail::invalid_security")
	}
	if address, err := mail.ParseAddress(s.FromAddress); (s.Enabled || s.FromAddress != "") && (err != nil || address.Address != s.FromAddress) {
		return i18n.Errorf("mail::invalid_from")
	}
	return nil
}

// Ready reports whether the notifications are emailed, they link to the external URL of the site.
func (s MailSettings) Ready(system *SystemSettings) bool {
	return s.Enabled && system.ExternalURL != ""
}

func (db *settings) GetMail(ctx context.Context) (*MailSettings, error) {
	raw, err := db.load(ctx, SystemSettingsUserID)
	if err != nil {
		return nil, err
	}
	row := mailSettingsRow{Mail: DefaultMailSettings()}
	if json.Unmarshal(raw, &row) != nil || row.Mail.Validate() != nil {
		row.Mail = DefaultMailSettings()
	}
	return &row.Mail, nil
}

func (db *settings) SaveMail(ctx context.Context, s MailSettings) error {
	return db.save(ctx, SystemSettingsUserID, mailSettingsRow{Mail: s.Normalize()})
}
