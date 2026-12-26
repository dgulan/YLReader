package parser

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"runtime"
	"sync"
	"testing"
)

func BenchmarkHotpathParserRegex(b *testing.B) {
	const content = "Chapter 123: synthetic body; Chapter 456: another body"
	const expr = "(?i)chapter\\s+(\\d+)"
	b.Run("list", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			v, err := evalListNodesRegex(expr, content)
			if err != nil {
				b.Fatal(err)
			}
			runtime.KeepAlive(v)
		}
	})
	b.Run("regex", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			v, err := evalRegex(expr, content)
			if err != nil {
				b.Fatal(err)
			}
			runtime.KeepAlive(v)
		}
	})
	b.Run("replace", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			v := applyReplace([]string{content}, expr, "Section $1", false)
			runtime.KeepAlive(v)
		}
	})
}

func clearTestRegexCache() {
	compiledRegexps.Lock()
	compiledRegexps.entries = make(map[string]*regexp.Regexp)
	compiledRegexps.Unlock()
}
func TestHotpathRegexCache(t *testing.T) {
	clearTestRegexCache()
	t.Cleanup(clearTestRegexCache)
	first, e := compileCachedRegexp("a(.*)")
	if e != nil {
		t.Fatal(e)
	}
	second, e := compileCachedRegexp("a(.*)")
	if e != nil || first != second {
		t.Fatal("same valid pattern not reused")
	}
	expectedErr := func() error { _, err := regexp.Compile("["); return err }()
	for i := 0; i < 2; i++ {
		re, err := compileCachedRegexp("[")
		if re != nil || err == nil || err.Error() != expectedErr.Error() || reflect.TypeOf(err) != reflect.TypeOf(expectedErr) {
			t.Fatal("compile error contract changed")
		}
	}
	compiledRegexps.RLock()
	_, bad := compiledRegexps.entries["["]
	compiledRegexps.RUnlock()
	if bad {
		t.Fatal("invalid pattern cached")
	}
	for i := 0; i < maxCompiledRegexps-1; i++ {
		if _, err := compileCachedRegexp(fmt.Sprintf("v%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	compiledRegexps.RLock()
	n := len(compiledRegexps.entries)
	compiledRegexps.RUnlock()
	if n != maxCompiledRegexps {
		t.Fatalf("cache count %d", n)
	}
	if _, err := compileCachedRegexp("after-eviction"); err != nil {
		t.Fatal(err)
	}
	compiledRegexps.RLock()
	n = len(compiledRegexps.entries)
	_, old := compiledRegexps.entries["a(.*)"]
	compiledRegexps.RUnlock()
	if n != 1 || old {
		t.Fatal("cache failed to evict at cap")
	}
	if !first.MatchString("abc") {
		t.Fatal("retained evicted expression became unusable")
	}
}
func TestHotpathRegexConcurrent(t *testing.T) {
	clearTestRegexCache()
	t.Cleanup(clearTestRegexCache)
	var wg sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 150; i++ {
				pattern := fmt.Sprintf("(?i)(sample|data)-%d", worker*150+i)
				re, err := compileCachedRegexp(pattern)
				if err != nil || !re.MatchString(fmt.Sprintf("SAMPLE-%d", worker*150+i)) {
					t.Errorf("bad concurrent cached regex")
					return
				}
				a, err := compileCachedRegexp("(a)?b")
				if err != nil || !a.MatchString("b") {
					t.Errorf("bad reused concurrent regex")
					return
				}
				results, err := evalRegex("(a)?b", "b ab")
				if err != nil || !reflect.DeepEqual(results, []string{"", "a"}) {
					t.Errorf("capture behavior changed: %v %v", results, err)
					return
				}
				list, err := evalListNodesRegex("(a)?b", "b ab")
				if err != nil || len(list) != 2 || list[0].text != "" || list[1].text != "a" {
					t.Errorf("list capture behavior changed")
					return
				}
				replaced := applyReplace([]string{"ab ab"}, "(a)b", "$1!", true)
				if !reflect.DeepEqual(replaced, []string{"a! ab"}) {
					t.Errorf("replacement semantics changed %v", replaced)
					return
				}
				compiledRegexps.RLock()
				n := len(compiledRegexps.entries)
				compiledRegexps.RUnlock()
				if n > maxCompiledRegexps {
					t.Errorf("cache exceeded cap %d", n)
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	if _, err := evalRegex("[", "sample"); !errors.Is(err, ErrRuleSyntax) {
		t.Fatal("regex error classification changed")
	}
	if _, err := evalListNodesRegex("[", "sample"); !errors.Is(err, ErrRuleSyntax) {
		t.Fatal("list error classification changed")
	}
	if got := applyReplace([]string{"sample"}, "[", "x", false); !reflect.DeepEqual(got, []string{"sample"}) {
		t.Fatal("invalid replace no-op changed")
	}
}
