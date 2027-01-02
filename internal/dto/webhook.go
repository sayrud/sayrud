package dto

import (
	"time"
)

// Webhook is a webhook of a project, the secret is only returned when generated.
type Webhook struct {
	// UID is the public identifier used to manage the webhook.
	UID string `json:"uid"`
	// Description is the manager's note about the purpose of this webhook.
	Description string `json:"description"`
	// URL is the destination for signed HTTP POST requests.
	URL string `json:"url"`
	// EventTypes are the event types delivered, empty for all.
	EventTypes []string `json:"eventTypes"`
	// TableUIDs are the tables delivered, empty for all; the deleted tables are kept.
	TableUIDs []string `json:"tableUIDs"`
	// SecretPrefix tells the secret apart, e.g. whsec_AbCd.
	SecretPrefix string `json:"secretPrefix"`
	// Status is active, failing (retrying the next event), paused by a manager, or disabled after failing too many times.
	Status string `json:"status" enums:"active,failing,paused,disabled"`
	// FailureCount is the number of the consecutive failures of the next event.
	FailureCount int `json:"failureCount"`
	// FailingSince marks the start of the current streak of delivery failures.
	FailingSince *time.Time `json:"failingSince" extensions:"x-nullable"`
	// NextAttemptAt is when a failing webhook retries.
	NextAttemptAt *time.Time `json:"nextAttemptAt" extensions:"x-nullable"`
	// DisabledAt records when automatic delivery was disabled.
	DisabledAt *time.Time `json:"disabledAt" extensions:"x-nullable"`
	// LastDeliveryAt records the most recent automatic delivery attempt.
	LastDeliveryAt *time.Time `json:"lastDeliveryAt" extensions:"x-nullable"`
	// LastStatusCode is the HTTP status of the last automatic delivery, or zero if no response arrived.
	LastStatusCode int `json:"lastStatusCode"`
	// CreatedAt records when the webhook was registered.
	CreatedAt time.Time `json:"createdAt"`
	// UpdatedAt records when the webhook was last updated.
	UpdatedAt time.Time `json:"updatedAt"`
} // @name Webhook

// WebhookWithSecret is a webhook with the plaintext secret, returned once when the secret is generated.
type WebhookWithSecret struct {
	// Webhook contains the settings of the webhook that uses the newly generated secret.
	Webhook *Webhook `json:"webhook"`
	// Secret signs the deliveries, it can not be read again.
	Secret string `json:"secret"`
} // @name WebhookWithSecret

// WebhookDelivery is an attempt to deliver an event, a manual retry or a test.
type WebhookDelivery struct {
	// ID identifies the delivery attempt for inspection or redelivery.
	ID int64 `json:"id"`
	// UID is the Sayrud-Delivery-Id header.
	UID string `json:"uid"`
	// EventID identifies the event across delivery attempts.
	EventID string `json:"eventId"`
	// EventType is the project event type, or ping for a test delivery.
	EventType string `json:"eventType"`
	// Trigger distinguishes automatic attempts, manual retries, and test deliveries.
	Trigger string `json:"trigger" enums:"auto,manual,test"`
	// Attempt is the number of the automatic attempt of the event, 0 for the others.
	Attempt int `json:"attempt"`
	// Status indicates whether delivery succeeded, failed, or was skipped.
	Status string `json:"status" enums:"succeeded,failed,skipped"`
	// StatusCode is the HTTP response status, or zero if no response arrived.
	StatusCode int `json:"statusCode"`
	// Error describes why the delivery failed or was skipped.
	Error string `json:"error"`
	// DurationMS is the elapsed time of the delivery attempt in milliseconds.
	DurationMS int `json:"durationMs"`
	// ResponseBody is the first 4 KiB of the response, only in the single delivery.
	ResponseBody *string `json:"responseBody,omitempty"`
	// CreatedAt records when this delivery attempt was logged.
	CreatedAt time.Time `json:"createdAt"`
} // @name WebhookDelivery

// WebhookDeliveriesResp is a page of the deliveries of a webhook, the newest first.
type WebhookDeliveriesResp struct {
	// Items are the delivery attempts on this page, newest first.
	Items []*WebhookDelivery `json:"items"`
	// NextCursor reads the older deliveries, 0 if there are none.
	NextCursor int64 `json:"nextCursor"`
} // @name WebhookDeliveriesResp
