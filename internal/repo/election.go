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

func (repo *ElectionRepo) candidates(ctx context.Context, electionID string) *gorm.DB {
	return repo.GetDB(ctx).Model(&model.ElectionCandidate{}).Where("election_id = ?", electionID)
}

func (repo *ElectionRepo) voters(ctx context.Context, electionID string, round int) *gorm.DB {
	return repo.GetDB(ctx).Model(&model.ElectionVoter{}).Where("election_id = ? AND round = ?", electionID, round)
}

func (repo *ElectionRepo) votes(ctx context.Context, electionID string, round int) *gorm.DB {
	return repo.GetDB(ctx).Model(&model.ElectionVote{}).Where("election_id = ? AND round = ?", electionID, round)
}

// ofRoom selects the ids of the room's elections.
func (repo *ElectionRepo) ofRoom(ctx context.Context, tx *gorm.DB, roomID string) *gorm.DB {
	return tx.WithContext(ctx).Model(new(model.Election)).Select("id").Where("room_id = ?", roomID)
}

// Get returns the room's election or nil.
func (repo *ElectionRepo) Get(ctx context.Context, roomID string) (*model.Election, error) {
	return repo.BaseRepo.First(repo.GetDB(ctx).Where("room_id = ?", roomID))
}

func (repo *ElectionRepo) Create(ctx context.Context, election *model.Election) error {
	return repo.CreateWithTx(ctx, repo.GetDB(ctx), election)
}

func (repo *ElectionRepo) CreateWithTx(ctx context.Context, tx *gorm.DB, election *model.Election) error {
	return tx.WithContext(ctx).Model(new(model.Election)).Create(election).Error
}

// DeleteByRoom removes the room's election with all its rows (no foreign
// keys, so children go first explicitly).
func (repo *ElectionRepo) DeleteByRoom(ctx context.Context, roomID string) error {
	return repo.DeleteByRoomWithTx(ctx, repo.GetDB(ctx), roomID)
}

func (repo *ElectionRepo) DeleteByRoomWithTx(ctx context.Context, tx *gorm.DB, roomID string) error {
	for _, child := range []any{&model.ElectionVote{}, &model.ElectionVoter{}, &model.ElectionCandidate{}} {
		if err := tx.WithContext(ctx).Model(child).Where("election_id IN (?)", repo.ofRoom(ctx, tx, roomID)).Delete(child).Error; err != nil {
			return err
		}
	}
	return tx.WithContext(ctx).Model(new(model.Election)).Where("room_id = ?", roomID).Delete(&model.Election{}).Error
}

// ResetAll voids every nomination and vote and puts running elections into
// waiting (startup recovery).
func (repo *ElectionRepo) ResetAll(ctx context.Context) error {
	return repo.ResetAllWithTx(ctx, repo.GetDB(ctx))
}

func (repo *ElectionRepo) ResetAllWithTx(ctx context.Context, tx *gorm.DB) error {
	for _, child := range []any{new(model.ElectionVote), new(model.ElectionVoter), new(model.ElectionCandidate)} {
		if err := tx.WithContext(ctx).Model(child).Where("1 = 1").Delete(child).Error; err != nil {
			return err
		}
	}
	return tx.WithContext(ctx).Model(new(model.Election)).Where("phase <> ?", model.PhaseWaiting).
		Updates(map[string]any{"phase": model.PhaseWaiting, "round": 0, "deadline": nil}).Error
}

func (repo *ElectionRepo) StartVoting(ctx context.Context, electionID string, round int, deadline time.Time) error {
	return repo.StartVotingWithTx(ctx, repo.GetDB(ctx), &model.Election{Base: model.Base{ID: electionID}, Round: round, Deadline: model.NullTime(deadline)})
}

func (repo *ElectionRepo) StartVotingWithTx(ctx context.Context, tx *gorm.DB, election *model.Election) error {
	return tx.WithContext(ctx).Model(new(model.Election)).Where("id = ?", election.ID).
		Updates(map[string]any{"phase": model.PhaseVoting, "round": election.Round, "deadline": model.TS(election.Deadline.Time)}).Error
}

// MemberGone ends userID's candidacy and stops the round waiting for their vote.
func (repo *ElectionRepo) MemberGone(ctx context.Context, roomID, userID string) error {
	return repo.Transaction(ctx, func(tx *gorm.DB) error {
		return repo.MemberGoneWithTx(ctx, tx, roomID, userID)
	})
}

// MemberGoneWithTx 与成员变更使用同一事务。
func (repo *ElectionRepo) MemberGoneWithTx(ctx context.Context, tx *gorm.DB, roomID, userID string) error {
	if err := tx.WithContext(ctx).Model(new(model.ElectionCandidate)).
		Where("user_id = ? AND active = ? AND election_id IN (?)", userID, true, repo.ofRoom(ctx, tx, roomID)).Update("active", false).Error; err != nil {
		return err
	}
	return tx.WithContext(ctx).Model(new(model.ElectionVoter)).
		Where("user_id = ? AND waiting = ? AND election_id IN (?)", userID, true, repo.ofRoom(ctx, tx, roomID)).Update("waiting", false).Error
}

// ActiveCandidates returns the candidates still standing, sorted.
func (repo *ElectionRepo) ActiveCandidates(ctx context.Context, electionID string) ([]string, error) {
	return repo.BaseRepo.Column(repo.candidates(ctx, electionID).Where("active = ?", true).Order("user_id"), "user_id")
}

func (repo *ElectionRepo) IsActiveCandidate(ctx context.Context, electionID, userID string) (bool, error) {
	return repo.BaseRepo.Exists(repo.candidates(ctx, electionID).Where("user_id = ? AND active = ?", userID, true))
}

// Nominate makes userID an active candidate (again, if they had dropped out).
func (repo *ElectionRepo) Nominate(ctx context.Context, electionID, userID string, now time.Time) error {
	candidate, err := NewElectionCandidateRepo(repo.GetDB(ctx)).Get(ctx, electionID, userID)
	switch {
	case err != nil:
		return err
	case candidate == nil:
		return repo.GetDB(ctx).Model(&model.ElectionCandidate{}).Create(&model.ElectionCandidate{Base: model.Base{ID: model.NewID(), CreatedAt: now},
			ElectionID: electionID, UserID: userID, Active: true}).Error
	case !candidate.Active:
		return repo.candidates(ctx, electionID).Where("user_id = ?", userID).Update("active", true).Error
	}
	return nil
}

// KeepCandidates deactivates every candidate except keep.
func (repo *ElectionRepo) KeepCandidates(ctx context.Context, electionID string, keep []string) error {
	return repo.KeepCandidatesWithTx(ctx, repo.GetDB(ctx), electionID, keep)
}

func (repo *ElectionRepo) KeepCandidatesWithTx(ctx context.Context, tx *gorm.DB, electionID string, keep []string) error {
	query := tx.WithContext(ctx).Model(new(model.ElectionCandidate)).Where("election_id = ?", electionID)
	if err := query.Update("active", false).Error; err != nil {
		return err
	}
	return query.Where("user_id IN ?", keep).Update("active", true).Error
}

func (repo *ElectionRepo) CreateVoter(ctx context.Context, electionID string, round int, userID string, now time.Time) error {
	return repo.CreateVoterWithTx(ctx, repo.GetDB(ctx), &model.ElectionVoter{Base: model.Base{ID: model.NewID(), CreatedAt: now}, ElectionID: electionID, Round: round, UserID: userID, Waiting: true})
}

func (repo *ElectionRepo) CreateVoterWithTx(ctx context.Context, tx *gorm.DB, voter *model.ElectionVoter) error {
	return tx.WithContext(ctx).Model(new(model.ElectionVoter)).Create(voter).Error
}

// Voters returns the round's eligible voters, sorted.
func (repo *ElectionRepo) Voters(ctx context.Context, electionID string, round int) ([]string, error) {
	return repo.BaseRepo.Column(repo.voters(ctx, electionID, round).Order("user_id"), "user_id")
}

func (repo *ElectionRepo) IsVoter(ctx context.Context, electionID string, round int, userID string) (bool, error) {
	return repo.BaseRepo.Exists(repo.voters(ctx, electionID, round).Where("user_id = ?", userID))
}

// WaitingVoters counts voters the round still waits for.
func (repo *ElectionRepo) WaitingVoters(ctx context.Context, electionID string, round int) (int, error) {
	var count int64
	err := repo.voters(ctx, electionID, round).Where("waiting = ?", true).Count(&count).Error
	return int(count), err
}

// CompletedVoters returns who voted this round, sorted.
func (repo *ElectionRepo) CompletedVoters(ctx context.Context, electionID string, round int) ([]string, error) {
	return repo.BaseRepo.Column(repo.votes(ctx, electionID, round).Order("voter_id"), "voter_id")
}

// VoteOf reports whether voterID voted this round and for whom ("" = abstained).
func (repo *ElectionRepo) VoteOf(ctx context.Context, electionID string, round int, voterID string) (voted bool, choice string, err error) {
	vote, err := NewElectionVoteRepo(repo.GetDB(ctx)).Get(ctx, electionID, round, voterID)
	if vote == nil || err != nil {
		return false, "", err
	}
	return true, vote.CandidateID, nil
}

// RecordVote stores the vote (candidateID "" abstains) and marks the voter done.
func (repo *ElectionRepo) RecordVote(ctx context.Context, vote model.ElectionVote) error {
	vote.ID = model.NewID()
	return repo.Transaction(ctx, func(tx *gorm.DB) error {
		return repo.RecordVoteWithTx(ctx, tx, &vote)
	})
}

func (repo *ElectionRepo) RecordVoteWithTx(ctx context.Context, tx *gorm.DB, vote *model.ElectionVote) error {
	if err := tx.WithContext(ctx).Model(new(model.ElectionVote)).Create(vote).Error; err != nil {
		return err
	}
	return tx.WithContext(ctx).Model(new(model.ElectionVoter)).Where("election_id = ? AND round = ? AND user_id = ?",
		vote.ElectionID, vote.Round, vote.VoterID).Update("waiting", false).Error
}

func (repo *ElectionRepo) Votes(ctx context.Context, electionID string, round int, candidateID string) (int, error) {
	var count int64
	err := repo.votes(ctx, electionID, round).Where("candidate_id = ?", candidateID).Count(&count).Error
	return int(count), err
}

type ElectionCandidateRepo struct {
	*BaseRepo[model.ElectionCandidate]
}

func NewElectionCandidateRepo(db *gorm.DB) *ElectionCandidateRepo {
	return &ElectionCandidateRepo{BaseRepo: NewBaseRepo[model.ElectionCandidate](db)}
}

func (repo *ElectionCandidateRepo) Get(ctx context.Context, electionID, userID string) (*model.ElectionCandidate, error) {
	return repo.BaseRepo.First(repo.GetDB(ctx).Where("election_id = ? AND user_id = ?", electionID, userID))
}

type ElectionVoteRepo struct{ *BaseRepo[model.ElectionVote] }

func NewElectionVoteRepo(db *gorm.DB) *ElectionVoteRepo {
	return &ElectionVoteRepo{BaseRepo: NewBaseRepo[model.ElectionVote](db)}
}

func (repo *ElectionVoteRepo) Get(ctx context.Context, electionID string, round int, voterID string) (*model.ElectionVote, error) {
	return repo.BaseRepo.First(repo.GetDB(ctx).Where("election_id = ? AND round = ? AND voter_id = ?", electionID, round, voterID))
}
