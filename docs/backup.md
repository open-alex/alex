# Back up a Hub and check a migration

Choose one Hub and a fresh destination outside its data tree. Store the result in protected, encrypted storage. A tar archive can contain the Vault and its local master key together. **The archive itself is unencrypted.** Configuration, database snapshots, conversations and raw tool output may also be sensitive.

## Choose what to take

| Command | Contents |
| --- | --- |
| `alex backup --hub-id default` | A SQLite snapshot, the Hub's configuration if present, Brain including its Git history, Vault files and published pages |
| `alex backup --hub-id default --include-history --dest /private/path/migration.tar.gz` | Core archive plus retained attachments, artifact blobs and raw execution transcripts |
| `alex backup --hub-id default --dest /private/path/state.db` | SQLite snapshot only. The database contains conversation text and references to files, but no copy of the external files |

Check `alex backup --help` for the installed version. Older binaries may only support the core archive and database export. A destination ending in `.db` cannot be combined with `--include-history`. Without `--dest`, the archive goes under the selected Hub's `db/backups/` directory. Use a unique name. Existing destinations are refused. The destination filesystem must support hard links. If necessary, stage on a private local filesystem and copy the finished file to encrypted storage.

SQLite uses `VACUUM INTO` for a consistent database snapshot. Files are copied separately. For a final migration, let active jobs finish and stop writes before taking the backup. Keep the previous installation available for rollback. Already expired files cannot be recovered.

## Check a copy offline

1. Use a trusted archive. Compare its SHA-256 digest with one recorded at the source. Inspect its paths with `tar -tzf`. Extract into a **new empty directory** with private permissions on an isolated host. Keep it separate from live data.
2. The archive contains paths relative to the Hub root. Locate `db/alex.db`, not a nested `hubs/` directory. With the SQLite CLI, run `sqlite3 -readonly db/alex.db 'PRAGMA quick_check;'` from that directory. Expect `ok`.
3. Check a known Brain document, a published page and, for a history archive, a known file under `blobs/artifacts/` and a log under `blobs/transcripts/`. Compare contents to a known sample. A healthy database alone cannot establish file coverage.
4. For recovery, prepare a fresh Alex home with the extracted directory as `hubs/<original-hub-id>/`. Keep the original Hub ID. Restore access to any external Vault key through the original key-management process. Keep secret values out of shell history and diagnostics.
5. Review network bindings, enabled channels, scheduled jobs and pending actions before startup. Keep the test environment offline. Starting a second copy with production connectivity can replay work. There is no automated restore command.

Node configuration, pairing credentials, execution journals, local worktrees, repositories, other Hubs, external secrets, logs, runtime locks and caches are outside these archives. Preserve unpushed work separately. Never discard a Node journal while execution results are unresolved.
