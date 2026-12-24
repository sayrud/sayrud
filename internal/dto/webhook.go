package dto

import (
	"time"
)

// Webhook is a webhook of a project, the secret is only returned when generated.
type Webhook struct {
	UID         string `json:"uid"`
	Description string `json:"description"`
	URL         string `json:"url"`
	// EventTypes are the event types delivered, empty for all.
	EventTypes []string `json:"eventTypes"`
	// TableUIDs are the tables delivered, empty for all; the deleted tables are kept.
	TableUIDs []string `json:"tableUIDs"`
	// BotID only delivers the events addressed to the bot or about its tasks, 0 for all.
	BotID int64 `json:"botId"`
	// SecretPrefix tells the secret apart, e.g. whsec_AbCd.
	SecretPrefix string `json:"secretPrefix"`
	// Status is active, failing (retrying the next event), paused by a manager, or disabled after failing too many times.
	Status string `json:"status" enums:"active,failing,paused,disabled"`
	// FailureCount is the number of the consecutive failures of the next event.
	FailureCount int        `json:"failureCount"`
	FailingSince *time.Time `json:"failingSince" extensions:"x-nullable"`
	// NextAttemptAt is when a failing webhook retries.
	NextAttemptAt  *time.Time `json:"nextAttemptAt" extensions:"x-nullable"`
	DisabledAt     *time.Time `json:"disabledAt" extensions:"x-nullable"`
	LastDeliveryAt *time.Time `json:"lastDeliveryAt" extensions:"x-nullable"`
	LastStatusCode int        `json:"lastStatusCode"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
} // @name Webhook

// WebhookWithSecret is a webhook with the plaintext secret, returned once when the secret is generated.
type WebhookWithSecret struct {
	Webhook *Webhook `json:"webhook"`
	// Secret signs the deliveries, it can not be read again.
	Secret string `json:"secret"`
} // @name WebhookWithSecret

// WebhookDelivery is an attempt to deliver an event, a manual retry or a test.
type WebhookDelivery struct {
	ID int64 `json:"id"`
	// UID is the Sayrud-Delivery-Id header.
	UID       string `json:"uid"`
	EventID   string `json:"eventId"`
	EventType string `json:"eventType"`
	Trigger   string `json:"trigger" enums:"auto,manual,test"`
	// Attempt is the number of the automatic attempt of the event, 0 for the others.
	Attempt    int    `json:"attempt"`
	Status     string `json:"status" enums:"succeeded,failed,skipped"`
	StatusCode int    `json:"statusCode"`
	Error      string `json:"error"`
	DurationMS int    `json:"durationMs"`
	// ResponseBody is the first 4 KiB of the response, only in the single delivery.
	ResponseBody *string   `json:"responseBody,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
} // @name WebhookDelivery

// WebhookDeliveriesResp is a page of the deliveries of a webhook, the newest first.
type WebhookDeliveriesResp struct {
	Items []*WebhookDelivery `json:"items"`
	// NextCursor reads the older deliveries, 0 if there are none.
	NextCursor int64 `json:"nextCursor"`
} // @name WebhookDeliveriesResp
