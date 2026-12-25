package wordfilter

import (
	"strings"
	"testing"
)

func TestWordFilterBlockMaskNormalizationAndHotReload(t *testing.T) {
	f := New([]string{"BadWord", "违禁词", "hack"})

	// 1. Exact, case-insensitive, full-width, and obfuscated separator matches.
	cases := []string{
		"this is a BADWORD here",
		"ＢａｄＷｏｒｄ",
		"b.a_d-w o r d",
		"包含违_禁.词内容",
		"H-A-C-K!",
	}
	for _, c := range cases {
		if !f.Contains(c) {
			t.Fatalf("expected Contains(%q) == true", c)
		}
	}
	if f.Contains("hello frontier adventurer") {
		t.Fatal("clean sentence falsely flagged")
	}

	// 2. Mask replaces exact rune spans including obfuscation separators, keeping clean text intact.
	masked := f.Mask("Hi b.a_d-word and 违禁词!")
	if strings.Contains(strings.ToLower(masked), "bad") || strings.Contains(masked, "违禁") {
		t.Fatalf("expected sensitive spans masked, got %q", masked)
	}
	if !strings.HasPrefix(masked, "Hi ") || !strings.HasSuffix(masked, "!") {
		t.Fatalf("expected surrounding clean text preserved, got %q", masked)
	}

	// 3. Name normalization collapses full-width and case consistently.
	if NormalizeName("  Ａｌｉｃｅ ") != "alice" {
		t.Fatalf("unexpected NormalizeName result: %q", NormalizeName("  Ａｌｉｃｅ "))
	}

	// 4. Atomic hot reload via reader replaces global dictionary without locks.
	prev := Default()
	t.Cleanup(func() { defaultFilter.Store(prev) })
	loaded, err := ReloadFromReader(strings.NewReader("# comment\n\nsecretban\n"))
	if err != nil || loaded.WordCount() != 1 || !Default().Contains("my Secret-Ban test") {
		t.Fatalf("ReloadFromReader failed: loaded=%+v err=%v", loaded, err)
	}
}
