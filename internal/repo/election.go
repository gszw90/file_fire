package repo

import (
	"time"

	"file_fire/internal/model"

	"gorm.io/gorm"
)

// ElectionRepo covers elections and their candidates, voters and votes.
type ElectionRepo struct{ *BaseRepo[*model.Election] }

func NewElectionRepo(db *gorm.DB) *ElectionRepo {
	return &ElectionRepo{
		BaseRepo: NewBaseRepo[*model.Election](db),
	}
}

func (r ElectionRepo) candidates(electionID string) *gorm.DB {
	return r.db.Model(&model.ElectionCandidate{}).Where("election_id = ?", electionID)
}

func (r ElectionRepo) voters(electionID string, round int) *gorm.DB {
	return r.db.Model(&model.ElectionVoter{}).Where("election_id = ? AND round = ?", electionID, round)
}

func (r ElectionRepo) votes(electionID string, round int) *gorm.DB {
	return r.db.Model(&model.ElectionVote{}).Where("election_id = ? AND round = ?", electionID, round)
}

// ofRoom selects the ids of the room's elections.
func (r ElectionRepo) ofRoom(roomID string) *gorm.DB {
	return r.db.Model(&model.Election{}).Select("id").Where("room_id = ?", roomID)
}

// Get returns the room's election or nil.
func (r ElectionRepo) Get(roomID string) (*model.Election, error) {
	return first[model.Election](r.db.Where("room_id = ?", roomID))
}

func (r ElectionRepo) Create(e *model.Election) error { return wrap(r.db.Create(e)) }

// DeleteByRoom removes the room's election with all its rows (no foreign
// keys, so children go first explicitly).
func (r ElectionRepo) DeleteByRoom(roomID string) error {
	for _, child := range []any{&model.ElectionVote{}, &model.ElectionVoter{}, &model.ElectionCandidate{}} {
		if err := wrap(r.db.Where("election_id IN (?)", r.ofRoom(roomID)).Delete(child)); err != nil {
			return err
		}
	}
	return wrap(r.db.Where("room_id = ?", roomID).Delete(&model.Election{}))
}

// ResetAll voids every nomination and vote and puts running elections into
// waiting (startup recovery).
func (r ElectionRepo) ResetAll() error {
	for _, child := range []any{&model.ElectionVote{}, &model.ElectionVoter{}, &model.ElectionCandidate{}} {
		if err := wrap(r.db.Where("1 = 1").Delete(child)); err != nil {
			return err
		}
	}
	return wrap(r.db.Model(&model.Election{}).Where("phase <> ?", model.PhaseWaiting).
		Updates(map[string]any{"phase": model.PhaseWaiting, "round": 0, "deadline": nil}))
}

func (r ElectionRepo) StartVoting(id string, round int, deadline time.Time) error {
	return wrap(r.db.Model(&model.Election{}).Where("id = ?", id).
		Updates(map[string]any{"phase": model.PhaseVoting, "round": round, "deadline": model.TS(deadline)}))
}

// MemberGone ends userID's candidacy and stops the round waiting for their vote.
func (r ElectionRepo) MemberGone(roomID, userID string) error {
	if err := wrap(r.db.Model(&model.ElectionCandidate{}).
		Where("user_id = ? AND active = ? AND election_id IN (?)", userID, true, r.ofRoom(roomID)).Update("active", false)); err != nil {
		return err
	}
	return wrap(r.db.Model(&model.ElectionVoter{}).
		Where("user_id = ? AND waiting = ? AND election_id IN (?)", userID, true, r.ofRoom(roomID)).Update("waiting", false))
}

// ActiveCandidates returns the candidates still standing, sorted.
func (r ElectionRepo) ActiveCandidates(electionID string) ([]string, error) {
	return column(r.candidates(electionID).Where("active = ?", true).Order("user_id"), "user_id")
}

func (r ElectionRepo) IsActiveCandidate(electionID, userID string) (bool, error) {
	return exists(r.candidates(electionID).Where("user_id = ? AND active = ?", userID, true))
}

// Nominate makes userID an active candidate (again, if they had dropped out).
func (r ElectionRepo) Nominate(electionID, userID string, now time.Time) error {
	c, err := first[model.ElectionCandidate](r.candidates(electionID).Where("user_id = ?", userID))
	switch {
	case err != nil:
		return err
	case c == nil:
		return wrap(r.db.Create(&model.ElectionCandidate{Base: model.Base{ID: model.NewID(), CreatedAt: now},
			ElectionID: electionID, UserID: userID, Active: true}))
	case !c.Active:
		return wrap(r.candidates(electionID).Where("user_id = ?", userID).Update("active", true))
	}
	return nil
}

// KeepCandidates deactivates every candidate except keep.
func (r ElectionRepo) KeepCandidates(electionID string, keep []string) error {
	if err := wrap(r.candidates(electionID).Update("active", false)); err != nil {
		return err
	}
	return wrap(r.candidates(electionID).Where("user_id IN ?", keep).Update("active", true))
}

func (r ElectionRepo) CreateVoter(electionID string, round int, userID string, now time.Time) error {
	return wrap(r.db.Create(&model.ElectionVoter{Base: model.Base{ID: model.NewID(), CreatedAt: now},
		ElectionID: electionID, Round: round, UserID: userID, Waiting: true}))
}

// Voters returns the round's eligible voters, sorted.
func (r ElectionRepo) Voters(electionID string, round int) ([]string, error) {
	return column(r.voters(electionID, round).Order("user_id"), "user_id")
}

func (r ElectionRepo) IsVoter(electionID string, round int, userID string) (bool, error) {
	return exists(r.voters(electionID, round).Where("user_id = ?", userID))
}

// WaitingVoters counts voters the round still waits for.
func (r ElectionRepo) WaitingVoters(electionID string, round int) (int, error) {
	var n int64
	err := wrap(r.voters(electionID, round).Where("waiting = ?", true).Count(&n))
	return int(n), err
}

// CompletedVoters returns who voted this round, sorted.
func (r ElectionRepo) CompletedVoters(electionID string, round int) ([]string, error) {
	return column(r.votes(electionID, round).Order("voter_id"), "voter_id")
}

// VoteOf reports whether voterID voted this round and for whom (nil = abstained).
func (r ElectionRepo) VoteOf(electionID string, round int, voterID string) (voted bool, choice *string, err error) {
	v, err := first[model.ElectionVote](r.votes(electionID, round).Where("voter_id = ?", voterID))
	if v == nil || err != nil {
		return false, nil, err
	}
	return true, v.CandidateID, nil
}

// RecordVote stores the vote (candidateID nil abstains) and marks the voter done.
func (r ElectionRepo) RecordVote(electionID string, round int, voterID string, candidateID *string, now time.Time) error {
	if err := wrap(r.db.Create(&model.ElectionVote{Base: model.Base{ID: model.NewID(), CreatedAt: now},
		ElectionID: electionID, Round: round, VoterID: voterID, CandidateID: candidateID})); err != nil {
		return err
	}
	return wrap(r.voters(electionID, round).Where("user_id = ?", voterID).Update("waiting", false))
}

func (r ElectionRepo) Votes(electionID string, round int, candidateID string) (int, error) {
	var n int64
	err := wrap(r.votes(electionID, round).Where("candidate_id = ?", candidateID).Count(&n))
	return int(n), err
}
