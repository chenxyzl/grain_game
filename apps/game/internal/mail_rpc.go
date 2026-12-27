package internal

import (
	"context"
	"errors"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/rpcx"
	"grain_game/proto/gen/ret"
)

func toMailHeader(m *MailRecord) *ret.MailHeader {
	return &ret.MailHeader{
		MailId:         m.ID,
		TemplateId:     m.TemplateID,
		FromUid:        m.FromUID,
		FromName:       m.FromName,
		Title:          m.Title,
		CreateTime:     m.CreateTime.Unix(),
		ExpireTime:     m.ExpireAt.Unix(),
		Read:           m.Read,
		Claimed:        m.Claimed,
		HasAttachments: m.HasAttachments(),
		Gold:           m.Gold,
		Gems:           m.Gems,
		IsSystem:       m.IsSystem,
	}
}

func toMailDetail(m *MailRecord) *ret.MailDetail {
	items := make([]*ret.Item, 0, len(m.Items))
	for _, it := range m.Items {
		items = append(items, &ret.Item{Tid: int32(it.TemplateID), Num: int64(it.Count)})
	}
	return &ret.MailDetail{
		Header:  toMailHeader(m),
		Content: m.Content,
		Items:   items,
		Params:  m.Params,
	}
}

func wrapMailErr(err error) error {
	if err == nil {
		return nil
	}
	code, msg := mapMailError(err)
	return rpcx.NewError(code, msg)
}

type mailServiceRPC struct{ s *MailService }

var _ rpcx.MailServiceServer[mailCall] = mailServiceRPC{}

func (m mailServiceRPC) GetMails(ctx context.Context, c mailCall, req *ret.GetMails_Request) (*ret.GetMails_Reply, error) {
	mails, err := m.s.GetMails(ctx, c.uid, req.Uids)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return &ret.GetMails_Reply{Mails: mails}, nil
}

func (m mailServiceRPC) ListMailHeaders(ctx context.Context, c mailCall, req *ret.ListMailHeaders_Request) (*ret.ListMailHeaders_Reply, error) {
	out, err := m.s.ListHeaders(ctx, c.uid, int(req.Offset), int(req.Limit), c.createdAt, c.serverID)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return out, nil
}

func (m mailServiceRPC) ReadMail(ctx context.Context, c mailCall, req *ret.ReadMail_Request) (*ret.ReadMail_Reply, error) {
	if req.MailId == 0 {
		return nil, rpcx.BadRequest("mail_id required")
	}
	detail, err := m.s.ReadMail(ctx, c.uid, req.MailId)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return &ret.ReadMail_Reply{Mail: detail}, nil
}

func (m mailServiceRPC) ClaimMail(ctx context.Context, c mailCall, req *ret.ClaimMail_Request) (*ret.ClaimMail_Reply, error) {
	if req.MailId == 0 {
		return nil, rpcx.BadRequest("mail_id required")
	}
	out, err := m.s.ClaimMail(ctx, c.uid, req.MailId, c.bag, c.wallet, c.savePlayer)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return out, nil
}

func (m mailServiceRPC) ClaimAllMails(ctx context.Context, c mailCall, _ *ret.ClaimAllMails_Request) (*ret.ClaimAllMails_Reply, error) {
	out, err := m.s.ClaimAllMails(ctx, c.uid, c.bag, c.wallet, c.savePlayer)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return out, nil
}

func (m mailServiceRPC) DeleteMail(ctx context.Context, c mailCall, req *ret.DeleteMail_Request) (*ret.DeleteMail_Reply, error) {
	if req.MailId == 0 {
		return nil, rpcx.BadRequest("mail_id required")
	}
	if err := m.s.DeleteMail(ctx, c.uid, req.MailId); err != nil {
		return nil, wrapMailErr(err)
	}
	return &ret.DeleteMail_Reply{MailId: req.MailId}, nil
}

func (m mailServiceRPC) DeleteReadMails(ctx context.Context, c mailCall, _ *ret.DeleteReadMails_Request) (*ret.DeleteReadMails_Reply, error) {
	ids, err := m.s.DeleteReadMails(ctx, c.uid)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return &ret.DeleteReadMails_Reply{DeletedMailIds: ids}, nil
}

func (m mailServiceRPC) SendPlayerMail(ctx context.Context, c mailCall, req *ret.SendPlayerMail_Request) (*ret.SendPlayerMail_Reply, error) {
	saved, err := m.s.SendPlayerMail(ctx, c.uid, c.senderName, req.ToUid, req.Title, req.Content, req.Gold, req.RequestId, c.wallet, c.mailMod)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	var id uint64
	if saved != nil {
		id = saved.ID
	}
	return &ret.SendPlayerMail_Reply{MailId: id}, nil
}

type playerMailRPC struct {
	s *MailService
	p iface.IPlayer
}

var _ rpcx.MailServiceServer[*iface.ClientCall] = playerMailRPC{}

func (pm playerMailRPC) call(call *iface.ClientCall) mailCall {
	serverID := pm.p.ServerID()
	if call != nil && call.ServerID != "" {
		serverID = call.ServerID
	}
	return mailCall{
		uid:        uint64(pm.p.CharID()),
		senderName: giface.GetMust[iface.IBase](pm.p).GetName(),
		serverID:   serverID,
		createdAt:  pm.p.CreatedAt(),
		bag:        giface.GetMust[iface.IBag](pm.p),
		wallet:     giface.GetMust[iface.IWallet](pm.p),
		mailMod:    giface.GetMust[iface.IMails](pm.p),
		savePlayer: func(ctx context.Context) error {
			return pm.p.Save(ctx, iface.SaveDirty)
		},
	}
}

func (pm playerMailRPC) GetMails(ctx context.Context, c *iface.ClientCall, req *ret.GetMails_Request) (*ret.GetMails_Reply, error) {
	return mailServiceRPC{pm.s}.GetMails(ctx, pm.call(c), req)
}
func (pm playerMailRPC) ListMailHeaders(ctx context.Context, c *iface.ClientCall, req *ret.ListMailHeaders_Request) (*ret.ListMailHeaders_Reply, error) {
	return mailServiceRPC{pm.s}.ListMailHeaders(ctx, pm.call(c), req)
}
func (pm playerMailRPC) ReadMail(ctx context.Context, c *iface.ClientCall, req *ret.ReadMail_Request) (*ret.ReadMail_Reply, error) {
	return mailServiceRPC{pm.s}.ReadMail(ctx, pm.call(c), req)
}
func (pm playerMailRPC) ClaimMail(ctx context.Context, c *iface.ClientCall, req *ret.ClaimMail_Request) (*ret.ClaimMail_Reply, error) {
	return mailServiceRPC{pm.s}.ClaimMail(ctx, pm.call(c), req)
}
func (pm playerMailRPC) ClaimAllMails(ctx context.Context, c *iface.ClientCall, req *ret.ClaimAllMails_Request) (*ret.ClaimAllMails_Reply, error) {
	return mailServiceRPC{pm.s}.ClaimAllMails(ctx, pm.call(c), req)
}
func (pm playerMailRPC) DeleteMail(ctx context.Context, c *iface.ClientCall, req *ret.DeleteMail_Request) (*ret.DeleteMail_Reply, error) {
	return mailServiceRPC{pm.s}.DeleteMail(ctx, pm.call(c), req)
}
func (pm playerMailRPC) DeleteReadMails(ctx context.Context, c *iface.ClientCall, req *ret.DeleteReadMails_Request) (*ret.DeleteReadMails_Reply, error) {
	return mailServiceRPC{pm.s}.DeleteReadMails(ctx, pm.call(c), req)
}
func (pm playerMailRPC) SendPlayerMail(ctx context.Context, c *iface.ClientCall, req *ret.SendPlayerMail_Request) (*ret.SendPlayerMail_Reply, error) {
	return mailServiceRPC{pm.s}.SendPlayerMail(ctx, pm.call(c), req)
}

func (s *MailService) buildRPCDispatcher() *rpcx.Dispatcher[mailCall] {
	d := rpcx.NewDispatcher[mailCall]()
	rpcx.BindMailService(d, mailServiceRPC{s: s})
	return d
}

// RegisterPlayerRPCs binds all 8 external Mail RPCs onto a PlayerActor's ClientDispatcher.
func (s *MailService) RegisterPlayerRPCs(p iface.IPlayer) {
	if s == nil || p == nil {
		return
	}
	d := p.ClientDispatcher()
	if d.Has(ret.Rpc_ListMailHeaders) {
		return
	}
	rpcx.BindMailService(d, playerMailRPC{s: s, p: p})
}

// HandleMailRPC dispatches all external mail RPCs cleanly through MailService's typed rpcx.Dispatcher.
func (s *MailService) HandleMailRPC(ctx context.Context, uid uint64, senderName string, serverID string, bag iface.IBag, wallet iface.IWallet, mailMod iface.IMails, r *ret.ReqPack) *ret.ReplyPack {
	return s.rpc.Dispatch(ctx, mailCall{
		uid:        uid,
		senderName: senderName,
		serverID:   serverID,
		bag:        bag,
		wallet:     wallet,
		mailMod:    mailMod,
	}, r)
}

func mapMailError(err error) (int32, string) {
	switch {
	case errors.Is(err, ErrMailInvalidInput), errors.Is(err, ErrMailSelfSend), errors.Is(err, ErrMailNoAttachments):
		return 400, err.Error()
	case errors.Is(err, ErrMailNotFound):
		return 404, err.Error()
	case errors.Is(err, ErrMailAlreadyClaimed), errors.Is(err, ErrMailUnclaimedAttachments), errors.Is(err, ErrMailExpired), errors.Is(err, ErrMailboxFull), errors.Is(err, iface.ErrBagFull), errors.Is(err, iface.ErrInsufficientFunds):
		return 409, err.Error()
	case errors.Is(err, ErrMailRateLimited):
		return 429, err.Error()
	default:
		return 503, "mail service unavailable"
	}
}
