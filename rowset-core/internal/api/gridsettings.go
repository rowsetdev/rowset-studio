package api

import (
	"errors"
	"net/http"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/store"
)

const defaultGridDensity = "default"

type gridSettingsBody struct {
	// Saved is false until the user has chosen something.
	Saved       bool   `json:"saved"`
	Density     string `json:"density"`
	DigitGroups bool   `json:"digitGroups"`
}

func (s *Server) gridSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	item, err := s.store.GridSettings(r.Context(), identityFromContext(r.Context()).UserID)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusOK, gridSettingsBody{Density: defaultGridDensity})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the grid settings could not be read")
		return
	}
	writeJSON(w, http.StatusOK, gridSettingsBody{Saved: true, Density: item.Density, DigitGroups: item.DigitGroups})
}

func (s *Server) saveGridSettings(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Density     string `json:"density"`
		DigitGroups bool   `json:"digitGroups"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	switch input.Density {
	case "compact", defaultGridDensity, "roomy":
	default:
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "density must be compact, default or roomy")
		return
	}
	item := store.GridSettings{UserID: identityFromContext(r.Context()).UserID, Density: input.Density, DigitGroups: input.DigitGroups}
	if err := s.store.SaveGridSettings(r.Context(), item); err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "the grid settings could not be saved")
		return
	}
	writeJSON(w, http.StatusOK, gridSettingsBody{Saved: true, Density: item.Density, DigitGroups: item.DigitGroups})
}
