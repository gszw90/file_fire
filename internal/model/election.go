package model

import "database/sql"

// Election phases.
const (
	PhaseWaiting    = "waiting"
	PhaseNomination = "nomination"
	PhaseVoting     = "voting"
)

type Election struct {
	Base
	RoomID   string
	Phase    string
	Round    int
	Deadline sql.NullTime `gorm:"serializer:isotime"`
}

type ElectionCandidate struct {
	Base
	ElectionID string
	UserID     string
	Active     bool
}

type ElectionVoter struct {
	Base
	ElectionID string
	Round      int
	UserID     string
	Waiting    bool
}

type ElectionVote struct {
	Base
	ElectionID  string
	Round       int
	VoterID     string
	CandidateID string `gorm:"serializer:nullstr"` // "" = abstain
}
