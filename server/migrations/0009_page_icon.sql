-- A symbol (one emoji) before the name of a page in the main menu.
ALTER TABLE pages ADD COLUMN icon TEXT NOT NULL DEFAULT '';
