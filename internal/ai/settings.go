// Package ai calls the global AI model configured by the admins.
package ai

import (
	"github.com/wuhan005/sayrud/internal/sso"
)

// SealAPIKey encrypts the API key of the model by auth.secret_key, it returns empty if the key is empty.
func SealAPIKey(apiKey string) (string, error) {
	if apiKey == "" {
		return "", nil
	}
	return sso.Seal([]byte(apiKey))
}

// OpenAPIKey decrypts the result of SealAPIKey.
func OpenAPIKey(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	raw, err := sso.Open(sealed)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
