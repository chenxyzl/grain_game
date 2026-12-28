package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"grain_game/proto/gen/ret"
)

func makeMethod(name string, id int32) *descriptorpb.MethodDescriptorProto {
	opts := &descriptorpb.MethodOptions{}
	proto.SetExtension(opts, ret.E_Rpc, &ret.RpcOption{
		Id:     id,
		Target: ret.RouteTarget_ROUTE_PLAYER,
		Auth:   ret.AuthScope_AUTH_CHARACTER,
	})
	return &descriptorpb.MethodDescriptorProto{
		Name:       proto.String(name),
		InputType:  proto.String(".ret." + name + ".Request"),
		OutputType: proto.String(".ret." + name + ".Reply"),
		Options:    opts,
	}
}

func makeService(name string, idMin, idMax int32, methods ...*descriptorpb.MethodDescriptorProto) *descriptorpb.ServiceDescriptorProto {
	svc := &descriptorpb.ServiceDescriptorProto{
		Name:   proto.String(name),
		Method: methods,
	}
	if idMin != 0 || idMax != 0 {
		opts := &descriptorpb.ServiceOptions{}
		proto.SetExtension(opts, ret.E_Service, &ret.ServiceOption{
			IdMin: idMin,
			IdMax: idMax,
		})
		svc.Options = opts
	}
	return svc
}

func makeFileSet(files ...*descriptorpb.FileDescriptorProto) *descriptorpb.FileDescriptorSet {
	return &descriptorpb.FileDescriptorSet{File: files}
}

func makeFile(name string, services ...*descriptorpb.ServiceDescriptorProto) *descriptorpb.FileDescriptorProto {
	return &descriptorpb.FileDescriptorProto{
		Name:    proto.String(name),
		Package: proto.String("ret"),
		Service: services,
	}
}

func TestCollectEntriesValidNonOverlappingRanges(t *testing.T) {
	avatarMethod := makeMethod("SwitchWeapon", 10101)
	proto.SetExtension(avatarMethod.Options, ret.E_Rpc, &ret.RpcOption{
		Id:     10101,
		Target: ret.RouteTarget_ROUTE_AVATAR,
		Auth:   ret.AuthScope_AUTH_CHARACTER,
	})
	gateMethod := makeMethod("Heartbeat", 10002)
	proto.SetExtension(gateMethod.Options, ret.E_Rpc, &ret.RpcOption{
		Id:     10002,
		Target: ret.RouteTarget_ROUTE_GATE,
		Auth:   ret.AuthScope_AUTH_PUBLIC,
	})
	pushMethod := makeMethod("NotifyPush", 10003)
	proto.SetExtension(pushMethod.Options, ret.E_Rpc, &ret.RpcOption{
		Id:     10003,
		Target: ret.RouteTarget_ROUTE_PLAYER,
		IsPush: true,
	})
	fds := makeFileSet(
		makeFile("ret/a.proto", makeService("AlphaService", 10000, 10099, makeMethod("Foo", 10000), makeMethod("Bar", 10001), gateMethod, pushMethod)),
		makeFile("ret/b.proto", makeService("BetaService", 10100, 10199, makeMethod("Baz", 10100), avatarMethod)),
	)
	entries, services, err := collectEntries(fds)
	if err != nil {
		t.Fatalf("expected valid descriptor set, got err: %v", err)
	}
	if len(entries) != 6 || len(services) != 2 {
		t.Fatalf("unexpected counts: entries=%d services=%d", len(entries), len(services))
	}
	if len(services[0].Methods) != 2 {
		t.Fatalf("expected gate/push methods excluded from AlphaService, got %d", len(services[0].Methods))
	}
	if len(services[1].Methods) != 2 {
		t.Fatalf("expected ROUTE_AVATAR method included in BetaService for Player fallback binding, got %d", len(services[1].Methods))
	}
}

func TestCollectEntriesRejectsRangeAndIDViolations(t *testing.T) {
	cases := []struct {
		name    string
		fds     *descriptorpb.FileDescriptorSet
		wantErr string
	}{
		{
			name: "missing service range",
			fds: makeFileSet(
				makeFile("ret/a.proto", makeService("AlphaService", 0, 0, makeMethod("Foo", 10000))),
			),
			wantErr: "missing required option (ret.service)",
		},
		{
			name: "overlapping service ranges",
			fds: makeFileSet(
				makeFile("ret/a.proto", makeService("AlphaService", 10000, 10100, makeMethod("Foo", 10000))),
				makeFile("ret/b.proto", makeService("BetaService", 10100, 10199, makeMethod("Bar", 10101))),
			),
			wantErr: "overlapping service ID ranges",
		},
		{
			name: "rpc id out of service range",
			fds: makeFileSet(
				makeFile("ret/a.proto", makeService("AlphaService", 10000, 10099, makeMethod("Foo", 10100))),
			),
			wantErr: "out of service range",
		},
		{
			name: "duplicate rpc id within service",
			fds: makeFileSet(
				makeFile("ret/a.proto", makeService("AlphaService", 10000, 10099, makeMethod("Foo", 10001), makeMethod("Bar", 10001))),
			),
			wantErr: "duplicate rpc id",
		},
		{
			name: "duplicate rpc name across services",
			fds: makeFileSet(
				makeFile("ret/a.proto", makeService("AlphaService", 10000, 10099, makeMethod("Same", 10000))),
				makeFile("ret/b.proto", makeService("BetaService", 10100, 10199, makeMethod("Same", 10100))),
			),
			wantErr: "duplicate rpc name",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := collectEntries(tc.fds)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}
