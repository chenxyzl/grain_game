package internal

import (
	"errors"
	"fmt"
	"grain_game/apps/gate/internal/constant"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/utils"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"io"
	"net"
	"net/http"
	"net/url"

	"github.com/chenxyzl/grain"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"google.golang.org/protobuf/proto"
)

var _ grain.Actor = (*WebsocketServer)(nil)

type WebsocketServer struct {
	grain.BaseActor
	path     string
	host     string
	port     string
	server   *http.Server
	sessions *utils.RWMap[string, grain.ActorRef]
}

func NewWebsocketServer(path, host, port string) *WebsocketServer {
	return &WebsocketServer{path: path, host: host, port: port, sessions: utils.NewRWMap[string, grain.ActorRef]()}
}

func (wss *WebsocketServer) Started() {
	wss.Logger().Info("websocket server start...")
	mux := http.NewServeMux()
	mux.HandleFunc(wss.path, wss.helpersHighLevelHandler)
	addr := net.JoinHostPort(wss.host, wss.port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		panic(fmt.Errorf("websocket server listen %q error: %v", addr, err))
	}

	if err = wss.System().SetNodeExtData(config.Get().GetGate().GetWssubkey(), ln.Addr().String()); err != nil {
		_ = ln.Close()
		panic(errors.Join(err, errors.New("websocket server set node ext data fail")))
	}

	s := &http.Server{Handler: mux}
	wss.server = s
	go func() {
		if err := s.Serve(ln); err != nil {
			if !errors.Is(err, http.ErrServerClosed) {
				wss.Logger().Error("websocket server closed unexpectedly", "err", err)
			} else {
				wss.Logger().Info("websocket server closed")
			}
		}
	}()
	//home change
	wss.System().Subscribe(wss.Self(), &pbi.HomeOnline_Notify{})
	wss.Logger().Info("websocket server start success", "websocket.addr", ln.Addr(), "websocket.addr", addr, "websocket.wsPath", wss.path)
}

func (wss *WebsocketServer) PreStop() {
	wss.System().Unsubscribe(wss.Self(), &pbi.HomeOnline_Notify{})
	if wss.server != nil {
		_ = wss.server.Close()
		wss.server = nil
	}
}

func (wss *WebsocketServer) Receive(ctx grain.Context) {
	switch ctx.Message().(type) {
	case *pbi.HomeOnline_Notify:
		wss.Logger().Info("watch home node changed")
	default:

	}
}

func (wss *WebsocketServer) helpersHighLevelHandler(w http.ResponseWriter, r *http.Request) {
	//recover
	defer utils.Recover(func(e any, trace string) { wss.Logger().Error("sess closed with error", "err", e, "trace", trace) })
	//update to websocket connection
	conn, _, _, err := ws.UpgradeHTTP(r, w)
	if err != nil {
		wss.Logger().Error("session upgrade connection failed", "err", err)
		return
	}
	defer conn.Close()
	//parse uri
	uri := r.RequestURI
	rq, err := url.Parse(uri)
	if err != nil {
		wss.Logger().Error("session parse uri failed", "uri", uri, "err", err)
		return
	}
	//parse rq
	m, err := url.ParseQuery(rq.RawQuery)
	if err != nil {
		wss.Logger().Error("session parse query error", "uri", uri, "rq", rq.RawQuery, "err", err)
		return
	}
	//get token
	token := m.Get(constant.ParamToken)
	if token == "" {
		wss.Logger().Error("session get token is nil", "uri", uri, "rq", rq.RawQuery, "m", m)
		return
	}
	//todo parse token?
	//
	wss.createSession(conn)
}

func (wss *WebsocketServer) createSession(conn net.Conn) {
	sess, err := wss.System().Spawn(func() grain.Actor { return newSession(wss.Self(), conn) }, grain.WithKindName(common.SessionKind))
	if err != nil {
		wss.Logger().Error("session spawn failed", "err", err)
		return
	}
	wss.sessions.Set(sess.ID(), sess)
	defer func() { wss.sessions.Delete(sess.ID()); wss.System().Poison(sess) }()
	wss.Logger().Info("session created", "id", sess.ID())
	//read msg
	for {
		bts, _, err := wsutil.ReadClientData(conn)
		if err == io.EOF {
			wss.Logger().Info("sess normal close1", "id", sess.ID(), "err", err)
			return
		}
		var netError net.Error
		if errors.As(err, &netError) && netError.Timeout() {
			wss.Logger().Info("sess normal close2", "id", sess.ID(), "err", err)
			return
		}
		var closeError wsutil.ClosedError
		if errors.As(err, &closeError) &&
			(closeError.Code == ws.StatusNoStatusRcvd ||
				closeError.Code == ws.StatusNormalClosure ||
				closeError.Code == ws.StatusGoingAway) {
			wss.Logger().Info("sess normal close3", "id", sess.ID(), "err", err)
			return
		}
		if err != nil {
			wss.Logger().Error("sess read message error", "id", sess.ID(), "err", err)
			return
		}
		//
		reqPack := &ret.ReqPack{}
		err = proto.Unmarshal(bts, reqPack)
		if err != nil {
			wss.Logger().Error("sess unmarshal err", "id", sess.ID(), "err", err)
		}
		sess.Tell(reqPack)
	}
}
