-- "Collection" became "pack": wikipedia_en_all_maxi, whatever its version.
ALTER TABLE bookmarks RENAME COLUMN collection_name TO pack_name;
ALTER TABLE history RENAME COLUMN collection_name TO pack_name;

UPDATE preferences
SET json = json_remove(json_set(json, '$.default_pack', json_extract(json, '$.default_collection')), '$.default_collection')
WHERE json_extract(json, '$.default_collection') IS NOT NULL;
