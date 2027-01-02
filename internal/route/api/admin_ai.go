package api

import (
	"cmp"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/sirupsen/logrus"

	"github.com/wuhan005/sayrud/internal/ai"
	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/form"
	"github.com/wuhan005/sayrud/internal/sso"
)

func toAdminAISettings(s *db.AISettings) *dto.AdminAISettings {
	apiKey, err := ai.OpenAPIKey(s.SealedAPIKey)
	return &dto.AdminAISettings{
		Enabled:        s.Enabled,
		APIFormat:      string(s.APIFormat),
		BaseURL:        s.BaseURL,
		Model:          s.Model,
		TimeoutSeconds: s.TimeoutSeconds,
		APIKeySet:      err == nil && apiKey != "",
		SecretsReady:   sso.SecretsReady(),
	}
}

// buildAISettings validates the form and returns the settings without the API key, requireModel requires the API URL and the model even if disabled.
func buildAISettings(f form.UpdateAISettings, requireModel bool) (*db.AISettings, error) {
	s := &db.AISettings{
		Enabled:        f.Enabled,
		APIFormat:      cmp.Or(db.AIFormat(f.APIFormat), db.AIFormatChatCompletions),
		BaseURL:        f.BaseURL,
		Model:          strings.TrimSpace(f.Model),
		TimeoutSeconds: f.TimeoutSeconds,
	}

	check := *s
	check.Enabled = s.Enabled || requireModel
	if err := check.Validate(); err != nil {
		return nil, err
	}
	s.BaseURL, _ = db.NormalizeAIBaseURL(s.BaseURL)
	return s, nil
}

// keepsAPIKey reports whether the saved API key is kept with the new settings. It is never sent to another address than the one it was given for.
func keepsAPIKey(saved, s *db.AISettings, f form.UpdateAISettings) bool {
	return !f.ClearAPIKey && s.BaseURL == saved.BaseURL
}

// formAPIKey returns the plaintext API key of the form: the new one if given, otherwise the saved one if it is kept and readable.
func formAPIKey(saved, s *db.AISettings, f form.UpdateAISettings) string {
	if apiKey := strings.TrimSpace(f.APIKey); apiKey != "" {
		return apiKey
	}
	if !keepsAPIKey(saved, s, f) {
		return ""
	}
	apiKey, _ := ai.OpenAPIKey(saved.SealedAPIKey)
	return apiKey
}

// GetAISettings
// @Summary Get the AI model settings
// @Tags Admin - AI
// @Description Requires the admin. The API key is not returned.
// @Produce json
// @Success 200 {object} dto.AdminAISettings
// @Failure 403 {string} string "Not an admin"
// @Failure 500 {string} string "Internal server error"
// @ID getAdminAISettings
// @Router /admin/ai [get]
func (adminRoute) GetAISettings(ctx context.Context) error {
	s, err := db.Settings.GetAI(ctx.Request().Context())
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to get AI settings")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(toAdminAISettings(s))
}

// UpdateAISettings
// @Summary Update the AI model settings
// @Tags Admin - AI
// @Description Requires the admin. The API key is encrypted by auth.secret_key, empty keeps the saved one unless the API URL changes. It updates the global AI model configuration immediately.
// @Accept json
// @Produce json
// @Param data body form.UpdateAISettings true "AI model settings"
// @Success 200 {object} dto.AdminAISettings
// @Failure 400 {string} string "Invalid settings"
// @Failure 403 {string} string "Not an admin"
// @Failure 500 {string} string "Internal server error"
// @ID updateAdminAISettings
// @Router /admin/ai [put]
func (adminRoute) UpdateAISettings(ctx context.Context, f form.UpdateAISettings) error {
	c := ctx.Request().Context()
	s, err := buildAISettings(f, false)
	if err != nil {
		return ctx.ApiErrorFrom(http.StatusBadRequest, err)
	}
	saved, err := db.Settings.GetAI(c)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to get AI settings")
		return ctx.ApiServerError()
	}

	switch {
	case strings.TrimSpace(f.APIKey) != "":
		if !sso.SecretsReady() {
			return ctx.ApiError(http.StatusBadRequest, "ai::secret_key_required")
		}
		if s.SealedAPIKey, err = ai.SealAPIKey(strings.TrimSpace(f.APIKey)); err != nil {
			logrus.WithContext(c).WithError(err).Error("Failed to seal the API key")
			return ctx.ApiServerError()
		}
	case keepsAPIKey(saved, s, f):
		s.SealedAPIKey = saved.SealedAPIKey
	}

	if err := db.Settings.SaveAI(c, *s); err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to save AI settings")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(toAdminAISettings(s))
}

// TestAISettings
// @Summary Test the AI model settings
// @Tags Admin - AI
// @Description Requires the admin. Send a short message to the unsaved model, the saved API key is used if it is not given and the API URL is the saved one.
// @Accept json
// @Produce json
// @Param data body form.UpdateAISettings true "AI model settings to test"
// @Success 200 {object} dto.TestAISettingsResp
// @Failure 400 {string} string "Invalid settings or the request failed"
// @Failure 403 {string} string "Not an admin"
// @Failure 500 {string} string "Internal server error"
// @ID testAdminAISettings
// @Router /admin/ai/test [post]
func (adminRoute) TestAISettings(ctx context.Context, f form.UpdateAISettings) error {
	c := ctx.Request().Context()
	s, err := buildAISettings(f, true)
	if err != nil {
		return ctx.ApiErrorFrom(http.StatusBadRequest, err)
	}
	saved, err := db.Settings.GetAI(c)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to get AI settings")
		return ctx.ApiServerError()
	}

	start := time.Now()
	reply, err := ai.NewClient(s, formAPIKey(saved, s, f)).Complete(c, "This is a connectivity test. Reply with OK only.", "ping")
	if err != nil {
		msg := errors.Cause(err).Error()
		var statusErr *ai.StatusError
		if errors.As(err, &statusErr) {
			msg = statusErr.Error()
		}
		if utf8.RuneCountInString(msg) > 300 {
			msg = string([]rune(msg)[:300])
		}
		return ctx.ApiError(http.StatusBadRequest, "ai::test_failed", msg)
	}

	if utf8.RuneCountInString(reply) > 500 {
		reply = string([]rune(reply)[:500])
	}
	return ctx.ApiSuccess(dto.TestAISettingsResp{Reply: reply, DurationMs: time.Since(start).Milliseconds()})
}
