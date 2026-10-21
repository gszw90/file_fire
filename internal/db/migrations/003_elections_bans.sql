-- Ownership elections and time-limited bans. phase: waiting | nomination | voting.
CREATE TABLE elections (
    id TEXT PRIMARY KEY,
    room_id TEXT,
    phase TEXT,
    round INTEGER,
    deadline TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX elections_room ON elections(room_id);
CREATE TRIGGER elections_touch AFTER UPDATE ON elections FOR EACH ROW WHEN NEW.updated_at = OLD.updated_at
BEGIN UPDATE elections SET updated_at = (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) WHERE id = NEW.id; END;

-- Candidates and voters are users, not member rows: leaving only flips flags.
CREATE TABLE election_candidates (
    id TEXT PRIMARY KEY,
    election_id TEXT,
    user_id TEXT,
    active INTEGER DEFAULT 1,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX election_candidates_election_user ON election_candidates(election_id, user_id);
CREATE TRIGGER election_candidates_touch AFTER UPDATE ON election_candidates FOR EACH ROW WHEN NEW.updated_at = OLD.updated_at
BEGIN UPDATE election_candidates SET updated_at = (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) WHERE id = NEW.id; END;

CREATE TABLE election_voters (
    id TEXT PRIMARY KEY,
    election_id TEXT,
    round INTEGER,
    user_id TEXT,
    waiting INTEGER DEFAULT 1,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX election_voters_election_round_user ON election_voters(election_id, round, user_id);
CREATE TRIGGER election_voters_touch AFTER UPDATE ON election_voters FOR EACH ROW WHEN NEW.updated_at = OLD.updated_at
BEGIN UPDATE election_voters SET updated_at = (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) WHERE id = NEW.id; END;

-- A row means the voter has voted; candidate_id NULL means abstain.
CREATE TABLE election_votes (
    id TEXT PRIMARY KEY,
    election_id TEXT,
    round INTEGER,
    voter_id TEXT,
    candidate_id TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX election_votes_election_round_voter ON election_votes(election_id, round, voter_id);
CREATE TRIGGER election_votes_touch AFTER UPDATE ON election_votes FOR EACH ROW WHEN NEW.updated_at = OLD.updated_at
BEGIN UPDATE election_votes SET updated_at = (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) WHERE id = NEW.id; END;

CREATE TABLE bans (
    id TEXT PRIMARY KEY,
    room_id TEXT,
    user_id TEXT,
    device_hash TEXT,
    expires_at TEXT,
    created_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at TEXT DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX bans_room_user ON bans(room_id, user_id);
CREATE INDEX bans_room_device ON bans(room_id, device_hash, expires_at);
CREATE TRIGGER bans_touch AFTER UPDATE ON bans FOR EACH ROW WHEN NEW.updated_at = OLD.updated_at
BEGIN UPDATE bans SET updated_at = (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')) WHERE id = NEW.id; END;
