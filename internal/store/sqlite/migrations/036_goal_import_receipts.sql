-- Each candidate in a reviewed Agent reply can be applied once, even when
-- the owner renames the goal or later moves it to a different planning cycle.
CREATE UNIQUE INDEX goal_import_receipt ON goal_revisions (
  tenant_id, owner_user_id, space_id,
  json_extract(snapshot, '$.import_turn'),
  json_extract(snapshot, '$.import_row')
) WHERE json_extract(snapshot, '$.import_row') IS NOT NULL;
