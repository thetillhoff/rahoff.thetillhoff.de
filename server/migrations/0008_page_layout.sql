-- A page has a layout: "werk" (fixed: photos, execution, description), "category" (fixed: text and the subpages) or "free" (blocks). The start page is free.
ALTER TABLE pages ADD COLUMN layout TEXT NOT NULL DEFAULT 'free' CHECK (layout IN ('werk', 'category', 'free'));
UPDATE pages SET layout = CASE WHEN id = 1 THEN 'free' WHEN kind = 'piece' THEN 'werk' ELSE 'category' END;
ALTER TABLE pages DROP COLUMN kind;
