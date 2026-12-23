package internal

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

var (
	ErrSeasonNotFound      = errors.New("season not found")
	ErrSeasonNotClosed     = errors.New("season is still active")
	ErrSeasonRewardClaimed = errors.New("season reward already claimed")
	ErrSeasonNotRanked     = errors.New("character has no rank in season")
)

type SeasonRankEntry struct {
	Rank        int
	CharacterID identity.CharacterID
	Score       int64
	ReachedAt   time.Time
}

type seasonRecord struct {
	seasonID    uint32
	closed      bool
	scores      map[identity.CharacterID]int64
	reachedAt   map[identity.CharacterID]time.Time
	seenReports map[string]bool
	claimed     map[identity.CharacterID]bool
	finalTop    []SeasonRankEntry
}

// SeasonRankService extends the check-in leaderboard to multi-season rankings with
// idempotent score reporting, clean season rollover, and once-only reward claims.
// Owned serially by the singleton SeasonRankActor (lock-free).
type SeasonRankService struct {
	activeSeason uint32
	seasons      map[uint32]*seasonRecord
	rewardByRank func(rank int) int64
	now          func() time.Time
}

func NewSeasonRankService(rewardByRank func(rank int) int64, now func() time.Time) *SeasonRankService {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	if rewardByRank == nil {
		rewardByRank = func(rank int) int64 {
			switch {
			case rank == 1:
				return 1000
			case rank <= 3:
				return 500
			case rank <= 10:
				return 200
			default:
				return 50
			}
		}
	}
	s := &SeasonRankService{
		activeSeason: 1,
		seasons:      make(map[uint32]*seasonRecord),
		rewardByRank: rewardByRank,
		now:          now,
	}
	s.seasons[1] = newSeasonRecord(1)
	return s
}

func newSeasonRecord(id uint32) *seasonRecord {
	return &seasonRecord{
		seasonID:    id,
		scores:      make(map[identity.CharacterID]int64),
		reachedAt:   make(map[identity.CharacterID]time.Time),
		seenReports: make(map[string]bool),
		claimed:     make(map[identity.CharacterID]bool),
	}
}

func (s *SeasonRankService) ActiveSeason() uint32 {
	return s.activeSeason
}

// ReportScore adds delta to charID in the active season idempotently by reportID.
func (s *SeasonRankService) ReportScore(reportID string, charID identity.CharacterID, delta int64) (seasonID uint32, total int64, applied bool) {
	if delta <= 0 || charID <= 0 {
		return 0, 0, false
	}
	rec := s.seasons[s.activeSeason]
	if reportID != "" && rec.seenReports[reportID] {
		return rec.seasonID, rec.scores[charID], false
	}
	if reportID != "" {
		rec.seenReports[reportID] = true
	}
	rec.scores[charID] += delta
	rec.reachedAt[charID] = s.now()
	return rec.seasonID, rec.scores[charID], true
}

func computeStandings(rec *seasonRecord) []SeasonRankEntry {
	out := make([]SeasonRankEntry, 0, len(rec.scores))
	for cid, sc := range rec.scores {
		out = append(out, SeasonRankEntry{
			CharacterID: cid,
			Score:       sc,
			ReachedAt:   rec.reachedAt[cid],
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if !out[i].ReachedAt.Equal(out[j].ReachedAt) {
			return out[i].ReachedAt.Before(out[j].ReachedAt)
		}
		return out[i].CharacterID < out[j].CharacterID
	})
	for i := range out {
		out[i].Rank = i + 1
	}
	return out
}

func (s *SeasonRankService) Top(seasonID uint32, limit int) ([]SeasonRankEntry, error) {
	rec, ok := s.seasons[seasonID]
	if !ok {
		return nil, ErrSeasonNotFound
	}
	var list []SeasonRankEntry
	if rec.closed {
		list = rec.finalTop
	} else {
		list = computeStandings(rec)
	}
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	return append([]SeasonRankEntry(nil), list...), nil
}

// RolloverSeason freezes final standings for the current season and opens seasonID+1 cleanly.
func (s *SeasonRankService) RolloverSeason() (closedSeason, newSeason uint32) {
	cur := s.seasons[s.activeSeason]
	cur.closed = true
	cur.finalTop = computeStandings(cur)
	closedSeason = cur.seasonID
	newSeason = cur.seasonID + 1
	s.activeSeason = newSeason
	s.seasons[newSeason] = newSeasonRecord(newSeason)
	return closedSeason, newSeason
}

// ClaimSeasonReward pays out a closed season's rank reward at most once per character.
func (s *SeasonRankService) ClaimSeasonReward(seasonID uint32, charID identity.CharacterID, wallet iface.IWallet) (int64, error) {
	rec, ok := s.seasons[seasonID]
	if !ok {
		return 0, ErrSeasonNotFound
	}
	if !rec.closed {
		return 0, ErrSeasonNotClosed
	}
	if rec.claimed[charID] {
		return 0, ErrSeasonRewardClaimed
	}
	rank := 0
	for _, entry := range rec.finalTop {
		if entry.CharacterID == charID {
			rank = entry.Rank
			break
		}
	}
	if rank == 0 {
		return 0, ErrSeasonNotRanked
	}
	rec.claimed[charID] = true
	reward := s.rewardByRank(rank)
	if wallet != nil && reward > 0 {
		_, _ = wallet.Credit(fmt.Sprintf("season:%d:%d", seasonID, charID), iface.CurrencyGold, reward)
	}
	return reward, nil
}

type seasonRankActor struct {
	grain.BaseActor
	svc *SeasonRankService
}

func NewSeasonRankActor() grain.Actor {
	return &seasonRankActor{}
}

func (a *seasonRankActor) Started() {
	a.svc = NewSeasonRankService(nil, nil)
}

func (*seasonRankActor) PreStop() {}

func (a *seasonRankActor) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.SeasonReportScore:
		a.svc.ReportScore(msg.ReportId, identity.CharacterID(msg.CharacterId), msg.Delta)
	case *pbi.SeasonQueryTop:
		sid := msg.SeasonId
		if sid == 0 {
			sid = a.svc.ActiveSeason()
		}
		rows, err := a.svc.Top(sid, int(msg.Limit))
		if err != nil {
			ctx.Reply(&pbi.SeasonQueryTopReply{SeasonId: sid})
			return
		}
		out := &pbi.SeasonQueryTopReply{SeasonId: sid}
		for _, r := range rows {
			out.Rows = append(out.Rows, &ret.SeasonRankRow{
				Rank:        int32(r.Rank),
				CharacterId: int64(r.CharacterID),
				Score:       r.Score,
			})
		}
		ctx.Reply(out)
	case *pbi.SeasonClaimReward:
		reward, err := a.svc.ClaimSeasonReward(msg.SeasonId, identity.CharacterID(msg.CharacterId), nil)
		if err != nil {
			ctx.Reply(&pbi.SeasonClaimRewardReply{Ok: false, Msg: err.Error()})
			return
		}
		ctx.Reply(&pbi.SeasonClaimRewardReply{Ok: true, RewardGold: reward})
	}
}
