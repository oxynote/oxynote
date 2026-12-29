# AGENTS.md

Core-side document invariants: branches, files, hooks, search, tags.
Cross-service storage rules (Hocuspocus, Yjs) live in
[server/AGENTS.md](../../../AGENTS.md); Go standards in
[server/core/AGENTS.md](../../AGENTS.md).

## Branches

- **The main branch is identified by its `default` flag, not its name**: the
  tree join keys on it, and `Document.ApplyBranchUpdate` refuses to rename
  it. `NewDocument` and `Duplicate` set `Default: true`; forks must not.
- **Duplication copies, never shares**: `Document.Duplicate` regenerates
  every block uid, rewrites image/file `src` paths to the new document (the
  file id is read off the src), and returns old→new maps for files (copied
  server-side) and block uids (hooks re-anchored; unmapped ones dropped).
- **Create, move and delete pages only through `manager`**: it checks
  access, records and announces.
- A content change calls `comment/manager`'s `ScheduleCheck`.

## History entries

`document_branch_history_entries` are restorable snapshots: name, icon,
content, hook definitions (type, block, settings; never watcher state)
and the author. Every write goes through
`RecordDocumentBranchHistoryEntry`, which locks the branch row, then
reads it and its hooks, in the transaction that wrote the change.

- Edits in one 30-minute bucket (by `created_at`) update the newest
  entry and its `updated_at`. An entry equal to the newest is skipped. A
  null author (system write) never replaces a set one.
- Hook create, update and delete flush the branch, then record an entry
  in their transaction. Reset does not.
- Create, duplicate, fork and merge write a **boundary** entry that never
  aggregates, written after `CopyHooks` so it lists the copies.
- Entries pin the files they reference, so the `DB_*HISTORY*` limits
  decide how long a removed image survives. Retention keeps each branch's
  newest entry past the limit, because it is the state the oldest kept
  change started from.

## Activity

A change to a document, branch, review, comment, tag, hook or page rules
writes its `activity` entry in the transaction that makes it. Sweeps,
document deletes and copied rules write none.

## Files and hooks

Files live at `organizations/{org}/documents/{doc}/files/{fileId}`. The id
is a nanoid the editor mints per upload, or core per imported file, not
the block uid, and an id that already has a row is refused with 409, so a
history entry keeps its object when a block's file is replaced. `GET
/api/documents/{id}/files/{fileId}-{fileName}` cuts the 21-char nanoid off
the front and ignores the name. The key is an S3 object key or a path
under the storage directory (`internal/storage/{s3,fs}`). Reclamation is
by sweep, never by a request handler:

- **The row outlives its owner.** `document_files` and `document_hooks`
  reference documents, branches and organizations with `ON DELETE SET
  NULL`; `document_files.storage_key` stays reachable once FKs are gone.
- `file/manager` ticks every 5 minutes: trims expired history, then reclaims
  files. A file is referenced if its id appears in any branch content,
  retained history entry, or comment or reply revision
  (`CheckDocumentFileReferenced`, in SQL). Revisions are never trimmed, so
  a comment's files outlive its edits and its deletion. Unreferenced files
  are stamped `unreferenced_at` and deleted a day later; NULL-FK rows skip
  the wait; files younger than a day are never touched.
- `hook/manager` does the same for hooks, calling `Hook.Delete` before
  dropping a row with a NULL FK. A merge detaches the target's hooks
  (`DetachDocumentHooksByBranchID`) rather than soft-deleting them.
- **Organization deletion is announced**: auth-realtime's
  `beforeDeleteOrganization` calls `POST /api/x/organizations/{id}/teardown`
  while rows still exist and throws if core fails.
- Create writes the row before the object; delete removes the object before
  the row.
- **A null hook state means not set up.** Copied hooks start null, never
  with the source's state; the operation sets them up after commit and
  the sweep retries what fails. Hook writes and the sweep share the
  manager's per-hook lock.

## Search

- **A search job names a scope, not a change**: a branch, a document or an
  org (`search.Job`). Applying it re-reads the scope's current rows, so jobs
  may run in any order or repeat. Every branch or document change queues
  one through the search manager's `Enqueue` in the same transaction
  (persist, fork, rename, merge, delete); document deletion queues one per
  id that `agent.DeleteDocument` returns.
- **Entries are branch-scoped**: id `<branchId>-<blockUid>`
  (`<branchId>-docname` for the name), carrying `documentId`, `branchId`,
  `branchName`, `branchDefault`.

## Tags

Tags are per branch, visibility per user: `tags` (unique name per org,
`sort_index` for order), `document_branch_tags` (cascading from both),
`user_tag_settings` (tags a user hides). The sidebar tree lists a document
under a tag by its default branch. A fork copies tags, a merge makes the
target carry exactly the source's, a duplicate copies the default
branch's.
