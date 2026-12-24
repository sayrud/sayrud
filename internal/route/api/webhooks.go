package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/sirupsen/logrus"
	"github.com/thanhpk/randstr"
	"gorm.io/datatypes"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/eventstream"
	"github.com/wuhan005/sayrud/internal/form"
	"github.com/wuhan005/sayrud/internal/i18n"
	"github.com/wuhan005/sayrud/internal/routeutil"
	"github.com/wuhan005/sayrud/internal/sso"
	"github.com/wuhan005/sayrud/internal/webhook"
)

var Webhook webhookRoute

type webhookRoute struct{}

const (
	webhookSecretPrefix      = "whsec_"
	webhookSecretLength      = 32
	maxWebhookDescriptionLen = 200
)

// webhookReleased is the lease of a webhook nobody holds.
var webhookReleased = time.Unix(0, 0).UTC()

// Webhooker maps the webhook of the webhookUID path parameter as *db.Webhook, it must belong to the project.
func (webhookRoute) Webhooker(ctx context.Context, project *db.Project) error {
	w, err := db.Webhooks.GetByUID(ctx.Request().Context(), project.ID, ctx.Param("webhookUID"))
	if err != nil {
		if errors.Is(err, db.ErrWebhookNotFound) {
			return ctx.ApiError(http.StatusNotFound, "webhook::not_found")
		}
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to get webhook")
		return ctx.ApiServerError()
	}
	ctx.Map(w)
	return nil
}

// toWebhook returns the webhook for the responses, tableUIDs are keyed by table ID.
func toWebhook(w *db.Webhook, tableUIDs map[int64]string) *dto.Webhook {
	out := &dto.Webhook{
		UID:            w.UID,
		Description:    w.Description,
		URL:            w.URL,
		EventTypes:     lo.Ternary(w.EventTypes == nil, []string{}, []string(w.EventTypes)),
		TableUIDs:      []string{},
		BotID:          w.BotID,
		SecretPrefix:   w.SecretPrefix,
		FailureCount:   w.FailureCount,
		FailingSince:   w.FailingSince,
		DisabledAt:     w.DisabledAt,
		LastDeliveryAt: w.LastDeliveryAt,
		LastStatusCode: w.LastStatusCode,
		CreatedAt:      w.CreatedAt,
		UpdatedAt:      w.UpdatedAt,
	}
	for _, id := range w.TableIDs {
		if uid, ok := tableUIDs[id]; ok {
			out.TableUIDs = append(out.TableUIDs, uid)
		}
	}
	switch {
	case w.Enabled && w.FailureCount > 0:
		out.Status = "failing"
		next := w.NextAttemptAt
		out.NextAttemptAt = &next
	case w.Enabled:
		out.Status = "active"
	case w.DisabledReason == db.WebhookDisabledFailing:
		out.Status = "disabled"
	default:
		out.Status = "paused"
	}
	return out
}

// webhookTables returns the UIDs of the tables of the webhooks keyed by ID.
func webhookTables(ctx context.Context, project *db.Project, list ...*db.Webhook) (map[int64]string, error) {
	var ids []int64
	for _, w := range list {
		ids = append(ids, w.TableIDs...)
	}
	return db.SLTables.UIDsByIDs(ctx.Request().Context(), project.ID, lo.Uniq(ids))
}

func toWebhookDelivery(d *db.WebhookDelivery, withBody bool) *dto.WebhookDelivery {
	out := &dto.WebhookDelivery{
		ID:         d.ID,
		UID:        d.UID,
		EventID:    d.EventID,
		EventType:  d.EventType,
		Trigger:    d.Trigger,
		Attempt:    d.Attempt,
		Status:     d.Status,
		StatusCode: d.StatusCode,
		Error:      d.Error,
		DurationMS: d.DurationMS,
		CreatedAt:  d.CreatedAt,
	}
	if withBody {
		body := d.ResponseBody
		out.ResponseBody = &body
	}
	return out
}

// respondWebhook writes the webhook with the UIDs of its tables.
func respondWebhook(ctx context.Context, project *db.Project, w *db.Webhook) error {
	tables, err := webhookTables(ctx, project, w)
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to resolve webhook tables")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(toWebhook(w, tables))
}

// webhookConfig validates the form, it writes the 400 response and returns false if invalid.
func webhookConfig(ctx context.Context, project *db.Project, f form.SaveWebhook) (string, string, []string, []int64, bool) {
	url := strings.TrimSpace(f.URL)
	if err := webhook.ValidateURL(url); err != nil {
		_ = ctx.ApiError(http.StatusBadRequest, "webhook::invalid_url")
		return "", "", nil, nil, false
	}
	description := strings.TrimSpace(f.Description)
	if utf8.RuneCountInString(description) > maxWebhookDescriptionLen {
		_ = ctx.ApiError(http.StatusBadRequest, "webhook::description_too_long", maxWebhookDescriptionLen)
		return "", "", nil, nil, false
	}
	var types []string
	for _, pattern := range f.EventTypes {
		matched, err := eventstream.MatchTypes(strings.TrimSpace(pattern))
		if err != nil {
			_ = ctx.ApiError(http.StatusBadRequest, "webhook::invalid_event_type", pattern)
			return "", "", nil, nil, false
		}
		types = append(types, matched...)
	}
	uids := lo.Uniq(f.TableUIDs)
	if len(uids) > eventstream.MaxTables {
		_ = ctx.ApiError(http.StatusBadRequest, "events::too_many_tables", eventstream.MaxTables)
		return "", "", nil, nil, false
	}
	resolved, err := db.SLTables.ResolveUIDs(ctx.Request().Context(), project.ID, uids)
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to resolve tables")
		_ = ctx.ApiServerError()
		return "", "", nil, nil, false
	}
	tableIDs := make([]int64, 0, len(uids))
	for _, uid := range uids {
		id, ok := resolved[uid]
		if !ok {
			_ = ctx.ApiError(http.StatusBadRequest, "webhook::table_not_found", uid)
			return "", "", nil, nil, false
		}
		tableIDs = append(tableIDs, id)
	}
	return url, description, eventstream.SortedTypes(types), tableIDs, true
}

// webhookBot checks the bot whose events are delivered is in the project, it writes the response and returns false if not.
func webhookBot(ctx context.Context, tx dbutil.Transactor, project *db.Project, id int64) bool {
	if id == 0 {
		return true
	}
	directory, err := routeutil.LoadDirectory(ctx.Request().Context(), gormOf(tx), project.ID)
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to load members")
		_ = ctx.ApiServerError()
		return false
	}
	if user := directory.User(id); user == nil || !user.IsBot() || !directory.IsMember(id) {
		_ = ctx.ApiError(http.StatusBadRequest, "webhook::bot_not_found")
		return false
	}
	return true
}

// newWebhookSecret returns a new secret and its sealed form.
func newWebhookSecret(ctx context.Context) (string, string, bool) {
	if !sso.SecretsReady() {
		_ = ctx.ApiError(http.StatusBadRequest, "credential::secret_key_required")
		return "", "", false
	}
	secret := webhookSecretPrefix + randstr.String(webhookSecretLength)
	sealed, err := sso.Seal([]byte(secret))
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to seal webhook secret")
		_ = ctx.ApiServerError()
		return "", "", false
	}
	return secret, sealed, true
}

// ListWebhooks
// @Summary List the webhooks of a project
// @Tags Webhooks
// @Description Only the managers can manage the webhooks, in the web app: an access token gets 403.
// @Description A webhook posts each event of the stream as JSON in order, with the headers Sayrud-Event-Id, Sayrud-Event-Type, Sayrud-Delivery-Id and Sayrud-Signature: t=<unix seconds>,v1=<hex HMAC-SHA256 of t + "." + body with the secret>.
// @Description Receivers should compute the signature over the raw body, compare it in constant time, accept any v1 value, reject a t more than 5 minutes away from now, and deduplicate by Sayrud-Event-Id since a delivery may be repeated.
// @Description A response other than 2xx is a failure, redirects are not followed; the event is retried after 10s, 1m, 5m, 15m, 30m, 1h, 2h, 4h, 8h, 12h, 24h and 24h (±10%), and the webhook is disabled after the 13th consecutive failure.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Success 200 {array} dto.Webhook
// @Failure 403 {string} string "Not a manager, or called with an access token"
// @Failure 404 {string} string "Project not found"
// @Failure 500 {string} string "Internal server error"
// @ID listWebhooks
// @Router /projects/{projectUID}/webhooks [get]
func (webhookRoute) List(ctx context.Context, project *db.Project) error {
	list, err := db.Webhooks.List(ctx.Request().Context(), project.ID)
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to list webhooks")
		return ctx.ApiServerError()
	}
	tables, err := webhookTables(ctx, project, list...)
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to resolve webhook tables")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(lo.Map(list, func(w *db.Webhook, _ int) *dto.Webhook { return toWebhook(w, tables) }))
}

// CreateWebhook
// @Summary Create a webhook
// @Tags Webhooks
// @Description The webhook starts from the current position of the stream. The secret is returned only once.
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param data body form.SaveWebhook true "Webhook"
// @Success 200 {object} dto.WebhookWithSecret
// @Failure 400 {string} string "Invalid URL, event type or table, too many webhooks, or no secret key configured"
// @Failure 403 {string} string "Not a manager, or called with an access token"
// @Failure 404 {string} string "Project not found"
// @Failure 500 {string} string "Internal server error"
// @ID createWebhook
// @Router /projects/{projectUID}/webhooks [post]
func (webhookRoute) Create(ctx context.Context, tx dbutil.Transactor, user *db.User, locale i18n.Locale, project *db.Project, f form.SaveWebhook) error {
	c := ctx.Request().Context()
	url, description, types, tableIDs, ok := webhookConfig(ctx, project, f)
	if !ok || !webhookBot(ctx, tx, project, f.BotID) {
		return nil
	}
	count, err := db.Webhooks.Count(c, project.ID)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to count webhooks")
		return ctx.ApiServerError()
	}
	if count >= db.MaxWebhooksPerProject {
		return ctx.ApiError(http.StatusBadRequest, "webhook::too_many", db.MaxWebhooksPerProject)
	}
	secret, sealed, ok := newWebhookSecret(ctx)
	if !ok {
		return nil
	}
	head, err := db.ProjectEvents.Head(c, project.ID)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to get event head")
		return ctx.ApiServerError()
	}
	w := &db.Webhook{
		ProjectID:     project.ID,
		Description:   description,
		URL:           url,
		EventTypes:    datatypes.JSONSlice[string](types),
		TableIDs:      datatypes.JSONSlice[int64](tableIDs),
		BotID:         f.BotID,
		SecretSealed:  sealed,
		SecretPrefix:  secret[:len(webhookSecretPrefix)+4],
		Lang:          locale.Lang(),
		Enabled:       true,
		CursorSeq:     head.LastSeq,
		NextAttemptAt: dbutil.Now(),
		LockedUntil:   webhookReleased,
		CreatedBy:     user.ID,
		UpdatedBy:     user.ID,
	}
	if err := db.Webhooks.Create(c, w); err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to create webhook")
		return ctx.ApiServerError()
	}
	tables, err := webhookTables(ctx, project, w)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to resolve webhook tables")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(dto.WebhookWithSecret{Webhook: toWebhook(w, tables), Secret: secret})
}

// GetWebhook
// @Summary Get a webhook
// @Tags Webhooks
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param webhookUID path string true "Webhook UID"
// @Success 200 {object} dto.Webhook
// @Failure 403 {string} string "Not a manager, or called with an access token"
// @Failure 404 {string} string "Project or webhook not found"
// @Failure 500 {string} string "Internal server error"
// @ID getWebhook
// @Router /projects/{projectUID}/webhooks/{webhookUID} [get]
func (webhookRoute) Get(ctx context.Context, project *db.Project, w *db.Webhook) error {
	return respondWebhook(ctx, project, w)
}

// resumeColumns are the changes resuming the deliveries of a webhook now.
func resumeColumns(userID int64) map[string]interface{} {
	return map[string]interface{}{
		"enabled":         true,
		"disabled_reason": "",
		"disabled_at":     nil,
		"failure_count":   0,
		"failing_since":   nil,
		"next_attempt_at": dbutil.Now(),
		"updated_by":      userID,
	}
}

// UpdateWebhook
// @Summary Update a webhook
// @Tags Webhooks
// @Description Change the configuration, the pending events are delivered with it. enabled false pauses the webhook, true resumes it from where it stopped.
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param webhookUID path string true "Webhook UID"
// @Param data body form.SaveWebhook true "Webhook"
// @Success 200 {object} dto.Webhook
// @Failure 400 {string} string "Invalid URL, event type or table"
// @Failure 403 {string} string "Not a manager, or called with an access token"
// @Failure 404 {string} string "Project or webhook not found"
// @Failure 500 {string} string "Internal server error"
// @ID updateWebhook
// @Router /projects/{projectUID}/webhooks/{webhookUID} [put]
func (webhookRoute) Update(ctx context.Context, tx dbutil.Transactor, hub *collab.Hub, user *db.User, locale i18n.Locale, project *db.Project, w *db.Webhook, f form.SaveWebhook) error {
	c := ctx.Request().Context()
	url, description, types, tableIDs, ok := webhookConfig(ctx, project, f)
	if !ok || !webhookBot(ctx, tx, project, f.BotID) {
		return nil
	}
	columns := map[string]interface{}{
		"url":         url,
		"description": description,
		"event_types": datatypes.JSONSlice[string](types),
		"table_ids":   datatypes.JSONSlice[int64](tableIDs),
		"bot_id":      f.BotID,
		"lang":        locale.Lang(),
		"updated_by":  user.ID,
	}
	if f.Enabled != nil && *f.Enabled != w.Enabled {
		if *f.Enabled {
			for k, v := range resumeColumns(user.ID) {
				columns[k] = v
			}
		} else {
			columns["enabled"], columns["disabled_reason"], columns["disabled_at"] = false, db.WebhookDisabledManual, dbutil.Now()
		}
	}
	if err := db.Webhooks.Update(c, w.ID, columns); err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to update webhook")
		return ctx.ApiServerError()
	}
	hub.WakeEventWaiters(project.ID)
	updated, err := db.Webhooks.GetByID(c, w.ID)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to reload webhook")
		return ctx.ApiServerError()
	}
	return respondWebhook(ctx, project, updated)
}

// DeleteWebhook
// @Summary Delete a webhook
// @Tags Webhooks
// @Description The deliveries of the webhook are deleted with it.
// @Param projectUID path string true "Project UID"
// @Param webhookUID path string true "Webhook UID"
// @Success 204 "No Content"
// @Failure 403 {string} string "Not a manager, or called with an access token"
// @Failure 404 {string} string "Project or webhook not found"
// @Failure 500 {string} string "Internal server error"
// @ID deleteWebhook
// @Router /projects/{projectUID}/webhooks/{webhookUID} [delete]
func (webhookRoute) Delete(ctx context.Context, w *db.Webhook) error {
	if err := db.Webhooks.Delete(ctx.Request().Context(), w.ID); err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to delete webhook")
		return ctx.ApiServerError()
	}
	return ctx.Status(http.StatusNoContent)
}

// RegenerateWebhookSecret
// @Summary Regenerate the secret of a webhook
// @Tags Webhooks
// @Description The old secret stops working at once. The new secret is returned only once.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param webhookUID path string true "Webhook UID"
// @Success 200 {object} dto.WebhookWithSecret
// @Failure 400 {string} string "No secret key configured"
// @Failure 403 {string} string "Not a manager, or called with an access token"
// @Failure 404 {string} string "Project or webhook not found"
// @Failure 500 {string} string "Internal server error"
// @ID regenerateWebhookSecret
// @Router /projects/{projectUID}/webhooks/{webhookUID}/secret [post]
func (webhookRoute) RegenerateSecret(ctx context.Context, user *db.User, project *db.Project, w *db.Webhook) error {
	c := ctx.Request().Context()
	secret, sealed, ok := newWebhookSecret(ctx)
	if !ok {
		return nil
	}
	prefix := secret[:len(webhookSecretPrefix)+4]
	if err := db.Webhooks.Update(c, w.ID, map[string]interface{}{"secret_sealed": sealed, "secret_prefix": prefix, "updated_by": user.ID}); err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to update webhook secret")
		return ctx.ApiServerError()
	}
	w.SecretSealed, w.SecretPrefix = sealed, prefix
	tables, err := webhookTables(ctx, project, w)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to resolve webhook tables")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(dto.WebhookWithSecret{Webhook: toWebhook(w, tables), Secret: secret})
}

// ResumeWebhook
// @Summary Resume the deliveries of a webhook
// @Tags Webhooks
// @Description Enable a paused, retrying or disabled webhook, clear its failures and deliver at once; skipBacklog continues from the current position.
// @Accept json
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param webhookUID path string true "Webhook UID"
// @Param data body form.ResumeWebhook true "Options"
// @Success 200 {object} dto.Webhook
// @Failure 403 {string} string "Not a manager, or called with an access token"
// @Failure 404 {string} string "Project or webhook not found"
// @Failure 500 {string} string "Internal server error"
// @ID resumeWebhook
// @Router /projects/{projectUID}/webhooks/{webhookUID}/resume [post]
func (webhookRoute) Resume(ctx context.Context, hub *collab.Hub, user *db.User, project *db.Project, w *db.Webhook, f form.ResumeWebhook) error {
	c := ctx.Request().Context()
	columns := resumeColumns(user.ID)
	if f.SkipBacklog {
		head, err := db.ProjectEvents.Head(c, project.ID)
		if err != nil {
			logrus.WithContext(c).WithError(err).Error("Failed to get event head")
			return ctx.ApiServerError()
		}
		columns["cursor_seq"] = head.LastSeq
	}
	if err := db.Webhooks.Update(c, w.ID, columns); err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to resume webhook")
		return ctx.ApiServerError()
	}
	hub.WakeEventWaiters(project.ID)
	updated, err := db.Webhooks.GetByID(c, w.ID)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to reload webhook")
		return ctx.ApiServerError()
	}
	return respondWebhook(ctx, project, updated)
}

// TestWebhook
// @Summary Send a test request to a webhook
// @Tags Webhooks
// @Description Post a signed {"type": "ping"} request now and return its delivery, the stream is not affected.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param webhookUID path string true "Webhook UID"
// @Success 200 {object} dto.WebhookDelivery
// @Failure 403 {string} string "Not a manager, or called with an access token"
// @Failure 404 {string} string "Project or webhook not found"
// @Failure 500 {string} string "Internal server error"
// @ID testWebhook
// @Router /projects/{projectUID}/webhooks/{webhookUID}/test [post]
func (webhookRoute) Test(ctx context.Context, dispatcher *webhook.Dispatcher, project *db.Project, w *db.Webhook) error {
	delivery, err := dispatcher.Ping(ctx.Request().Context(), w, project)
	if err != nil || delivery.CreatedAt.IsZero() {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to test webhook")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(toWebhookDelivery(delivery, true))
}

// ListWebhookDeliveries
// @Summary List the deliveries of a webhook
// @Tags Webhooks
// @Description The deliveries are kept as long as the events, the newest first, without the response bodies.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param webhookUID path string true "Webhook UID"
// @Param cursor query int false "nextCursor of the previous page"
// @Param limit query int false "Number of deliveries, 20 by default and at most 100"
// @Success 200 {object} dto.WebhookDeliveriesResp
// @Failure 403 {string} string "Not a manager, or called with an access token"
// @Failure 404 {string} string "Project or webhook not found"
// @Failure 500 {string} string "Internal server error"
// @ID listWebhookDeliveries
// @Router /projects/{projectUID}/webhooks/{webhookUID}/deliveries [get]
func (webhookRoute) ListDeliveries(ctx context.Context, w *db.Webhook) error {
	limit := pageLimit(ctx)
	before, _ := strconv.ParseInt(ctx.Query("cursor"), 10, 64)
	list, err := db.Webhooks.ListDeliveries(ctx.Request().Context(), w.ID, before, limit+1)
	if err != nil {
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to list webhook deliveries")
		return ctx.ApiServerError()
	}
	resp := dto.WebhookDeliveriesResp{Items: []*dto.WebhookDelivery{}}
	if len(list) > limit {
		list = list[:limit]
		resp.NextCursor = list[limit-1].ID
	}
	for _, d := range list {
		resp.Items = append(resp.Items, toWebhookDelivery(d, false))
	}
	return ctx.ApiSuccess(resp)
}

// webhookDelivery returns the delivery of the deliveryID path parameter, it writes the response and returns nil if absent.
func webhookDelivery(ctx context.Context, w *db.Webhook) *db.WebhookDelivery {
	id, _ := strconv.ParseInt(ctx.Param("deliveryID"), 10, 64)
	d, err := db.Webhooks.GetDelivery(ctx.Request().Context(), w.ID, id)
	if err != nil {
		if errors.Is(err, db.ErrWebhookDeliveryNotFound) {
			_ = ctx.ApiError(http.StatusNotFound, "webhook::delivery_not_found")
			return nil
		}
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to get webhook delivery")
		_ = ctx.ApiServerError()
		return nil
	}
	return d
}

// GetWebhookDelivery
// @Summary Get a delivery of a webhook
// @Tags Webhooks
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param webhookUID path string true "Webhook UID"
// @Param deliveryID path int true "Delivery ID"
// @Success 200 {object} dto.WebhookDelivery
// @Failure 403 {string} string "Not a manager, or called with an access token"
// @Failure 404 {string} string "Project, webhook or delivery not found"
// @Failure 500 {string} string "Internal server error"
// @ID getWebhookDelivery
// @Router /projects/{projectUID}/webhooks/{webhookUID}/deliveries/{deliveryID} [get]
func (webhookRoute) GetDelivery(ctx context.Context, w *db.Webhook) error {
	d := webhookDelivery(ctx, w)
	if d == nil {
		return nil
	}
	return ctx.ApiSuccess(toWebhookDelivery(d, true))
}

// RetryWebhookDelivery
// @Summary Retry a delivery of a webhook
// @Tags Webhooks
// @Description Send the event of the delivery again now as a new manual delivery, the position and the failures of the webhook stay the same.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param webhookUID path string true "Webhook UID"
// @Param deliveryID path int true "Delivery ID"
// @Success 200 {object} dto.WebhookDelivery
// @Failure 403 {string} string "Not a manager, or called with an access token"
// @Failure 404 {string} string "Project, webhook or delivery not found"
// @Failure 410 {string} string "The event has been pruned"
// @Failure 500 {string} string "Internal server error"
// @ID retryWebhookDelivery
// @Router /projects/{projectUID}/webhooks/{webhookUID}/deliveries/{deliveryID}/retry [post]
func (webhookRoute) RetryDelivery(ctx context.Context, dispatcher *webhook.Dispatcher, project *db.Project, w *db.Webhook) error {
	previous := webhookDelivery(ctx, w)
	if previous == nil {
		return nil
	}
	delivery, err := dispatcher.Redeliver(ctx.Request().Context(), w, project, previous)
	if err != nil {
		if errors.Is(err, webhook.ErrEventExpired) {
			return ctx.ApiError(http.StatusGone, "webhook::event_expired")
		}
		logrus.WithContext(ctx.Request().Context()).WithError(err).Error("Failed to retry webhook delivery")
		return ctx.ApiServerError()
	}
	if delivery.CreatedAt.IsZero() {
		// The request was canceled before the delivery finished.
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(toWebhookDelivery(delivery, true))
}
