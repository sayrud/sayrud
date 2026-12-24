package notify

import (
	"context"

	"github.com/cockroachdb/errors"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/netguard"
	"github.com/wuhan005/sayrud/internal/sso"
	"github.com/wuhan005/sayrud/internal/workflow"
)

var _ Channel = (*Email)(nil)

// Email sends the digests with the SMTP server of the mail settings.
type Email struct {
	settings db.SettingsStore
}

func NewEmail(settings db.SettingsStore) *Email {
	return &Email{settings: settings}
}

func (e *Email) Ready(ctx context.Context) (bool, error) {
	mail, err := e.settings.GetMail(ctx)
	if err != nil {
		return false, errors.Wrap(err, "get mail settings")
	}
	system, err := e.settings.GetSystem(ctx)
	if err != nil {
		return false, errors.Wrap(err, "get system settings")
	}
	return mail.Ready(system), nil
}

func (e *Email) Send(ctx context.Context, d *Digest) error {
	mail, err := e.settings.GetMail(ctx)
	if err != nil {
		return errors.Wrap(err, "get mail settings")
	}
	password, err := OpenPassword(mail.SealedPassword)
	if err != nil {
		return errors.Wrap(err, "open the password of the mail settings")
	}
	return SendMail(ctx, e.settings, mail, password, workflow.Mail{To: []string{d.User.Email}, Subject: d.Subject(), Content: d.Text()})
}

// SendMail sends the message with the mail settings and the plaintext password.
func SendMail(ctx context.Context, settings db.SettingsStore, s *db.MailSettings, password string, m workflow.Mail) error {
	return workflow.SendSMTP(ctx, workflow.SMTPServer{
		Host: s.Host, Port: s.Port, Security: s.Security, Username: s.Username, Password: password, FromAddress: s.FromAddress, FromName: s.FromName,
	}, m, netguard.Allowlist(ctx, settings))
}

// OpenPassword decrypts the password of the mail settings, empty if there is none.
func OpenPassword(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	raw, err := sso.Open(sealed)
	return string(raw), err
}
