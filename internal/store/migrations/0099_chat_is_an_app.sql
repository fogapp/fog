-- Chat is an app now (docs/chat-moved.md). Two things fog kept only for it
-- end here; what chat itself held — its rooms, people's devices and keys —
-- stays untouched until it has been moved to the app, and a later release
-- lets it go.

-- The sessions fog minted for chat's devices: a browser's chat credential,
-- a native client's token. The app signs its own devices in, and these
-- were already no one to fog's own routes.
DELETE FROM people_sessions
WHERE device_id IS NOT NULL OR issued_as IN ('chat', 'chat-host', 'device');

-- The chat capability between paired fogs. Households' chats are
-- introduced to each other as apps are (apps.introduce) and talk directly.
DELETE FROM fed_capabilities WHERE capability = 'chat';
