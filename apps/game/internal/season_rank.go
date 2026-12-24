package internal

import (
	"context"
	"errors"
	"time"

	"github.com/chenxyzl/arank"
	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	defaultSeasonID    uint32 = 1
	seasonRankTimeout         = 3 * time.Second
	defaultSeasonLimit        = 10
	maxSeasonLimit            = 100
)

var (
	ErrSeasonRankUnavailable = errors.New("season rank board unavailable")
)

type SeasonRankEntry struct {
	Rank        int
	CharacterID identity.CharacterID
	Score       int64
}

// SeasonRankService 基于 github.com/chenxyzl/arank v1.0.1（Redis ZSET）实现赛季实时排行榜（暂不开启结算），
// 由单例 SeasonRankActor 串行独占并做 reportID 幂等去重，全程无锁。
type SeasonRankService struct {
	board       *arank.Service
	boardID     int32
	seenReports map[string]bool
}

func NewSeasonRankService(board *arank.Service) *SeasonRankService {
	return &SeasonRankService{
		board:       board,
		boardID:     seasonBoard,
		seenReports: make(map[string]bool),
	}
}

// ReportScore adds delta to charID in arank idempotently by reportID.
func (s *SeasonRankService) ReportScore(ctx context.Context, reportID string, charID identity.CharacterID, delta int64) (total int64, applied bool, err error) {
	if s.board == nil {
		return 0, false, ErrSeasonRankUnavailable
	}
	if delta <= 0 || charID <= 0 {
		return 0, false, nil
	}
	_, cur, err := s.board.GetRankAndScore(ctx, s.boardID, uint64(charID))
	if err != nil {
		return 0, false, err
	}
	if reportID != "" && s.seenReports[reportID] {
		return int64(cur), false, nil
	}
	next := cur + uint64(delta)
	if _, err := s.board.UpdateScore(ctx, s.boardID, uint64(charID), next, nil); err != nil {
		return int64(cur), false, err
	}
	if reportID != "" {
		s.seenReports[reportID] = true
	}
	return int64(next), true, nil
}

// Top returns the top entries from the live arank season leaderboard.
func (s *SeasonRankService) Top(ctx context.Context, limit int) ([]SeasonRankEntry, error) {
	if s.board == nil {
		return nil, ErrSeasonRankUnavailable
	}
	if limit <= 0 {
		limit = defaultSeasonLimit
	}
	if limit > maxSeasonLimit {
		limit = maxSeasonLimit
	}
	items, err := s.board.GetRankList(ctx, s.boardID, 1, int32(limit))
	if err != nil {
		return nil, err
	}
	out := make([]SeasonRankEntry, 0, len(items))
	for _, it := range items {
		out = append(out, SeasonRankEntry{
			Rank:        int(it.Rank),
			CharacterID: identity.CharacterID(it.UID),
			Score:       int64(it.Score),
		})
	}
	return out, nil
}

type seasonRankActor struct {
	grain.BaseActor
	board *arank.Service
	svc   *SeasonRankService
}

func NewSeasonRankActor(board *arank.Service) grain.Actor {
	return &seasonRankActor{board: board}
}

func (a *seasonRankActor) Started() {
	a.svc = NewSeasonRankService(a.board)
}

func (*seasonRankActor) PreStop() {}

func (a *seasonRankActor) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.SeasonReportScore:
		opCtx, cancel := context.WithTimeout(context.Background(), seasonRankTimeout)
		_, _, err := a.svc.ReportScore(opCtx, msg.ReportId, identity.CharacterID(msg.CharacterId), msg.Delta)
		cancel()
		if err != nil {
			a.Logger().Warn("season rank report failed", "charId", msg.CharacterId, "err", err)
		}
	case *pbi.SeasonQueryTop:
		opCtx, cancel := context.WithTimeout(context.Background(), seasonRankTimeout)
		rows, err := a.svc.Top(opCtx, int(msg.Limit))
		cancel()
		out := &pbi.SeasonQueryTopReply{SeasonId: defaultSeasonID}
		if err != nil {
			a.Logger().Warn("season rank query failed", "err", err)
			ctx.Reply(out)
			return
		}
		for _, r := range rows {
			out.Rows = append(out.Rows, &ret.SeasonRankRow{
				Rank:        int32(r.Rank),
				CharacterId: int64(r.CharacterID),
				Score:       r.Score,
			})
		}
		ctx.Reply(out)
	case *pbi.SeasonClaimReward:
		ctx.Reply(&pbi.SeasonClaimRewardReply{Ok: false, Msg: "season settlement not enabled"})
	}
}
