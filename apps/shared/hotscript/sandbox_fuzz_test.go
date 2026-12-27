package hotscript

import "testing"

// FuzzHotScriptReloadAndEval 对无锁规则沙箱 JSON 编译与 AST 求值执行模糊测试，
// 验证任意恶意嵌套/畸形脚本均被深度与步数预算安全拦截，绝不 panic。
func FuzzHotScriptReloadAndEval(f *testing.F) {
	f.Add([]byte(`{"version":"v1","rules":[{"id":"r1","hook":"drop_bonus","when":{"op":"gt","field":"level","value":10},"actions":[{"type":"mul_rate","param":"2.0"}]}]}`), "drop_bonus")
	f.Add([]byte(`{}`), "")
	f.Add([]byte(`{"version":"bad","rules":[{"id":"r","hook":"h","when":{"op":"and","children":[{"op":"eq","field":"a","value":1}]}}]}`), "h")

	f.Fuzz(func(t *testing.T, raw []byte, hook string) {
		if len(raw) > 32*1024 {
			return
		}
		eng := NewEngine()
		if _, err := eng.ReloadJSON(raw, ""); err != nil {
			return
		}
		_, _ = eng.EvalHook(hook, EvalContext{
			Ints: map[string]int64{"level": 20, "a": 1},
			Strs: map[string]string{"world": "w1"},
			Tags: []string{"vip"},
		})
	})
}
