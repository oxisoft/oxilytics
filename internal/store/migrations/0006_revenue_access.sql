-- +goose Up
-- Who may see money (OL-38, v1.1.0).
--
-- Admins always see revenue. A viewer sees it only when an admin switched it
-- on for that account. API tokens see it only when created with the revenue
-- capability, which like can_run_sync is fixed at creation. Both columns are
-- NOT NULL DEFAULT 0, so every existing viewer, token, the MCP and the mobile
-- app keep exactly the view they had before.
ALTER TABLE users ADD COLUMN view_revenue INTEGER NOT NULL DEFAULT 0;
ALTER TABLE api_tokens ADD COLUMN can_view_revenue INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE api_tokens DROP COLUMN can_view_revenue;
ALTER TABLE users DROP COLUMN view_revenue;
