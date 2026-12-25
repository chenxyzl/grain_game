package internal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chenxyzl/arank"
	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	seasonRankTimeout             = 3 * time.Second
	seasonSettleTimeout           = 8 * time.Second
	defaultSeasonLimit            = 10
	maxSeasonLimit                = 100
	seasonRewardRank1Max          = 1
	seasonRewardRank3Max          = 3
	seasonRewardRank10Max         = 10
	seasonRewardTop1Gold    int64 = 1000
	seasonRewardTop3Gold    int64 = 500
	seasonRewardTop10Gold   int64 = 300
	seasonRewardTop100Gold  int64 = 100
	seasonSettleIdempPrefix       = "season_settle:"
	seasonSettleMailSender        = "SeasonRank"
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

// RemoveCharacter removes charID from the live arank leaderboard (ZREM) during server transfer
// and returns the character's previous score so it can be persisted and re-entered on the target server.
func (s *SeasonRankService) RemoveCharacter(ctx context.Context, charID identity.CharacterID) (int64, error) {
	if s.board == nil || charID <= 0 {
		return 0, nil
	}
	_, cur, err := s.board.GetRankAndScore(ctx, s.boardID, uint64(charID))
	if err != nil {
		return 0, err
	}
	if _, err := s.board.DeleteRankItems(ctx, s.boardID, uint64(charID)); err != nil {
		return int64(cur), err
	}
	return int64(cur), nil
}

// ReenterCharacter re-inserts a transferred character onto the target server's leaderboard with their persisted score.
func (s *SeasonRankService) ReenterCharacter(ctx context.Context, charID identity.CharacterID, score int64) error {
	if s.board == nil || charID <= 0 || score <= 0 {
		return nil
	}
	_, err := s.board.UpdateScore(ctx, s.boardID, uint64(charID), uint64(score), nil)
	return err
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

// SeasonRewardGoldForRank returns the deterministic gold reward for a settled season rank position.
func SeasonRewardGoldForRank(rank int) int64 {
	switch {
	case rank <= 0 || rank > maxSeasonLimit:
		return 0
	case rank <= seasonRewardRank1Max:
		return seasonRewardTop1Gold
	case rank <= seasonRewardRank3Max:
		return seasonRewardTop3Gold
	case rank <= seasonRewardRank10Max:
		return seasonRewardTop10Gold
	default:
		return seasonRewardTop100Gold
	}
}

// Settle snapshots the current top ranked entries and dispatches idempotent settlement reward mails.
// MailService enforces (toUid, idempotencyKey) uniqueness so retries never double-award.
func (s *SeasonRankService) Settle(ctx context.Context, cycleKey string, topLimit int, mail *MailService) (int, error) {
	cycleKey = strings.TrimSpace(cycleKey)
	if cycleKey == "" {
		return 0, errors.New("cycle_key required")
	}
	if mail == nil {
		return 0, errors.New("mail service unavailable for season settlement")
	}
	if topLimit <= 0 {
		topLimit = maxSeasonLimit
	}
	entries, err := s.Top(ctx, topLimit)
	if err != nil {
		return 0, err
	}
	settled := 0
	for _, entry := range entries {
		rewardGold := SeasonRewardGoldForRank(entry.Rank)
		if rewardGold <= 0 || entry.CharacterID <= 0 {
			continue
		}
		_, err := mail.SendSystemMail(ctx, &MailRecord{
			ToUID:          uint64(entry.CharacterID),
			FromName:       seasonSettleMailSender,
			Title:          fmt.Sprintf("Season Settlement Reward (%s)", cycleKey),
			Content:        fmt.Sprintf("Congratulations! You finished Rank #%d with %d points in cycle %s.", entry.Rank, entry.Score, cycleKey),
			Gold:           rewardGold,
			IdempotencyKey: fmt.Sprintf("%s%s:char:%d", seasonSettleIdempPrefix, cycleKey, entry.CharacterID),
		})
		if err != nil {
			return settled, err
		}
		settled++
	}
	return settled, nil
}

type seasonRankActor struct {
	grain.BaseActor
	board *arank.Service
	mail  *MailService
	svc   *SeasonRankService
}

func NewSeasonRankActor(board *arank.Service, mail *MailService) grain.Actor {
	return &seasonRankActor{board: board, mail: mail}
}

func (a *seasonRankActor) Started() error {
	a.svc = NewSeasonRankService(a.board)
	return nil
}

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
		seasonID := msg.SeasonId
		if seasonID == 0 {
			seasonID = uint32(gameclock.Default().LogicWeekKey(gameclock.Now()))
		}
		out := &pbi.SeasonQueryTopReply{SeasonId: seasonID}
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
	case *pbi.SeasonSettle:
		if msg == nil || strings.TrimSpace(msg.CycleKey) == "" {
			ctx.Reply(&pbi.SeasonSettleReply{Ok: false, Msg: "cycle_key required"})
			return
		}
		opCtx, cancel := context.WithTimeout(context.Background(), seasonSettleTimeout)
		count, err := a.svc.Settle(opCtx, msg.CycleKey, int(msg.TopLimit), a.mail)
		cancel()
		if err != nil {
			a.Logger().Warn("season rank settle failed", "cycle", msg.CycleKey, "err", err)
			ctx.Reply(&pbi.SeasonSettleReply{Ok: false, CycleKey: msg.CycleKey, SettledCount: int32(count), Msg: err.Error()})
			return
		}
		ctx.Reply(&pbi.SeasonSettleReply{Ok: true, CycleKey: msg.CycleKey, SettledCount: int32(count)})
	case *pbi.SeasonClaimReward:
		ctx.Reply(&pbi.SeasonClaimRewardReply{Ok: false, Msg: "season rewards are delivered via scheduled settlement mail"})
	}
}
