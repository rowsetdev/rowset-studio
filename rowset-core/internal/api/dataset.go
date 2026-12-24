package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/rowsetdev/rowset-studio/rowset-core/internal/engine"
)

func (s *Server) createDataset(w http.ResponseWriter, r *http.Request) {
	if !localOriginAllowed(r) || !engine.DuckDBAvailable {
		writeError(w, http.StatusForbidden, "UNSUPPORTED", "file analysis requires a local Rowset build with DuckDB")
		return
	}
	extension := strings.ToLower(filepath.Ext(r.URL.Query().Get("file")))
	switch extension {
	case ".csv", ".json", ".ndjson", ".jsonl", ".parquet":
	default:
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "choose a CSV, JSON, NDJSON or Parquet file")
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" || len(name) > 200 {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "provide a dataset name of up to 200 bytes")
		return
	}

	root, err := filepath.Abs(filepath.Join(filepath.Dir(s.config.DBPath), "datasets"))
	if err == nil {
		err = os.MkdirAll(root, 0o700)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "dataset folder unavailable")
		return
	}
	directory, err := os.MkdirTemp(root, "dataset-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "dataset folder unavailable")
		return
	}
	saved := false
	defer func() {
		if !saved {
			_ = os.RemoveAll(directory)
		}
	}()
	source := filepath.Join(directory, "upload"+extension)
	file, err := os.OpenFile(source, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "upload file unavailable")
		return
	}
	size, copyErr := io.Copy(file, http.MaxBytesReader(w, r.Body, importMaxBytes))
	closeErr := file.Close()
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(copyErr, &tooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "analysis files are limited to 256 MiB")
		return
	case copyErr != nil || closeErr != nil:
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "the upload could not be stored")
		return
	case size == 0:
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "the uploaded file is empty")
		return
	}
	database := filepath.Join(directory, "dataset.duckdb")
	if err := engine.CreateDuckDBDataset(r.Context(), database, source, extension); err != nil {
		writeError(w, http.StatusBadRequest, "DATASET_IMPORT_FAILED", err.Error())
		return
	}
	if err := os.Remove(source); err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not remove the upload")
		return
	}
	input := connectionInput{Name: name, Engine: "duckdb", Database: &database, Environment: "dev"}
	body, err := json.Marshal(input)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not prepare dataset connection")
		return
	}
	saved = s.saveNewConnection(w, r, input, body, nil)
}
