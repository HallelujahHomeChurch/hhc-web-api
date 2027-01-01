-- Keep attempted revision identities independently of the current gate row.
ALTER TABLE hhc_web.bulletin_cutover_generation
 ADD COLUMN attempts jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(attempts)='array'),
 ADD COLUMN superseded_by text REFERENCES hhc_web.bulletin_cutover_generation(generation);
