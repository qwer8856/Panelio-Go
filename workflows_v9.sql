ALTER TABLE panelio_media.task_definitions DROP CONSTRAINT task_definitions_task_key_check;
ALTER TABLE panelio_media.task_definitions ADD CONSTRAINT task_definitions_task_key_check
    CHECK(task_key IN ('infrastructure.health','library.scan','library.incremental','sessions.cleanup','storage.qb','logs.cleanup'));
