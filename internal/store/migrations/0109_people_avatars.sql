-- A person's picture: one per person, shared with every app that signs
-- them in (the OIDC picture claim, the app people directory, SCIM photos).
--
-- avatar_key names the picture's address, /avatar/<key>. It is random,
-- made the first time a picture is set and kept afterwards, so an app that
-- stored the address shows the new picture when the person changes it —
-- and nobody can walk addresses to collect the household's faces. version
-- is the upload's unix milliseconds: the ?v= that moves caches along.
ALTER TABLE people ADD COLUMN avatar_key TEXT;
CREATE UNIQUE INDEX idx_people_avatar_key ON people(avatar_key);

CREATE TABLE people_avatars (
    person_id   INTEGER PRIMARY KEY REFERENCES people(id) ON DELETE CASCADE,
    image       BLOB NOT NULL,                     -- PNG, re-encoded by fog
    version     INTEGER NOT NULL,
    updated_at  TEXT NOT NULL
);
