package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"grain_game/proto/gen/ret"
)

type rpcEntry struct {
	ID             int32
	Name           string
	Service        string
	File           string
	InputGoType    string // e.g. "*ret.EquipItem_Request"
	OutputGoType   string // e.g. "*ret.EquipItem_Reply"
	Target         ret.RouteTarget
	Auth           ret.AuthScope
	Retryable      bool
	ImmediateFlush bool
	IsPush         bool
	ActorName      string
	RouteKeyField  string
}

type serviceRange struct {
	Name  string
	File  string
	IDMin int32
	IDMax int32
}

type serviceGroup struct {
	Name    string
	File    string
	Methods []rpcEntry
}

func main() {
	descPath := flag.String("desc", "", "path to compiled protobuf FileDescriptorSet")
	outRetID := flag.String("out-ret-id", "proto/gen/ret/rpc_id.gen.go", "output path for generated ret.Rpc_Id constants")
	outMeta := flag.String("out-meta", "apps/shared/rpcmeta/routes.gen.go", "output path for generated rpcmeta routing table")
	outServices := flag.String("out-services", "apps/shared/rpcx/services.gen.go", "output path for generated typed ServiceServer interfaces and BindAuto")
	outGDScript := flag.String("out-gd", "client/rpc_ids.gen.gd", "output path for generated Godot GDScript RPC IDs")
	flag.Parse()

	if *descPath == "" {
		fatalf("-desc is required")
	}
	raw, err := os.ReadFile(*descPath)
	if err != nil {
		fatalf("read descriptor set %s: %v", *descPath, err)
	}
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &fds); err != nil {
		fatalf("unmarshal FileDescriptorSet: %v", err)
	}

	entries, services, err := collectEntries(&fds)
	if err != nil {
		fatalf("%v", err)
	}
	if len(entries) == 0 {
		fatalf("no RPC methods found with option (ret.rpc)")
	}

	writeFormattedGo(*outRetID, renderRetIDs(entries))
	writeFormattedGo(*outMeta, renderRouteMeta(entries))
	writeFormattedGo(*outServices, renderServices(services))
	writeText(*outGDScript, renderGDScript(entries))
	fmt.Printf("rpcgen: generated %d RPC specs (%d services) -> %s, %s, %s, %s\n",
		len(entries), len(services), *outRetID, *outMeta, *outServices, *outGDScript)
}

// protoTypeToRetGo converts a protobuf fully-qualified type name (e.g. ".ret.EquipItem.Request")
// into its generated Go pointer type in package ret (e.g. "*ret.EquipItem_Request").
func protoTypeToRetGo(fqn string) (string, error) {
	trimmed := strings.TrimPrefix(fqn, ".ret.")
	if trimmed == fqn {
		return "", fmt.Errorf("expected type in package ret, got %q", fqn)
	}
	return "*ret." + strings.ReplaceAll(trimmed, ".", "_"), nil
}

func collectEntries(fds *descriptorpb.FileDescriptorSet) ([]rpcEntry, []serviceGroup, error) {
	byID := make(map[int32]rpcEntry)
	byName := make(map[string]rpcEntry)
	byService := make(map[string]serviceRange)
	var ranges []serviceRange
	svcMap := make(map[string]*serviceGroup)
	var list []rpcEntry

	for _, f := range fds.GetFile() {
		if f.GetPackage() != "ret" {
			continue
		}
		for _, svc := range f.GetService() {
			if svc.GetOptions() == nil || !proto.HasExtension(svc.GetOptions(), ret.E_Service) {
				return nil, nil, fmt.Errorf("%s: service %s missing required option (ret.service) ID range", f.GetName(), svc.GetName())
			}
			svcOpt, ok := proto.GetExtension(svc.GetOptions(), ret.E_Service).(*ret.ServiceOption)
			if !ok || svcOpt == nil {
				return nil, nil, fmt.Errorf("%s: service %s invalid option (ret.service)", f.GetName(), svc.GetName())
			}
			idMin, idMax := svcOpt.GetIdMin(), svcOpt.GetIdMax()
			if idMin <= 0 || idMax < idMin {
				return nil, nil, fmt.Errorf("%s: service %s invalid ID range [%d, %d]", f.GetName(), svc.GetName(), idMin, idMax)
			}
			if prev, dup := byService[svc.GetName()]; dup {
				return nil, nil, fmt.Errorf("duplicate service name %s: %s vs %s", svc.GetName(), prev.File, f.GetName())
			}
			sr := serviceRange{Name: svc.GetName(), File: f.GetName(), IDMin: idMin, IDMax: idMax}
			byService[svc.GetName()] = sr
			ranges = append(ranges, sr)

			for _, m := range svc.GetMethod() {
				if m.GetOptions() == nil || !proto.HasExtension(m.GetOptions(), ret.E_Rpc) {
					return nil, nil, fmt.Errorf("%s: method %s.%s missing required option (ret.rpc)", f.GetName(), svc.GetName(), m.GetName())
				}
				opt, ok := proto.GetExtension(m.GetOptions(), ret.E_Rpc).(*ret.RpcOption)
				if !ok || opt == nil {
					return nil, nil, fmt.Errorf("%s: method %s.%s invalid option (ret.rpc)", f.GetName(), svc.GetName(), m.GetName())
				}
				if opt.GetId() <= 0 {
					return nil, nil, fmt.Errorf("%s: method %s.%s must declare positive rpc id", f.GetName(), svc.GetName(), m.GetName())
				}
				if opt.GetId() < idMin || opt.GetId() > idMax {
					return nil, nil, fmt.Errorf("%s: method %s.%s rpc id %d out of service range [%d, %d]", f.GetName(), svc.GetName(), m.GetName(), opt.GetId(), idMin, idMax)
				}
				inType, err := protoTypeToRetGo(m.GetInputType())
				if err != nil {
					return nil, nil, fmt.Errorf("%s: method %s.%s input: %w", f.GetName(), svc.GetName(), m.GetName(), err)
				}
				outType, err := protoTypeToRetGo(m.GetOutputType())
				if err != nil {
					return nil, nil, fmt.Errorf("%s: method %s.%s output: %w", f.GetName(), svc.GetName(), m.GetName(), err)
				}
				e := rpcEntry{
					ID:             opt.GetId(),
					Name:           m.GetName(),
					Service:        svc.GetName(),
					File:           f.GetName(),
					InputGoType:    inType,
					OutputGoType:   outType,
					Target:         opt.GetTarget(),
					Auth:           opt.GetAuth(),
					Retryable:      opt.GetRetryable(),
					ImmediateFlush: opt.GetImmediateFlush(),
					IsPush:         opt.GetIsPush(),
					ActorName:      opt.GetActorName(),
					RouteKeyField:  opt.GetRouteKeyField(),
				}
				if prev, dup := byID[e.ID]; dup {
					return nil, nil, fmt.Errorf("duplicate rpc id %d: %s.%s (%s) vs %s.%s (%s)", e.ID, prev.Service, prev.Name, prev.File, e.Service, e.Name, e.File)
				}
				if prev, dup := byName[e.Name]; dup {
					return nil, nil, fmt.Errorf("duplicate rpc name %s: %s (%s) vs %s (%s)", e.Name, prev.Service, prev.File, e.Service, e.File)
				}
				byID[e.ID] = e
				byName[e.Name] = e
				list = append(list, e)

				// Only include non-push, non-Gate-only methods in backend ServiceServer interfaces.
				// ROUTE_AVATAR methods are included so PlayerActor automatically binds its DirectMove:false fallback handlers via BindAuto.
				if !e.IsPush && e.Target != ret.RouteTarget_ROUTE_GATE {
					sg := svcMap[e.Service]
					if sg == nil {
						sg = &serviceGroup{Name: e.Service, File: e.File}
						svcMap[e.Service] = sg
					}
					sg.Methods = append(sg.Methods, e)
				}
			}
		}
	}

	// Verify that no two services declare overlapping [id_min, id_max] ranges.
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i].IDMin != ranges[j].IDMin {
			return ranges[i].IDMin < ranges[j].IDMin
		}
		return ranges[i].Name < ranges[j].Name
	})
	for i := 1; i < len(ranges); i++ {
		prev, cur := ranges[i-1], ranges[i]
		if prev.IDMax >= cur.IDMin {
			return nil, nil, fmt.Errorf("overlapping service ID ranges: %s [%d, %d] (%s) vs %s [%d, %d] (%s)",
				prev.Name, prev.IDMin, prev.IDMax, prev.File,
				cur.Name, cur.IDMin, cur.IDMax, cur.File)
		}
	}

	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	services := make([]serviceGroup, 0, len(svcMap))
	for _, sg := range svcMap {
		sort.Slice(sg.Methods, func(i, j int) bool { return sg.Methods[i].ID < sg.Methods[j].ID })
		services = append(services, *sg)
	}
	sort.Slice(services, func(i, j int) bool { return services[i].Name < services[j].Name })
	return list, services, nil
}

func renderRetIDs(entries []rpcEntry) []byte {
	var buf bytes.Buffer
	buf.WriteString("// Code generated by tools/rpcgen; DO NOT EDIT.\n")
	buf.WriteString("package ret\n\n")
	buf.WriteString("import \"strconv\"\n\n")
	buf.WriteString("// Rpc_Id identifies an external client <-> server RPC declared via option (ret.rpc).\n")
	buf.WriteString("type Rpc_Id int32\n\n")
	buf.WriteString("const (\n")
	buf.WriteString("\tRpc_Null Rpc_Id = 0\n")
	for _, e := range entries {
		fmt.Fprintf(&buf, "\tRpc_%s Rpc_Id = %d // %s.%s\n", e.Name, e.ID, e.Service, e.Name)
	}
	buf.WriteString(")\n\n")

	buf.WriteString("var Rpc_Id_name = map[int32]string{\n")
	buf.WriteString("\t0: \"Null\",\n")
	for _, e := range entries {
		fmt.Fprintf(&buf, "\t%d: %q,\n", e.ID, e.Name)
	}
	buf.WriteString("}\n\n")

	buf.WriteString("var Rpc_Id_value = map[string]int32{\n")
	buf.WriteString("\t\"Null\": 0,\n")
	for _, e := range entries {
		fmt.Fprintf(&buf, "\t%q: %d,\n", e.Name, e.ID)
	}
	buf.WriteString("}\n\n")

	buf.WriteString("func (x Rpc_Id) String() string {\n")
	buf.WriteString("\tif name, ok := Rpc_Id_name[int32(x)]; ok {\n")
	buf.WriteString("\t\treturn name\n")
	buf.WriteString("\t}\n")
	buf.WriteString("\treturn strconv.FormatInt(int64(x), 10)\n")
	buf.WriteString("}\n")
	return buf.Bytes()
}

func renderServices(services []serviceGroup) []byte {
	var buf bytes.Buffer
	buf.WriteString("// Code generated by tools/rpcgen; DO NOT EDIT.\n")
	buf.WriteString("package rpcx\n\n")
	buf.WriteString("import (\n")
	buf.WriteString("\t\"context\"\n\n")
	buf.WriteString("\t\"grain_game/proto/gen/ret\"\n")
	buf.WriteString(")\n\n")

	for _, svc := range services {
		ifaceName := svc.Name + "Server"
		fmt.Fprintf(&buf, "// %s is the compile-time checked RPC contract for %s (%s).\n", ifaceName, svc.Name, svc.File)
		fmt.Fprintf(&buf, "type %s[C any] interface {\n", ifaceName)
		for _, m := range svc.Methods {
			fmt.Fprintf(&buf, "\t%s(ctx context.Context, call C, req %s) (%s, error)\n", m.Name, m.InputGoType, m.OutputGoType)
		}
		buf.WriteString("}\n\n")

		fmt.Fprintf(&buf, "// Bind%s binds every RPC method of %s onto d with zero reflection.\n", svc.Name, svc.Name)
		fmt.Fprintf(&buf, "func Bind%s[C any](d *Dispatcher[C], srv %s[C]) {\n", svc.Name, ifaceName)
		for _, m := range svc.Methods {
			fmt.Fprintf(&buf, "\tHandle(d, ret.Rpc_%s, srv.%s)\n", m.Name, m.Name)
		}
		buf.WriteString("}\n\n")
	}

	buf.WriteString("// BindAuto automatically discovers and binds every generated *ServiceServer[C] interface\n")
	buf.WriteString("// implemented by impl onto d — zero reflection and zero manual per-RPC registration.\n")
	buf.WriteString("func BindAuto[C any](d *Dispatcher[C], impl any) int {\n")
	buf.WriteString("\tif d == nil || impl == nil {\n")
	buf.WriteString("\t\treturn 0\n")
	buf.WriteString("\t}\n")
	buf.WriteString("\tbound := 0\n")
	for _, svc := range services {
		fmt.Fprintf(&buf, "\tif srv, ok := impl.(%sServer[C]); ok {\n", svc.Name)
		fmt.Fprintf(&buf, "\t\tBind%s(d, srv)\n", svc.Name)
		buf.WriteString("\t\tbound++\n")
		buf.WriteString("\t}\n")
	}
	buf.WriteString("\treturn bound\n")
	buf.WriteString("}\n")
	return buf.Bytes()
}

func targetKindExpr(t ret.RouteTarget) string {
	switch t {
	case ret.RouteTarget_ROUTE_GATE:
		return "common.GateKind"
	case ret.RouteTarget_ROUTE_ACCOUNT:
		return "common.AccountKind"
	case ret.RouteTarget_ROUTE_PLAYER:
		return "common.PlayerKind"
	case ret.RouteTarget_ROUTE_AVATAR:
		return "common.AvatarKind"
	case ret.RouteTarget_ROUTE_ESTATE:
		return "common.EstateKind"
	case ret.RouteTarget_ROUTE_FRIEND:
		return "common.FriendKind"
	case ret.RouteTarget_ROUTE_PARTY:
		return "common.PartyKind"
	case ret.RouteTarget_ROUTE_GUILD:
		return "common.GuildKind"
	case ret.RouteTarget_ROUTE_MATCH_POOL:
		return "common.MatchPoolKind"
	case ret.RouteTarget_ROUTE_AUCTION_SHARD:
		return "common.AuctionShardKind"
	case ret.RouteTarget_ROUTE_TRADE_SESSION:
		return "common.TradeSessionKind"
	default:
		fatalf("unsupported route target: %v", t)
		return ""
	}
}

func renderRouteMeta(entries []rpcEntry) []byte {
	var buf bytes.Buffer
	buf.WriteString("// Code generated by tools/rpcgen; DO NOT EDIT.\n")
	buf.WriteString("package rpcmeta\n\n")
	buf.WriteString("import (\n")
	buf.WriteString("\t\"grain_game/apps/shared/common\"\n")
	buf.WriteString("\t\"grain_game/proto/gen/ret\"\n")
	buf.WriteString(")\n\n")
	buf.WriteString("// RouteSpec captures compile-time routing, auth, retry, and flush metadata for one external RPC.\n")
	buf.WriteString("type RouteSpec struct {\n")
	buf.WriteString("\tID             int32\n")
	buf.WriteString("\tName           string\n")
	buf.WriteString("\tService        string\n")
	buf.WriteString("\tTarget         ret.RouteTarget\n")
	buf.WriteString("\tTargetKind     string\n")
	buf.WriteString("\tAuth           ret.AuthScope\n")
	buf.WriteString("\tRetryable      bool\n")
	buf.WriteString("\tImmediateFlush bool\n")
	buf.WriteString("\tIsPush         bool\n")
	buf.WriteString("\tActorName      string\n")
	buf.WriteString("\tRouteKeyField  string\n")
	buf.WriteString("}\n\n")

	buf.WriteString("var byID = map[int32]RouteSpec{\n")
	for _, e := range entries {
		fmt.Fprintf(&buf, "\t%d: {\n", e.ID)
		fmt.Fprintf(&buf, "\t\tID:             %d,\n", e.ID)
		fmt.Fprintf(&buf, "\t\tName:           %q,\n", e.Name)
		fmt.Fprintf(&buf, "\t\tService:        %q,\n", e.Service)
		fmt.Fprintf(&buf, "\t\tTarget:         ret.RouteTarget_%s,\n", e.Target.String())
		fmt.Fprintf(&buf, "\t\tTargetKind:     %s,\n", targetKindExpr(e.Target))
		fmt.Fprintf(&buf, "\t\tAuth:           ret.AuthScope_%s,\n", e.Auth.String())
		fmt.Fprintf(&buf, "\t\tRetryable:      %t,\n", e.Retryable)
		fmt.Fprintf(&buf, "\t\tImmediateFlush: %t,\n", e.ImmediateFlush)
		fmt.Fprintf(&buf, "\t\tIsPush:         %t,\n", e.IsPush)
		if e.ActorName != "" {
			fmt.Fprintf(&buf, "\t\tActorName:      %q,\n", e.ActorName)
		}
		if e.RouteKeyField != "" {
			fmt.Fprintf(&buf, "\t\tRouteKeyField:  %q,\n", e.RouteKeyField)
		}
		buf.WriteString("\t},\n")
	}
	buf.WriteString("}\n\n")

	buf.WriteString("var allSpecs = []RouteSpec{\n")
	for _, e := range entries {
		fmt.Fprintf(&buf, "\tbyID[%d],\n", e.ID)
	}
	buf.WriteString("}\n\n")

	buf.WriteString("// Lookup returns the generated RouteSpec for an external RPC ID.\n")
	buf.WriteString("func Lookup(id int32) (RouteSpec, bool) {\n")
	buf.WriteString("\tspec, ok := byID[id]\n")
	buf.WriteString("\treturn spec, ok\n")
	buf.WriteString("}\n\n")

	buf.WriteString("// IsImmediateFlush reports whether completing rpcID requires an immediate incremental save.\n")
	buf.WriteString("func IsImmediateFlush(id int32) bool {\n")
	buf.WriteString("\treturn byID[id].ImmediateFlush\n")
	buf.WriteString("}\n\n")

	buf.WriteString("// IsRetryable reports whether rpcID is safe for Gate transient-failure retries.\n")
	buf.WriteString("func IsRetryable(id int32) bool {\n")
	buf.WriteString("\treturn byID[id].Retryable\n")
	buf.WriteString("}\n\n")

	buf.WriteString("// All returns a copy of all generated external RPC route specifications ordered by ID.\n")
	buf.WriteString("func All() []RouteSpec {\n")
	buf.WriteString("\tout := make([]RouteSpec, len(allSpecs))\n")
	buf.WriteString("\tcopy(out, allSpecs)\n")
	buf.WriteString("\treturn out\n")
	buf.WriteString("}\n")
	return buf.Bytes()
}

func toUpperSnake(s string) string {
	var out []rune
	runes := []rune(s)
	for i, r := range runes {
		if i > 0 && unicode.IsUpper(r) && (unicode.IsLower(runes[i-1]) || (i+1 < len(runes) && unicode.IsLower(runes[i+1]))) {
			out = append(out, '_')
		}
		out = append(out, unicode.ToUpper(r))
	}
	return string(out)
}

func renderGDScript(entries []rpcEntry) []byte {
	var buf bytes.Buffer
	buf.WriteString("# Code generated by tools/rpcgen; DO NOT EDIT.\n")
	buf.WriteString("extends RefCounted\n")
	buf.WriteString("class_name RpcIDs\n\n")
	for _, e := range entries {
		kind := "RPC"
		if e.IsPush {
			kind = "PUSH"
		}
		fmt.Fprintf(&buf, "const %s := %d # %s.%s (%s)\n", toUpperSnake(e.Name), e.ID, e.Service, e.Name, kind)
	}
	return buf.Bytes()
}

func writeFormattedGo(path string, src []byte) {
	formatted, err := format.Source(src)
	if err != nil {
		fatalf("gofmt %s failed: %v\n%s", path, err, string(src))
	}
	writeText(path, formatted)
}

func writeText(path string, content []byte) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		fatalf("write %s: %v", path, err)
	}
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "rpcgen: "+format+"\n", args...)
	os.Exit(1)
}
