-- A hidden offsite copy no longer keeps its document (SetOffsiteCopyState).
-- Rows hidden before that still do: legacy Files manifests, tens of MB each,
-- which every recovery kit carried. Nothing reads a hidden row's doc.
UPDATE offsite_copies SET doc = '' WHERE state = 'hidden' AND doc <> '';
