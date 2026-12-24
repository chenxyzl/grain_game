package iface

import (
	"fmt"
	"reflect"
	"strings"

	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
)

// IDataModuleBinder 由 BasePlayerModule[M] 实现，供 Player 在模块注册期校验类型绑定、
// 在角色加载期自动从 *model.Character 注入归属子模型并初始化其内部容器。
type IDataModuleBinder interface {
	ValidateDataBinding()
	BindData(ch *model.Character)
}

type dirtySubModel interface {
	IsDirty() bool
	CleanDirty()
}

type charSubModelBinding struct {
	fieldName string
	subType   reflect.Type
	elemType  reflect.Type
	getter    reflect.Value
	setter    reflect.Value
}

var (
	noModelType = reflect.TypeFor[NoModel]()
	// charSubModelBindings 在进程启动时通过一次反射扫描构建完成，之后全局只读（并发无锁安全）。
	charSubModelBindings = buildCharSubModelBindings()
)

func buildCharSubModelBindings() map[reflect.Type]charSubModelBinding {
	charPtrType := reflect.TypeFor[*model.Character]()
	dirtyIface := reflect.TypeFor[dirtySubModel]()
	bindings := make(map[reflect.Type]charSubModelBinding)

	for i := range charPtrType.NumMethod() {
		gm := charPtrType.Method(i)
		if !strings.HasPrefix(gm.Name, "Get") || len(gm.Name) <= 3 {
			continue
		}
		if gm.Type.NumIn() != 1 || gm.Type.NumOut() != 1 {
			continue
		}
		subType := gm.Type.Out(0)
		if subType.Kind() != reflect.Pointer || subType.Elem().Kind() != reflect.Struct {
			continue
		}
		if !subType.Implements(dirtyIface) {
			continue
		}
		fieldName := strings.TrimPrefix(gm.Name, "Get")
		sm, ok := charPtrType.MethodByName("Set" + fieldName)
		if !ok || sm.Type.NumIn() != 2 || sm.Type.NumOut() != 0 || sm.Type.In(1) != subType {
			continue
		}
		if prev, dup := bindings[subType]; dup {
			panic(fmt.Sprintf("duplicate Character sub-model type %s on fields %s and %s", subType, prev.fieldName, fieldName))
		}
		bindings[subType] = charSubModelBinding{
			fieldName: fieldName,
			subType:   subType,
			elemType:  subType.Elem(),
			getter:    gm.Func,
			setter:    sm.Func,
		}
	}
	return bindings
}

// RegisteredSubModelCount 返回 Character 上通过启动期扫描发现的可绑定子模型数量（供单测核验）。
func RegisteredSubModelCount() int {
	return len(charSubModelBindings)
}

func isNoModel[M any]() bool {
	return reflect.TypeFor[M]() == noModelType
}

func lookupCharSubModel(subType reflect.Type) (charSubModelBinding, bool) {
	b, ok := charSubModelBindings[subType]
	return b, ok
}

func bindCharSubModel[M any](ch *model.Character) *M {
	if ch == nil {
		panic("cannot bind module data to nil Character")
	}
	subType := reflect.TypeFor[*M]()
	b, ok := lookupCharSubModel(subType)
	if !ok {
		panic("character sub-model binding not found for type: " + subType.String())
	}
	chVal := reflect.ValueOf(ch)
	cur := b.getter.Call([]reflect.Value{chVal})[0]
	if cur.IsNil() {
		cur = reflect.New(b.elemType)
		b.setter.Call([]reflect.Value{chVal, cur})
	}
	sub := cur.Interface().(*M)
	if initer, ok := any(sub).(model.ContainerInitializer); ok {
		initer.EnsureContainers()
	}
	return sub
}

// BasePlayerModule 是所有 PlayerActor 业务模块的统一泛型基类：
//   - 持久化模块嵌入 BasePlayerModule[model.CharXxx]：
//     * 注册期：Player.RegisterModule 自动校验 *M 在 *model.Character 上存在唯一绑定（Fail-Fast）
//     * 加载期：Player.BindCharacter 自动将归属子模型注入 data 并初始化内部容器
//     * 运行期：m.Data() 直接返回强类型 *M（单条指针读 + nil 防呆，零反射、零分配）
//   - 无持久化数据模块嵌入 BasePlayerModule[iface.NoModel]（或 struct{}）：
//     * 注册期与加载期自动跳过绑定（零额外开销），误调 Data() 时立即 panic 防呆
//
// 所有权约束：仅模块自身可通过 m.Data() 修改归属子模型，严禁经业务接口向外暴露 *M 指针。
type BasePlayerModule[M any] struct {
	giface.BaseModule[IPlayer]
	data *M
}

func (b *BasePlayerModule[M]) ValidateDataBinding() {
	if isNoModel[M]() {
		return
	}
	subType := reflect.TypeFor[*M]()
	if _, ok := lookupCharSubModel(subType); !ok {
		panic("character sub-model binding not found for type: " + subType.String())
	}
}

func (b *BasePlayerModule[M]) BindData(ch *model.Character) {
	if isNoModel[M]() {
		return
	}
	b.data = bindCharSubModel[M](ch)
}

// Data 返回已自动绑定的强类型子模型指针。
// 在 BindCharacter 完成之前调用，或对声明为 NoModel 的模块调用时，均会立即 panic 暴露误用。
func (b *BasePlayerModule[M]) Data() *M {
	if b.data == nil {
		if isNoModel[M]() {
			panic("module declared NoModel has no persistent data")
		}
		panic("module data accessed before BindCharacter: *" + reflect.TypeFor[M]().String())
	}
	return b.data
}
