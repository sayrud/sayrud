// Package webhook posts the events of the projects to the subscribed URLs in order, signed and retried with backoff.
package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strconv"
	"strings"
	"time"
)

// The request headers of the deliveries.
const (
	HeaderEventID    = "Sayrud-Event-Id"
	HeaderEventType  = "Sayrud-Event-Type"
	HeaderDeliveryID = "Sayrud-Delivery-Id"
	HeaderSignature  = "Sayrud-Signature"
	UserAgent        = "Sayrud-Webhook/1"
)

// SignatureTolerance is the largest difference between the signed time and now that the receivers should accept.
const SignatureTolerance = 5 * time.Minute

// Sign returns the Sayrud-Signature header of the body sent at t: t=<unix>,v1=<hex(HMAC-SHA256(secret, t + "." + body))>.
func Sign(secret string, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return "t=" + ts + ",v1=" + signature(secret, ts, body)
}

func signature(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// Verify checks the Sayrud-Signature header the way the receivers should: any v1 signature matches and the time is within the tolerance of now.
func Verify(secret string, body []byte, header string, now time.Time, tolerance time.Duration) bool {
	var ts string
	var signatures []string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts = v
		case "v1":
			signatures = append(signatures, v)
		}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || math.Abs(now.Sub(time.Unix(sec, 0)).Seconds()) > tolerance.Seconds() {
		return false
	}
	expected := signature(secret, ts, body)
	for _, s := range signatures {
		if hmac.Equal([]byte(s), []byte(expected)) {
			return true
		}
	}
	return false
}

// RetrySchedule is the wait after the nth consecutive failure of an event, before the jitter.
var RetrySchedule = []time.Duration{
	10 * time.Second,
	time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
	time.Hour,
	2 * time.Hour,
	4 * time.Hour,
	8 * time.Hour,
	12 * time.Hour,
	24 * time.Hour,
	24 * time.Hour,
}

// MaxFailures is the number of consecutive failures disabling a webhook: the first attempt and all the retries.
var MaxFailures = len(RetrySchedule) + 1

// RetryJitter is the largest fraction a wait is randomly shortened or lengthened by.
const RetryJitter = 0.1

// RetryDelay returns the wait after the nth consecutive failure, jitter is in [-1, 1] and scales RetryJitter.
func RetryDelay(failures int, jitter float64) time.Duration {
	if failures < 1 {
		failures = 1
	}
	base := RetrySchedule[min(failures, len(RetrySchedule))-1]
	return time.Duration(float64(base) * (1 + RetryJitter*max(-1, min(1, jitter))))
}
