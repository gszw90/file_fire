package repo

import (
	"context"
	"time"

	"file_fire/internal/model"

	"gorm.io/gorm"
)

// ElectionRepo covers elections and their candidates, voters and votes.
type ElectionRepo struct{ *BaseRepo[model.Election] }

func NewElectionRepo(db *gorm.DB) *ElectionRepo {
	return &ElectionRepo{
		BaseRepo: NewBaseRepo[model.Election](db),
	}
}

func (r *ElectionRepo) candidates(ctx context.Context, electionID string) *gorm.DB {
	return r.GetDB(ctx).Model(&model.ElectionCandidate{}).Where("election_id = ?", electionID)
}

func (r *ElectionRepo) voters(ctx context.Context, electionID string, round int) *gorm.DB {
	return r.GetDB(ctx).Model(&model.ElectionVoter{}).Where("election_id = ? AND round = ?", electionID, round)
}

func (r *ElectionRepo) votes(ctx context.Context, electionID string, round int) *gorm.DB {
	return r.GetDB(ctx).Model(&model.ElectionVote{}).Where("election_id = ? AND round = ?", electionID, round)
}

// ofRoom selects the ids of the room's elections.
func (r *ElectionRepo) ofRoom(ctx context.Context, tx *gorm.DB, roomID string) *gorm.DB {
	return tx.WithContext(ctx).Model(new(model.Election)).Select("id").Where("room_id = ?", roomID)
}

// Get returns the room's election or nil.
func (r *ElectionRepo) Get(ctx context.Context, roomID string) (*model.Election, error) {
	return r.BaseRepo.First(r.GetDB(ctx).Where("room_id = ?", roomID))
}

func (r *ElectionRepo) Create(ctx context.Context, e *model.Election) error {
	return r.CreateWithTx(ctx, r.GetDB(ctx), e)
}

func (r *ElectionRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, e *model.Election) error {
	return tx.WithContext(ctx).Model(new(model.Election)).Create(e).Error
}

// DeleteByRoom removes the room's election with all its rows (no foreign
// keys, so children go first explicitly).
func (r *ElectionRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return r.DeleteByRoomWithTx(ctx, r.GetDB(ctx), roomID)
}

func (r *ElectionRepo) DeleteByRoomWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	for _, child := range []any{&model.ElectionVote{}, &model.ElectionVoter{}, &model.ElectionCandidate{}} {
		if err := tx.WithContext(ctx).Model(child).Where("election_id IN (?)", r.ofRoom(ctx, tx, roomID)).Delete(child).Error; err != nil {
			return err
		}
	}
	return tx.WithContext(ctx).Model(new(model.Election)).Where("room_id = ?", roomID).Delete(&model.Election{}).Error
}

// ResetAll voids every nomination and vote and puts running elections into
// waiting (startup recovery).
func (r *ElectionRepo) ResetAll(ctx context.Context) error {
	return r.ResetAllWithTx(ctx, r.GetDB(ctx))
}

func (r *ElectionRepo) ResetAllWithTx(ctx context.Context, tx *gorm.DB) error {
	for _, child := range []any{new(model.ElectionVote), new(model.ElectionVoter), new(model.ElectionCandidate)} {
		if err := tx.WithContext(ctx).Model(child).Where("1 = 1").Delete(child).Error; err != nil {
			return err
		}
	}
	return tx.WithContext(ctx).Model(new(model.Election)).Where("phase <> ?", model.PhaseWaiting).
		Updates(map[string]any{"phase": model.PhaseWaiting, "round": 0, "deadline": nil}).Error
}

func (r *ElectionRepo) StartVoting(ctx context.Context, id string, round int, deadline time.Time) error {
	return r.StartVotingWithTx(ctx, r.GetDB(ctx), &model.Election{Base: model.Base{ID: id}, Round: round, Deadline: model.NullTime(deadline)})
}

func (r *ElectionRepo) StartVotingWithTx(ctx context.Context, tx *gorm.DB, election *model.Election) error {
	return tx.WithContext(ctx).Model(new(model.Election)).Where("id = ?", election.ID).
		Updates(map[string]any{"phase": model.PhaseVoting, "round": election.Round, "deadline": model.TS(election.Deadline.Time)}).Error
}

// MemberGone ends userID's candidacy and stops the round waiting for their vote.
func (r *ElectionRepo) MemberGone(ctx context.Context, roomID, userID string) error {
	return r.Transaction(ctx, func(tx *gorm.DB) error {
		return r.MemberGoneWithTx(ctx, tx, roomID, userID)
	})
}

// MemberGoneWithTx 与成员变更使用同一事务。
func (r *ElectionRepo) MemberGoneWithTx(ctx context.Context, tx *gorm.DB, roomID, userID string) error {
	if err := tx.WithContext(ctx).Model(new(model.ElectionCandidate)).
		Where("user_id = ? AND active = ? AND election_id IN (?)", userID, true, r.ofRoom(ctx, tx, roomID)).Update("active", false).Error; err != nil {
		return err
	}
	return tx.WithContext(ctx).Model(new(model.ElectionVoter)).
		Where("user_id = ? AND waiting = ? AND election_id IN (?)", userID, true, r.ofRoom(ctx, tx, roomID)).Update("waiting", false).Error
}

// ActiveCandidates returns the candidates still standing, sorted.
func (r *ElectionRepo) ActiveCandidates(ctx context.Context, electionID string) ([]string, error) {
	return r.BaseRepo.Column(r.candidates(ctx, electionID).Where("active = ?", true).Order("user_id"), "user_id")
}

func (r *ElectionRepo) IsActiveCandidate(ctx context.Context, electionID, userID string) (bool, error) {
	return r.BaseRepo.Exists(r.candidates(ctx, electionID).Where("user_id = ? AND active = ?", userID, true))
}

// Nominate makes userID an active candidate (again, if they had dropped out).
func (r *ElectionRepo) Nominate(ctx context.Context, electionID, userID string, now time.Time) error {
	c, err := NewElectionCandidateRepo(r.GetDB(ctx)).Get(ctx, electionID, userID)
	switch {
	case err != nil:
		return err
	case c == nil:
		return r.GetDB(ctx).Model(&model.ElectionCandidate{}).Create(&model.ElectionCandidate{Base: model.Base{ID: model.NewID(), CreatedAt: now},
			ElectionID: electionID, UserID: userID, Active: true}).Error
	case !c.Active:
		return r.candidates(ctx, electionID).Where("user_id = ?", userID).Update("active", true).Error
	}
	return nil
}

// KeepCandidates deactivates every candidate except keep.
func (r *ElectionRepo) KeepCandidates(ctx context.Context, electionID string, keep []string) error {
	return r.KeepCandidatesWithTx(ctx, r.GetDB(ctx), electionID, keep)
}

func (r *ElectionRepo) KeepCandidatesWithTx(ctx context.Context, tx *gorm.DB, electionID string, keep []string) error {
	q := tx.WithContext(ctx).Model(new(model.ElectionCandidate)).Where("election_id = ?", electionID)
	if err := q.Update("active", false).Error; err != nil {
		return err
	}
	return q.Where("user_id IN ?", keep).Update("active", true).Error
}

func (r *ElectionRepo) CreateVoter(ctx context.Context, electionID string, round int, userID string, now time.Time) error {
	return r.CreateVoterWithTx(ctx, r.GetDB(ctx), &model.ElectionVoter{Base: model.Base{ID: model.NewID(), CreatedAt: now}, ElectionID: electionID, Round: round, UserID: userID, Waiting: true})
}

func (r *ElectionRepo) CreateVoterWithTx(ctx context.Context, tx *gorm.DB, voter *model.ElectionVoter) error {
	return tx.WithContext(ctx).Model(new(model.ElectionVoter)).Create(voter).Error
}

// Voters returns the round's eligible voters, sorted.
func (r *ElectionRepo) Voters(ctx context.Context, electionID string, round int) ([]string, error) {
	return r.BaseRepo.Column(r.voters(ctx, electionID, round).Order("user_id"), "user_id")
}

func (r *ElectionRepo) IsVoter(ctx context.Context, electionID string, round int, userID string) (bool, error) {
	return r.BaseRepo.Exists(r.voters(ctx, electionID, round).Where("user_id = ?", userID))
}

// WaitingVoters counts voters the round still waits for.
func (r *ElectionRepo) WaitingVoters(ctx context.Context, electionID string, round int) (int, error) {
	var n int64
	err := r.voters(ctx, electionID, round).Where("waiting = ?", true).Count(&n).Error
	return int(n), err
}

// CompletedVoters returns who voted this round, sorted.
func (r *ElectionRepo) CompletedVoters(ctx context.Context, electionID string, round int) ([]string, error) {
	return r.BaseRepo.Column(r.votes(ctx, electionID, round).Order("voter_id"), "voter_id")
}

// VoteOf reports whether voterID voted this round and for whom ("" = abstained).
func (r *ElectionRepo) VoteOf(ctx context.Context, electionID string, round int, voterID string) (voted bool, choice string, err error) {
	v, err := NewElectionVoteRepo(r.GetDB(ctx)).Get(ctx, electionID, round, voterID)
	if v == nil || err != nil {
		return false, "", err
	}
	return true, v.CandidateID, nil
}

// RecordVote stores the vote (candidateID "" abstains) and marks the voter done.
func (r *ElectionRepo) RecordVote(ctx context.Context, vote model.ElectionVote) error {
	vote.ID = model.NewID()
	return r.Transaction(ctx, func(tx *gorm.DB) error {
		return r.RecordVoteWithTx(ctx, tx, &vote)
	})
}

func (r *ElectionRepo) RecordVoteWithTx(ctx context.Context, tx *gorm.DB, vote *model.ElectionVote) error {
	if err := tx.WithContext(ctx).Model(new(model.ElectionVote)).Create(vote).Error; err != nil {
		return err
	}
	return tx.WithContext(ctx).Model(new(model.ElectionVoter)).Where("election_id = ? AND round = ? AND user_id = ?",
		vote.ElectionID, vote.Round, vote.VoterID).Update("waiting", false).Error
}

func (r *ElectionRepo) Votes(ctx context.Context, electionID string, round int, candidateID string) (int, error) {
	var n int64
	err := r.votes(ctx, electionID, round).Where("candidate_id = ?", candidateID).Count(&n).Error
	return int(n), err
}

type ElectionCandidateRepo struct {
	*BaseRepo[model.ElectionCandidate]
}

func NewElectionCandidateRepo(db *gorm.DB) *ElectionCandidateRepo {
	return &ElectionCandidateRepo{BaseRepo: NewBaseRepo[model.ElectionCandidate](db)}
}

func (r *ElectionCandidateRepo) Get(ctx context.Context, electionID, userID string) (*model.ElectionCandidate, error) {
	return r.BaseRepo.First(r.GetDB(ctx).Where("election_id = ? AND user_id = ?", electionID, userID))
}

type ElectionVoteRepo struct{ *BaseRepo[model.ElectionVote] }

func NewElectionVoteRepo(db *gorm.DB) *ElectionVoteRepo {
	return &ElectionVoteRepo{BaseRepo: NewBaseRepo[model.ElectionVote](db)}
}

func (r *ElectionVoteRepo) Get(ctx context.Context, electionID string, round int, voterID string) (*model.ElectionVote, error) {
	return r.BaseRepo.First(r.GetDB(ctx).Where("election_id = ? AND round = ? AND voter_id = ?", electionID, round, voterID))
}
