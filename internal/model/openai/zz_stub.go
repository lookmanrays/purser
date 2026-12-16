// Package openai supplies the gateway's OpenAI-compatible provider.
package openai

import (
	"net/http"

	"github.com/lookmanrays/purser/internal/model"
)

var unimplemented = func() { panic("unimplemented: P3-01a") }

// New builds the gateway's OpenAI-compatible provider.
func New(_ string, _ model.ProviderConfig) (model.Provider, error) {
	unimplemented()
	return nil, nil
}

// NewWithClient builds the provider using the given HTTP client.
func NewWithClient(_ string, _ model.ProviderConfig, _ *http.Client) (model.Provider, error) {
	unimplemented()
	return nil, nil
}
