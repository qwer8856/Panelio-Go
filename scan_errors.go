package main

import (
	"context"
	"errors"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type sourceScanError struct {
	Code, Stage, FolderID string
	Cause                 error
}

func (e *sourceScanError) Error() string { return e.Code }
func (e *sourceScanError) Unwrap() error { return e.Cause }
func scanFailure(code, stage, folder string, cause error) error {
	if code == "" {
		code = scanErrorCode(cause)
	}
	return &sourceScanError{code, stage, folder, cause}
}
func scanErrorCode(err error) string {
	var source *sourceScanError
	if errors.As(err, &source) {
		return source.Code
	}
	var provider *providerError
	if errors.As(err, &provider) {
		return provider.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "scan_timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "scan_interrupted"
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "scan_source_unavailable"
	}
	if errors.Is(err, fs.ErrPermission) {
		return "scan_directory_denied"
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "scan_directory_missing"
	}
	var database *pgconn.PgError
	if errors.As(err, &database) {
		return "scan_database_failed"
	}
	if err == nil {
		return "scan_execution_failed"
	}
	switch err.Error() {
	case "Google Drive is not configured":
		return "google_drive_not_configured"
	case "Google Drive authorization or permission was rejected", "Google Drive authorization expired; refresh token was rejected":
		return "drive_access_denied"
	case "Google Drive file or folder was not found":
		return "drive_folder_not_found"
	case "Google Drive quota limit reached; retry later":
		return "drive_rate_limited"
	case "Google Drive is temporarily unavailable", "Google Drive service is unavailable", "Google OAuth service is unavailable":
		return "drive_connection_failed"
	case "Google Drive search was incomplete; scan was not applied":
		return "drive_incomplete_search"
	case "Google Drive returned invalid metadata", "Google Drive returned invalid file metadata", "Google Drive returned invalid file size", "Google OAuth returned an invalid token response":
		return "drive_invalid_response"
	}
	return "scan_execution_failed"
}

// Store only known codes and identifiers, never provider response text or credentials.
func scanErrorDetail(err error) map[string]string {
	out := map[string]string{"code": scanErrorCode(err), "stage": "apply_index"}
	var source *sourceScanError
	if errors.As(err, &source) {
		out["stage"] = source.Stage
		if googleFileIDPattern.MatchString(source.FolderID) {
			out["folder_id"] = source.FolderID
		}
	}
	var database *pgconn.PgError
	if errors.As(err, &database) {
		out["database_code"] = database.Code
	}
	return out
}
