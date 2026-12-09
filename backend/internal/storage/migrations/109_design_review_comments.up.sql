-- Design comments (design workflow): anchor a review comment to a design
-- revision + artifact. start_line/end_line = 0 means a whole-artifact comment.
ALTER TABLE task_review_comments ADD COLUMN design_revision_id TEXT;
ALTER TABLE task_review_comments ADD COLUMN artifact_path TEXT;
CREATE INDEX idx_review_comments_design_rev ON task_review_comments(design_revision_id);
