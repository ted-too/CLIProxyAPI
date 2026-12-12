package handlers

import (
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/problems"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
)

// noteUnknownModel tells the problems tracker when a request is refused
// because no credential offers its model. Such a request never reaches a
// provider and leaves no usage record, so nothing else would show it. It is
// called once per request, where the refusal is final: looking a model up
// to ask what it supports is not a request for it.
func (h *BaseAPIHandler) noteUnknownModel(modelName string, refusal *interfaces.ErrorMessage) {
	if refusal == nil || refusal.StatusCode != http.StatusBadRequest {
		return
	}
	resolved := h.ResolveRequestedModelName(modelName)
	base := strings.TrimSpace(thinking.ParseSuffix(resolved).ModelName)
	if base == "" || len(RegisteredModelProviders(resolved, base)) > 0 {
		// Refused for another reason, such as an image model on a text route.
		return
	}
	problems.Default().NoteUnknownModel(base)
}
