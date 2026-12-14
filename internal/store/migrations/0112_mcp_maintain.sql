-- An MCP token may change what an app runs through Maintenance (approve a
-- case's plan, edit a patch stack, restack, send a patch upstream or to
-- Patch) only if the operator minted it with this right. Reads and talking
-- to a case need none. Existing tokens get the narrow default.
ALTER TABLE mcp_tokens ADD COLUMN can_maintain INTEGER NOT NULL DEFAULT 0;
