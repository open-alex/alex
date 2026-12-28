import { DatabaseSync } from "node:sqlite";

// These fixture writers share a temporary database with a live Hub. Use
// SQLite's own bounded wait for short transactions, without replaying writes.
export function openFixtureDatabase(path) {
  const db = new DatabaseSync(path);
  try {
    db.exec("PRAGMA busy_timeout=5000");
    return db;
  } catch (error) {
    db.close();
    throw error;
  }
}
