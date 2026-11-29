-- Two columns nothing reads or writes: issues were never notified one at a
-- time (error_groups.last_notified_at is the one in use), and the chat
-- that MCP tokens could post to moved out to its own app.
--
-- people.email_verified_at is unused too, but the release before this one
-- still names it when it clears an email; it goes one release later, so a
-- rollback to that release still runs.
ALTER TABLE issues DROP COLUMN last_notified_at;
ALTER TABLE mcp_tokens DROP COLUMN can_post_chat;
