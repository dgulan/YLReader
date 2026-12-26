package parser

import (
	"regexp"
	"sync"
)

const maxCompiledRegexps = 512

var compiledRegexps = struct {
	sync.RWMutex
	entries map[string]*regexp.Regexp
}{entries: make(map[string]*regexp.Regexp)}

// Compiled rules are read-only; regexp.Regexp supports concurrent matching.
// Compile outside the lock, never cache errors, and bound retained entries.
func compileCachedRegexp(expr string) (*regexp.Regexp, error) {
	compiledRegexps.RLock()
	re := compiledRegexps.entries[expr]
	compiledRegexps.RUnlock()
	if re != nil {
		return re, nil
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, err
	}
	compiledRegexps.Lock()
	defer compiledRegexps.Unlock()
	if cached := compiledRegexps.entries[expr]; cached != nil {
		return cached, nil
	}
	if len(compiledRegexps.entries) >= maxCompiledRegexps {
		compiledRegexps.entries = make(map[string]*regexp.Regexp)
	}
	compiledRegexps.entries[expr] = re
	return re, nil
}
