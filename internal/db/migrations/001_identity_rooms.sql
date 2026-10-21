-- Schema rules (user decisions 2026-10-19):
-- * every table has id, created_at, updated_at; updated_at is kept by *_touch triggers;
-- * times are fixed-width UTC ISO-8601 text, so text order is time order;
-- * no foreign keys and no field checks (CHECK/NOT NULL/UNIQUE): the service
--   validates values, maintains relations and enforces uniqueness under the
--   room lock (single DB connection). Indexes exist for lookups only.

-- Identities, rooms, one-time invitations and memberships.
CREATE TABLE users (
    id TEXT PRIMARY KEY,
    credential_hash TEXT,
    nickname TEXT,
    device_hash TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX users_credential ON users(credential_hash);
CREATE TRIGGER users_touch AFTER UPDATE ON users FOR EACH ROW WHEN NEW.updated_at = OLD.updated_at
BEGIN UPDATE users SET updated_at = (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) WHERE id = NEW.id; END;

-- status: active | electing | destroying. owner_id is a current member or NULL.
CREATE TABLE rooms (
    id TEXT PRIMARY KEY,
    owner_id TEXT,
    owner_offline_since TEXT,
    status TEXT,
    empty_since TEXT,
    last_message_seq INTEGER DEFAULT 0,
    used_bytes INTEGER DEFAULT 0,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX rooms_status_empty ON rooms(status, empty_since);
CREATE TRIGGER rooms_touch AFTER UPDATE ON rooms FOR EACH ROW WHEN NEW.updated_at = OLD.updated_at
BEGIN UPDATE rooms SET updated_at = (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) WHERE id = NEW.id; END;

-- Only the SHA-256 of the secret is stored; consumed_by set once by a successful join.
CREATE TABLE invitations (
    id TEXT PRIMARY KEY,
    room_id TEXT,
    secret_hash TEXT,
    created_by TEXT,
    consumed_by TEXT,
    consumed_at TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX invitations_secret ON invitations(secret_hash);
CREATE INDEX invitations_room ON invitations(room_id);
CREATE TRIGGER invitations_touch AFTER UPDATE ON invitations FOR EACH ROW WHEN NEW.updated_at = OLD.updated_at
BEGIN UPDATE invitations SET updated_at = (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) WHERE id = NEW.id; END;

-- One row per (room_id, user_id); a member row is not an online connection.
CREATE TABLE members (
    id TEXT PRIMARY KEY,
    room_id TEXT,
    user_id TEXT,
    joined_at TEXT,
    offline_since TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX members_room_user ON members(room_id, user_id);
CREATE INDEX members_user_room ON members(user_id, room_id);
CREATE TRIGGER members_touch AFTER UPDATE ON members FOR EACH ROW WHEN NEW.updated_at = OLD.updated_at
BEGIN UPDATE members SET updated_at = (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) WHERE id = NEW.id; END;
