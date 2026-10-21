-- Messages and attachments. Files live at rooms/{room_id}/{attachment_id}.
CREATE TABLE attachments (
    id TEXT PRIMARY KEY,
    room_id TEXT,
    uploader_user_id TEXT,
    original_name TEXT,
    size_bytes INTEGER,
    media_type TEXT,
    previewable INTEGER,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX attachments_room ON attachments(room_id);
CREATE TRIGGER attachments_touch AFTER UPDATE ON attachments FOR EACH ROW WHEN NEW.updated_at = OLD.updated_at
BEGIN UPDATE attachments SET updated_at = (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) WHERE id = NEW.id; END;

-- kind: text | image | file | system. seq is per room from 1; (room_id, sender_user_id,
-- client_message_id) identifies a submission for idempotent retries.
CREATE TABLE messages (
    id TEXT PRIMARY KEY,
    room_id TEXT,
    seq INTEGER,
    kind TEXT,
    sender_user_id TEXT,
    sender_nickname TEXT,
    text TEXT DEFAULT '',
    attachment_id TEXT,
    client_message_id TEXT,
    submission_id TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX messages_room_seq ON messages(room_id, seq);
CREATE INDEX messages_client ON messages(room_id, sender_user_id, client_message_id);
CREATE TRIGGER messages_touch AFTER UPDATE ON messages FOR EACH ROW WHEN NEW.updated_at = OLD.updated_at
BEGIN UPDATE messages SET updated_at = (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) WHERE id = NEW.id; END;
