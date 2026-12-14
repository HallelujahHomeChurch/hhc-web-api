# Historical bulletin inventory preview

This offline operator command compares a restricted source inventory with a CMS
snapshot. It reads one JSON object on stdin and emits one array of decisions in
descending issue order on stdout. It has no network, database or publish mode.
Keep inputs and results outside source control and ordinary logs.

```sh
umask 077
go run ./cmd/bulletin-inventory < "$PRIVATE/inventory.json" > "$PRIVATE/preview.json"
```

Both arrays are required. The example is synthetic.

```json
{
  "Sources": [
    {"Number":1234,"Name":"更新1234期.pdf","Series":"general","Locale":"zh-Hant",
     "SHA256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
     "Kind":"complete"}
  ],
  "Editions": [
    {"Number":1235,"Aliases":[],"Status":"published","PDF":true,"Traditional":true,
     "Simplified":false,"Draft":false}
  ]
}
```

The input producer checks the actual bytes and supplies a basename, lowercase SHA-256,
issue identity, series, locale and evidence class. A filename alone does not prove
that a file is complete. Classify isolated inserts, song sheets, covers and message
files as `part`. Use `uncertain` for insufficient evidence and `damaged` for
unreadable files. Use `complete` only for a whole-issue candidate with supporting
evidence. Optional RevisionDate must be a verified ISO calendar date. Do not use
file timestamps. Record source locations and rejections separately in the restricted
inventory. An archive mirror does not represent another issue.

Each general CMS Edition carries current and historical numbers, state, a published
Traditional PDF flag and optional checksum, two online publication flags, and a
pending edit flag. Match only within the same authorised snapshot. A listing-only
preview is provisional. Missing fields in a UI listing do not prove absence of
drafts, withdrawal, alias collisions, late jobs or changed source bytes.

- `missing` means absent from this snapshot, never permission to create a record.
- `add-reading`, `derive`, and `migrate` describe work on existing content.
  Never replace an existing PDF just because an archive update is available.
- `compare` means different PDF digests. CompareRequired also flags unknown checksums.
- `draft`, `withdrawn`, `check-cms`, `check-source`, `no-source` and `conflict`
  require investigation. Enumerate gaps and Word-only holdings separately.
- Revalidate the authoritative CMS snapshot, source and permission scope before
  preparing any separate operational plan. This preview is not executable.

## Optional rehearsal

Add an Evidence array to request a second, stricter preview. An empty array
holds every issue. For each source use Number, Checksum (SHA-256), Version
(CMS issue version), Traditional and Simplified (published revision numbers),
Checked (completed source and content review), and AbsenceVerified (independent
confirmation that no existing or removed edition would be overwritten).
Zero revisions denote absent revisions. Never derive AbsenceVerified from
a listing alone. A missing row, incomplete review, alias conflict, draft,
withdrawal or source mismatch blocks the affected action.

The result contains stable comparison keys for eligible preview steps.
These keys are not grants. Recompute the plan and validate current source,
authorization and CMS state before any future execution. The command has
no production connection, upload, publish or notification path.
