package api

import (
	"github.com/sirupsen/logrus"

	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
)

var Site siteRoute

type siteRoute struct{}

// Get
// @Summary Get the site information
// @Tags Site
// @Description Public information used by the sign-in page, such as whether signing up is allowed.
// @Produce json
// @Success 200 {object} dto.SiteInfo
// @Failure 500 {string} string "Internal server error"
// @ID getSiteInfo
// @Router /site [get]
func (siteRoute) Get(ctx context.Context) error {
	settings, ok := loadSettings(ctx)
	if !ok {
		return nil
	}
	providers, err := db.AuthProviders.ListEnabled(ctx.Request().Context())
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to list enabled auth providers")
		return ctx.ApiServerError()
	}
	mail, err := db.Settings.GetMail(ctx.Request().Context())
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to get mail settings")
		return ctx.ApiServerError()
	}
	info := dto.ToSiteInfo(settings, providers)
	info.EmailNotifications = mail.Ready(settings)
	return ctx.ApiSuccess(info)
}
