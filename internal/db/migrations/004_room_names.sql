-- Owner-chosen room name; '' means unnamed and clients fall back to the id.
ALTER TABLE rooms ADD COLUMN name TEXT DEFAULT '';
