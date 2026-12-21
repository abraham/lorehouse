-- "Book" became "collection" everywhere but Kiwix's own formats.
ALTER TABLE bookmarks RENAME COLUMN book_name TO collection_name;
ALTER TABLE history RENAME COLUMN book_name TO collection_name;

UPDATE preferences
SET json = json_remove(json_set(json, '$.default_collection', json_extract(json, '$.default_book')), '$.default_book')
WHERE json_extract(json, '$.default_book') IS NOT NULL;
