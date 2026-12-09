DROP INDEX IF EXISTS idx_review_comments_design_rev;
ALTER TABLE task_review_comments DROP COLUMN artifact_path;
ALTER TABLE task_review_comments DROP COLUMN design_revision_id;
