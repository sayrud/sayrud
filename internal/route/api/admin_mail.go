package api

import (
	"net/http"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/sirupsen/logrus"

	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/form"
	"github.com/wuhan005/sayrud/internal/notify"
	"github.com/wuhan005/sayrud/internal/sso"
	"github.com/wuhan005/sayrud/internal/workflow"
)

// respondMailSettings responds the settings without the password.
func respondMailSettings(ctx context.Context, s *db.MailSettings) error {
	system, ok := loadSettings(ctx)
	if !ok {
		return nil
	}
	password, err := notify.OpenPassword(s.SealedPassword)
	return ctx.ApiSuccess(dto.AdminMailSettings{
		Enabled:        s.Enabled,
		Host:           s.Host,
		Port:           s.Port,
		Security:       s.Security,
		Username:       s.Username,
		FromAddress:    s.FromAddress,
		FromName:       s.FromName,
		PasswordSet:    err == nil && password != "",
		SecretsReady:   sso.SecretsReady(),
		ExternalURLSet: system.ExternalURL != "",
	})
}

// mailSettingsOf returns the settings of the form without the password.
func mailSettingsOf(f form.UpdateMailSettings) *db.MailSettings {
	s := db.MailSettings{
		Enabled: f.Enabled, Host: f.Host, Port: f.Port, Security: f.Security, Username: f.Username, FromAddress: f.FromAddress, FromName: f.FromName,
	}.Normalize()
	return &s
}

// keepsPassword reports whether the saved password is kept with the new settings. It is never sent to another server than the one it was given for.
func keepsPassword(saved, s *db.MailSettings, f form.UpdateMailSettings) bool {
	return !f.ClearPassword && s.Host == saved.Host
}

// GetMailSettings
// @Summary Get the mail settings
// @Tags Admin - Mail
// @Description Requires the admin. The password is not returned.
// @Produce json
// @Success 200 {object} dto.AdminMailSettings
// @Failure 403 {string} string "Not an admin"
// @Failure 500 {string} string "Internal server error"
// @ID getAdminMailSettings
// @Router /admin/mail [get]
func (adminRoute) GetMailSettings(ctx context.Context) error {
	s, err := db.Settings.GetMail(ctx.Request().Context())
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to get mail settings")
		return ctx.ApiServerError()
	}
	return respondMailSettings(ctx, s)
}

// UpdateMailSettings
// @Summary Update the mail settings
// @Tags Admin - Mail
// @Description Requires the admin. The SMTP server sends the notifications of the users. The password is encrypted by auth.secret_key, empty keeps the saved one unless the host changes.
// @Accept json
// @Produce json
// @Param data body form.UpdateMailSettings true "Mail settings"
// @Success 200 {object} dto.AdminMailSettings
// @Failure 400 {string} string "Invalid settings"
// @Failure 403 {string} string "Not an admin"
// @Failure 500 {string} string "Internal server error"
// @ID updateAdminMailSettings
// @Router /admin/mail [put]
func (adminRoute) UpdateMailSettings(ctx context.Context, f form.UpdateMailSettings) error {
	c := ctx.Request().Context()
	s := mailSettingsOf(f)
	if err := s.Validate(); err != nil {
		return ctx.ApiErrorFrom(http.StatusBadRequest, err)
	}
	saved, err := db.Settings.GetMail(c)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to get mail settings")
		return ctx.ApiServerError()
	}
	switch {
	case f.Password != "":
		if !sso.SecretsReady() {
			return ctx.ApiError(http.StatusBadRequest, "mail::secret_key_required")
		}
		if s.SealedPassword, err = sso.Seal([]byte(f.Password)); err != nil {
			logrus.WithContext(c).WithError(err).Error("Failed to seal the password")
			return ctx.ApiServerError()
		}
	case keepsPassword(saved, s, f):
		s.SealedPassword = saved.SealedPassword
	}
	if err := db.Settings.SaveMail(c, *s); err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to save mail settings")
		return ctx.ApiServerError()
	}
	return respondMailSettings(ctx, s)
}

// TestMailSettings
// @Summary Test the mail settings
// @Tags Admin - Mail
// @Description Requires the admin. Send a test email to the address of the admin with the unsaved settings, the saved password is used if it is not given and the host is the saved one.
// @Accept json
// @Produce json
// @Param data body form.UpdateMailSettings true "Mail settings to test"
// @Success 204 "No Content"
// @Failure 400 {string} string "Invalid settings or the email can not be sent"
// @Failure 403 {string} string "Not an admin"
// @Failure 500 {string} string "Internal server error"
// @ID testAdminMailSettings
// @Router /admin/mail/test [post]
func (adminRoute) TestMailSettings(ctx context.Context, user *db.User, f form.UpdateMailSettings) error {
	c := ctx.Request().Context()
	s := mailSettingsOf(f)
	s.Enabled = true
	if err := s.Validate(); err != nil {
		return ctx.ApiErrorFrom(http.StatusBadRequest, err)
	}
	password := f.Password
	if password == "" {
		saved, err := db.Settings.GetMail(c)
		if err != nil {
			logrus.WithContext(c).WithError(err).Error("Failed to get mail settings")
			return ctx.ApiServerError()
		}
		if keepsPassword(saved, s, f) {
			password, _ = notify.OpenPassword(saved.SealedPassword)
		}
	}
	if err := notify.SendMail(c, db.Settings, s, password, workflow.Mail{
		To: []string{user.Email}, Subject: ctx.Tr("credential::test_subject"), Content: ctx.Tr("credential::test_content"),
	}); err != nil {
		msg := err.Error()
		var actionErr *workflow.ActionError
		if errors.As(err, &actionErr) {
			msg = actionErr.Message
		}
		if utf8.RuneCountInString(msg) > 300 {
			msg = string([]rune(msg)[:300])
		}
		return ctx.ApiError(http.StatusBadRequest, "credential::test_failed", msg)
	}
	return ctx.Status(http.StatusNoContent)
}
