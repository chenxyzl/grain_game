package internal

import (
	"grain_game/proto/gen/ret"
	"testing"
)

func TestRejectInvalidRPC(t *testing.T) {
	for _, test := range []struct {
		id   ret.Rpc_Id
		data []byte
		code int32
	}{
		{ret.Rpc_NewMail, nil, 404}, {ret.Rpc_CheckIn, []byte{1}, 400},
	} {
		req := &ret.ReqPack{Sn: 42, RpcId: int32(test.id), Data: test.data}
		reply := new(Services).dispatch(1, req)
		if reply.Sn != 42 || reply.RpcId != req.RpcId || reply.Code != test.code {
			t.Fatal(reply)
		}
	}
}
