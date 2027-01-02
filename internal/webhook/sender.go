package webhook

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/cockroachdb/errors"

	"github.com/wuhan005/sayrud/internal/netguard"
)

const (
	// requestTimeout is the longest time of an attempt, including connecting, the TLS handshake, waiting for and reading the response.
	requestTimeout = 10 * time.Second
	// maxResponseBody is the size of the response body kept.
	maxResponseBody = 4 << 10
	// maxErrorLength is the number of characters of an error kept.
	maxErrorLength = 500
	// MaxURLLength is the longest URL of a webhook.
	MaxURLLength = 2048
)

// ValidateURL checks the URL of a webhook: http or https with a host, without credentials or a fragment. Whether the address is allowed is checked when dialing.
func ValidateURL(raw string) error {
	if raw == "" || len(raw) > MaxURLLength {
		return errors.New("invalid length")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return errors.New("invalid URL")
	}
	return nil
}

// Request is a delivery to send.
type Request struct {
	// URL is the destination of the HTTP POST request.
	URL string
	// Secret is the key used to sign the timestamp and payload.
	Secret string
	// Body contains the exact bytes signed and sent to the receiver.
	Body []byte
	// EventID identifies the event across retries and manual redeliveries.
	EventID string
	// EventType is the event name sent to the receiver, or ping for a test.
	EventType string
	// DeliveryID uniquely identifies this attempt in the Sayrud-Delivery-Id header.
	DeliveryID string
	// SentAt is the signed time.
	SentAt time.Time
}

// Result is the outcome of a delivery.
type Result struct {
	// OK reports whether the receiver returned a 2xx response.
	OK bool
	// StatusCode is the HTTP response status, or zero if no response arrived.
	StatusCode int
	// Error describes the transport failure or unsuccessful response.
	Error string
	// Duration measures the elapsed time of the delivery attempt.
	Duration time.Duration
	// ResponseBody contains up to the first 4 KiB of the response, converted to valid UTF-8.
	ResponseBody string
	// Canceled reports the delivery was interrupted by the caller, e.g. shutting down, and is not a failure of the receiver.
	Canceled bool
}

// Sender posts the deliveries through the guarded dialer.
type Sender struct {
	// Allowlist returns the non-public networks allowed.
	Allowlist func(ctx context.Context) []netip.Prefix
	// Timeout overrides requestTimeout in tests.
	Timeout time.Duration
}

// Send posts the request, it never follows redirects.
func (s *Sender) Send(ctx context.Context, r Request) Result {
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = requestTimeout
	}
	var networks []netip.Prefix
	if s.Allowlist != nil {
		networks = s.Allowlist(ctx)
	}
	dialer := netguard.Dialer(networks)
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
			DisableKeepAlives:     true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	attemptCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	result := Result{}
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, r.URL, bytes.NewReader(r.Body))
	if err != nil {
		result.Error = truncate(fmt.Sprintf("invalid request: %v", err))
		return result
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set(HeaderEventID, r.EventID)
	req.Header.Set(HeaderEventType, r.EventType)
	req.Header.Set(HeaderDeliveryID, r.DeliveryID)
	req.Header.Set(HeaderSignature, Sign(r.Secret, r.SentAt, r.Body))

	resp, err := client.Do(req)
	if err != nil {
		result.Duration = time.Since(start)
		if ctx.Err() != nil {
			result.Canceled = true
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		var blocked *netguard.BlockedError
		if errors.As(err, &blocked) {
			err = blocked
		} else if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("timed out after %s", timeout)
		}
		result.Error = truncate(err.Error())
		return result
	}
	defer func() { _ = resp.Body.Close() }()
	// The body is only kept for display, an incomplete read keeps what has arrived.
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	result.Duration = time.Since(start)
	result.StatusCode = resp.StatusCode
	result.ResponseBody = strings.ToValidUTF8(string(raw), "\uFFFD")
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		result.OK = true
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		result.Error = "redirects are not followed"
	default:
		result.Error = fmt.Sprintf("the receiver responded %d", resp.StatusCode)
	}
	return result
}

func truncate(s string) string {
	runes := []rune(s)
	if len(runes) <= maxErrorLength {
		return s
	}
	return string(runes[:maxErrorLength])
}
