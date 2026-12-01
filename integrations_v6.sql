ALTER TABLE panelio_media.audit_events DROP CONSTRAINT audit_events_action_check;
ALTER TABLE panelio_media.audit_events ADD CONSTRAINT audit_events_action_check
    CHECK(action IN ('account_enabled','account_disabled','scan_requested','task_configured','task_triggered',
    'library_created','library_configured','source_created','source_configured','catalog_job_requested',
    'catalog_job_controlled','metadata_match_requested','strm_export_created','strm_export_revoked',
    'storage_job_created','storage_job_controlled','telegram_webhook_registered'));
